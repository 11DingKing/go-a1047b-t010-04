package service

import (
	"context"
	"fmt"
	"time"

	"arcticexpress/internal/domain"
	"arcticexpress/internal/store"
)

// ShippingService owns the post-allocation lifecycle: loading, temperature
// monitoring, sailing, delay-driven reschedule, and document-deadline
// enforcement.
type ShippingService struct {
	store *store.Store
	clock domain.Clock
}

// NewShippingService constructs a ShippingService.
func NewShippingService(s *store.Store) *ShippingService {
	return &ShippingService{store: s, clock: s.Clock()}
}

// StartLoading moves a deposit-paid booking into the loading state. If any cargo
// batch is already over threshold the booking is frozen instead and an
// escort-review notification is emitted.
func (s *ShippingService) StartLoading(ctx context.Context, bookingID string) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if booking.HasFrozenBatch() {
		return nil, domain.ErrBookingFrozen
	}
	if booking.HasOverThresholdBatch() {
		if err := booking.Transition(domain.StatusFrozen, s.clock.Now()); err != nil {
			return nil, err
		}
		s.store.AddNotification(bookingID, "temperature_freeze",
			"cargo batch over threshold; shipment frozen pending escort review")
		_ = s.store.UpdateBooking(ctx, booking)
		return booking, domain.ErrTemperatureExceeded
	}
	if err := booking.Transition(domain.StatusLoading, s.clock.Now()); err != nil {
		return nil, err
	}
	if err := s.store.UpdateBooking(ctx, booking); err != nil {
		return nil, err
	}
	return booking, nil
}

// ReportTemperature records a temperature reading for a specific batch. If the
// reading exceeds the batch's band the booking is frozen and the escort
// specialist is notified.
func (s *ShippingService) ReportTemperature(ctx context.Context, bookingID, batchID string, tempC float64) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	batch := booking.FindBatch(batchID)
	if batch == nil {
		return nil, fmt.Errorf("batch %s not found in booking %s", batchID, bookingID)
	}
	now := s.clock.Now()
	if err := batch.ReportTemperature(tempC, now); err != nil {
		if err == domain.ErrTemperatureExceeded {
			batch.Freeze(now)
			booking.Status = domain.StatusFrozen
			booking.UpdatedAt = now
			s.store.AddNotification(bookingID, "temperature_freeze",
				fmt.Sprintf("batch %s exceeded threshold at %.1fC; shipment frozen", batchID, tempC))
			_ = s.store.UpdateBooking(ctx, booking)
			return booking, domain.ErrTemperatureExceeded
		}
		return booking, err
	}
	_ = s.store.UpdateBooking(ctx, booking)
	return booking, nil
}

// ReviewTemperature clears a frozen batch after an escort specialist confirms
// the cargo is safe, returning the booking to the loading state.
func (s *ShippingService) ReviewTemperature(ctx context.Context, bookingID, batchID, reviewer string) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if booking.Status != domain.StatusFrozen {
		return nil, fmt.Errorf("%w: booking is not frozen", domain.ErrInvalidState)
	}
	batch := booking.FindBatch(batchID)
	if batch == nil {
		return nil, fmt.Errorf("batch %s not found", batchID)
	}
	batch.ClearReview(reviewer, s.clock.Now())
	if !booking.HasFrozenBatch() {
		if err := booking.Transition(domain.StatusLoading, s.clock.Now()); err != nil {
			return nil, err
		}
	}
	s.store.AddNotification(bookingID, "temperature_review",
		fmt.Sprintf("batch %s reviewed and cleared by %s", batchID, reviewer))
	if err := s.store.UpdateBooking(ctx, booking); err != nil {
		return nil, err
	}
	return booking, nil
}

// CompleteLoading transitions a loading booking to loaded, signifying the cargo
// is stowed and ready to sail.
func (s *ShippingService) CompleteLoading(ctx context.Context, bookingID string) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if err := booking.Transition(domain.StatusLoaded, s.clock.Now()); err != nil {
		return nil, err
	}
	if err := s.store.UpdateBooking(ctx, booking); err != nil {
		return nil, err
	}
	return booking, nil
}

// SubmitDocument files a single document for a booking.
func (s *ShippingService) SubmitDocument(ctx context.Context, bookingID string, docType domain.DocumentType) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	for i := range booking.Documents {
		if booking.Documents[i].Type == docType {
			booking.Documents[i].Submit(s.clock.Now())
			_ = s.store.UpdateBooking(ctx, booking)
			return booking, nil
		}
	}
	return nil, fmt.Errorf("document type %s not declared for booking", docType)
}

// SailVoyage transitions a scheduled voyage to sailed and advances every
// loaded booking on that voyage to sailed.
func (s *ShippingService) SailVoyage(ctx context.Context, voyageID string) error {
	voyage, err := s.store.GetVoyage(ctx, voyageID)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	if err := voyage.Sail(now); err != nil {
		return err
	}
	bookings, err := s.store.ListBookingsByVoyage(ctx, voyageID)
	if err != nil {
		return err
	}
	for _, b := range bookings {
		if b.Status == domain.StatusLoaded {
			_ = b.Transition(domain.StatusSailed, now)
			b.SailedAt = &now
			_ = s.store.UpdateBooking(ctx, b)
		}
	}
	return nil
}

// ReportDelay records a delay on a voyage. If the delay exceeds 24 hours every
// sailed booking on that voyage is rescheduled to the next voyage at the
// original locked price and a compensation record is created.
func (s *ShippingService) ReportDelay(ctx context.Context, voyageID string, hours float64) ([]string, error) {
	voyage, err := s.store.GetVoyage(ctx, voyageID)
	if err != nil {
		return nil, err
	}
	voyage.ReportDelay(hours)
	_ = s.store.UpdateVoyage(ctx, voyage)

	if !voyage.IsDelayedBeyond(domain.DelayRescheduleThresholdHours) {
		return nil, nil
	}

	var rescheduled []string
	bookings, err := s.store.ListBookingsByVoyage(ctx, voyageID)
	if err != nil {
		return nil, err
	}
	for _, b := range bookings {
		if b.Status != domain.StatusSailed {
			continue
		}
		if err := s.rescheduleBooking(ctx, b, voyage, hours); err != nil {
			continue
		}
		rescheduled = append(rescheduled, b.ID)
	}
	return rescheduled, nil
}

// rescheduleBooking moves a booking to the next voyage, preserves the original
// price, and records a compensation payout proportional to the delay.
func (s *ShippingService) rescheduleBooking(ctx context.Context, b *domain.Booking, oldVoyage *domain.Voyage, delayHours float64) error {
	if oldVoyage.NextVoyageID == "" {
		s.store.AddNotification(b.ID, "reschedule_failed", "no next voyage configured")
		return domain.ErrNoNextVoyage
	}
	nextVoyage, err := s.store.GetVoyage(ctx, oldVoyage.NextVoyageID)
	if err != nil {
		return err
	}
	if !nextVoyage.HasCapacity(b.RequiredCapacity) {
		return domain.ErrInsufficientCapacity
	}
	_ = nextVoyage.Reserve(b.RequiredCapacity)
	_ = s.store.UpdateVoyage(ctx, nextVoyage)
	compensation := b.UnitPrice * b.RequiredCapacity * (delayHours / 100.0)
	if err := b.RescheduleTo(nextVoyage.ID, fmt.Sprintf("delay %.0fh exceeded threshold", delayHours), compensation, s.clock.Now()); err != nil {
		return err
	}
	b.AddNotification(fmt.Sprintf("rescheduled to voyage %s at original price %.2f; compensation %.2f", nextVoyage.ID, b.UnitPrice, compensation))
	s.store.AddNotification(b.ID, "delay_reschedule",
		fmt.Sprintf("voyage delayed %.0fh; rescheduled to %s with compensation %.2f", delayHours, nextVoyage.ID, compensation))
	return s.store.UpdateBooking(ctx, b)
}

// CheckDocumentDeadlines enforces the rule that destination-port documents must
// be submitted 48 hours before sailing. Bookings with outstanding documents are
// rerouted to the next port on the voyage and the customer is notified.
func (s *ShippingService) CheckDocumentDeadlines(ctx context.Context, voyageID string) ([]string, error) {
	voyage, err := s.store.GetVoyage(ctx, voyageID)
	if err != nil {
		return nil, err
	}
	deadline := voyage.ScheduledATD.Add(-time.Duration(domain.DocumentDeadlineHours) * time.Hour)
	if s.clock.Now().Before(deadline) {
		return nil, nil
	}

	var rerouted []string
	bookings, err := s.store.ListBookingsByVoyage(ctx, voyageID)
	if err != nil {
		return nil, err
	}
	for _, b := range bookings {
		if b.IsTerminal() {
			continue
		}
		if domain.AllDocumentsSubmitted(b.Documents) {
			continue
		}
		nextPort, ok := voyage.NextPortAfter(b.DestinationPort)
		if !ok {
			s.store.AddNotification(b.ID, "document_missing",
				"documents missing and no later port available on voyage")
			continue
		}
		b.RerouteToPort(nextPort, s.clock.Now())
		s.store.AddNotification(b.ID, "document_deadline",
			fmt.Sprintf("documents not submitted %dh before sailing; rerouted to %s",
				domain.DocumentDeadlineHours, nextPort))
		_ = s.store.UpdateBooking(ctx, b)
		rerouted = append(rerouted, b.ID)
	}
	return rerouted, nil
}

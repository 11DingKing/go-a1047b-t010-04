package service

import (
	"context"
	"fmt"
	"time"

	"arcticexpress/internal/domain"
	"arcticexpress/internal/store"
)

// BookingService orchestrates the submission, validation, allocation, deposit
// and cancellation flows. It is the application layer above the store and
// domain; all cross-entity invariants are enforced here.
type BookingService struct {
	store *store.Store
	clock domain.Clock
}

// NewBookingService constructs a BookingService.
func NewBookingService(s *store.Store) *BookingService {
	return &BookingService{store: s, clock: s.Clock()}
}

// SubmitBookingRequest is the input DTO for a new booking.
type SubmitBookingRequest struct {
	IdempotencyKey  string
	CustomerID      string
	VoyageID        string
	OriginPort      string
	DestinationPort string
	CargoBatches    []domain.CargoBatch
	Documents       []domain.Document
}

// SubmitBooking validates port order and document declarations, then creates a
// pending booking. The caller must invoke AllocateVoyage separately to trigger
// the credit-weighted space allocation; this separation lets multiple
// concurrent submissions compete in a single deterministic pass.
func (s *BookingService) SubmitBooking(ctx context.Context, req SubmitBookingRequest) (*domain.Booking, error) {
	if req.IdempotencyKey == "" {
		return nil, fmt.Errorf("idempotency key is required")
	}
	if existing, err := s.store.GetBookingByIdempotencyKey(ctx, req.IdempotencyKey); err == nil && existing != nil {
		return existing, domain.ErrDuplicateIdempotency
	}

	customer, err := s.store.GetCustomer(ctx, req.CustomerID)
	if err != nil {
		return nil, fmt.Errorf("customer lookup: %w", err)
	}

	voyage, err := s.store.GetVoyage(ctx, req.VoyageID)
	if err != nil {
		return nil, fmt.Errorf("voyage lookup: %w", err)
	}

	if err := voyage.ValidatePortOrder(req.OriginPort, req.DestinationPort); err != nil {
		return nil, fmt.Errorf("port validation: %w", err)
	}

	if !domain.HasRequiredDocumentTypes(req.Documents) {
		return nil, domain.ErrMissingDocuments
	}

	if len(req.CargoBatches) == 0 {
		return nil, fmt.Errorf("at least one cargo batch is required")
	}

	var requiredCapacity float64
	for _, b := range req.CargoBatches {
		requiredCapacity += b.VolumeCBM
	}

	now := s.clock.Now()
	booking := &domain.Booking{
		ID:               domain.NewID("bk"),
		IdempotencyKey:   req.IdempotencyKey,
		CustomerID:       req.CustomerID,
		AccountManagerID: customer.AccountManagerID,
		VoyageID:         req.VoyageID,
		OriginPort:       req.OriginPort,
		DestinationPort:  req.DestinationPort,
		CargoBatches:     req.CargoBatches,
		RequiredCapacity: requiredCapacity,
		Status:           domain.StatusPending,
		CreditRating:     customer.CreditRating,
		UnitPrice:        voyage.UnitPrice,
		Documents:        req.Documents,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := s.store.CreateBooking(ctx, booking); err != nil {
		return nil, err
	}
	return booking, nil
}

// AllocateVoyage runs the batch allocation pass for all pending bookings on a
// voyage, resolving concurrent competition by credit rating then order time.
func (s *BookingService) AllocateVoyage(ctx context.Context, voyageID string) (*store.AllocationResult, error) {
	return s.store.AllocateVoyageSpace(ctx, voyageID)
}

// PayDeposit records a deposit payment for a space-locked booking.
func (s *BookingService) PayDeposit(ctx context.Context, bookingID string) (*domain.Booking, error) {
	booking, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if err := booking.PayDeposit(s.clock.Now()); err != nil {
		return nil, err
	}
	if err := s.store.UpdateBooking(ctx, booking); err != nil {
		return nil, err
	}
	return booking, nil
}

// CancelBooking cancels a booking and, when it held space, promotes waitlisted
// bookings to fill the released capacity.
func (s *BookingService) CancelBooking(ctx context.Context, bookingID string) (*domain.Booking, *store.AllocationResult, error) {
	result, err := s.store.CancelBookingSpace(ctx, bookingID)
	if err != nil {
		return nil, nil, err
	}
	updated, err := s.store.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, nil, err
	}
	return updated, result, nil
}

// ReleaseExpiredDeposits scans for space-locked bookings whose deposit deadline
// has passed, releases their space, and promotes the waitlist. It returns the
// IDs of bookings that were released. This is the failure-recovery path invoked
// by the background scheduler.
func (s *BookingService) ReleaseExpiredDeposits(ctx context.Context) ([]string, error) {
	locked, err := s.store.ListBookingsByStatus(ctx, domain.StatusSpaceLocked)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	var released []string
	for _, b := range locked {
		if !b.IsDepositOverdue(now) {
			continue
		}
		if err := s.store.ReleaseBookingSpace(ctx, b.ID); err != nil {
			continue
		}
		released = append(released, b.ID)
		s.store.AddNotification(b.ID, "deposit_timeout",
			"deposit deadline expired; space released")
		if _, err := s.store.PromoteWaitlist(ctx, b.VoyageID); err != nil {
			continue
		}
	}
	return released, nil
}

// GetBooking retrieves a booking by ID.
func (s *BookingService) GetBooking(ctx context.Context, id string) (*domain.Booking, error) {
	return s.store.GetBooking(ctx, id)
}

// ListBookingsByVoyage returns all bookings associated with a voyage.
func (s *BookingService) ListBookingsByVoyage(ctx context.Context, voyageID string) ([]*domain.Booking, error) {
	return s.store.ListBookingsByVoyage(ctx, voyageID)
}

// deadlineHelp returns the deposit deadline for testing and observability.
func (s *BookingService) depositDeadline(booking *domain.Booking) *time.Time {
	return booking.DepositDeadline
}

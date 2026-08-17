package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"arcticexpress/internal/domain"
	"arcticexpress/internal/store"
)

// helper: fully progress a booking through submit → allocate → deposit → loading.
func fullBookingToLoading(t *testing.T, clock *domain.FixedClock, st *store.Store, bs *BookingService, ss *ShippingService, idKey, customerID, voyageID string, tMin, tMax float64) *domain.Booking {
	t.Helper()
	ctx := context.Background()
	b, err := bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  idKey,
		CustomerID:      customerID,
		VoyageID:        voyageID,
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("batch_"+idKey, 10, tMin, tMax)},
		Documents:       requiredDocs(),
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := bs.AllocateVoyage(ctx, voyageID); err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if _, err := bs.PayDeposit(ctx, b.ID); err != nil {
		t.Fatalf("deposit: %v", err)
	}
	if _, err := ss.StartLoading(ctx, b.ID); err != nil {
		t.Fatalf("start loading: %v", err)
	}
	got, _ := bs.GetBooking(ctx, b.ID)
	return got
}

func TestTemperatureFreezeAndReview(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	ss := NewShippingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	b := fullBookingToLoading(t, clock, st, bs, ss, "temp1", "cust1", "vy1", -10, 25)
	if b.Status != domain.StatusLoading {
		t.Fatalf("expected loading, got %s", b.Status)
	}

	// report an over-threshold temperature → freeze
	_, err := ss.ReportTemperature(ctx, b.ID, "batch_temp1", 30.0)
	if !errors.Is(err, domain.ErrTemperatureExceeded) {
		t.Fatalf("expected ErrTemperatureExceeded, got %v", err)
	}
	frozen, _ := bs.GetBooking(ctx, b.ID)
	if frozen.Status != domain.StatusFrozen {
		t.Fatalf("expected frozen, got %s", frozen.Status)
	}

	// review clears the freeze and returns to loading
	cleared, err := ss.ReviewTemperature(ctx, b.ID, "batch_temp1", "escort_001")
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if cleared.Status != domain.StatusLoading {
		t.Fatalf("expected loading after review, got %s", cleared.Status)
	}

	// complete loading after review
	loaded, err := ss.CompleteLoading(ctx, b.ID)
	if err != nil {
		t.Fatalf("complete loading: %v", err)
	}
	if loaded.Status != domain.StatusLoaded {
		t.Fatalf("expected loaded, got %s", loaded.Status)
	}
}

func TestStartLoadingFreezesOnOverThreshold(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	ss := NewShippingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	b, err := bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  "sl1",
		CustomerID:      "cust1",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("batch_sl1", 10, -10, 25)},
		Documents:       requiredDocs(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bs.AllocateVoyage(ctx, "vy1"); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.PayDeposit(ctx, b.ID); err != nil {
		t.Fatal(err)
	}

	// Simulate a pre-existing over-threshold reading on the batch before loading
	// starts (device reported a bad reading while the booking was deposit_paid).
	booking, _ := bs.GetBooking(ctx, b.ID)
	booking.CargoBatches[0].CurrentTempC = 40.0
	now := clock.Now()
	booking.CargoBatches[0].LastReportedAt = &now
	_ = st.UpdateBooking(ctx, booking)

	_, err = ss.StartLoading(ctx, b.ID)
	if !errors.Is(err, domain.ErrTemperatureExceeded) {
		t.Fatalf("expected ErrTemperatureExceeded on over-threshold loading, got %v", err)
	}
	after, _ := bs.GetBooking(ctx, b.ID)
	if after.Status != domain.StatusFrozen {
		t.Fatalf("expected frozen after over-threshold loading attempt, got %s", after.Status)
	}
}

func TestSailVoyageAdvancesBookings(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	ss := NewShippingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	b := fullBookingToLoading(t, clock, st, bs, ss, "sail1", "cust1", "vy1", -10, 25)
	if _, err := ss.CompleteLoading(ctx, b.ID); err != nil {
		t.Fatalf("complete loading: %v", err)
	}

	if err := ss.SailVoyage(ctx, "vy1"); err != nil {
		t.Fatalf("sail: %v", err)
	}
	sailed, _ := bs.GetBooking(ctx, b.ID)
	if sailed.Status != domain.StatusSailed {
		t.Fatalf("expected sailed, got %s", sailed.Status)
	}
	voyage, _ := st.GetVoyage(ctx, "vy1")
	if voyage.Status != domain.VoyageStatusSailed {
		t.Fatalf("voyage should be sailed, got %s", voyage.Status)
	}
}

func TestDelayReschedule(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	ss := NewShippingService(st)
	seedCustomer(t, st, "cust1", 7)
	// First voyage has a next-voyage link; the second voyage is the reschedule target.
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "vy2")
	seedVoyage(t, st, "vy2", 100, clock.Now().Add(240*time.Hour), "")

	ctx := context.Background()
	b := fullBookingToLoading(t, clock, st, bs, ss, "delay1", "cust1", "vy1", -10, 25)
	if _, err := ss.CompleteLoading(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := ss.SailVoyage(ctx, "vy1"); err != nil {
		t.Fatal(err)
	}

	originalPrice := b.UnitPrice
	rescheduled, err := ss.ReportDelay(ctx, "vy1", 30.0)
	if err != nil {
		t.Fatalf("report delay: %v", err)
	}
	if len(rescheduled) != 1 || rescheduled[0] != b.ID {
		t.Fatalf("expected booking %s rescheduled, got %v", b.ID, rescheduled)
	}

	after, _ := bs.GetBooking(ctx, b.ID)
	if after.Status != domain.StatusRescheduled {
		t.Fatalf("expected rescheduled, got %s", after.Status)
	}
	if after.VoyageID != "vy2" {
		t.Fatalf("expected voyage vy2, got %s", after.VoyageID)
	}
	if after.OriginalVoyageID != "vy1" {
		t.Fatalf("expected original voyage vy1, got %s", after.OriginalVoyageID)
	}
	if after.UnitPrice != originalPrice {
		t.Fatalf("price should be preserved: expected %.2f, got %.2f", originalPrice, after.UnitPrice)
	}
	if after.Compensation == nil || after.Compensation.Amount <= 0 {
		t.Fatalf("compensation should be recorded, got %+v", after.Compensation)
	}
}

func TestDocumentDeadlineReroute(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	ss := NewShippingService(st)
	seedCustomer(t, st, "cust1", 7)
	// Scheduled ATD is 24h away — inside the 48h document deadline window.
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(24*time.Hour), "")

	ctx := context.Background()
	b, err := bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  "doc1",
		CustomerID:      "cust1",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("batch_doc1", 10, -10, 25)},
		Documents:       requiredDocs(), // both documents in "missing" status
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bs.AllocateVoyage(ctx, "vy1"); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.PayDeposit(ctx, b.ID); err != nil {
		t.Fatal(err)
	}

	rerouted, err := ss.CheckDocumentDeadlines(ctx, "vy1")
	if err != nil {
		t.Fatalf("check doc deadlines: %v", err)
	}
	if len(rerouted) != 1 || rerouted[0] != b.ID {
		t.Fatalf("expected booking %s rerouted, got %v", b.ID, rerouted)
	}
	after, _ := bs.GetBooking(ctx, b.ID)
	if after.DestinationPort != "DEHAM" {
		t.Fatalf("expected destination rerouted to DEHAM, got %s", after.DestinationPort)
	}
}

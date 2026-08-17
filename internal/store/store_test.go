package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"arcticexpress/internal/domain"
)

func newTestClock() *domain.FixedClock {
	return domain.NewFixedClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
}

func setupVoyage(t *testing.T, s *Store, id string, capacity float64) *domain.Voyage {
	t.Helper()
	v, err := domain.NewVoyage(id, "MV Test", "CNSHA", []domain.PortCall{
		{PortCode: "CNSHA", Sequence: 1, ETA: time.Now()},
		{PortCode: "NLRTM", Sequence: 2, ETA: time.Now().Add(48 * time.Hour)},
		{PortCode: "DEHAM", Sequence: 3, ETA: time.Now().Add(72 * time.Hour)},
	}, capacity, 100.0, time.Now().Add(120*time.Hour))
	if err != nil {
		t.Fatalf("create voyage: %v", err)
	}
	if err := s.CreateVoyage(context.Background(), v); err != nil {
		t.Fatalf("store voyage: %v", err)
	}
	return v
}

func makeBooking(id, voyageID, customerID string, credit int, capacity float64, created time.Time) *domain.Booking {
	return &domain.Booking{
		ID:               id,
		IdempotencyKey:   id,
		CustomerID:       customerID,
		VoyageID:         voyageID,
		OriginPort:       "CNSHA",
		DestinationPort:  "NLRTM",
		RequiredCapacity: capacity,
		Status:           domain.StatusPending,
		CreditRating:     credit,
		UnitPrice:        100.0,
		CreatedAt:        created,
		UpdatedAt:        created,
		CargoBatches:     []domain.CargoBatch{{ID: "b1", VolumeCBM: capacity}},
	}
}

func TestAllocateVoyageSpaceCreditPriority(t *testing.T) {
	s := New(newTestClock())
	setupVoyage(t, s, "vy1", 50)

	ctx := context.Background()
	// Low-credit forwarder submits first (earlier timestamp)
	bkLow := makeBooking("bk_low", "vy1", "ff_low", 3, 50, time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	bkHigh := makeBooking("bk_high", "vy1", "ff_high", 9, 50, time.Date(2026, 6, 1, 8, 0, 1, 0, time.UTC))
	if err := s.CreateBooking(ctx, bkLow); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBooking(ctx, bkHigh); err != nil {
		t.Fatal(err)
	}

	result, err := s.AllocateVoyageSpace(ctx, "vy1")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if len(result.Allocated) != 1 || result.Allocated[0] != "bk_high" {
		t.Fatalf("higher-credit booking should win, got %v", result.Allocated)
	}
	if len(result.Waitlisted) != 1 || result.Waitlisted[0] != "bk_low" {
		t.Fatalf("lower-credit booking should be waitlisted, got %v", result.Waitlisted)
	}
}

func TestAllocateVoyageSpaceOrderTimeTiebreak(t *testing.T) {
	s := New(newTestClock())
	setupVoyage(t, s, "vy2", 30)

	ctx := context.Background()
	t0 := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	bkA := makeBooking("bkA", "vy2", "ffA", 7, 30, t0)
	bkB := makeBooking("bkB", "vy2", "ffB", 7, 30, t0.Add(1*time.Second))
	if err := s.CreateBooking(ctx, bkA); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBooking(ctx, bkB); err != nil {
		t.Fatal(err)
	}

	result, err := s.AllocateVoyageSpace(ctx, "vy2")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if len(result.Allocated) != 1 || result.Allocated[0] != "bkA" {
		t.Fatalf("earlier booking should win on tie, got %v", result.Allocated)
	}
}

func TestAllocateOverflowToWaitlist(t *testing.T) {
	s := New(newTestClock())
	setupVoyage(t, s, "vy3", 40)

	ctx := context.Background()
	bk1 := makeBooking("bk1", "vy3", "ff1", 5, 25, time.Now())
	bk2 := makeBooking("bk2", "vy3", "ff2", 5, 25, time.Now().Add(time.Second))
	if err := s.CreateBooking(ctx, bk1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBooking(ctx, bk2); err != nil {
		t.Fatal(err)
	}

	result, err := s.AllocateVoyageSpace(ctx, "vy3")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if len(result.Allocated) != 1 || len(result.Waitlisted) != 1 {
		t.Fatalf("expected 1 allocated + 1 waitlisted, got %+v", result)
	}
	bk2After, _ := s.GetBooking(ctx, "bk2")
	if bk2After.Status != domain.StatusWaitlisted {
		t.Fatalf("bk2 should be waitlisted, got %s", bk2After.Status)
	}
}

func TestCancelPromotesWaitlist(t *testing.T) {
	s := New(newTestClock())
	setupVoyage(t, s, "vy4", 25)

	ctx := context.Background()
	bk1 := makeBooking("bk1", "vy4", "ff1", 8, 25, time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	bk2 := makeBooking("bk2", "vy4", "ff2", 5, 25, time.Date(2026, 6, 1, 8, 0, 1, 0, time.UTC))
	if err := s.CreateBooking(ctx, bk1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBooking(ctx, bk2); err != nil {
		t.Fatal(err)
	}

	if _, err := s.AllocateVoyageSpace(ctx, "vy4"); err != nil {
		t.Fatal(err)
	}

	bk1After, _ := s.GetBooking(ctx, "bk1")
	if bk1After.Status != domain.StatusSpaceLocked {
		t.Fatalf("bk1 should be locked, got %s", bk1After.Status)
	}

	result, err := s.CancelBookingSpace(ctx, "bk1")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if len(result.Allocated) != 1 || result.Allocated[0] != "bk2" {
		t.Fatalf("bk2 should be promoted after bk1 cancel, got %v", result.Allocated)
	}
	bk2After, _ := s.GetBooking(ctx, "bk2")
	if bk2After.Status != domain.StatusSpaceLocked {
		t.Fatalf("bk2 should be space_locked after promotion, got %s", bk2After.Status)
	}
}

func TestIdempotencyKeyPreventsDuplicate(t *testing.T) {
	s := New(newTestClock())
	ctx := context.Background()
	bk := makeBooking("bkX", "vy5", "ff1", 5, 10, time.Now())
	bk.IdempotencyKey = "key-123"
	if err := s.CreateBooking(ctx, bk); err != nil {
		t.Fatal(err)
	}
	dup := makeBooking("bkY", "vy5", "ff1", 5, 10, time.Now())
	dup.IdempotencyKey = "key-123"
	if err := s.CreateBooking(ctx, dup); !errors.Is(err, domain.ErrDuplicateIdempotency) {
		t.Fatalf("duplicate idempotency key should be rejected, got %v", err)
	}
	found, err := s.GetBookingByIdempotencyKey(ctx, "key-123")
	if err != nil {
		t.Fatalf("lookup by key: %v", err)
	}
	if found.ID != "bkX" {
		t.Fatalf("should return original booking bkX, got %s", found.ID)
	}
}

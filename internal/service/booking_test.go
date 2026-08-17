package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"arcticexpress/internal/domain"
	"arcticexpress/internal/store"
)

func testClock() *domain.FixedClock {
	return domain.NewFixedClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
}

func seedCustomer(t *testing.T, s *store.Store, id string, credit int) *domain.Customer {
	t.Helper()
	c, err := domain.NewCustomer(id, id, domain.CustomerTypeFreightForwarder, credit, "am_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateCustomer(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	return c
}

func seedVoyage(t *testing.T, s *store.Store, id string, capacity float64, atd time.Time, nextVoyageID string) *domain.Voyage {
	t.Helper()
	v, err := domain.NewVoyage(id, "MV Test", "CNSHA", []domain.PortCall{
		{PortCode: "CNSHA", Sequence: 1, ETA: atd},
		{PortCode: "NLRTM", Sequence: 2, ETA: atd.Add(48 * time.Hour)},
		{PortCode: "DEHAM", Sequence: 3, ETA: atd.Add(72 * time.Hour)},
	}, capacity, 100.0, atd)
	if err != nil {
		t.Fatal(err)
	}
	v.NextVoyageID = nextVoyageID
	if err := s.CreateVoyage(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	return v
}

func makeBatch(id string, volume, tMin, tMax float64) domain.CargoBatch {
	b, _ := domain.NewCargoBatch(id, domain.CargoTypeEnergyStorage, 1000, volume, tMin, tMax)
	return *b
}

func requiredDocs() []domain.Document {
	return []domain.Document{
		{ID: "d1", Type: domain.DocTypeCustomsDeclaration, Status: domain.DocStatusMissing},
		{ID: "d2", Type: domain.DocTypeBillOfLading, Status: domain.DocStatusMissing},
	}
}

func submitAndAllocate(t *testing.T, bs *BookingService, idKey, customerID, voyageID string, capacity float64) *domain.Booking {
	t.Helper()
	ctx := context.Background()
	b, err := bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  idKey,
		CustomerID:      customerID,
		VoyageID:        voyageID,
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("batch_"+idKey, capacity, -10, 25)},
		Documents:       requiredDocs(),
	})
	if err != nil {
		t.Fatalf("submit booking: %v", err)
	}
	if _, err := bs.AllocateVoyage(ctx, voyageID); err != nil {
		t.Fatalf("allocate: %v", err)
	}
	updated, err := bs.GetBooking(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func TestSubmitBookingValidation(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	// invalid destination port (not on route)
	_, err := bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  "k1",
		CustomerID:      "cust1",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "UNKNOWN",
		CargoBatches:    []domain.CargoBatch{makeBatch("b1", 10, -10, 25)},
		Documents:       requiredDocs(),
	})
	if !errors.Is(err, domain.ErrPortNotOnRoute) {
		t.Fatalf("unknown destination should fail with ErrPortNotOnRoute, got %v", err)
	}

	// missing documents
	_, err = bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  "k2",
		CustomerID:      "cust1",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("b1", 10, -10, 25)},
		Documents:       []domain.Document{{Type: domain.DocTypeCustomsDeclaration}},
	})
	if !errors.Is(err, domain.ErrMissingDocuments) {
		t.Fatalf("incomplete docs should fail with ErrMissingDocuments, got %v", err)
	}

	// unknown customer
	_, err = bs.SubmitBooking(ctx, SubmitBookingRequest{
		IdempotencyKey:  "k3",
		CustomerID:      "ghost",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("b1", 10, -10, 25)},
		Documents:       requiredDocs(),
	})
	if !errors.Is(err, domain.ErrCustomerNotFound) {
		t.Fatalf("unknown customer should fail, got %v", err)
	}
}

func TestSubmitBookingIdempotency(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	req := SubmitBookingRequest{
		IdempotencyKey:  "idem-key-1",
		CustomerID:      "cust1",
		VoyageID:        "vy1",
		OriginPort:      "CNSHA",
		DestinationPort: "NLRTM",
		CargoBatches:    []domain.CargoBatch{makeBatch("b1", 10, -10, 25)},
		Documents:       requiredDocs(),
	}
	first, err := bs.SubmitBooking(ctx, req)
	if err != nil {
		t.Fatalf("first submit: %v", err)
	}
	second, err := bs.SubmitBooking(ctx, req)
	if !errors.Is(err, domain.ErrDuplicateIdempotency) {
		t.Fatalf("second submit should return ErrDuplicateIdempotency, got %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("idempotent response should return same booking ID: %s vs %s", second.ID, first.ID)
	}
}

func TestPayDepositFlow(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	seedCustomer(t, st, "cust1", 7)
	seedVoyage(t, st, "vy1", 100, clock.Now().Add(120*time.Hour), "")

	b := submitAndAllocate(t, bs, "dep1", "cust1", "vy1", 10)
	if b.Status != domain.StatusSpaceLocked {
		t.Fatalf("expected space_locked after allocation, got %s", b.Status)
	}

	paid, err := bs.PayDeposit(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("pay deposit: %v", err)
	}
	if paid.Status != domain.StatusDepositPaid {
		t.Fatalf("expected deposit_paid, got %s", paid.Status)
	}
}

func TestReleaseExpiredDepositsPromotesWaitlist(t *testing.T) {
	clock := testClock()
	st := store.New(clock)
	bs := NewBookingService(st)
	seedCustomer(t, st, "cust_low", 3)
	seedCustomer(t, st, "cust_high", 9)
	seedVoyage(t, st, "vy1", 20, clock.Now().Add(120*time.Hour), "")

	ctx := context.Background()
	bkLow := submitAndAllocate(t, bs, "low", "cust_low", "vy1", 20)
	bkHigh := submitAndAllocate(t, bs, "high", "cust_high", "vy1", 20)

	if bkLow.Status != domain.StatusSpaceLocked {
		t.Fatalf("low-credit booking should be locked, got %s", bkLow.Status)
	}
	bkHighAfter, _ := bs.GetBooking(ctx, bkHigh.ID)
	if bkHighAfter.Status != domain.StatusWaitlisted {
		t.Fatalf("high-credit booking should be waitlisted, got %s", bkHighAfter.Status)
	}

	// Advance past the 4-hour deposit deadline.
	clock.Advance(5 * time.Hour)

	released, err := bs.ReleaseExpiredDeposits(ctx)
	if err != nil {
		t.Fatalf("release expired: %v", err)
	}
	if len(released) != 1 || released[0] != bkLow.ID {
		t.Fatalf("should release bkLow, got %v", released)
	}
	bkLowFinal, _ := bs.GetBooking(ctx, bkLow.ID)
	if bkLowFinal.Status != domain.StatusReleased {
		t.Fatalf("bkLow should be released, got %s", bkLowFinal.Status)
	}
	bkHighFinal, _ := bs.GetBooking(ctx, bkHigh.ID)
	if bkHighFinal.Status != domain.StatusSpaceLocked {
		t.Fatalf("bkHigh should be promoted after release, got %s", bkHighFinal.Status)
	}
}

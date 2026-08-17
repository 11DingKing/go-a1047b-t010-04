package domain

import (
	"errors"
	"testing"
	"time"
)

func TestBookingStateTransitions(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := &Booking{Status: StatusPending, CreatedAt: base, UpdatedAt: base}

	// pending -> space_locked
	b.LockSpace(base)
	if b.Status != StatusSpaceLocked {
		t.Fatalf("expected space_locked, got %s", b.Status)
	}
	if b.DepositDeadline == nil || !b.DepositDeadline.Equal(base.Add(4*time.Hour)) {
		t.Fatalf("deposit deadline should be 4h after lock, got %v", b.DepositDeadline)
	}

	// space_locked -> deposit_paid
	if err := b.PayDeposit(base.Add(2 * time.Hour)); err != nil {
		t.Fatalf("pay deposit: %v", err)
	}
	if b.Status != StatusDepositPaid {
		t.Fatalf("expected deposit_paid, got %s", b.Status)
	}

	// deposit_paid -> loading
	if err := b.Transition(StatusLoading, base.Add(3*time.Hour)); err != nil {
		t.Fatalf("transition to loading: %v", err)
	}
	// loading -> loaded
	if err := b.Transition(StatusLoaded, base.Add(4*time.Hour)); err != nil {
		t.Fatalf("transition to loaded: %v", err)
	}
	// loaded -> sailed
	if err := b.Transition(StatusSailed, base.Add(5*time.Hour)); err != nil {
		t.Fatalf("transition to sailed: %v", err)
	}
	// sailed -> completed
	if err := b.Transition(StatusCompleted, base.Add(72*time.Hour)); err != nil {
		t.Fatalf("transition to completed: %v", err)
	}
}

func TestBookingInvalidTransition(t *testing.T) {
	now := time.Now().UTC()
	b := &Booking{Status: StatusRejected, UpdatedAt: now}
	if !errors.Is(b.Transition(StatusSpaceLocked, now), ErrInvalidState) {
		t.Fatal("transitioning from a terminal state should return ErrInvalidState")
	}
	b2 := &Booking{Status: StatusPending, UpdatedAt: now}
	if !errors.Is(b2.Transition(StatusCompleted, now), ErrInvalidState) {
		t.Fatal("pending -> completed is not a legal direct transition")
	}
}

func TestBookingDepositDeadlineOverdue(t *testing.T) {
	lockTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	b := &Booking{Status: StatusPending, CreatedAt: lockTime, UpdatedAt: lockTime}
	b.LockSpace(lockTime)

	if b.IsDepositOverdue(lockTime.Add(3 * time.Hour)) {
		t.Fatal("should not be overdue before 4h")
	}
	if !b.IsDepositOverdue(lockTime.Add(4*time.Hour + time.Minute)) {
		t.Fatal("should be overdue after 4h")
	}
	if err := b.PayDeposit(lockTime.Add(5 * time.Hour)); !errors.Is(err, ErrDepositDeadlinePassed) {
		t.Fatalf("paying after deadline should fail, got %v", err)
	}
}

func TestBookingReschedulePreservesPrice(t *testing.T) {
	now := time.Now().UTC()
	b := &Booking{
		ID:        "bk_1",
		VoyageID:  "vy_old",
		UnitPrice: 120.50,
		Status:    StatusSailed,
		UpdatedAt: now,
	}
	err := b.RescheduleTo("vy_new", "delay 30h", 36.15, now)
	if err != nil {
		t.Fatalf("reschedule: %v", err)
	}
	if b.Status != StatusRescheduled {
		t.Fatalf("expected rescheduled, got %s", b.Status)
	}
	if b.VoyageID != "vy_new" {
		t.Fatalf("voyage should be vy_new, got %s", b.VoyageID)
	}
	if b.OriginalVoyageID != "vy_old" {
		t.Fatalf("original voyage should be preserved, got %s", b.OriginalVoyageID)
	}
	if b.UnitPrice != 120.50 {
		t.Fatalf("unit price should be unchanged, got %.2f", b.UnitPrice)
	}
	if b.Compensation == nil || b.Compensation.Amount != 36.15 {
		t.Fatalf("compensation should be recorded, got %+v", b.Compensation)
	}
}

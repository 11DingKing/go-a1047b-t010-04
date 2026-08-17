package domain

import (
	"errors"
	"fmt"
	"time"
)

// Business deadlines (hours).
const (
	DepositDeadlineHours          = 4
	DocumentDeadlineHours         = 48
	DelayRescheduleThresholdHours = 24
)

// BookingStatus enumerates every state a booking can occupy.
type BookingStatus string

const (
	StatusPending     BookingStatus = "pending"
	StatusSpaceLocked BookingStatus = "space_locked"
	StatusDepositPaid BookingStatus = "deposit_paid"
	StatusWaitlisted  BookingStatus = "waitlisted"
	StatusRejected    BookingStatus = "rejected"
	StatusReleased    BookingStatus = "released"
	StatusLoading     BookingStatus = "loading"
	StatusFrozen      BookingStatus = "frozen"
	StatusLoaded      BookingStatus = "loaded"
	StatusSailed      BookingStatus = "sailed"
	StatusRescheduled BookingStatus = "rescheduled"
	StatusCompleted   BookingStatus = "completed"
	StatusCancelled   BookingStatus = "cancelled"
)

// Sentinel errors returned by domain logic. Services wrap these with context.
var (
	ErrInsufficientCapacity  = errors.New("insufficient capacity")
	ErrInvalidPortSequence   = errors.New("invalid port sequence")
	ErrPortNotOnRoute        = errors.New("port not on voyage route")
	ErrMissingDocuments      = errors.New("missing customs documents")
	ErrDepositDeadlinePassed = errors.New("deposit deadline has passed")
	ErrTemperatureExceeded   = errors.New("temperature threshold exceeded")
	ErrBookingFrozen         = errors.New("booking is frozen")
	ErrInvalidState          = errors.New("invalid state transition")
	ErrDuplicateIdempotency  = errors.New("duplicate idempotency key")
	ErrBookingNotFound       = errors.New("booking not found")
	ErrVoyageNotFound        = errors.New("voyage not found")
	ErrCustomerNotFound      = errors.New("customer not found")
	ErrNotWaitlisted         = errors.New("booking is not waitlisted")
	ErrNoNextVoyage          = errors.New("no next voyage configured for reschedule")
	ErrDocumentsNotSubmitted = errors.New("documents not submitted before deadline")
)

// Compensation records a payout owed to the cargo owner when a voyage is delayed
// beyond the threshold and the booking is rescheduled.
type Compensation struct {
	ID        string
	BookingID string
	VoyageID  string
	Amount    float64
	Reason    string
	CreatedAt time.Time
}

// Booking is the aggregate root for a single shipping request.
type Booking struct {
	ID               string
	IdempotencyKey   string
	CustomerID       string
	AccountManagerID string
	VoyageID         string
	OriginPort       string
	DestinationPort  string
	CargoBatches     []CargoBatch
	RequiredCapacity float64
	Status           BookingStatus
	CreditRating     int
	UnitPrice        float64
	OriginalVoyageID string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	SpaceLockedAt    *time.Time
	DepositDeadline  *time.Time
	DepositPaidAt    *time.Time
	LoadedAt         *time.Time
	SailedAt         *time.Time
	RescheduledAt    *time.Time
	RescheduleReason string
	Documents        []Document
	Compensation     *Compensation
	Notifications    []string
}

// allowedTransitions defines the legal state-machine edges.
var allowedTransitions = map[BookingStatus][]BookingStatus{
	StatusPending:     {StatusSpaceLocked, StatusWaitlisted, StatusRejected, StatusCancelled},
	StatusSpaceLocked: {StatusDepositPaid, StatusReleased, StatusCancelled},
	StatusWaitlisted:  {StatusSpaceLocked, StatusCancelled, StatusRejected},
	StatusDepositPaid: {StatusLoading, StatusFrozen, StatusCancelled, StatusRescheduled},
	StatusLoading:     {StatusFrozen, StatusLoaded, StatusCancelled},
	StatusFrozen:      {StatusLoading, StatusCancelled},
	StatusLoaded:      {StatusSailed, StatusRescheduled},
	StatusSailed:      {StatusRescheduled, StatusCompleted},
	StatusRescheduled: {StatusSailed, StatusCompleted, StatusCancelled},
}

// CanTransitionTo reports whether a direct transition to target is legal.
func (b *Booking) CanTransitionTo(target BookingStatus) bool {
	for _, s := range allowedTransitions[b.Status] {
		if s == target {
			return true
		}
	}
	return false
}

// Transition performs a guarded state change and stamps UpdatedAt.
func (b *Booking) Transition(target BookingStatus, at time.Time) error {
	if !b.CanTransitionTo(target) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidState, b.Status, target)
	}
	b.Status = target
	b.UpdatedAt = at
	return nil
}

// LockSpace moves the booking to space_locked and sets the deposit deadline
// to four hours from the lock time.
func (b *Booking) LockSpace(at time.Time) {
	now := at
	deadline := at.Add(time.Duration(DepositDeadlineHours) * time.Hour)
	b.Status = StatusSpaceLocked
	b.SpaceLockedAt = &now
	b.DepositDeadline = &deadline
	b.UpdatedAt = at
}

// PayDeposit records the deposit and advances to deposit_paid, rejecting
// payments made after the deadline.
func (b *Booking) PayDeposit(at time.Time) error {
	if b.Status != StatusSpaceLocked {
		return fmt.Errorf("%w: cannot pay deposit from %s", ErrInvalidState, b.Status)
	}
	if b.DepositDeadline != nil && at.After(*b.DepositDeadline) {
		return ErrDepositDeadlinePassed
	}
	b.Status = StatusDepositPaid
	b.DepositPaidAt = &at
	b.UpdatedAt = at
	return nil
}

// Release moves the booking to released (deposit timeout or cancellation of a
// space_locked booking).
func (b *Booking) Release(at time.Time) {
	b.Status = StatusReleased
	b.UpdatedAt = at
}

// IsDepositOverdue reports whether a space_locked booking has passed its
// deposit deadline.
func (b *Booking) IsDepositOverdue(at time.Time) bool {
	if b.Status != StatusSpaceLocked || b.DepositDeadline == nil {
		return false
	}
	return at.After(*b.DepositDeadline)
}

// Cancel transitions to cancelled if the current state allows it.
func (b *Booking) Cancel(at time.Time) error {
	if !b.CanTransitionTo(StatusCancelled) {
		return fmt.Errorf("%w: cannot cancel from %s", ErrInvalidState, b.Status)
	}
	b.Status = StatusCancelled
	b.UpdatedAt = at
	return nil
}

// AddNotification appends a human-readable message for downstream consumers.
func (b *Booking) AddNotification(msg string) {
	b.Notifications = append(b.Notifications, msg)
}

// HasOverThresholdBatch reports whether any cargo batch currently exceeds its
// temperature band.
func (b *Booking) HasOverThresholdBatch() bool {
	for i := range b.CargoBatches {
		if b.CargoBatches[i].IsOverThreshold() {
			return true
		}
	}
	return false
}

// HasFrozenBatch reports whether any cargo batch is in the frozen state.
func (b *Booking) HasFrozenBatch() bool {
	for i := range b.CargoBatches {
		if b.CargoBatches[i].IsFrozen() {
			return true
		}
	}
	return false
}

// FindBatch returns a pointer to the batch with the given id, or nil.
func (b *Booking) FindBatch(batchID string) *CargoBatch {
	for i := range b.CargoBatches {
		if b.CargoBatches[i].ID == batchID {
			return &b.CargoBatches[i]
		}
	}
	return nil
}

// RescheduleTo moves the booking onto a new voyage while preserving the
// original locked price and recording the reason. A compensation record is
// created when the reason is a delay.
func (b *Booking) RescheduleTo(newVoyageID string, reason string, amount float64, at time.Time) error {
	if !b.CanTransitionTo(StatusRescheduled) {
		return fmt.Errorf("%w: cannot reschedule from %s", ErrInvalidState, b.Status)
	}
	if b.OriginalVoyageID == "" {
		b.OriginalVoyageID = b.VoyageID
	}
	b.VoyageID = newVoyageID
	b.Status = StatusRescheduled
	b.RescheduledAt = &at
	b.RescheduleReason = reason
	b.UpdatedAt = at
	if amount > 0 {
		b.Compensation = &Compensation{
			ID:        NewID("comp"),
			BookingID: b.ID,
			VoyageID:  b.OriginalVoyageID,
			Amount:    amount,
			Reason:    reason,
			CreatedAt: at,
		}
	}
	return nil
}

// RerouteToPort changes the destination to a later port on the same voyage and
// notifies the customer of the adjusted delivery window.
func (b *Booking) RerouteToPort(newPort string, at time.Time) {
	b.DestinationPort = newPort
	b.UpdatedAt = at
	b.AddNotification(fmt.Sprintf("destination rerouted to %s; delivery window adjusted", newPort))
}

// IsTerminal reports whether the booking is in a final state.
func (b *Booking) IsTerminal() bool {
	switch b.Status {
	case StatusCompleted, StatusCancelled, StatusReleased, StatusRejected:
		return true
	}
	return false
}

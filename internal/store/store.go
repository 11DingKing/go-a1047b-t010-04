package store

import (
	"context"
	"sort"
	"sync"
	"time"

	"arcticexpress/internal/domain"
)

// AllocationResult summarises the outcome of a batch allocation pass.
type AllocationResult struct {
	VoyageID   string
	Allocated  []string
	Waitlisted []string
}

// Store is a concurrency-safe in-memory persistence layer. It owns a single
// RWMutex; all mutating operations take the write lock so that allocation,
// cancellation and promotion are atomic.
type Store struct {
	mu            sync.RWMutex
	customers     map[string]*domain.Customer
	voyages       map[string]*domain.Voyage
	bookings      map[string]*domain.Booking
	idempotency   map[string]string
	notifications []Notification
	clock         domain.Clock
}

// Notification is a lightweight record used by services to surface events to the
// HTTP layer and tests.
type Notification struct {
	ID        string
	BookingID string
	Type      string
	Message   string
	CreatedAt time.Time
}

// New creates a Store backed by the given clock.
func New(clock domain.Clock) *Store {
	return &Store{
		customers:   make(map[string]*domain.Customer),
		voyages:     make(map[string]*domain.Voyage),
		bookings:    make(map[string]*domain.Booking),
		idempotency: make(map[string]string),
		clock:       clock,
	}
}

// Clock returns the store's clock.
func (s *Store) Clock() domain.Clock { return s.clock }

// ----- Customer -----

func (s *Store) CreateCustomer(_ context.Context, c *domain.Customer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.customers[c.ID]; exists {
		return domain.ErrDuplicateIdempotency
	}
	s.customers[c.ID] = c
	return nil
}

func (s *Store) GetCustomer(_ context.Context, id string) (*domain.Customer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.customers[id]
	if !ok {
		return nil, domain.ErrCustomerNotFound
	}
	return c, nil
}

// ----- Voyage -----

func (s *Store) CreateVoyage(_ context.Context, v *domain.Voyage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.voyages[v.ID]; exists {
		return domain.ErrDuplicateIdempotency
	}
	s.voyages[v.ID] = v
	return nil
}

func (s *Store) GetVoyage(_ context.Context, id string) (*domain.Voyage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.voyages[id]
	if !ok {
		return nil, domain.ErrVoyageNotFound
	}
	return v, nil
}

// GetVoyageLocked returns a voyage pointer valid while the caller holds the
// store's write lock. Used internally by atomic allocation methods.
func (s *Store) getVoyageLocked(id string) (*domain.Voyage, bool) {
	v, ok := s.voyages[id]
	return v, ok
}

func (s *Store) ListVoyages(_ context.Context) ([]*domain.Voyage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Voyage, 0, len(s.voyages))
	for _, v := range s.voyages {
		out = append(out, v)
	}
	return out, nil
}

// ----- Booking -----

func (s *Store) CreateBooking(_ context.Context, b *domain.Booking) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.IdempotencyKey != "" {
		if _, exists := s.idempotency[b.IdempotencyKey]; exists {
			return domain.ErrDuplicateIdempotency
		}
		s.idempotency[b.IdempotencyKey] = b.ID
	}
	if _, exists := s.bookings[b.ID]; exists {
		return domain.ErrDuplicateIdempotency
	}
	s.bookings[b.ID] = b
	return nil
}

func (s *Store) GetBooking(_ context.Context, id string) (*domain.Booking, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.bookings[id]
	if !ok {
		return nil, domain.ErrBookingNotFound
	}
	return b, nil
}

func (s *Store) UpdateBooking(_ context.Context, b *domain.Booking) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.bookings[b.ID]; !exists {
		return domain.ErrBookingNotFound
	}
	s.bookings[b.ID] = b
	return nil
}

func (s *Store) GetBookingByIdempotencyKey(_ context.Context, key string) (*domain.Booking, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.idempotency[key]
	if !ok {
		return nil, domain.ErrBookingNotFound
	}
	b, exists := s.bookings[id]
	if !exists {
		return nil, domain.ErrBookingNotFound
	}
	return b, nil
}

func (s *Store) ListBookingsByVoyage(_ context.Context, voyageID string) ([]*domain.Booking, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*domain.Booking
	for _, b := range s.bookings {
		if b.VoyageID == voyageID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Store) ListBookingsByStatus(_ context.Context, status domain.BookingStatus) ([]*domain.Booking, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*domain.Booking
	for _, b := range s.bookings {
		if b.Status == status {
			out = append(out, b)
		}
	}
	return out, nil
}

// ----- Notifications -----

func (s *Store) AddNotification(bookingID, ntype, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifications = append(s.notifications, Notification{
		ID:        domain.NewID("note"),
		BookingID: bookingID,
		Type:      ntype,
		Message:   message,
		CreatedAt: s.clock.Now(),
	})
}

func (s *Store) ListNotifications() []Notification {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Notification, len(s.notifications))
	copy(out, s.notifications)
	return out
}

// ListNotificationsByBooking returns the notifications recorded for a single
// booking, in the order they were emitted. Used by the per-booking audit view.
func (s *Store) ListNotificationsByBooking(bookingID string) []Notification {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Notification, 0, len(s.notifications))
	for _, n := range s.notifications {
		if n.BookingID == bookingID {
			out = append(out, n)
		}
	}
	return out
}

// ----- Atomic allocation -----

// AllocateVoyageSpace is the concurrency boundary for the 配载 (loading
// allocation) step. It takes the write lock, gathers every pending booking on
// the voyage, sorts by credit rating (descending) then created time (ascending),
// and reserves capacity in that order. Bookings that cannot be served are moved
// to waitlisted. This guarantees that when multiple freight forwarders race for
// the same space the outcome is deterministic and credit-weighted.
func (s *Store) AllocateVoyageSpace(_ context.Context, voyageID string) (*AllocationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	voyage, ok := s.getVoyageLocked(voyageID)
	if !ok {
		return nil, domain.ErrVoyageNotFound
	}

	now := s.clock.Now()

	var pending []*domain.Booking
	for _, b := range s.bookings {
		if b.VoyageID == voyageID && b.Status == domain.StatusPending {
			pending = append(pending, b)
		}
	}

	sort.SliceStable(pending, func(i, j int) bool {
		if pending[i].CreditRating != pending[j].CreditRating {
			return pending[i].CreditRating > pending[j].CreditRating
		}
		return pending[i].CreatedAt.Before(pending[j].CreatedAt)
	})

	result := &AllocationResult{VoyageID: voyageID}
	for _, b := range pending {
		if voyage.HasCapacity(b.RequiredCapacity) {
			_ = voyage.Reserve(b.RequiredCapacity)
			b.LockSpace(now)
			result.Allocated = append(result.Allocated, b.ID)
		} else {
			b.Status = domain.StatusWaitlisted
			b.UpdatedAt = now
			result.Waitlisted = append(result.Waitlisted, b.ID)
		}
	}
	return result, nil
}

// PromoteWaitlist re-evaluates waitlisted bookings on a voyage after capacity
// has been freed (e.g. by a cancellation or release). It follows the same
// credit-then-time ordering as the initial allocation.
func (s *Store) PromoteWaitlist(_ context.Context, voyageID string) (*AllocationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	voyage, ok := s.getVoyageLocked(voyageID)
	if !ok {
		return nil, domain.ErrVoyageNotFound
	}

	now := s.clock.Now()

	var waitlisted []*domain.Booking
	for _, b := range s.bookings {
		if b.VoyageID == voyageID && b.Status == domain.StatusWaitlisted {
			waitlisted = append(waitlisted, b)
		}
	}

	sort.SliceStable(waitlisted, func(i, j int) bool {
		if waitlisted[i].CreditRating != waitlisted[j].CreditRating {
			return waitlisted[i].CreditRating > waitlisted[j].CreditRating
		}
		return waitlisted[i].CreatedAt.Before(waitlisted[j].CreatedAt)
	})

	result := &AllocationResult{VoyageID: voyageID}
	for _, b := range waitlisted {
		if voyage.HasCapacity(b.RequiredCapacity) {
			_ = voyage.Reserve(b.RequiredCapacity)
			b.LockSpace(now)
			result.Allocated = append(result.Allocated, b.ID)
		} else {
			result.Waitlisted = append(result.Waitlisted, b.ID)
		}
	}
	return result, nil
}

// ReleaseBookingSpace returns a booking's reserved capacity to the voyage and
// marks the booking as released. Called when a deposit deadline passes.
func (s *Store) ReleaseBookingSpace(_ context.Context, bookingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.bookings[bookingID]
	if !ok {
		return domain.ErrBookingNotFound
	}
	if b.Status != domain.StatusSpaceLocked {
		return domain.ErrInvalidState
	}
	voyage, ok := s.getVoyageLocked(b.VoyageID)
	if !ok {
		return domain.ErrVoyageNotFound
	}
	voyage.Release(b.RequiredCapacity)
	now := s.clock.Now()
	b.Release(now)
	return nil
}

// CancelBookingSpace releases capacity for a booking that occupies space and
// then promotes waitlisted bookings to fill the gap. Bookings that never held
// space (waitlisted, pending) are simply marked cancelled.
func (s *Store) CancelBookingSpace(_ context.Context, bookingID string) (*AllocationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.bookings[bookingID]
	if !ok {
		return nil, domain.ErrBookingNotFound
	}
	now := s.clock.Now()

	hadSpace := b.Status == domain.StatusSpaceLocked || b.Status == domain.StatusDepositPaid
	if hadSpace {
		voyage, ok := s.getVoyageLocked(b.VoyageID)
		if !ok {
			return nil, domain.ErrVoyageNotFound
		}
		voyage.Release(b.RequiredCapacity)
	}
	if err := b.Cancel(now); err != nil {
		return nil, err
	}

	if !hadSpace {
		return &AllocationResult{VoyageID: b.VoyageID}, nil
	}
	return s.promoteWaitlistLocked(b.VoyageID, now)
}

func (s *Store) promoteWaitlistLocked(voyageID string, now time.Time) (*AllocationResult, error) {
	voyage, ok := s.getVoyageLocked(voyageID)
	if !ok {
		return nil, domain.ErrVoyageNotFound
	}
	var waitlisted []*domain.Booking
	for _, b := range s.bookings {
		if b.VoyageID == voyageID && b.Status == domain.StatusWaitlisted {
			waitlisted = append(waitlisted, b)
		}
	}
	sort.SliceStable(waitlisted, func(i, j int) bool {
		if waitlisted[i].CreditRating != waitlisted[j].CreditRating {
			return waitlisted[i].CreditRating > waitlisted[j].CreditRating
		}
		return waitlisted[i].CreatedAt.Before(waitlisted[j].CreatedAt)
	})
	result := &AllocationResult{VoyageID: voyageID}
	for _, b := range waitlisted {
		if voyage.HasCapacity(b.RequiredCapacity) {
			_ = voyage.Reserve(b.RequiredCapacity)
			b.LockSpace(now)
			result.Allocated = append(result.Allocated, b.ID)
		} else {
			result.Waitlisted = append(result.Waitlisted, b.ID)
		}
	}
	return result, nil
}

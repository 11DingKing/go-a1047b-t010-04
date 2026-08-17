package background

import (
	"context"
	"log"
	"sync"
	"time"

	"arcticexpress/internal/service"
	"arcticexpress/internal/store"
)

// Scheduler runs periodic background tasks: deposit-deadline enforcement and
// document-deadline checks. It is the failure-recovery engine that releases
// expired space and reroutes bookings with outstanding documents.
type Scheduler struct {
	booking  *service.BookingService
	shipping *service.ShippingService
	store    *store.Store
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	running  bool
}

// NewScheduler constructs a Scheduler with the given tick interval.
func NewScheduler(b *service.BookingService, sh *service.ShippingService, st *store.Store, interval time.Duration) *Scheduler {
	return &Scheduler{
		booking:  b,
		shipping: sh,
		store:    st,
		interval: interval,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start launches the background loop in a goroutine. Calling Start twice
// without Stop is a no-op.
func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()

	go s.loop()
}

// Stop signals the background loop to exit and blocks until it has stopped.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	s.mu.Unlock()
	close(s.stop)
	<-s.done
}

func (s *Scheduler) loop() {
	ticker := time.NewTicker(s.interval)
	defer func() {
		ticker.Stop()
		close(s.done)
	}()
	for {
		select {
		case <-ticker.C:
			s.Tick(context.Background())
		case <-s.stop:
			return
		}
	}
}

// Tick executes one pass of every background check. Exposed so tests can drive
// recovery deterministically without waiting for the ticker.
func (s *Scheduler) Tick(ctx context.Context) {
	released, err := s.booking.ReleaseExpiredDeposits(ctx)
	if err != nil {
		log.Printf("deposit release tick: %v", err)
	}
	if len(released) > 0 {
		log.Printf("released %d expired deposits: %v", len(released), released)
	}

	voyages, err := s.store.ListVoyages(ctx)
	if err != nil {
		log.Printf("list voyages tick: %v", err)
		return
	}
	for _, v := range voyages {
		if v.Status == "scheduled" || v.Status == "sailed" || v.Status == "delayed" {
			rerouted, err := s.shipping.CheckDocumentDeadlines(ctx, v.ID)
			if err != nil {
				log.Printf("document deadline check for voyage %s: %v", v.ID, err)
				continue
			}
			if len(rerouted) > 0 {
				log.Printf("rerouted %d bookings on voyage %s for missing documents", len(rerouted), v.ID)
			}
		}
	}
}

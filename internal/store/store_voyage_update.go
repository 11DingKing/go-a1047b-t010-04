package store

import (
	"context"

	"arcticexpress/internal/domain"
)

// UpdateVoyage persists mutations to an existing voyage (delay reports,
// reschedule side-effects, etc.).
func (s *Store) UpdateVoyage(_ context.Context, v *domain.Voyage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.voyages[v.ID]; !exists {
		return domain.ErrVoyageNotFound
	}
	s.voyages[v.ID] = v
	return nil
}

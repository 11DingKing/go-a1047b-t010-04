package domain

import (
	"errors"
	"time"
)

// VoyageStatus tracks the operational state of a sailing.
type VoyageStatus string

const (
	VoyageStatusScheduled VoyageStatus = "scheduled"
	VoyageStatusSailed    VoyageStatus = "sailed"
	VoyageStatusDelayed   VoyageStatus = "delayed"
	VoyageStatusCompleted VoyageStatus = "completed"
)

// PortCall is a single stop on a voyage route, ordered by Sequence.
type PortCall struct {
	PortCode string
	Sequence int
	ETA      time.Time
}

// Voyage represents a single sailing of a vessel along an ordered set of ports
// with a fixed total capacity measured in cubic metres.
type Voyage struct {
	ID            string
	VesselName    string
	DeparturePort string
	PortCalls     []PortCall
	TotalCapacity float64
	UsedCapacity  float64
	Status        VoyageStatus
	ScheduledATD  time.Time
	ActualATD     time.Time
	DelayHours    float64
	NextVoyageID  string
	UnitPrice     float64
	CreatedAt     time.Time
}

// AvailableCapacity returns the remaining unreserved capacity.
func (v *Voyage) AvailableCapacity() float64 { return v.TotalCapacity - v.UsedCapacity }

// HasCapacity reports whether the voyage can accommodate the requested amount.
func (v *Voyage) HasCapacity(needed float64) bool { return v.AvailableCapacity() >= needed }

// Reserve deducts capacity for a confirmed allocation.
func (v *Voyage) Reserve(needed float64) error {
	if !v.HasCapacity(needed) {
		return ErrInsufficientCapacity
	}
	v.UsedCapacity += needed
	return nil
}

// Release returns previously reserved capacity to the pool.
func (v *Voyage) Release(amount float64) {
	v.UsedCapacity -= amount
	if v.UsedCapacity < 0 {
		v.UsedCapacity = 0
	}
}

// PortSequence returns the 1-based sequence number for a port, or 0 if the port
// is not on this voyage's route.
func (v *Voyage) PortSequence(portCode string) int {
	for _, pc := range v.PortCalls {
		if pc.PortCode == portCode {
			return pc.Sequence
		}
	}
	return 0
}

// ValidatePortOrder ensures the origin is the departure port and the destination
// appears later in the port-call sequence.
func (v *Voyage) ValidatePortOrder(origin, destination string) error {
	if v.DeparturePort != origin {
		return ErrInvalidPortSequence
	}
	seq := v.PortSequence(destination)
	if seq == 0 {
		return ErrPortNotOnRoute
	}
	return nil
}

// NextPortAfter returns the port code immediately after the given port, useful
// when a batch must be re-routed to a later port.
func (v *Voyage) NextPortAfter(portCode string) (string, bool) {
	for i, pc := range v.PortCalls {
		if pc.PortCode == portCode && i+1 < len(v.PortCalls) {
			return v.PortCalls[i+1].PortCode, true
		}
	}
	return "", false
}

// Sail transitions the voyage from scheduled to sailed and records the actual
// time of departure.
func (v *Voyage) Sail(at time.Time) error {
	if v.Status != VoyageStatusScheduled {
		return errors.New("voyage is not in scheduled state")
	}
	v.Status = VoyageStatusSailed
	v.ActualATD = at
	return nil
}

// ReportDelay records the current delay in hours and flips the status to
// delayed when the delay is non-zero.
func (v *Voyage) ReportDelay(hours float64) {
	v.DelayHours = hours
	if hours > 0 && v.Status == VoyageStatusSailed {
		v.Status = VoyageStatusDelayed
	}
}

// IsDelayedBeyond reports whether the delay exceeds the given threshold.
func (v *Voyage) IsDelayedBeyond(thresholdHours float64) bool {
	return v.DelayHours > thresholdHours
}

// Complete marks the voyage as finished.
func (v *Voyage) Complete() { v.Status = VoyageStatusCompleted }

// NewVoyage validates and constructs a Voyage.
func NewVoyage(id, vesselName, departurePort string, portCalls []PortCall, totalCapacity, unitPrice float64, scheduledATD time.Time) (*Voyage, error) {
	if id == "" {
		return nil, errors.New("voyage id is required")
	}
	if totalCapacity <= 0 {
		return nil, errors.New("total capacity must be positive")
	}
	if len(portCalls) == 0 {
		return nil, errors.New("voyage must have at least one port call")
	}
	return &Voyage{
		ID:            id,
		VesselName:    vesselName,
		DeparturePort: departurePort,
		PortCalls:     portCalls,
		TotalCapacity: totalCapacity,
		UnitPrice:     unitPrice,
		ScheduledATD:  scheduledATD,
		Status:        VoyageStatusScheduled,
		CreatedAt:     time.Now().UTC(),
	}, nil
}

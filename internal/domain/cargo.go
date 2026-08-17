package domain

import (
	"errors"
	"time"
)

// CargoType identifies the category of temperature-sensitive cargo.
type CargoType string

const (
	CargoTypeEnergyStorage CargoType = "energy_storage_cabinet"
	CargoTypePVModule      CargoType = "pv_module"
	CargoTypeOtherTempSens CargoType = "other_temperature_sensitive"
)

// TemperatureStatus tracks the thermal state of a single cargo batch.
type TemperatureStatus string

const (
	TempStatusNormal   TemperatureStatus = "normal"
	TempStatusExceeded TemperatureStatus = "exceeded"
	TempStatusFrozen   TemperatureStatus = "frozen"
	TempStatusCleared  TemperatureStatus = "cleared"
)

// CargoBatch is a homogeneous unit of cargo within a booking. Each batch has its
// own acceptable temperature band; an out-of-band reading freezes the shipment.
type CargoBatch struct {
	ID             string
	Type           CargoType
	WeightKg       float64
	VolumeCBM      float64
	TempMinCelsius float64
	TempMaxCelsius float64
	CurrentTempC   float64
	TempStatus     TemperatureStatus
	LastReportedAt *time.Time
	FrozenAt       *time.Time
	ReviewedBy     string
	ReviewedAt     *time.Time
}

// ReportTemperature records a temperature reading from the monitoring device
// attached to this batch. If the reading falls outside the acceptable band the
// batch is marked as exceeded and ErrTemperatureExceeded is returned.
func (b *CargoBatch) ReportTemperature(tempC float64, at time.Time) error {
	if b.TempStatus == TempStatusFrozen {
		return ErrBookingFrozen
	}
	b.CurrentTempC = tempC
	b.LastReportedAt = &at
	if tempC < b.TempMinCelsius || tempC > b.TempMaxCelsius {
		b.TempStatus = TempStatusExceeded
		return ErrTemperatureExceeded
	}
	if b.TempStatus == TempStatusExceeded {
		b.TempStatus = TempStatusNormal
	}
	return nil
}

// Freeze locks the batch so no further temperature reports are accepted until a
// human review clears it.
func (b *CargoBatch) Freeze(at time.Time) {
	b.TempStatus = TempStatusFrozen
	b.FrozenAt = &at
}

// ClearReview marks the batch as reviewed and safe to proceed with loading.
func (b *CargoBatch) ClearReview(reviewer string, at time.Time) {
	b.TempStatus = TempStatusCleared
	b.ReviewedBy = reviewer
	b.ReviewedAt = &at
	b.FrozenAt = nil
}

// IsOverThreshold returns true when the last reading is outside the safe band.
func (b *CargoBatch) IsOverThreshold() bool {
	if b.LastReportedAt == nil {
		return false
	}
	return b.CurrentTempC < b.TempMinCelsius || b.CurrentTempC > b.TempMaxCelsius
}

// IsFrozen reports whether the batch is in the frozen (pending review) state.
func (b *CargoBatch) IsFrozen() bool {
	return b.TempStatus == TempStatusFrozen
}

// NewCargoBatch constructs a batch with validated temperature bounds.
func NewCargoBatch(id string, ctype CargoType, weightKg, volumeCBM, tempMin, tempMax float64) (*CargoBatch, error) {
	if id == "" {
		return nil, errors.New("batch id is required")
	}
	if weightKg <= 0 {
		return nil, errors.New("weight must be positive")
	}
	if volumeCBM <= 0 {
		return nil, errors.New("volume must be positive")
	}
	if tempMin >= tempMax {
		return nil, errors.New("tempMin must be below tempMax")
	}
	return &CargoBatch{
		ID:             id,
		Type:           ctype,
		WeightKg:       weightKg,
		VolumeCBM:      volumeCBM,
		TempMinCelsius: tempMin,
		TempMaxCelsius: tempMax,
		TempStatus:     TempStatusNormal,
		CurrentTempC:   (tempMin + tempMax) / 2,
	}, nil
}

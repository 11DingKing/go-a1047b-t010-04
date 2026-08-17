package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// NewID generates a unique identifier with the given prefix.
func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand should never fail on Linux; fall back to time-based id.
		return prefix + "_" + hex.EncodeToString([]byte(time.Now().UTC().Format("060102150405")))
	}
	return prefix + "_" + hex.EncodeToString(b)
}

// CustomerType classifies the commercial relationship a customer has with the
// carrier. Cargo owners ship their own goods; freight forwarders act on behalf
// of multiple shippers and compete for the same space.
type CustomerType string

const (
	CustomerTypeCargoOwner       CustomerType = "cargo_owner"
	CustomerTypeFreightForwarder CustomerType = "freight_forwarder"
)

var ErrInvalidCreditRating = errors.New("credit rating must be between 1 and 10")

// Customer is the party that requests shipping capacity. CreditRating (1-10)
// drives priority when multiple parties compete for the same space.
type Customer struct {
	ID               string
	Name             string
	Type             CustomerType
	CreditRating     int
	AccountManagerID string
	CreatedAt        time.Time
}

// NewCustomer validates and constructs a Customer.
func NewCustomer(id, name string, ctype CustomerType, creditRating int, accountManagerID string) (*Customer, error) {
	if id == "" {
		return nil, errors.New("customer id is required")
	}
	if name == "" {
		return nil, errors.New("customer name is required")
	}
	if creditRating < 1 || creditRating > 10 {
		return nil, ErrInvalidCreditRating
	}
	if accountManagerID == "" {
		return nil, errors.New("account manager id is required")
	}
	return &Customer{
		ID:               id,
		Name:             name,
		Type:             ctype,
		CreditRating:     creditRating,
		AccountManagerID: accountManagerID,
		CreatedAt:        time.Now().UTC(),
	}, nil
}

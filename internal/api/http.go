package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"arcticexpress/internal/domain"
	"arcticexpress/internal/service"
	"arcticexpress/internal/store"
)

// Server wires HTTP routes to the booking and shipping services.
type Server struct {
	booking  *service.BookingService
	shipping *service.ShippingService
	store    *store.Store
	mux      *http.ServeMux
}

// NewServer constructs a Server and registers all routes.
func NewServer(b *service.BookingService, sh *service.ShippingService, st *store.Store) *Server {
	s := &Server{booking: b, shipping: sh, store: st, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.health)
	s.mux.HandleFunc("POST /api/customers", s.createCustomer)
	s.mux.HandleFunc("POST /api/voyages", s.createVoyage)
	s.mux.HandleFunc("GET /api/voyages/{id}", s.getVoyage)
	s.mux.HandleFunc("POST /api/bookings", s.submitBooking)
	s.mux.HandleFunc("GET /api/bookings/{id}", s.getBooking)
	s.mux.HandleFunc("POST /api/bookings/{id}/deposit", s.payDeposit)
	s.mux.HandleFunc("POST /api/bookings/{id}/cancel", s.cancelBooking)
	s.mux.HandleFunc("POST /api/bookings/{id}/loading", s.startLoading)
	s.mux.HandleFunc("POST /api/bookings/{id}/temperature", s.reportTemperature)
	s.mux.HandleFunc("POST /api/bookings/{id}/review", s.reviewTemperature)
	s.mux.HandleFunc("POST /api/bookings/{id}/documents", s.submitDocument)
	s.mux.HandleFunc("POST /api/bookings/{id}/complete-loading", s.completeLoading)
	s.mux.HandleFunc("POST /api/voyages/{id}/allocate", s.allocateVoyage)
	s.mux.HandleFunc("POST /api/voyages/{id}/sail", s.sailVoyage)
	s.mux.HandleFunc("POST /api/voyages/{id}/delay", s.reportDelay)
	s.mux.HandleFunc("GET /api/notifications", s.listNotifications)
	s.mux.HandleFunc("GET /api/bookings/{id}/notifications", s.listBookingNotifications)
}

// ServeHTTP makes Server an http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// ----- Handlers -----

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type createCustomerRequest struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Type             domain.CustomerType `json:"type"`
	CreditRating     int                 `json:"credit_rating"`
	AccountManagerID string              `json:"account_manager_id"`
}

func (s *Server) createCustomer(w http.ResponseWriter, r *http.Request) {
	var req createCustomerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	c, err := domain.NewCustomer(req.ID, req.Name, req.Type, req.CreditRating, req.AccountManagerID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.CreateCustomer(r.Context(), c); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

type portCallInput struct {
	PortCode string `json:"port_code"`
	Sequence int    `json:"sequence"`
	ETA      string `json:"eta"`
}

type createVoyageRequest struct {
	ID            string          `json:"id"`
	VesselName    string          `json:"vessel_name"`
	DeparturePort string          `json:"departure_port"`
	PortCalls     []portCallInput `json:"port_calls"`
	TotalCapacity float64         `json:"total_capacity"`
	UnitPrice     float64         `json:"unit_price"`
	ScheduledATD  string          `json:"scheduled_atd"`
	NextVoyageID  string          `json:"next_voyage_id"`
}

func (s *Server) createVoyage(w http.ResponseWriter, r *http.Request) {
	var req createVoyageRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var portCalls []domain.PortCall
	for _, pc := range req.PortCalls {
		eta, err := time.Parse(time.RFC3339, pc.ETA)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid eta format, use RFC3339"))
			return
		}
		portCalls = append(portCalls, domain.PortCall{
			PortCode: pc.PortCode,
			Sequence: pc.Sequence,
			ETA:      eta,
		})
	}
	atd, err := time.Parse(time.RFC3339, req.ScheduledATD)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid scheduled_atd format, use RFC3339"))
		return
	}
	v, err := domain.NewVoyage(req.ID, req.VesselName, req.DeparturePort, portCalls, req.TotalCapacity, req.UnitPrice, atd)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	v.NextVoyageID = req.NextVoyageID
	if err := s.store.CreateVoyage(r.Context(), v); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) getVoyage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, err := s.store.GetVoyage(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

type cargoBatchInput struct {
	ID             string           `json:"id"`
	Type           domain.CargoType `json:"type"`
	WeightKg       float64          `json:"weight_kg"`
	VolumeCBM      float64          `json:"volume_cbm"`
	TempMinCelsius float64          `json:"temp_min_celsius"`
	TempMaxCelsius float64          `json:"temp_max_celsius"`
}

type documentInput struct {
	Type domain.DocumentType `json:"type"`
}

type submitBookingRequest struct {
	IdempotencyKey  string            `json:"idempotency_key"`
	CustomerID      string            `json:"customer_id"`
	VoyageID        string            `json:"voyage_id"`
	OriginPort      string            `json:"origin_port"`
	DestinationPort string            `json:"destination_port"`
	CargoBatches    []cargoBatchInput `json:"cargo_batches"`
	Documents       []documentInput   `json:"documents"`
}

func (s *Server) submitBooking(w http.ResponseWriter, r *http.Request) {
	var req submitBookingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var batches []domain.CargoBatch
	for _, b := range req.CargoBatches {
		batch, err := domain.NewCargoBatch(b.ID, b.Type, b.WeightKg, b.VolumeCBM, b.TempMinCelsius, b.TempMaxCelsius)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		batches = append(batches, *batch)
	}
	var docs []domain.Document
	for _, d := range req.Documents {
		docs = append(docs, domain.Document{
			ID:     domain.NewID("doc"),
			Type:   d.Type,
			Status: domain.DocStatusMissing,
		})
	}
	booking, err := s.booking.SubmitBooking(r.Context(), service.SubmitBookingRequest{
		IdempotencyKey:  req.IdempotencyKey,
		CustomerID:      req.CustomerID,
		VoyageID:        req.VoyageID,
		OriginPort:      req.OriginPort,
		DestinationPort: req.DestinationPort,
		CargoBatches:    batches,
		Documents:       docs,
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrDuplicateIdempotency) {
			status = http.StatusConflict
		}
		if errors.Is(err, domain.ErrCustomerNotFound) || errors.Is(err, domain.ErrVoyageNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, booking)
}

func (s *Server) getBooking(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.store.GetBooking(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) payDeposit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.booking.PayDeposit(r.Context(), id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) cancelBooking(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, result, err := s.booking.CancelBooking(r.Context(), id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"booking": b, "promotion": result})
}

func (s *Server) startLoading(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.shipping.StartLoading(r.Context(), id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, domain.ErrTemperatureExceeded) {
			status = http.StatusUnprocessableEntity
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

type temperatureRequest struct {
	BatchID string  `json:"batch_id"`
	TempC   float64 `json:"temp_celsius"`
}

func (s *Server) reportTemperature(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req temperatureRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.shipping.ReportTemperature(r.Context(), id, req.BatchID, req.TempC)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, domain.ErrTemperatureExceeded) {
			status = http.StatusUnprocessableEntity
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

type reviewRequest struct {
	BatchID  string `json:"batch_id"`
	Reviewer string `json:"reviewer"`
}

func (s *Server) reviewTemperature(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req reviewRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.shipping.ReviewTemperature(r.Context(), id, req.BatchID, req.Reviewer)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

type submitDocumentRequest struct {
	Type domain.DocumentType `json:"type"`
}

func (s *Server) submitDocument(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req submitDocumentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.shipping.SubmitDocument(r.Context(), id, req.Type)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) completeLoading(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.shipping.CompleteLoading(r.Context(), id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrBookingNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) allocateVoyage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	result, err := s.booking.AllocateVoyage(r.Context(), id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrVoyageNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) sailVoyage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.shipping.SailVoyage(r.Context(), id); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrVoyageNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sailed"})
}

type delayRequest struct {
	Hours float64 `json:"hours"`
}

func (s *Server) reportDelay(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req delayRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	rescheduled, err := s.shipping.ReportDelay(r.Context(), id, req.Hours)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, domain.ErrVoyageNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rescheduled": rescheduled})
}

func (s *Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	notes := s.store.ListNotifications()
	writeJSON(w, http.StatusOK, notes)
}

func (s *Server) listBookingNotifications(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.store.GetBooking(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, s.store.ListNotificationsByBooking(id))
}

// ----- Helpers -----

func decodeJSON(r *http.Request, v any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(ct, "application/json") {
		return errors.New("content-type must be application/json")
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// ParseFloat is a convenience for handlers that need query-param floats.
func ParseFloat(s string) (float64, error) {
	return strconv.ParseFloat(s, 64)
}

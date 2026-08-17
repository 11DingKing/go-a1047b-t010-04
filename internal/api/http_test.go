package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"arcticexpress/internal/api"
	"arcticexpress/internal/domain"
	"arcticexpress/internal/service"
	"arcticexpress/internal/store"
)

type harness struct {
	t        *testing.T
	handler  http.Handler
	clock    *domain.FixedClock
	store    *store.Store
	booking  *service.BookingService
	shipping *service.ShippingService
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	clock := domain.NewFixedClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	st := store.New(clock)
	bs := service.NewBookingService(st)
	ss := service.NewShippingService(st)
	return &harness{
		t: t, handler: api.NewServer(bs, ss, st), clock: clock,
		store: st, booking: bs, shipping: ss,
	}
}

func (h *harness) do(method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			h.t.Fatalf("encode %s %s: %v", method, path, err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.handler.ServeHTTP(rr, req)
	return rr
}

func (h *harness) mustDo(method, path string, body any, want int) map[string]any {
	h.t.Helper()
	rr := h.do(method, path, body)
	if rr.Code != want {
		h.t.Fatalf("%s %s: expected %d, got %d: %s", method, path, want, rr.Code, rr.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		h.t.Fatalf("decode %s %s: %v, body=%s", method, path, err, rr.Body.String())
	}
	return m
}

func (h *harness) mustList(method, path string, want int) []map[string]any {
	h.t.Helper()
	rr := h.do(method, path, nil)
	if rr.Code != want {
		h.t.Fatalf("%s %s: expected %d, got %d: %s", method, path, want, rr.Code, rr.Body.String())
	}
	var a []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &a); err != nil {
		h.t.Fatalf("decode %s %s: %v, body=%s", method, path, err, rr.Body.String())
	}
	return a
}

func (h *harness) seedCustomer(id string, credit int) {
	h.t.Helper()
	h.mustDo("POST", "/api/customers", map[string]any{
		"id": id, "name": id, "type": "freight_forwarder",
		"credit_rating": credit, "account_manager_id": "am_1",
	}, http.StatusCreated)
}

func (h *harness) seedVoyage(id string, capacity float64, atd time.Time, nextVoyageID string) {
	h.t.Helper()
	h.mustDo("POST", "/api/voyages", map[string]any{
		"id": id, "vessel_name": "MV Arctic", "departure_port": "CNSHA",
		"port_calls": []map[string]any{
			{"port_code": "CNSHA", "sequence": 1, "eta": atd.Format(time.RFC3339)},
			{"port_code": "NLRTM", "sequence": 2, "eta": atd.Add(48 * time.Hour).Format(time.RFC3339)},
			{"port_code": "DEHAM", "sequence": 3, "eta": atd.Add(72 * time.Hour).Format(time.RFC3339)},
		},
		"total_capacity": capacity, "unit_price": 100.0,
		"scheduled_atd": atd.Format(time.RFC3339), "next_voyage_id": nextVoyageID,
	}, http.StatusCreated)
}

func (h *harness) submit(idemKey, customerID, voyageID string, volume float64) string {
	h.t.Helper()
	created := h.mustDo("POST", "/api/bookings", map[string]any{
		"idempotency_key": idemKey, "customer_id": customerID, "voyage_id": voyageID,
		"origin_port": "CNSHA", "destination_port": "NLRTM",
		"cargo_batches": []map[string]any{{
			"id": "batch_" + idemKey, "type": "energy_storage_cabinet",
			"weight_kg": 1000.0, "volume_cbm": volume,
			"temp_min_celsius": -10.0, "temp_max_celsius": 25.0,
		}},
		"documents": []map[string]any{
			{"type": "customs_declaration"}, {"type": "bill_of_lading"},
		},
	}, http.StatusCreated)
	id, ok := created["ID"].(string)
	if !ok || id == "" {
		h.t.Fatalf("expected a booking id, got %v", created)
	}
	return id
}

// twoBookingAuditTrail produces a notification log that interleaves entries from
// two different bookings, and returns the two booking ids.
//
// The first booking locks the whole voyage and lets its deposit window lapse, so
// the second booking is promoted off the waitlist. That yields a deposit_timeout
// entry for the first booking followed by temperature entries for the second.
func (h *harness) twoBookingAuditTrail() (string, string) {
	h.t.Helper()
	h.seedCustomer("cust_first", 5)
	h.seedCustomer("cust_second", 9)
	h.seedVoyage("vy1", 20, h.clock.Now().Add(480*time.Hour), "")

	first := h.submit("first", "cust_first", "vy1", 20)
	h.mustDo("POST", "/api/voyages/vy1/allocate", nil, http.StatusOK)
	second := h.submit("second", "cust_second", "vy1", 20)
	h.mustDo("POST", "/api/voyages/vy1/allocate", nil, http.StatusOK)

	// The first holder never pays; the sweep releases the space and promotes the
	// queued booking. This records a deposit_timeout entry for the first booking.
	h.clock.Advance(5 * time.Hour)
	if _, err := h.booking.ReleaseExpiredDeposits(newContext()); err != nil {
		h.t.Fatalf("release expired deposits: %v", err)
	}

	h.mustDo("POST", "/api/bookings/"+second+"/deposit", nil, http.StatusOK)
	h.mustDo("POST", "/api/bookings/"+second+"/loading", nil, http.StatusOK)
	// Two out-of-band readings, each recording an entry for the second booking.
	h.do("POST", "/api/bookings/"+second+"/temperature", map[string]any{
		"batch_id": "batch_second", "temp_celsius": 33.0,
	})
	h.mustDo("POST", "/api/bookings/"+second+"/review", map[string]any{
		"batch_id": "batch_second", "reviewer": "escort_001",
	}, http.StatusOK)
	return first, second
}

func typesFor(notes []map[string]any) []string {
	out := make([]string, 0, len(notes))
	for _, n := range notes {
		out = append(out, n["BookingID"].(string)+"/"+n["Type"].(string))
	}
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestBookingAuditTrailDoesNotDisturbGlobalLog asserts reading one booking's
// audit trail leaves the system-wide notification log untouched.
func TestBookingAuditTrailDoesNotDisturbGlobalLog(t *testing.T) {
	h := newHarness(t)
	first, second := h.twoBookingAuditTrail()

	before := typesFor(h.mustList("GET", "/api/notifications", http.StatusOK))
	if len(before) < 3 {
		t.Fatalf("fixture expects at least 3 log entries, got %v", before)
	}

	h.mustList("GET", "/api/bookings/"+second+"/notifications", http.StatusOK)

	after := typesFor(h.mustList("GET", "/api/notifications", http.StatusOK))
	if !sameStrings(before, after) {
		t.Fatalf("reading a booking audit trail changed the global log:\n before %v\n after  %v", before, after)
	}
	_ = first
}

// TestBookingAuditTrailIsRepeatable asserts the per-booking audit trail returns
// the same entries however often it is read, in either order.
func TestBookingAuditTrailIsRepeatable(t *testing.T) {
	h := newHarness(t)
	first, second := h.twoBookingAuditTrail()

	firstTrail := typesFor(h.mustList("GET", "/api/bookings/"+first+"/notifications", http.StatusOK))
	if len(firstTrail) == 0 {
		t.Fatal("expected the first booking to have an audit trail")
	}
	secondTrail := typesFor(h.mustList("GET", "/api/bookings/"+second+"/notifications", http.StatusOK))
	if len(secondTrail) == 0 {
		t.Fatal("expected the second booking to have an audit trail")
	}

	if again := typesFor(h.mustList("GET", "/api/bookings/"+first+"/notifications", http.StatusOK)); !sameStrings(again, firstTrail) {
		t.Fatalf("first booking trail changed on re-read:\n first %v\n again %v", firstTrail, again)
	}
	if again := typesFor(h.mustList("GET", "/api/bookings/"+second+"/notifications", http.StatusOK)); !sameStrings(again, secondTrail) {
		t.Fatalf("second booking trail changed on re-read:\n first %v\n again %v", secondTrail, again)
	}
}

// TestBookingAuditTrailOnlyReturnsOwnEntries asserts each trail is scoped to its
// own booking and that the trails partition the global log.
func TestBookingAuditTrailOnlyReturnsOwnEntries(t *testing.T) {
	h := newHarness(t)
	first, second := h.twoBookingAuditTrail()

	total := len(h.mustList("GET", "/api/notifications", http.StatusOK))

	firstTrail := h.mustList("GET", "/api/bookings/"+first+"/notifications", http.StatusOK)
	for _, n := range firstTrail {
		if n["BookingID"] != first {
			t.Fatalf("first booking trail leaked an entry for %v", n["BookingID"])
		}
	}
	secondTrail := h.mustList("GET", "/api/bookings/"+second+"/notifications", http.StatusOK)
	for _, n := range secondTrail {
		if n["BookingID"] != second {
			t.Fatalf("second booking trail leaked an entry for %v", n["BookingID"])
		}
	}
	if len(firstTrail)+len(secondTrail) != total {
		t.Fatalf("trails must partition the %d log entries, got %d + %d",
			total, len(firstTrail), len(secondTrail))
	}
}

// TestGlobalLogHasNoDuplicateEntries asserts the log never reports the same
// notification twice, including after audit trails have been read.
func TestGlobalLogHasNoDuplicateEntries(t *testing.T) {
	h := newHarness(t)
	first, second := h.twoBookingAuditTrail()

	h.mustList("GET", "/api/bookings/"+second+"/notifications", http.StatusOK)
	h.mustList("GET", "/api/bookings/"+first+"/notifications", http.StatusOK)

	seen := map[string]bool{}
	for _, n := range h.mustList("GET", "/api/notifications", http.StatusOK) {
		id := n["ID"].(string)
		if seen[id] {
			t.Fatalf("notification %s appears more than once in the log", id)
		}
		seen[id] = true
	}
}

// TestAuditTrailForUnknownBooking asserts an unknown booking is a plain 404.
func TestAuditTrailForUnknownBooking(t *testing.T) {
	h := newHarness(t)
	rr := h.do("GET", "/api/bookings/bk_does_not_exist/notifications", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for an unknown booking, got %d: %s", rr.Code, rr.Body.String())
	}
}

func newContext() context.Context { return context.Background() }

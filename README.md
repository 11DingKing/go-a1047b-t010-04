# Arctic Express — Shipping Slot & Timeliness Service

A self-contained Go backend that manages Arctic-route cargo bookings,
capacity allocation, temperature-controlled loading, voyage tracking and
delay-driven rescheduling for temperature-sensitive cargo (energy storage
cabinets, PV modules, etc.).

## Business domain

The service implements the full lifecycle of a booking:

1. **Submission & validation** — a cargo owner (via account manager) submits a
   booking with cargo-batch metadata. The system validates port-call order,
   document declarations, and customer/voyage existence.
2. **Capacity allocation (配载)** — pending bookings on a voyage are allocated in
   a single atomic pass, sorted by customer credit rating (desc) then submission
   time (asc). Overflow enters a waitlist queue.
3. **Deposit** — allocated bookings must pay a deposit within 4 hours; the
   background scheduler releases expired locks and promotes the waitlist.
4. **Temperature monitoring** — before loading, temperature devices report per
   batch. Any out-of-band reading freezes the shipment; an escort review is
   required to unfreeze.
5. **Sailing & delay** — after sailing, a delay beyond 24 hours triggers
   automatic reschedule to the next voyage at the original locked price, with a
   compensation payout.
6. **Document deadline** — destination-port documents must be filed 48 hours
   before sailing; missing documents cause the batch to be rerouted to a later
   port with a customer notification.

## Project layout

```
cmd/server/            HTTP server entry point and wiring
internal/domain/       Entities, state machine, value objects, clock
internal/store/        Concurrency-safe in-memory persistence + atomic allocation
internal/service/      Application orchestration (BookingService, ShippingService)
internal/api/          HTTP handlers and routing
internal/background/   Periodic scheduler (deposit timeout, document deadline)
```

## Quick start

```bash
# Run tests
go test -timeout=120s -count=1 ./...

# Build and run locally
go build -o arctic-express ./cmd/server
./arctic-express
# → listens on :56365
```

### Configuration

| Env var         | Default  | Description                                    |
|-----------------|----------|------------------------------------------------|
| `PORT`          | `56365`  | HTTP listen port                               |
| `TICK_INTERVAL` | `30s`    | Background scheduler tick for deadline checks  |

## HTTP API

| Method | Path                                  | Description                          |
|--------|---------------------------------------|--------------------------------------|
| GET    | `/api/health`                         | Health check                         |
| POST   | `/api/customers`                      | Create customer                      |
| POST   | `/api/voyages`                        | Create voyage                        |
| GET    | `/api/voyages/{id}`                   | Get voyage                           |
| POST   | `/api/bookings`                       | Submit booking                       |
| GET    | `/api/bookings/{id}`                  | Get booking                          |
| POST   | `/api/voyages/{id}/allocate`          | Run capacity allocation              |
| POST   | `/api/bookings/{id}/deposit`          | Pay deposit                          |
| POST   | `/api/bookings/{id}/cancel`           | Cancel booking (promotes waitlist)   |
| POST   | `/api/bookings/{id}/loading`          | Start loading (temperature check)    |
| POST   | `/api/bookings/{id}/temperature`      | Report batch temperature             |
| POST   | `/api/bookings/{id}/review`           | Escort review of frozen batch        |
| POST   | `/api/bookings/{id}/documents`        | Submit a document                    |
| POST   | `/api/bookings/{id}/complete-loading` | Mark loading complete                |
| POST   | `/api/voyages/{id}/sail`              | Sail the voyage                      |
| POST   | `/api/voyages/{id}/delay`             | Report delay (may trigger reschedule)|
| GET    | `/api/notifications`                  | List system notifications            |
| GET    | `/api/bookings/{id}/notifications`    | Audit trail for a single booking     |

## Docker

```bash
# Build (supports linux/amd64 and linux/arm64)
docker build -t arctic-express .

# Run
docker run -p 56365:56365 arctic-express

# Multi-arch build
docker buildx build --platform linux/amd64,linux/arm64 -t arctic-express .
```

## Testing

```bash
go test -timeout=120s -count=1 ./...
```

Tests cover normal paths, error paths, state-machine transitions, concurrent
allocation, idempotency, deposit-timeout recovery, temperature freeze/review,
delay reschedule, and document-deadline reroute — all without external services.

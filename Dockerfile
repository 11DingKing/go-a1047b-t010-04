# syntax=docker/dockerfile:1

# ---- Builder stage ----
# $BUILDPLATFORM lets Docker cross-compile for the target arch from the host arch.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src

COPY go.mod ./
RUN go mod download

COPY . .

# Static binary, no CGO, stripped symbols for a small final image.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -ldflags="-s -w" -trimpath -o /arctic-express ./cmd/server

# ---- Runtime stage ----
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /arctic-express /usr/local/bin/arctic-express

EXPOSE 56365

ENTRYPOINT ["arctic-express"]

package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"arcticexpress/internal/api"
	"arcticexpress/internal/background"
	"arcticexpress/internal/domain"
	"arcticexpress/internal/service"
	"arcticexpress/internal/store"
)

const defaultPort = "56365"

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}

	tickInterval := 30 * time.Second
	if v := os.Getenv("TICK_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			tickInterval = d
		}
	}

	clock := domain.SystemClock{}
	st := store.New(clock)
	bookingSvc := service.NewBookingService(st)
	shippingSvc := service.NewShippingService(st)
	server := api.NewServer(bookingSvc, shippingSvc, st)

	scheduler := background.NewScheduler(bookingSvc, shippingSvc, st, tickInterval)
	scheduler.Start()
	defer scheduler.Stop()

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           server,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("arctic-express server listening on :%s", port)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Println("shutdown signal received")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("graceful shutdown: %v", err)
	}
	log.Println("server stopped")
}

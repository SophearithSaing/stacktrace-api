package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"stacktrace-api/internal/config"

	"github.com/jackc/pgx/v5/pgxpool"
)

// main loads configuration and starts the HTTP server.
func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

// run initializes the database and serves HTTP until the server stops.
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	db, err := pgxpool.New(context.Background(), cfg.DBURL)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = db.Ping(ctx)
	cancel()
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	slog.Info("database connected")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	slog.Info("server listening", "address", server.Addr)
	return server.ListenAndServe()
}

// health reports that the server is running.
func health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

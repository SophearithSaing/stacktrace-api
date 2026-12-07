package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"stacktrace-api/internal/agent"
	"stacktrace-api/internal/agentjob"
	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/config"
	"stacktrace-api/internal/middleware"
	"stacktrace-api/internal/response"
	"stacktrace-api/internal/social"
	"stacktrace-api/migrations"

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

	connectCtx, cancelConnect := context.WithTimeout(context.Background(), 10*time.Second)
	err = db.Ping(connectCtx)
	cancelConnect()
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	migrationCtx, cancelMigrations := context.WithTimeout(context.Background(), 3*time.Minute)
	err = migrations.Apply(migrationCtx, db)
	cancelMigrations()
	if err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}
	slog.Info("database schema is up to date")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)

	authRepo := auth.NewRepository(db)
	tokenConfig := auth.TokenConfig{
		Secret:          cfg.JWTSecret,
		Issuer:          cfg.JWTIssuer,
		Audience:        cfg.JWTAudience,
		AccessLifetime:  cfg.JWTAccessExpiresIn,
		RefreshLifetime: cfg.JWTRefreshExpiresIn,
	}
	authService := auth.NewService(authRepo, tokenConfig)
	if err := authService.BootstrapAdmin(ctx, cfg.AdminPassword); err != nil {
		return fmt.Errorf("bootstrap admin: %w", err)
	}
	cookieConfig := auth.CookieConfig{SameSite: http.SameSiteLaxMode}
	if cfg.AppEnv == config.AppEnvProduction {
		cookieConfig.Secure = true
		cookieConfig.SameSite = http.SameSiteNoneMode
	}
	authHandler := auth.NewHandler(authService, cookieConfig)
	authHandler.RegisterRoutes(mux)

	agentRepo := agent.NewRepository(db)
	agentService := agent.NewService(agentRepo)
	if err := agentService.BootstrapProfiles(ctx); err != nil {
		return fmt.Errorf("bootstrap agent profiles: %w", err)
	}
	cancel()

	agentHandler := agent.NewHandler(agentService)
	agentHandler.RegisterRoutes(mux, authHandler.RequireAdmin)

	agentJobRepo := agentjob.NewRepository(db)
	agentJobService := agentjob.NewService(agentJobRepo)
	agentJobHandler := agentjob.NewHandler(agentJobService)
	agentJobHandler.RegisterRoutes(mux, authHandler.RequireAdmin)

	socialRepo := social.NewRepository(db)
	socialService := social.NewService(socialRepo, agentJobService.QueuePostTriggers)
	socialHandler := social.NewHandler(socialService)
	socialHandler.RegisterRoutes(mux, authHandler.RequireAuth)

	csrf := http.NewCrossOriginProtection()
	if err := csrf.AddTrustedOrigin(cfg.ClientURL); err != nil {
		return fmt.Errorf("configure trusted client origin: %w", err)
	}
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response.Error(w, http.StatusForbidden, "INVALID_ORIGIN", "request origin is not allowed")
	}))

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           middleware.CORS(cfg.ClientURL, csrf.Handler(mux)),
		ReadHeaderTimeout: 5 * time.Second,
	}

	togetherClient := agentjob.NewTogetherClient(cfg.TogetherAPIKey, cfg.TogetherModel)
	worker := agentjob.NewWorker(agentJobRepo, socialService, togetherClient)
	workerCtx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		worker.Run(workerCtx)
	}()
	defer func() {
		stopWorker()
		<-workerDone
	}()

	slog.Info("server listening", "address", server.Addr)
	return server.ListenAndServe()
}

// health reports that the server is running.
func health(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

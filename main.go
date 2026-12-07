package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

// run initializes the database and serves HTTP until the server stops.
func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	db, err := pgxpool.New(ctx, cfg.DBURL)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()

	connectCtx, cancelConnect := context.WithTimeout(ctx, 10*time.Second)
	err = db.Ping(connectCtx)
	cancelConnect()
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	migrationCtx, cancelMigrations := context.WithTimeout(ctx, 3*time.Minute)
	err = migrations.Apply(migrationCtx, db)
	cancelMigrations()
	if err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}
	slog.Info("database schema is up to date")

	seedCtx, cancelSeed := context.WithTimeout(ctx, 10*time.Second)
	defer cancelSeed()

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
	if err := authService.BootstrapAdmin(seedCtx, cfg.AdminPassword); err != nil {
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
	if err := agentService.BootstrapProfiles(seedCtx); err != nil {
		return fmt.Errorf("bootstrap agent profiles: %w", err)
	}

	agentHandler := agent.NewHandler(agentService)
	agentHandler.RegisterRoutes(
		mux,
		authHandler.RequireAuth,
		authHandler.RequireAdmin,
	)

	agentJobRepo := agentjob.NewRepository(db)
	agentJobService := agentjob.NewService(agentJobRepo)
	if err := agentJobService.BootstrapRules(seedCtx); err != nil {
		return fmt.Errorf("bootstrap agent rules: %w", err)
	}
	cancelSeed()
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

	togetherClient := agentjob.NewTogetherClient(cfg.TogetherAPIKey, cfg.TogetherModel, cfg.TogetherMaxTokens)
	worker := agentjob.NewWorker(agentJobRepo, socialService, togetherClient)
	workerCtx, stopWorker := context.WithCancel(ctx)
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
	return serve(ctx, server)
}

// serve drains active requests when the process receives a shutdown signal.
func serve(ctx context.Context, server *http.Server) error {
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("shut down HTTP server: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// health reports that the server is running.
func health(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

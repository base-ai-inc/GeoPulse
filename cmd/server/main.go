// Command geopulse-server runs the GeoPulse web UI and API, the job queue and
// worker pool, the scheduler, the alert engine and the retention job.
//
//	geopulse-server                      serve (default)
//	geopulse-server genkey               print a new GEOPULSE_MASTER_KEY
//	geopulse-server reset-password USER  set a new password (GEOPULSE_NEW_PASSWORD or generated)
//	geopulse-server healthcheck          exit 0 if the local server answers /healthz
package main

import (
	"context"
	"errors"
	"fmt"
	"geopulse"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"geopulse/internal/auth"
	"geopulse/internal/config"
	"geopulse/internal/crypto"
	server "geopulse/internal/http"
	"geopulse/internal/store"
)

// version is the semantic version from the VERSION file plus the git commit,
// e.g. "1.0.0 (91438f2)". See version.go at the repository root.
var version = geopulse.Info().String()

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "genkey":
		var k string
		if k, err = crypto.GenerateKey(); err == nil {
			fmt.Println(k)
		}
	case "reset-password":
		err = resetPassword(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	case "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("unknown command %q (serve, genkey, reset-password, healthcheck, version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newLogger(format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if strings.EqualFold(format, "json") {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func openStore(ctx context.Context, cfg *config.Config) (*store.Store, *crypto.Box, error) {
	box, err := crypto.NewBox(cfg.MasterKey)
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, nil, err
	}
	if err := st.VerifyMasterKey(ctx, box); err != nil {
		st.Close()
		return nil, nil, err
	}
	return st, box, nil
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogFormat)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, box, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := bootstrapAdmin(ctx, st, cfg, log); err != nil {
		return err
	}

	srv, err := server.New(server.Options{Config: cfg, Store: st, Box: box, Logger: log, Build: geopulse.Info()})
	if err != nil {
		return err
	}

	go purgeSessionsLoop(ctx, st, log)
	if err := srv.Start(ctx); err != nil {
		return err
	}
	defer srv.Wait()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: SSE progress streams and backup downloads stay open.
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("GeoPulse listening", "addr", cfg.Addr, "db", cfg.DBPath, "version", version)
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shCtx)
	}
	return nil
}

// bootstrapAdmin creates the first admin on an empty database.
func bootstrapAdmin(ctx context.Context, st *store.Store, cfg *config.Config, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	pw, generated := cfg.AdminPassword, false
	if pw == "" {
		if pw, err = auth.GeneratePassword(); err != nil {
			return err
		}
		generated = true
	} else if err := auth.ValidatePassword(pw); err != nil {
		return fmt.Errorf("GEOPULSE_ADMIN_PASSWORD: %w", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	id, err := st.CreateUser(ctx, cfg.AdminUser, hash, store.RoleAdmin)
	if err != nil {
		return err
	}
	_ = st.Audit(ctx, id, "admin_bootstrap", map[string]any{"username": cfg.AdminUser, "generated_password": generated})
	if generated {
		log.Warn("created first admin with a GENERATED password — sign in and change it under Admin → Users",
			"username", cfg.AdminUser, "password", pw)
	} else {
		log.Info("created first admin from GEOPULSE_ADMIN_PASSWORD", "username", cfg.AdminUser)
	}
	return nil
}

func purgeSessionsLoop(ctx context.Context, st *store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := st.PurgeExpiredSessions(ctx); err != nil && ctx.Err() == nil {
			log.Error("purge sessions", "err", err)
		} else if n > 0 {
			log.Info("purged expired sessions", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func resetPassword(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: geopulse-server reset-password USERNAME")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, _, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	u, err := st.UserByUsername(ctx, args[0])
	if err != nil {
		return fmt.Errorf("user %q: %w", args[0], err)
	}
	pw, generated := os.Getenv("GEOPULSE_NEW_PASSWORD"), false
	if pw == "" {
		if pw, err = auth.GeneratePassword(); err != nil {
			return err
		}
		generated = true
	} else if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	_ = st.DeleteUserSessions(ctx, u.ID, "")
	_ = st.Audit(ctx, u.ID, "password_reset_cli", nil)
	if generated {
		fmt.Printf("New password for %s: %s\n", u.Username, pw)
	} else {
		fmt.Printf("Password for %s updated.\n", u.Username)
	}
	return nil
}

func healthcheck() error {
	_ = config.LoadDotEnv(".env")
	addr := os.Getenv("GEOPULSE_ADDR")
	if addr == "" {
		addr = ":8088"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %d", res.StatusCode)
	}
	return nil
}

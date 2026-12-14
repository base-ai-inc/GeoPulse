// Command geopulse-agent is the region agent: it runs reachability and
// page-render checks from where it is deployed, for HMAC-signed requests
// from the GeoPulse server.
package main

import (
	"context"
	"errors"
	"fmt"
	"geopulse"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"geopulse/internal/agent"
	"geopulse/internal/agentproto"
	"geopulse/internal/config"
)

// version is the semantic version from the VERSION file plus the git commit,
// e.g. "1.0.0 (91438f2)". See version.go at the repository root.
var version = geopulse.Info().String()

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(version)
			return
		case "healthcheck":
			addr := env("GEOPULSE_AGENT_ADDR", ":8081")
			if strings.HasPrefix(addr, ":") {
				addr = "127.0.0.1" + addr
			}
			c := http.Client{Timeout: 3 * time.Second}
			res, err := c.Get("http://" + addr + "/healthz")
			if err != nil || res.StatusCode != http.StatusOK {
				os.Exit(1)
			}
			return
		}
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "geopulse-agent:", err)
		os.Exit(1)
	}
}

func run() error {
	_ = config.LoadDotEnv(".env")
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if env("GEOPULSE_LOG_FORMAT", "text") == "json" {
		log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	secret := strings.TrimSpace(os.Getenv("GEOPULSE_AGENT_SECRET"))
	if len(secret) < agentproto.MinSecretLen {
		return fmt.Errorf("GEOPULSE_AGENT_SECRET must be set to at least %d characters (the same value as on the server)", agentproto.MinSecretLen)
	}
	region := env("GEOPULSE_AGENT_REGION", env("FLY_REGION", "local"))
	// "auto": the region follows this machine's public IP country
	// ("local-de" while a VPN app is set to Germany).
	follow := region == agentproto.RegionFollowing
	var renderCmd []string
	if rc := env("GEOPULSE_RENDER_CMD", "node workers/render/render.js"); rc != "off" {
		renderCmd = strings.Fields(rc)
	}
	allowHeaded, _ := strconv.ParseBool(os.Getenv("GEOPULSE_AGENT_ALLOW_HEADED"))
	maxRenders, _ := strconv.Atoi(os.Getenv("GEOPULSE_AGENT_MAX_RENDERS"))
	geo := env("GEOPULSE_AGENT_GEOIP_URL", "https://ipinfo.io/json")
	if geo == "off" {
		geo = ""
	}
	if follow && geo == "" {
		region, follow = "local", false
	}

	a := agent.New(agent.Config{
		Secret: []byte(secret), Region: region, Version: version, RenderCmd: renderCmd,
		RenderChannel: os.Getenv("GEOPULSE_RENDER_CHANNEL"), AllowHeaded: allowHeaded, MaxRenders: maxRenders,
		GeoIPURL: geo, FollowLocation: follow, Logger: log,
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go a.LookupGeo(ctx)

	addr := env("GEOPULSE_AGENT_ADDR", ":8081")
	srv := &http.Server{
		Addr: addr, Handler: a.Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 3 * time.Minute, IdleTimeout: 120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("GeoPulse agent listening", "addr", addr, "region", region, "follow_location", follow, "version", version,
		"render", len(renderCmd) > 0, "allow_headed", allowHeaded)
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		sh, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return srv.Shutdown(sh)
	}
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

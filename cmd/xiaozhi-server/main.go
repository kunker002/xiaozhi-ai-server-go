// Command xiaozhi-server runs the xiaozhi AI voice assistant backend and its manager console.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/mcphub"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/server"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
	"github.com/kunker002/xiaozhi-ai-server-go/web"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to config file")
	debug := flag.Bool("debug", false, "enable debug logging")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	if err := store.Seed(st, cfg.Seed); err != nil {
		log.Error("seed database", "err", err)
		os.Exit(1)
	}
	if cfg.Admin.Password == "admin123" {
		log.Warn("the manager console uses the default password; change admin.password in config.yaml")
	}

	hub := mcphub.New(st, log)
	if err := hub.Reload(); err != nil {
		log.Error("load mcp servers", "err", err)
	}
	defer hub.Close()

	sm := session.NewManager(cfg, st, log)
	sm.SetMCP(hub)
	srv := server.New(cfg, st, sm, log, web.FS())
	httpSrv := &http.Server{Addr: cfg.Server.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		log.Info("xiaozhi server listening", "addr", cfg.Server.Addr,
			"websocket", "/xiaozhi/v1/", "ota", "/xiaozhi/ota/", "console", "/")
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			os.Exit(1)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpSrv.Shutdown(ctx)
}

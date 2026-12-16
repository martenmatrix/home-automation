package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"
)

// Filter on the actual TCP peer before parsing HTTP, even during DHCP changes.
type localListener struct {
	*net.TCPListener
	api *API
}

func (l localListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptTCP()
		if err != nil {
			return nil, err
		}
		if l.api.allowed(conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()) && l.api.allowed(conn.LocalAddr().(*net.TCPAddr).AddrPort().Addr()) {
			return conn, nil
		}
		conn.Close()
	}
}

func (a *API) monitor(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	previous := map[string][]string{}
	for {
		rooms, err := a.reports()
		if err != nil {
			slog.Error("cannot read automation state")
		}
		for id, room := range rooms {
			if !slices.Equal(previous[id], room.Issues) {
				if len(room.Issues) > 0 {
					slog.Warn("check authenticated status", "issues", room.Issues)
				} else {
					slog.Info("room issues resolved")
				}
				previous[id] = room.Issues
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func run() error {
	dir := flag.String("config", "/etc/ventkeeper", "directory containing config.json and token")
	path := flag.String("db", "/var/lib/ventkeeper/state.db", "SQLite path")
	check := flag.Bool("check", false, "only validate configuration")
	flag.Parse()
	c, key, err := loadConfig(*dir)
	if err != nil {
		return err
	}
	if *check {
		return nil
	}
	db, err := openStore(*path, c)
	if err != nil {
		return fmt.Errorf("cannot initialize storage: %w", err)
	}
	defer db.Close()
	api := newAPI(c, key, db)
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: c.Port})
	if err != nil {
		return errors.New("cannot bind configured port")
	}
	server := http.Server{Handler: api, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go api.monitor(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(localListener{l, api}) }()
	slog.Info("listening", "rooms", len(c.Rooms))
	select {
	case err = <-done:
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		defer cancel()
		slog.Info("stopping")
		return server.Shutdown(drain)
	}
}

func main() {
	syscall.Umask(0077)
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("startup or shutdown failed", "reason", err.Error())
		os.Exit(1)
	}
}

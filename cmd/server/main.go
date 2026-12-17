package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/api"
	"github.com/nekogravitycat/gravity-vpn/internal/infra"
	"github.com/nekogravitycat/gravity-vpn/internal/scheduler"
	"github.com/nekogravitycat/gravity-vpn/internal/server"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
	"github.com/nekogravitycat/gravity-vpn/web"
)

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func credentials() (string, error) {
	key := os.Getenv("VULTR_API_KEY")
	if file := os.Getenv("VULTR_API_KEY_FILE"); file != "" {
		if key != "" {
			return "", errors.New("ambiguous credentials")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return "", errors.New("cannot read secret")
		}
		key = string(b)
	}
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, " \t\r\n") {
		return "", errors.New("invalid credentials")
	}
	return key, nil
}

func main() {
	key, err := credentials()
	if err != nil {
		log.Fatal("Set VULTR_API_KEY or VULTR_API_KEY_FILE")
	}
	origin := env("PUBLIC_ORIGIN", "http://127.0.0.1:8080")
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || origin != u.Scheme+"://"+u.Host {
		log.Fatal("Invalid PUBLIC_ORIGIN")
	}
	maxTTL, err := strconv.ParseInt(env("MAX_TTL_SECONDS", "0"), 10, 64)
	if err != nil || maxTTL < 0 {
		log.Fatal("Invalid MAX_TTL_SECONDS")
	}
	maxServers, err := strconv.Atoi(env("MAX_SERVERS", "3"))
	if err != nil || maxServers < 0 {
		log.Fatal("Invalid MAX_SERVERS")
	}
	dir := env("DATA_DIR", "data")
	if os.MkdirAll(dir, 0700) != nil {
		log.Fatal("Cannot create data directory")
	}
	runner, err := infra.New(dir, key)
	if err != nil {
		log.Fatal("Check MANAGER_IPV4 and WIREGUARD_PORT")
	}
	if _, err = exec.LookPath("tofu"); err != nil {
		log.Fatal("OpenTofu is required")
	}
	lock, err := os.OpenFile(filepath.Join(dir, "manager.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		log.Fatal("Cannot obtain exclusive manager lock")
	}
	defer lock.Close()
	db, err := store.Open(filepath.Join(dir, "manager.db"), time.Now, store.Limits{MaxTTL: maxTTL, MaxServers: maxServers})
	if err != nil {
		log.Fatal("Cannot initialize database")
	}
	defer db.Close()
	catalog := vultr.New(key)
	service := server.Service{DataDir: dir, Store: db, Catalog: catalog}
	srv := http.Server{
		Addr:        env("LISTEN_ADDR", "127.0.0.1:8080"),
		Handler:     api.New(service, origin, http.FileServerFS(web.Assets)),
		ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: time.Minute,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		log.Fatal("Cannot bind HTTP listener")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = db.Recover(ctx); err != nil {
		log.Fatal("Queue recovery failed")
	}
	log.Print("Starting Gravity VPN")
	// Warm the catalog cache so the first Create server dialog opens quickly.
	go func() {
		if _, err := catalog.Regions(ctx); err != nil && ctx.Err() == nil {
			log.Print("Catalog warm-up failed; it will load on first request")
		}
	}()
	worker := server.Worker{Store: db, Infra: runner}
	done := make(chan error, 3)
	go func() { done <- worker.Run(ctx) }()
	go func() { done <- scheduler.Run(ctx, db) }()
	go func() { done <- srv.Serve(listener) }()
	failed := false
	remaining := 3
	select {
	case <-ctx.Done():
	case <-done:
		remaining--
		failed = ctx.Err() == nil
		stop()
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if srv.Shutdown(shutdown) != nil {
		srv.Close()
	}
	for range remaining {
		<-done
	}
	if failed {
		log.Fatal("A manager component stopped unexpectedly")
	}
}

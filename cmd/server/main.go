package main

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/api"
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
	dir := env("DATA_DIR", "data")
	if os.MkdirAll(dir, 0700) != nil {
		log.Fatal("Cannot create data directory")
	}
	db, err := store.Open(filepath.Join(dir, "manager.db"), time.Now, maxTTL)
	if err != nil {
		log.Fatal("Cannot initialize database")
	}
	defer db.Close()
	service := server.Service{DataDir: dir, Store: db, Catalog: vultr.New(key)}
	srv := http.Server{
		Addr:        env("LISTEN_ADDR", "127.0.0.1:8080"),
		Handler:     api.New(service, origin, http.FileServerFS(web.Assets)),
		ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: time.Minute,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	log.Print("Starting Gravity VPN")
	if srv.ListenAndServe() != nil {
		log.Fatal("HTTP server stopped")
	}
}

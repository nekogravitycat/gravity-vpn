package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/server"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
)

type handler struct{ server.Service }

func New(service server.Service, origin string, assets http.Handler) http.Handler {
	h := handler{service}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/regions", h.regions)
	mux.HandleFunc("GET /api/plans", h.plans)
	mux.HandleFunc("GET /api/servers", h.list)
	mux.HandleFunc("GET /api/servers/{id}", h.list)
	mux.HandleFunc("GET /api/servers/{id}/profile", h.profile)
	mux.HandleFunc("POST /api/servers", h.submit)
	mux.HandleFunc("PATCH /api/servers/{id}/ttl", h.submit)
	mux.HandleFunc("DELETE /api/servers/{id}", h.destroy)
	missing := func(w http.ResponseWriter, r *http.Request) { fail(w, store.ErrNotFound) }
	mux.HandleFunc("/api", missing)
	mux.HandleFunc("/api/", missing)
	mux.Handle("GET /{$}", assets)
	mux.Handle("GET /assets/", assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				slog.Error("Request handler failed")
				fail(w, errors.New("internal failure"))
			}
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		switch r.Method {
		case "POST", "PATCH", "DELETE":
			if origin == "" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin {
				respond(w, 403, map[string]string{"error": "Origin rejected"})
				return
			}
			if r.Method == "DELETE" {
				if r.ContentLength != 0 {
					fail(w, server.ErrInvalid)
					return
				}
			} else {
				media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
					respond(w, 415, map[string]string{"error": "Expected application/json"})
					return
				}
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	status, msg := 500, "Internal error"
	switch {
	case errors.Is(err, server.ErrInvalid), errors.Is(err, vultr.ErrRegion), errors.Is(err, store.ErrExpiry):
		status, msg = 400, "Invalid request, selection, expiry or idempotency key"
	case errors.Is(err, store.ErrConflict):
		status, msg = 409, "Server state or idempotency key conflict"
	case errors.Is(err, store.ErrLimit):
		status, msg = 429, "Server limit reached"
	case errors.Is(err, store.ErrNotFound):
		status, msg = 404, "Not found"
	case errors.Is(err, vultr.ErrUnavailable):
		status, msg = 502, "Provider catalog unavailable"
	default:
		slog.Error("Operation failed")
	}
	respond(w, status, map[string]string{"error": msg})
}

func (h handler) regions(w http.ResponseWriter, r *http.Request) {
	data, err := h.Catalog.Regions(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"regions": data, "server_time": h.Store.Now()})
}

func (h handler) plans(w http.ResponseWriter, r *http.Request) {
	data, err := h.Catalog.Plans(r.Context(), r.URL.Query().Get("region"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"plans": data, "server_time": h.Store.Now()})
}

func (h handler) list(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	data, err := h.Store.List(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	if id != "" {
		respond(w, 200, map[string]any{"server": data[0], "server_time": h.Store.Now()})
		return
	}
	respond(w, 200, map[string]any{"servers": data, "server_time": h.Store.Now()})
}

func (h handler) destroy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.Store.Destroy(r.Context(), id); err != nil {
		fail(w, err)
		return
	}
	respond(w, 202, map[string]string{"id": id})
}

// Decode exact field names once. Duplicate deadlines must never silently
// turn a finite request into a permanent one.
func decodeMutation(body io.Reader, m *server.Mutation) error {
	dec := json.NewDecoder(body)
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return server.ErrInvalid
	}
	fields := map[string]any{"expires_at": &m.ExpiresAt}
	if m.ID == "" {
		fields["region"] = &m.Region
		fields["plan"] = &m.Plan
	}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok || fields[name] == nil {
			return server.ErrInvalid
		}
		if err := dec.Decode(fields[name]); err != nil {
			return server.ErrInvalid
		}
		delete(fields, name)
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || len(fields) != 0 || dec.Decode(new(any)) != io.EOF {
		return server.ErrInvalid
	}
	return nil
}

func (h handler) submit(w http.ResponseWriter, r *http.Request) {
	m := server.Mutation{ID: r.PathValue("id")}
	if len(r.Header.Values("Idempotency-Key")) != 1 || decodeMutation(http.MaxBytesReader(w, r.Body, 16384), &m) != nil {
		fail(w, server.ErrInvalid)
		return
	}
	result, err := h.Submit(r.Context(), r.Header.Get("Idempotency-Key"), m)
	if err != nil {
		fail(w, err)
		return
	}
	status := http.StatusOK
	if m.ID == "" {
		status = http.StatusAccepted
	}
	respond(w, status, result)
}

func (h handler) profile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	data, err := h.Store.Profile(r.Context(), id, func() ([]byte, error) {
		if h.DataDir == "" || !filepath.IsLocal(id) || filepath.Base(id) != id {
			return nil, store.ErrNotFound
		}
		root, err := os.OpenRoot(h.DataDir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return root.ReadFile(filepath.Join("servers", id, "profile.conf"))
	})
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "gravity-" + id + ".conf"}))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

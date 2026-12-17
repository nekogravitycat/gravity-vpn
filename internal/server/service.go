package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
)

type Catalog interface {
	Regions(context.Context) ([]vultr.Region, error)
	Plans(context.Context, string) ([]vultr.Plan, error)
}

type Service struct {
	DataDir string
	Store   *store.Store
	Catalog Catalog
}

var ErrInvalid = errors.New("invalid request")
var validKey = regexp.MustCompile(`^[!-~]{1,128}$`)

type Mutation struct {
	ID, Region, Plan string
	ExpiresAt        *int64
}

func (s Service) Submit(ctx context.Context, key string, m Mutation) (store.Result, error) {
	if !validKey.MatchString(key) {
		return store.Result{}, ErrInvalid
	}
	payload, _ := json.Marshal(m)
	req := store.Request{Key: key, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(payload))}
	if r, found, err := s.Store.Replay(ctx, req); found || err != nil {
		return r, err
	}
	if err := s.Store.ValidateExpiry(m.ExpiresAt, s.Store.Now()); err != nil {
		return store.Result{}, err
	}
	if m.ID == "" {
		if m.Region == "" || m.Plan == "" {
			return store.Result{}, ErrInvalid
		}
		plans, err := s.Catalog.Plans(ctx, m.Region)
		if err != nil {
			return store.Result{}, err
		}
		for _, p := range plans {
			if p.ID == m.Plan {
				return s.Store.Mutate(ctx, req, store.Result{ID: rand.Text(), ExpiresAt: m.ExpiresAt}, m.Region, m.Plan)
			}
		}
		return store.Result{}, ErrInvalid
	}
	if m.Region != "" || m.Plan != "" {
		return store.Result{}, ErrInvalid
	}
	return s.Store.Mutate(ctx, req, store.Result{ID: m.ID, ExpiresAt: m.ExpiresAt}, "", "")
}

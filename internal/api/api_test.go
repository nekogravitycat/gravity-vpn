package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/server"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
	"github.com/nekogravitycat/gravity-vpn/web"
)

const origin = "https://vpn.example"
const create = `{"region":"nrt","plan":"small","expires_at":150}`
const servers = "/api/servers"

type catalog struct {
	plans []vultr.Plan
	err   error
}

func (c *catalog) Regions(context.Context) ([]vultr.Region, error) {
	return []vultr.Region{{ID: "nrt"}}, c.err
}

func (c *catalog) Plans(context.Context, string) ([]vultr.Plan, error) { return c.plans, c.err }

type fixture struct {
	h       http.Handler
	now     int64
	catalog *catalog
}

func setup(t *testing.T) *fixture {
	f := &fixture{now: 100, catalog: &catalog{plans: []vultr.Plan{{ID: "small"}}}}
	db, err := store.Open(":memory:", func() time.Time { return time.Unix(f.now, 0) }, store.Limits{MaxTTL: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.h = New(server.Service{Store: db, Catalog: f.catalog}, origin, http.FileServerFS(web.Assets))
	return f
}

func (f *fixture) run(method, url, body, key, source, media string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	if source != "" {
		req.Header.Set("Origin", source)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.Header.Set("Content-Type", media)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}

func (f *fixture) call(t *testing.T, method, url, body, key string, status int) string {
	t.Helper()
	w := f.run(method, url, body, key, origin, "application/json; charset=utf-8")
	if w.Code != status || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("%s %s got %d %s, want %d", method, url, w.Code, w.Body.String(), status)
	}
	return w.Body.String()
}

func (f *fixture) add(t *testing.T) string {
	var result store.Result
	if err := json.Unmarshal([]byte(f.call(t, "POST", servers, create, "create", 202)), &result); err != nil || result.ID == "" || *result.ExpiresAt != 150 {
		t.Fatal(result, err)
	}
	return servers + "/" + result.ID
}

func TestSmokeAndOrigin(t *testing.T) {
	f := setup(t)
	if w := f.run("GET", "/", "", "", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Gravity VPN") {
		t.Fatal(w)
	}
	f.call(t, "GET", servers, "", "", 200)
	f.call(t, "GET", "/api/unknown", "", "", 404)
	f.call(t, "GET", "/api/regions", "", "", 200)
	f.call(t, "GET", "/api/plans?region=nrt", "", "", 200)
	for method, url := range map[string]string{"POST": servers, "PATCH": servers + "/a/ttl", "DELETE": servers + "/a"} {
		for _, source := range []string{"", "null", "https://vpn.example.evil", "http://vpn.example"} {
			if w := f.run(method, url, "", "", source, ""); w.Code != 403 {
				t.Error(method, source, w.Code)
			}
		}
		if w := f.run(method, url, "{}", "key", origin, "text/plain"); w.Code != 415 && w.Code != 400 {
			t.Error(method, w.Code)
		}
	}
}

func TestRedactionAndStalePlan(t *testing.T) {
	f := setup(t)
	var logs bytes.Buffer
	saved := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(saved)
	secret := "api-token private-key profile.conf terraform.tfstate"
	f.catalog.err = errors.New(secret)
	body := f.call(t, "POST", servers, create, "new", 500)
	for _, part := range strings.Fields(secret) {
		if strings.Contains(logs.String()+body, part) {
			t.Error("sensitive value exposed")
		}
	}
	f.catalog.err = vultr.ErrUnavailable
	f.call(t, "GET", "/api/regions", "", "", 502)
	f.catalog.err = nil
	f.catalog.plans = []vultr.Plan{}
	f.call(t, "POST", servers, create, "new", 400)
	if !strings.Contains(f.call(t, "GET", servers, "", "", 200), `"servers":[]`) {
		t.Error("unexpected server")
	}
}

func TestExpiryAndReplay(t *testing.T) {
	f := setup(t)
	url := f.add(t)
	f.catalog.err = vultr.ErrUnavailable
	if f.add(t) != url {
		t.Fatal("duplicate")
	}
	f.call(t, "POST", servers, create, "", 400)
	f.call(t, "POST", servers, strings.Replace(create, "150", "160", 1), "create", 409)
	for _, value := range []string{"100", "99", "201", "1700000000000", "true", "1.5", "1e2", `"123"`, "[]", "{}"} {
		f.call(t, "POST", servers, strings.Replace(create, "150", value, 1), "invalid", 400)
		f.call(t, "PATCH", url+"/ttl", `{"expires_at":`+value+"}", "invalid", 400)
	}
	f.call(t, "POST", servers, `{"region":"nrt","plan":"small"}`, "invalid", 400)
	f.call(t, "PATCH", url+"/ttl", "{}", "invalid", 400)
	for i, value := range []string{"190", "120", "null", "140"} {
		body := `{"expires_at":` + value + "}"
		if !strings.Contains(f.call(t, "PATCH", url+"/ttl", body, fmt.Sprint(i), 200), body[1:]) {
			t.Error(value)
		}
	}
	f.call(t, "PATCH", url+"/ttl", `{"expires_at":190}`, "0", 200)
	if !strings.Contains(f.call(t, "GET", url, "", "", 200), `"expires_at":140`) {
		t.Fatal("replay changed expiry")
	}
	f.now = 140
	if !strings.Contains(f.call(t, "GET", url, "", "", 200), `"overdue":true`) {
		t.Fatal("not overdue")
	}
	f.call(t, "PATCH", url+"/ttl", `{"expires_at":null}`, "late", 409)
	f.call(t, "DELETE", url, "", "", 202)
	f.call(t, "DELETE", url, "", "", 202)
	f.call(t, "DELETE", servers+"/other", "", "", 404)
}

func TestDeleteRace(t *testing.T) {
	f := setup(t)
	url := f.add(t)
	var wg sync.WaitGroup
	wg.Go(func() {
		w := f.run("PATCH", url+"/ttl", `{"expires_at":null}`, "edit", origin, "application/json")
		if w.Code != 200 && w.Code != 409 {
			t.Error(w.Code)
		}
	})
	f.call(t, "DELETE", url, "", "", 202)
	wg.Wait()
	f.call(t, "PATCH", url+"/ttl", `{"expires_at":190}`, "again", 409)
	if !strings.Contains(f.call(t, "GET", url, "", "", 200), `"cleanup_risk":true`) {
		t.Error("missing warning")
	}
}

func TestPermanentAndStrictBodies(t *testing.T) {
	f := setup(t)
	for _, body := range []string{
		create + "{}",
		strings.Replace(create, "150", `150,"expires_at":null`, 1),
		strings.Replace(create, "expires_at", "Expires_At", 1),
		strings.Replace(create, "150", `150,"unknown":true`, 1),
	} {
		f.call(t, "POST", servers, body, "key", 400)
	}
	result := f.call(t, "POST", servers, strings.Replace(create, "150", "null", 1), "key", 202)
	if !strings.Contains(result, `"expires_at":null`) {
		t.Fatal(result)
	}
}

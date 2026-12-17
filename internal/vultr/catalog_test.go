package vultr

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

func TestCatalog(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/regions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing credentials")
		}
		fmt.Fprint(w, `{"regions":[{"id":"nrt"},{"id":"empty"},{"id":"private","connectivity":["nat_gateway"]}]}`)
	})
	mux.HandleFunc("/os", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"os":[{"name":"Ubuntu 26.04.1 LTS x64","family":"ubuntu","arch":"x64"}]}`)
	})
	mux.HandleFunc("/plans", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			fmt.Fprint(w, `{"plans":[{"id":"old","type":"vc2","deploy_ondemand":true,"locations":["nrt"]}],"meta":{"links":{"next":"a+b="}}}`)
			return
		}
		if r.URL.Query().Get("cursor") != "a+b=" {
			t.Error("invalid cursor")
		}
		fmt.Fprint(w, `{"plans":[
 {"id":"small","type":"vc2","deploy_ondemand":true,"locations":["nrt","empty","private"]},
 {"id":"other","type":"vc2","deploy_ondemand":true,"locations":["empty"]},
 {"id":"preemptible","type":"vc2","deploy_ondemand":false,"locations":["nrt"]},
 {"id":"premium","type":"vhp","deploy_ondemand":true,"locations":["nrt"]},
 {"id":"small-v6","type":"vc2","deploy_ondemand":true,"locations":["nrt"]},
 {"id":"small-free","type":"vc2","deploy_ondemand":true,"locations":["nrt"]},
 {"id":"metal","type":"vbm","deploy_ondemand":true,"locations":["nrt"]}
 ]}`)
	})
	mux.HandleFunc("/regions/nrt/availability", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"available_plans":["small","other","preemptible","premium","small-v6","small-free","metal"]}`)
	})
	mux.HandleFunc("/regions/empty/availability", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"available_plans":[]}`)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c := New("fixture")
	c.base = ts.URL
	ctx := t.Context()
	regions, err := c.Regions(ctx)
	if err != nil || len(regions) != 1 || regions[0].ID != "nrt" {
		t.Fatal(regions, err)
	}
	plans, err := c.Plans(ctx, "nrt")
	if err != nil || len(plans) != 1 || plans[0].ID != "small" {
		t.Fatal(plans, err)
	}
	if p, err := c.Plans(ctx, "empty"); err != nil || p == nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	if _, err := c.Plans(ctx, "bad"); err != ErrRegion {
		t.Fatal(err)
	}
	c.base += "/missing"
	if _, err := c.Plans(ctx, "nrt"); err != ErrUnavailable {
		t.Fatal(err)
	}
}

// TestLiveCatalog performs only public GET requests and requires no credentials.
func TestLiveCatalog(t *testing.T) {
	if os.Getenv("LIVE_CATALOG") != "1" {
		t.Skip("set LIVE_CATALOG=1 to query Vultr")
	}
	c := New("")
	ctx := t.Context()
	plans, err := c.Plans(ctx, "nrt")
	if err != nil || len(plans) == 0 {
		t.Fatal("Tokyo plans", len(plans), err)
	}
	t.Log("Tokyo plans", len(plans))
	regions, err := c.Regions(ctx)
	if err != nil || !slices.ContainsFunc(regions, func(r Region) bool { return r.ID == "nrt" }) {
		t.Fatal("regions", len(regions), err)
	}
	t.Log("deployable regions", len(regions))
}

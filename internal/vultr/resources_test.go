package vultr

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestImageAndOwnership(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/os", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"os":[
 {"id":1,"name":"Ubuntu 26.04 LTS x64","arch":"x64","family":"ubuntu"},
 {"id":2,"name":"Ubuntu 26.04.10 LTS x64","arch":"x64","family":"ubuntu"},
 {"id":3,"name":"Ubuntu 26.04.9 LTS x64","arch":"x64","family":"ubuntu"},
 {"id":4,"name":"Ubuntu 26.10 LTS x64","arch":"x64","family":"ubuntu"}]}`)
	})
	mux.HandleFunc("/instances", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"instances":[{"id":"vm","label":"gravity-a","tags":["gravity-a"],"main_ip":"192.0.2.1","firewall_group_id":"g"}]}`)
	})
	mux.HandleFunc("/firewalls", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"firewall_groups":[{"id":"g","description":"gravity-a"}]}`)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c := New("fixture")
	c.base = ts.URL
	ctx := t.Context()
	if id, err := c.Ubuntu(ctx); err != nil || id != 2 {
		t.Fatal(id, err)
	}
	want := Resources{"vm", "g", "192.0.2.1"}
	if got, err := c.Owned(ctx, "gravity-a", want); err != nil || got != want {
		t.Fatal(got, err)
	}
	if _, err := c.Owned(ctx, "gravity-b", want); err != ErrOwnership {
		t.Fatal("wrong deployment accepted")
	}
	if err := c.Absent(ctx, "gravity-a", want); err != ErrOwnership {
		t.Fatal("missing ID lookup overrode inventory")
	}
	if err := c.Absent(ctx, "gravity-b", Resources{"other", "other-group", ""}); err != nil {
		t.Fatal(err)
	}
}

// Ownership checks must never reuse a cached inventory. A stale listing made
// a destroyed server look present for ten minutes, and made a server created
// soon after another one look missing, which rolled back a billed deployment.
func TestOwnershipSeesCurrentInventory(t *testing.T) {
	var state atomic.Int32 // 0: server a, 1: servers a and b, 2: none
	listings := map[string][3]string{
		"/instances": {
			`{"instances":[{"id":"vm","label":"gravity-a","tags":["gravity-a"],"main_ip":"192.0.2.1","firewall_group_id":"g"}]}`,
			`{"instances":[{"id":"vm","label":"gravity-a","tags":["gravity-a"],"main_ip":"192.0.2.1","firewall_group_id":"g"},
 {"id":"vm2","label":"gravity-b","tags":["gravity-b"],"main_ip":"192.0.2.2","firewall_group_id":"g2"}]}`,
			`{"instances":[]}`,
		},
		"/firewalls": {
			`{"firewall_groups":[{"id":"g","description":"gravity-a"}]}`,
			`{"firewall_groups":[{"id":"g","description":"gravity-a"},{"id":"g2","description":"gravity-b"}]}`,
			`{"firewall_groups":[]}`,
		},
	}
	mux := http.NewServeMux()
	for path, bodies := range listings {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, bodies[state.Load()]) })
	}
	mux.HandleFunc("/instances/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	mux.HandleFunc("/firewalls/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c := New("fixture")
	c.base = ts.URL
	ctx := t.Context()
	a := Resources{"vm", "g", "192.0.2.1"}
	if got, err := c.Owned(ctx, "gravity-a", a); err != nil || got != a {
		t.Fatal(got, err)
	}
	state.Store(1)
	b := Resources{"vm2", "g2", "192.0.2.2"}
	if got, err := c.Owned(ctx, "gravity-b", b); err != nil || got != b {
		t.Fatal("new deployment hidden by a stale inventory", got, err)
	}
	state.Store(2)
	if err := c.Absent(ctx, "gravity-a", a); err != nil {
		t.Fatal("destroyed server reported by a stale inventory", err)
	}
}

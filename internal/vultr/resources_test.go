package vultr

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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

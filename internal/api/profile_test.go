package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/server"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/web"
)

func TestProfileAccess(t *testing.T) {
	ctx := t.Context()
	now := int64(100)
	db, err := store.Open(":memory:", func() time.Time { return time.Unix(now, 0) }, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	f := fixture{h: New(server.Service{Store: db, DataDir: root}, origin, http.FileServerFS(web.Assets))}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	download := func(id string, code int) {
		t.Helper()
		w := f.run("GET", servers+"/"+id+"/profile", "", "", "", "")
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code)
		}
		if code == 200 {
			if w.Body.String() != "private-"+id || !strings.Contains(w.Header().Get("Content-Disposition"), "gravity-"+id+".conf") {
				t.Error("wrong profile")
			}
		} else if strings.Contains(w.Body.String(), "private-") {
			t.Fatal("profile leaked")
		}
	}
	download("missing", 404)
	for _, id := range []string{"a", "b"} {
		result := store.Result{ID: id}
		if id == "a" {
			expiry := int64(101)
			result.ExpiresAt = &expiry
		}
		_, err = db.Mutate(ctx, store.Request{Key: id, Fingerprint: id}, result, "nrt", "small")
		check(err)
		dir := filepath.Join(root, "servers", id)
		check(os.MkdirAll(dir, 0700))
		check(os.WriteFile(filepath.Join(dir, "profile.conf"), []byte("private-"+id), 0600))
		download(id, 409)
		j, err := db.Claim(ctx)
		check(err)
		check(db.Finish(ctx, j, store.Update{Status: "ready"}))
		download(id, 200)
	}
	if f.run("GET", "/servers/a/profile.conf", "", "", "", "").Code != 404 {
		t.Fatal("static exposure")
	}
	now = 101
	download("a", 409)
	download("b", 200)
	check(db.Destroy(ctx, "b"))
	download("b", 409)
	j, err := db.Claim(ctx)
	check(err)
	check(db.Finish(ctx, j, store.Update{Status: "error"}))
	download("b", 409)
}

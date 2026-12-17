package infra

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
	"github.com/nekogravitycat/gravity-vpn/internal/wireguard"
)

// TestLiveDeployment creates two billable instances only on explicit opt-in.
// The protected data directory survives the test if cleanup is uncertain.
func TestLiveDeployment(t *testing.T) {
	if os.Getenv("LIVE_DEPLOY") != "two-tokyo-instances" {
		t.Skip("requires explicit billable opt-in")
	}
	key, err := os.ReadFile(os.Getenv("VULTR_API_KEY_FILE"))
	if err != nil {
		t.Fatal("missing API key file")
	}
	root, err := filepath.Abs(os.Getenv("LIVE_DATA_DIR"))
	if err != nil || os.Getenv("LIVE_DATA_DIR") == "" {
		t.Fatal("set LIVE_DATA_DIR")
	}
	r, err := New(root, strings.TrimSpace(string(key)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	plans, err := vultr.New(r.key).Plans(ctx, "nrt")
	if err != nil {
		t.Fatal(err)
	}
	available := false
	for _, p := range plans {
		if p.ID == "vc2-1c-1gb" {
			available = true
		}
	}
	if !available {
		t.Fatal("Tokyo plan unavailable")
	}
	if _, err = r.catalog.Owned(ctx, "gravity-"+rand.Text(), vultr.Resources{}); err != nil {
		t.Fatal(err)
	}
	var guests []wireguard.Guest
	cleanup := func(id string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		return r.Destroy(ctx, id)
	}
	for i := 1; i <= 2; i++ {
		id := strings.ToLower(rand.Text())
		t.Logf("Starting guest %d (%s)", i, id)
		t.Cleanup(func() {
			if _, err := os.Stat(filepath.Join(root, "servers", id)); os.IsNotExist(err) {
				return
			}
			if err := cleanup(id); err != nil {
				t.Error("retain workspace", id, err)
			} else {
				t.Log("Confirmed removal", id)
			}
		})
		deploy, stop := context.WithTimeout(ctx, 7*time.Minute)
		guest, err := r.Provision(deploy, id, "nrt", "vc2-1c-1gb")
		stop()
		if err != nil {
			t.Fatal(err)
		}
		t.Log("Verified SSH, cloud-init, WireGuard and profile", i)
		if _, err := os.Stat(filepath.Join(guest.Dir, "bootstrap.key")); !os.IsNotExist(err) {
			t.Fatal("bootstrap key still present")
		}
		if err = guest.Configure(ctx); err != nil {
			t.Fatal("pinned restart", err)
		}
		guests = append(guests, guest)
	}
	if err = cleanup(guests[0].Server); err != nil {
		t.Fatal(err)
	}
	t.Log("Confirmed first removal")
	if err = guests[1].Configure(ctx); err != nil {
		t.Fatal("second guest unavailable", err)
	}
	t.Log("Verified isolated cleanup and pinned recovery")
}

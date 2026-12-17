package infra

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/server"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
)

func TestStateIsolation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tofu"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tofu", "terraform.tfstate")
	const data = `{"version":4,"resources":[
 {"type":"vultr_instance","module":"module.vpn","mode":"managed","name":"vpn","instances":[{"attributes":{"id":"vm","label":"gravity-a","firewall_group_id":"group"}}]},
 {"type":"vultr_firewall_group","module":"module.vpn","mode":"managed","name":"vpn","instances":[{"attributes":{"id":"group","description":"gravity-a"}}]}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := state(dir, "gravity-b"); !errors.Is(err, uncertain) {
		t.Fatal("wrong workspace accepted")
	}
	if ids, ok, err := state(dir, "gravity-a"); err != nil || !ok || ids.Instance != "vm" || ids.Firewall != "group" {
		t.Fatal(ids, err)
	}
	for _, bad := range []string{"", strings.Replace(data, "vm", "other", 1), strings.Replace(data, "group\"}", "other\"}", 1)} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := state(dir, "gravity-a"); !errors.Is(err, uncertain) {
			t.Fatal("accepted inconsistent state")
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":4,"resources":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if ids, ok, err := state(dir, "gravity-a"); err != nil || ok || ids.Instance != "vm" {
		t.Fatal("lost cleanup identity")
	}
}

func TestSecretTransport(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tofu"), 0700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MANAGER_IPV4", "192.0.2.1")
	t.Setenv("TF_LOG", "TRACE")
	r, err := New(dir, "api-fixture")
	if err != nil {
		t.Fatal(err)
	}
	const fake = `#!/bin/sh
printf '%s' "$*" >args
[ "$TF_VAR_user_data" = bootstrap-fixture ] && [ "$VULTR_API_KEY" = api-fixture ] && [ -z "$TF_LOG" ] && touch_marker=yes
echo "$touch_marker" >marker
echo "$TF_VAR_user_data $VULTR_API_KEY" >&2
echo "Error: plan unavailable in region" >&2
exit 1
`
	bin := t.TempDir()
	if err = os.WriteFile(filepath.Join(bin, "tofu"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	var logs bytes.Buffer
	saved := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(saved)
	out, err := r.run(t.Context(), dir, "bootstrap-fixture", "apply", "-input=false")
	args, e := os.ReadFile(filepath.Join(dir, "tofu", "args"))
	if err == nil || e != nil || strings.Contains(err.Error()+string(out)+string(args)+logs.String(), "fixture") {
		t.Fatal("unsafe secret transport")
	}
	// The provider's own error must still reach the log for diagnosis.
	if !strings.Contains(logs.String(), "plan unavailable in region") || !strings.Contains(logs.String(), "op=apply") {
		t.Fatal("OpenTofu failure not logged", logs.String())
	}
	marker, e := os.ReadFile(filepath.Join(dir, "tofu", "marker"))
	if e != nil || string(marker) != "yes\n" {
		t.Fatal("environment mismatch")
	}
}

type testInventory struct {
	outage  bool
	checked bool
}

func (f *testInventory) Ubuntu(context.Context) (int, error) { return 2760, nil }
func (f *testInventory) Owned(_ context.Context, _ string, want vultr.Resources) (vultr.Resources, error) {
	return want, nil
}
func (f *testInventory) Absent(_ context.Context, _ string, want vultr.Resources) error {
	f.checked = true
	if f.outage || want.Instance != "vm" || want.Firewall != "g" {
		return vultr.ErrUnavailable
	}
	return nil
}

func TestRollbackOnLostBootstrap(t *testing.T) {
	bin := t.TempDir()
	const fake = `#!/bin/sh
case "$1" in
 init) exit 0 ;;
 apply)
 /bin/rm ../bootstrap.key
 echo '{"version":4,"resources":[{"module":"module.vpn","mode":"managed","type":"vultr_instance","name":"vpn","instances":[{"attributes":{"id":"vm","label":"gravity-a","firewall_group_id":"g"}}]}]}' >terraform.tfstate ;;
 output) echo '{"instance":"vm","firewall":"g","ip":"192.0.2.2"}' ;;
 destroy) echo '{"version":4,"resources":[]}' >terraform.tfstate ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "tofu"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	fixture := &testInventory{outage: true}
	r := Runner{root: t.TempDir(), ip: "192.0.2.1", port: 51820, catalog: fixture}
	ctx := t.Context()
	if _, err := r.Provision(ctx, "a", "nrt", "small"); !errors.Is(err, uncertain) || !fixture.checked {
		t.Fatal("did not attempt rollback", err)
	}
	dir := filepath.Join(r.root, "servers", "a")
	if _, err := os.Stat(filepath.Join(dir, "tofu", "terraform.tfstate")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bootstrap.key", "profile.conf"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("unsafe recovery")
		}
	}
	if _, err := r.Provision(ctx, "a", "nrt", "small"); !errors.Is(err, os.ErrExist) {
		t.Fatal("blind recreation")
	}
	fixture.outage = false
	if err := r.Destroy(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("workspace retained after confirmation")
	}
}

type recoveryInventory struct {
	testInventory
	blocked bool
}

func (f *recoveryInventory) Owned(_ context.Context, label string, want vultr.Resources) (vultr.Resources, error) {
	if f.blocked || label != "gravity-a" || want.Instance != "vm" || want.Firewall != "g" {
		return vultr.Resources{}, vultr.ErrOwnership
	}
	return want, nil
}

func TestInterruptedApplyReconcilesBeforeDestroy(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	dir := filepath.Join(root, "servers", "a", "tofu")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const partial = `{"version":4,"resources":[
 {"module":"module.vpn","mode":"managed","type":"vultr_instance","name":"vpn","instances":[{"attributes":{"id":"vm","label":"gravity-a","firewall_group_id":"g"}}]},
 {"module":"module.vpn","mode":"managed","type":"vultr_firewall_group","name":"vpn","instances":[{"attributes":{"id":"g","description":"gravity-a"}}]}]}`
	path := filepath.Join(dir, "terraform.tfstate")
	if err := os.WriteFile(path, []byte(partial), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	const fake = `#!/bin/sh
echo "$1" >>../../../actions
[ "$1" = destroy ] || exit 1
echo '{"version":4,"resources":[]}' >terraform.tfstate
`
	if err := os.WriteFile(filepath.Join(bin, "tofu"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	fixture := &recoveryInventory{blocked: true}
	r := &Runner{root: root, catalog: fixture}
	open := func() *store.Store {
		db, err := store.Open(filepath.Join(root, "manager.db"), time.Now, store.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	if _, err := db.Mutate(ctx, store.Request{Key: "a", Fingerprint: "a"}, store.Result{ID: "a"}, "nrt", "small"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Claim(ctx); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = open()
	w := server.Worker{Store: db, Infra: r}
	if err := w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "actions")); !os.IsNotExist(err) {
		t.Fatal("unverified OpenTofu operation")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != partial {
		t.Fatal("lost state")
	}
	rows, err := db.List(ctx, "a")
	if err != nil || !rows[0].CleanupFailed || !rows[0].CleanupRisk {
		t.Fatal(rows, err)
	}
	db.Close()
	fixture.blocked = false
	db = open()
	defer db.Close()
	w.Store = db
	if err = db.Destroy(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err = w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "actions"))
	if err != nil || string(b) != "destroy\n" || !fixture.checked {
		t.Fatal("recovery did not confirm a single destroy")
	}
}

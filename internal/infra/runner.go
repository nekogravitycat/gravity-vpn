// Package infra owns per-server OpenTofu workspaces and verified cleanup.
package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	assets "github.com/nekogravitycat/gravity-vpn/infra"
	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
	"github.com/nekogravitycat/gravity-vpn/internal/wireguard"
)

type inventory interface {
	Ubuntu(context.Context) (int, error)
	Owned(context.Context, string, vultr.Resources) (vultr.Resources, error)
	Absent(context.Context, string, vultr.Resources) error
}

type Runner struct {
	root, key, ip string
	port          uint16
	catalog       inventory
}

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")
var uncertain = errors.New("cleanup unconfirmed; retain workspace and retry")

func New(root, key string) (*Runner, error) {
	ip, err := netip.ParseAddr(os.Getenv("MANAGER_IPV4"))
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || key == "" || root == "" {
		return nil, errors.New("invalid deployment settings")
	}
	port := uint64(51820)
	if raw := os.Getenv("WIREGUARD_PORT"); raw != "" {
		port, err = strconv.ParseUint(raw, 10, 16)
		if err != nil || port == 0 {
			return nil, errors.New("invalid WireGuard port")
		}
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Runner{absolute, key, ip.String(), uint16(port), vultr.New(key)}, nil
}

// tail keeps only the last bytes written, enough for OpenTofu's final error.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - 4096; extra > 0 {
		t.buf = t.buf[extra:]
	}
	return len(p), nil
}

// redact removes every credential the manager handed to OpenTofu.
func redact(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return strings.TrimSpace(text)
}

func (r *Runner) run(ctx context.Context, dir, secret, op string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "tofu", append([]string{op, "-no-color"}, args...)...)
	cmd.Dir = filepath.Join(dir, "tofu")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1"}
	// The image points this at a read-only provider mirror, so init never downloads.
	if config := os.Getenv("TF_CLI_CONFIG_FILE"); config != "" {
		cmd.Env = append(cmd.Env, "TF_CLI_CONFIG_FILE="+config)
	}
	if op == "apply" || op == "destroy" {
		cmd.Env = append(cmd.Env, "VULTR_API_KEY="+r.key)
	}
	if secret != "" {
		cmd.Env = append(cmd.Env, "TF_VAR_user_data="+secret)
	}
	stderr := &tail{}
	cmd.Stderr = stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 30 * time.Second
	var out []byte
	var err error
	if op == "output" {
		out, err = cmd.Output()
	} else {
		err = cmd.Run()
	}
	if err != nil {
		// The user data carries the bootstrap secret. OpenTofu masks it as a
		// sensitive variable, but redact it, and each of its lines, regardless.
		hidden := []string{r.key, secret}
		for line := range strings.Lines(secret) {
			if line = strings.TrimSpace(line); len(line) >= 20 {
				hidden = append(hidden, line)
			}
		}
		message := redact(string(bytes.ToValidUTF8(stderr.buf, nil)), hidden...)
		slog.Error("OpenTofu failed", "server", filepath.Base(dir), "op", op, "err", err.Error(), "stderr", message)
		return nil, errors.New("OpenTofu " + op + " failed")
	}
	return out, nil
}

type deployment struct {
	Label   string `json:"label"`
	Region  string `json:"region"`
	Plan    string `json:"plan"`
	OS      int    `json:"os_id"`
	Manager string `json:"manager_ip"`
	Port    uint16 `json:"port"`
}

func (r *Runner) apply(ctx context.Context, dir, id string, cfg deployment, check func(string) error) (wireguard.Guest, error) {
	var err error
	workspace := filepath.Join(dir, "tofu")
	if err = os.CopyFS(workspace, assets.Files); err != nil {
		return wireguard.Guest{}, err
	}
	data, _ := json.Marshal(map[string]deployment{"deployment": cfg})
	if err = os.WriteFile(filepath.Join(workspace, "deployment.auto.tfvars.json"), data, 0600); err != nil {
		return wireguard.Guest{}, err
	}
	if _, err = r.run(ctx, dir, "", "init", "-input=false", "-lockfile=readonly"); err != nil {
		return wireguard.Guest{}, err
	}
	cloud, err := wireguard.Bootstrap(dir)
	if err != nil {
		return wireguard.Guest{}, err
	}
	if err = check("Creating Vultr resources"); err != nil {
		return wireguard.Guest{}, err
	}
	if _, err = r.run(ctx, dir, cloud, "apply", "-auto-approve", "-input=false", "-parallelism=1"); err != nil {
		return wireguard.Guest{}, err
	}
	if err = check("Checking resource ownership"); err != nil {
		return wireguard.Guest{}, err
	}
	out, err := r.run(ctx, dir, "", "output", "-json", "guest")
	if err != nil {
		return wireguard.Guest{}, err
	}
	var want vultr.Resources
	if json.Unmarshal(out, &want) != nil || want.Instance == "" || want.Firewall == "" {
		slog.Error("Unexpected OpenTofu output", "server", id)
		return wireguard.Guest{}, uncertain
	}
	ip, err := netip.ParseAddr(want.IP)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		slog.Error("Unusable instance address", "server", id, "ip", want.IP)
		return wireguard.Guest{}, uncertain
	}
	actual, err := r.catalog.Owned(ctx, cfg.Label, want)
	if err != nil || actual != want {
		slog.Error("Ownership check failed after apply", "server", id, "err", fmt.Sprint(err),
			"want", fmt.Sprintf("%+v", want), "found", fmt.Sprintf("%+v", actual))
		return wireguard.Guest{}, uncertain
	}
	data, _ = json.Marshal(want)
	if err = os.WriteFile(filepath.Join(dir, "resources.json"), data, 0600); err != nil {
		return wireguard.Guest{}, err
	}
	return wireguard.Guest{Server: id, Instance: want.Instance, IP: want.IP, Port: r.port, Dir: dir}, nil
}

// Provision is the standalone integration entry point. The worker uses
// Deploy instead so it can durably queue rollback before attempting it.
func (r *Runner) Provision(ctx context.Context, id, region, plan string) (wireguard.Guest, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	guest, err := r.deploy(ctx, id, region, plan, func(string) error { return nil })
	if err != nil && guest.Dir != "" {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer stop()
		if e := r.Destroy(cleanup, id); e != nil {
			return wireguard.Guest{}, errors.Join(err, uncertain)
		}
	}
	return guest, err
}

func (r *Runner) Deploy(ctx context.Context, id, region, plan string, check func(string) error) (string, error) {
	guest, err := r.deploy(ctx, id, region, plan, check)
	return guest.IP, err
}

func (r *Runner) deploy(ctx context.Context, id, region, plan string, check func(string) error) (wireguard.Guest, error) {
	if !validID.MatchString(id) {
		return wireguard.Guest{}, vultr.ErrOwnership
	}
	osID, err := r.catalog.Ubuntu(ctx)
	if err != nil {
		return wireguard.Guest{}, err
	}
	cfg := deployment{"gravity-" + id, region, plan, osID, r.ip, r.port}
	root := filepath.Join(r.root, "servers")
	if err = os.MkdirAll(root, 0700); err != nil {
		return wireguard.Guest{}, err
	}
	dir := filepath.Join(root, id)
	if err = os.Mkdir(dir, 0700); err != nil {
		return wireguard.Guest{}, err
	}
	if err = check("Initializing OpenTofu"); err != nil {
		return wireguard.Guest{Dir: dir}, err
	}
	guest, err := r.apply(ctx, dir, id, cfg, check)
	if err != nil {
		return wireguard.Guest{Dir: dir}, err
	}
	if err = check("Verifying SSH and cloud-init"); err != nil {
		return guest, err
	}
	// Only SSH can be canceled immediately. Let OpenTofu finish writing state.
	sshCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sshCtx.Done():
				return
			case <-ticker.C:
				if check("") != nil {
					stop()
					return
				}
			}
		}
	}()
	err = guest.ConfigureChecked(sshCtx, check)
	stop()
	<-done
	return guest, err
}

func (r *Runner) Destroy(ctx context.Context, id string) error {
	if !validID.MatchString(id) {
		return uncertain
	}
	dir := filepath.Join(r.root, "servers", id)
	label := "gravity-" + id
	// Name the failing step: every one of them surfaces as the same public error.
	failed := func(step string, err error) error {
		slog.Error("Cleanup step failed", "server", id, "step", step, "err", err.Error())
		return uncertain
	}
	want, managed, err := state(dir, label)
	if err != nil {
		return failed("read state", err)
	}
	if _, err = r.catalog.Owned(ctx, label, want); err != nil {
		return failed("check ownership", err)
	}
	if managed {
		if _, err = r.run(ctx, dir, "", "destroy", "-input=false", "-auto-approve", "-parallelism=1"); err != nil {
			return failed("destroy", err)
		}
	}
	if err = r.catalog.Absent(ctx, label, want); err != nil {
		return failed("confirm absence", err)
	}
	if err = os.RemoveAll(dir); err != nil {
		return failed("remove workspace", err)
	}
	return nil
}

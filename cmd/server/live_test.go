package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/infra"
	"github.com/nekogravitycat/gravity-vpn/internal/store"
)

// Run the real manager in a separate process so a restart drops all memory.
func TestManagerProcess(t *testing.T) {
	if os.Getenv("GRAVITY_TEST_PROCESS") != "1" {
		t.Skip("child process only")
	}
	main()
}

// TestLiveLifecycle creates one paid instance. Never use a temporary directory
// that the test framework would delete on failure.
func TestLiveLifecycle(t *testing.T) {
	if os.Getenv("LIVE_LIFECYCLE") != "one-tokyo-instance" {
		t.Skip("requires billable opt-in")
	}
	key, err := credentials()
	if err != nil {
		t.Fatal(err)
	}
	parent := os.Getenv("LIVE_DATA_DIR")
	if !filepath.IsAbs(parent) {
		t.Fatal("provide an absolute LIVE_DATA_DIR")
	}
	dir, err := os.MkdirTemp(parent, "lifecycle-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("Isolated workspace", dir)
	runner, err := infra.New(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	origin := "http://" + addr
	t.Setenv("LISTEN_ADDR", addr)
	t.Setenv("PUBLIC_ORIGIN", origin)
	t.Setenv("DATA_DIR", dir)
	t.Setenv("GRAVITY_TEST_PROCESS", "1")
	client := &http.Client{Timeout: 40 * time.Second}
	var child *exec.Cmd
	stop := func() {
		if child == nil {
			return
		}
		child.Process.Signal(os.Interrupt)
		if err := child.Wait(); err != nil {
			t.Error("manager exited unexpectedly", err)
		}
		child = nil
	}
	start := func() {
		child = exec.Command(os.Args[0], "-test.run=^TestManagerProcess$")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		for range 100 {
			res, e := client.Get(origin + "/api/servers")
			if e == nil {
				res.Body.Close()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("HTTP startup timed out")
	}
	defer func() {
		stop()
		entries, e := os.ReadDir(filepath.Join(dir, "servers"))
		if e != nil && !os.IsNotExist(e) {
			t.Error(e)
		}
		for _, entry := range entries {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			err := runner.Destroy(cleanup, entry.Name())
			cancel()
			if err != nil {
				t.Error("cleanup unconfirmed; inspect retained workspace", err)
			} else {
				t.Error("fallback cleanup was required and succeeded")
			}
		}
	}()
	request := func(method, path, key, body string, status int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, origin+"/api/servers"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, status)
		}
		return data
	}
	start()
	var created store.Result
	input := fmt.Sprintf(`{"region":"nrt","plan":"vc2-1c-1gb","expires_at":%d}`, time.Now().Unix()+1200)
	if json.Unmarshal(request("POST", "", "create", input, 202), &created) != nil || created.ID == "" {
		t.Fatal("invalid create response")
	}
	path := "/" + created.ID
	wait := func(target string, limit time.Duration) {
		until := time.Now().Add(limit)
		last := ""
		for time.Now().Before(until) {
			var detail struct {
				Server store.Server `json:"server"`
			}
			if json.Unmarshal(request("GET", path, "", "", 200), &detail) != nil {
				t.Fatal("invalid detail")
			}
			s := detail.Server
			if s.Progress != last {
				t.Log(s.Status, s.Progress)
				last = s.Progress
			}
			if s.Status == target {
				if s.CleanupRisk || s.Error != "" {
					t.Fatal("unexpected cleanup risk or error")
				}
				return
			}
			if target == "ready" && (s.Status == "destroyed" || s.CleanupRisk) {
				t.Fatal("deployment failed")
			}
			time.Sleep(time.Second)
		}
		t.Fatal("timed out waiting for", target)
	}
	wait("ready", 16*time.Minute)
	profile := request("GET", path+"/profile", "", "", 200)
	if !bytes.Contains(profile, []byte("PrivateKey = ")) || !bytes.Contains(profile, []byte("AllowedIPs = 0.0.0.0/0, ::/0")) {
		t.Fatal("invalid profile")
	}
	clear(profile)
	end := time.Now().Unix() + 6
	request("PATCH", path+"/ttl", "shorten", fmt.Sprintf(`{"expires_at":%d}`, end), 200)
	stop()
	t.Log("Stopped before expiry")
	time.Sleep(time.Until(time.Unix(end+1, 0)))
	start()
	request("GET", path+"/profile", "", "", 409)
	request("PATCH", path+"/ttl", "late", `{"expires_at":null}`, 409)
	t.Log("Rejected late download and edit after restart")
	wait("destroyed", 8*time.Minute)
	if _, err := os.Stat(filepath.Join(dir, "servers", created.ID)); !os.IsNotExist(err) {
		t.Fatal("workspace retained")
	}
}

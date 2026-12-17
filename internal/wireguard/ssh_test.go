package wireguard

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
func proof(secret []byte, k ssh.PublicKey) string {
	h := hmac.New(sha256.New, secret)
	h.Write(append([]byte("gravity-v1:"), k.Marshal()...))
	return fmt.Sprintf("SSH-2.0-OpenSSH gravity1-%x", h.Sum(nil))
}
func file(t *testing.T, g Guest, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(g.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func guest(t *testing.T) Guest {
	t.Helper()
	g := Guest{Server: "server", Instance: "instance", IP: "192.0.2.1", Dir: t.TempDir(), Port: 51820}
	cloud, err := Bootstrap(g.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cloud, "PRIVATE KEY") || strings.Contains(cloud, encoding.EncodeToString(file(t, g, "login.key"))) || strings.Contains(cloud, "[Interface]") {
		t.Fatal("sensitive cloud config")
	}
	return g
}
func TestProof(t *testing.T) {
	a, b := guest(t), guest(t)
	secret := file(t, a, "bootstrap.key")
	key := signer(t).PublicKey()
	banner := proof(secret, key)
	if err := verify(banner, key, secret); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(verify("SSH-2.0-OpenSSH", key, secret), errPending) {
		t.Fatal("missing tag")
	}
	for _, bad := range []string{banner + "x", strings.ToUpper(banner), "SSH-2.0-x gravity1-" + strings.Repeat("0", 64), banner + " " + banner} {
		if verify(bad, key, secret) == nil {
			t.Fatal("invalid proof accepted")
		}
	}
	if verify(banner, signer(t).PublicKey(), secret) == nil || verify(banner, key, file(t, b, "bootstrap.key")) == nil {
		t.Fatal("proof replay")
	}
	if err := os.Remove(filepath.Join(a.Dir, "bootstrap.key")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.Configure(t.Context()), errTrust) {
		t.Fatal("re-enrollment")
	}
}

func TestSSHRecovery(t *testing.T) {
	for _, mode := range []string{"fresh", "pinned-before-removal", "pinned-after-removal", "substitute", "reconnect-failure", "stale-banner", "missing", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			g := guest(t)
			original, other := signer(t), signer(t)
			secret := file(t, g, "bootstrap.key")
			if strings.HasPrefix(mode, "pinned") || mode == "substitute" {
				b, _ := json.Marshal(pin{g.Server, g.Instance, original.PublicKey().Marshal()})
				if err := save(g.Dir, "host.json", b); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(g.Dir, "bootstrap.key")); err != nil {
					t.Fatal(err)
				}
				wrong := g
				wrong.Instance = "replacement"
				if _, _, err := wrong.trust(); err == nil {
					t.Fatal("pin not bound")
				}
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			g.sshAddress = ln.Addr().String()
			var configured atomic.Int32
			go func() {
				for n := 0; ; n++ {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					key := original
					if mode == "substitute" || (n > 0 && mode == "reconnect-failure") {
						key = other
					}
					banner := "SSH-2.0-OpenSSH"
					if (n == 0 && mode != "pinned-after-removal" && mode != "missing") || mode == "stale-banner" {
						banner = proof(secret, key.PublicKey())
					}
					if mode == "malformed" {
						banner += "x"
					}
					cfg := &ssh.ServerConfig{ServerVersion: banner, PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
					cfg.AddHostKey(key)
					go func() {
						defer conn.Close()
						server, chans, reqs, e := ssh.NewServerConn(conn, cfg)
						if e != nil {
							return
						}
						defer server.Close()
						go ssh.DiscardRequests(reqs)
						for ch := range chans {
							c, requests, e := ch.Accept()
							if e != nil {
								return
							}
							req := <-requests
							if req == nil {
								return
							}
							var cmd struct{ Command string }
							ssh.Unmarshal(req.Payload, &cmd)
							req.Reply(true, nil)
							if strings.HasPrefix(cmd.Command, "sh -s") {
								configured.Add(1)
								io.Copy(io.Discard, c)
								fmt.Fprintln(c, encoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
							}
							c.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							c.Close()
						}
					}()
				}
			}()
			limit := 5 * time.Second
			if mode == "missing" {
				limit = 150 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			err = g.Configure(ctx)
			success := mode == "fresh" || strings.HasPrefix(mode, "pinned")
			if success {
				if err != nil || configured.Load() != 1 {
					t.Fatal(err, configured.Load())
				}
				if _, err = os.Stat(filepath.Join(g.Dir, "bootstrap.key")); !os.IsNotExist(err) {
					t.Fatal("secret retained")
				}
				if _, _, err = g.trust(); err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil || configured.Load() != 0 {
					t.Fatal("configured untrusted guest")
				}
				if _, err = os.Stat(filepath.Join(g.Dir, "profile.conf")); !os.IsNotExist(err) {
					t.Fatal("profile exposed")
				}
			}
		})
	}
}

func TestProfile(t *testing.T) {
	a, b := guest(t), guest(t)
	private, peer, err := clientKeys(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	second, server, err := clientKeys(b.Dir)
	if err != nil || private == second || peer == server {
		t.Fatal("client key collision")
	}
	if err = a.profile(private, server); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(a.Dir, "profile.conf"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("profile permissions")
	}
	data := string(file(t, a, "profile.conf"))
	for _, item := range []string{private, server, "192.0.2.1:51820", "DNS = 1.1.1.1", "0.0.0.0/0, ::/0"} {
		if !strings.Contains(data, item) {
			t.Fatal("invalid profile")
		}
	}
}

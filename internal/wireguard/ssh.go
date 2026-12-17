package wireguard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/nekogravitycat/gravity-vpn/scripts"
	"golang.org/x/crypto/ssh"
)

type Guest struct {
	Server, Instance, IP, Dir string
	Port                      uint16
	sshAddress                string
}

var (
	errTrust   = errors.New("SSH host verification failed")
	errPending = errors.New("SSH not ready")
	tagPattern = regexp.MustCompile(` gravity1-([0-9a-f]{64})$`)
)

func save(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Link(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Bootstrap is called only inside a newly created deployment directory.
func Bootstrap(dir string) (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	if err = save(dir, "login.key", der); err != nil {
		return "", err
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	defer clear(secret)
	if err = save(dir, "bootstrap.key", secret); err != nil {
		return "", err
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	var data bytes.Buffer
	tmpl, err := template.New("bootstrap").Parse(scripts.CloudInit)
	if err != nil {
		return "", err
	}
	err = tmpl.Execute(&data, map[string]string{"Secret": base64.StdEncoding.EncodeToString(secret), "Public": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))})
	return data.String(), err
}

type pin struct {
	Server, Instance string
	Blob             []byte
}

func (g Guest) trust() (ssh.PublicKey, []byte, error) {
	data, err := os.ReadFile(filepath.Join(g.Dir, "host.json"))
	if errors.Is(err, os.ErrNotExist) {
		secret, e := os.ReadFile(filepath.Join(g.Dir, "bootstrap.key"))
		if e != nil || len(secret) != 32 {
			return nil, nil, errTrust
		}
		return nil, secret, nil
	}
	var p pin
	if err != nil || json.Unmarshal(data, &p) != nil || p.Server != g.Server || p.Instance != g.Instance {
		return nil, nil, errTrust
	}
	key, err := ssh.ParsePublicKey(p.Blob)
	if err != nil || key.Type() != ssh.KeyAlgoED25519 {
		return nil, nil, errTrust
	}
	return key, nil, nil
}
func verify(version string, key ssh.PublicKey, secret []byte) error {
	if len(secret) != 32 || key.Type() != ssh.KeyAlgoED25519 {
		return errTrust
	}
	if !strings.Contains(version, "gravity1") {
		return errPending
	}
	match := tagPattern.FindStringSubmatch(version)
	if match == nil || strings.Count(version, "gravity1") != 1 {
		return errTrust
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("gravity-v1:"))
	mac.Write(key.Marshal())
	if !hmac.Equal([]byte(match[1]), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return errTrust
	}
	return nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// Peek at the identification line without consuming it from the SSH exchange.
func version(r *bufio.Reader) (string, error) {
	for n := 1; n <= 255; n++ {
		b, err := r.Peek(n)
		if err != nil {
			return "", errPending
		}
		if b[n-1] == '\n' {
			if !bytes.HasPrefix(b, []byte("SSH-2.0-")) {
				return "", errTrust
			}
			return strings.TrimSuffix(string(b[:n-1]), "\r"), nil
		}
	}
	return "", errTrust
}

type session struct {
	*ssh.Client
	stop   func() bool
	key    ssh.PublicKey
	marked bool
}

func (s *session) close() { s.stop(); s.Close() }
func (g Guest) connect(ctx context.Context, signer ssh.Signer, fixed ssh.PublicKey, secret []byte) (*session, error) {
	addr := g.sshAddress
	if addr == "" {
		addr = net.JoinHostPort(g.IP, "22")
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, errPending
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	ok := false
	defer func() {
		if !ok {
			stop()
			conn.Close()
		}
	}()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	r := bufio.NewReader(conn)
	banner, err := version(r)
	if err != nil {
		return nil, err
	}
	if fixed == nil && !strings.Contains(banner, "gravity1") {
		return nil, errPending
	}
	config := &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}}
	config.HostKeyCallback = func(host string, remote net.Addr, candidate ssh.PublicKey) error {
		if fixed == nil {
			if err := verify(banner, candidate, secret); err != nil {
				return err
			}
			fixed = candidate
		}
		return ssh.FixedHostKey(fixed)(host, remote, candidate)
	}
	cc, channels, requests, err := ssh.NewClientConn(bufferedConn{conn, r}, addr, config)
	if err != nil {
		return nil, errTrust
	}
	ok = true
	conn.SetDeadline(time.Time{})
	return &session{ssh.NewClient(cc, channels, requests), stop, fixed, strings.Contains(banner, "gravity1")}, nil
}
func (s *session) run(command, stdin string) (string, error) {
	shell, err := s.NewSession()
	if err != nil {
		return "", errTrust
	}
	defer shell.Close()
	shell.Stdin = strings.NewReader(stdin)
	out, err := shell.Output(command)
	if err != nil {
		return "", errors.New("guest command failed")
	}
	return strings.TrimSpace(string(out)), nil
}

func (g Guest) login(ctx context.Context) (*session, error) {
	fixed, secret, err := g.trust()
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	der, err := os.ReadFile(filepath.Join(g.Dir, "login.key"))
	if err != nil {
		return nil, errTrust
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errTrust
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, errTrust
	}
	var first *session
	for {
		first, err = g.connect(ctx, signer, fixed, secret)
		if !errors.Is(err, errPending) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	if err != nil {
		return nil, err
	}
	defer first.close()
	if fixed == nil {
		data, _ := json.Marshal(pin{g.Server, g.Instance, first.key.Marshal()})
		if err = save(g.Dir, "host.json", data); err != nil {
			return nil, errTrust
		}
	}
	clear(secret)
	if err = os.Remove(filepath.Join(g.Dir, "bootstrap.key")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errTrust
	}
	if _, err = first.run("rm -f /etc/ssh/sshd_config.d/00-gravity.conf && /usr/sbin/sshd -t && systemctl reload ssh && cloud-init status --wait >/dev/null", ""); err != nil {
		return nil, errors.New("SSH reload or cloud-init failed")
	}
	fixed, _, err = g.trust()
	if err != nil || fixed == nil {
		return nil, errTrust
	}
	second, err := g.connect(ctx, signer, fixed, nil)
	if err != nil {
		return nil, errTrust
	}
	if second.marked {
		second.close()
		return nil, errTrust
	}
	return second, nil
}

func (g Guest) Configure(ctx context.Context) error {
	return g.ConfigureChecked(ctx, func(string) error { return nil })
}

func (g Guest) ConfigureChecked(ctx context.Context, check func(string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	client, err := g.login(ctx)
	if err != nil {
		return err
	}
	defer client.close()
	if err = check("Configuring WireGuard"); err != nil {
		return err
	}
	private, peer, err := clientKeys(g.Dir)
	if err != nil {
		return err
	}
	server, err := client.run(fmt.Sprintf("sh -s -- '%s' %d", peer, g.Port), scripts.Configure)
	if err != nil {
		return errors.New("WireGuard checks failed")
	}
	if err = check("Saving profile"); err != nil {
		return err
	}
	return g.profile(private, server)
}

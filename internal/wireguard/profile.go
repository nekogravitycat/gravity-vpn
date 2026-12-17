package wireguard

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
)

var encoding = base64.StdEncoding

func clientKeys(dir string) (string, string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "client.key"))
	if errors.Is(err, os.ErrNotExist) {
		raw = make([]byte, 32)
		rand.Read(raw)
		raw[0] &= 248
		raw[31] = (raw[31] & 127) | 64
		err = save(dir, "client.key", raw)
	}
	if err != nil {
		return "", "", err
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", "", err
	}
	return encoding.EncodeToString(raw), encoding.EncodeToString(key.PublicKey().Bytes()), nil
}

func (g Guest) profile(private, server string) error {
	ip, err := netip.ParseAddr(g.IP)
	key, e := encoding.DecodeString(server)
	if err != nil || !ip.Is4() || g.Port == 0 || e != nil || len(key) != 32 || encoding.EncodeToString(key) != server || bytes.Equal(key, make([]byte, 32)) {
		return errors.New("invalid profile inputs")
	}
	data := []byte(fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = 10.66.0.2/32, fd66::2/128
DNS = 1.1.1.1

[Peer]
PublicKey = %s
Endpoint = %s:%d
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 25
`, private, server, g.IP, g.Port))
	err = save(g.Dir, "profile.conf", data)
	if errors.Is(err, os.ErrExist) {
		old, e := os.ReadFile(filepath.Join(g.Dir, "profile.conf"))
		if e == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	return err
}

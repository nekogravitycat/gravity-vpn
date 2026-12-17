#!/bin/sh
set -eu
umask 077
peer=$1
port=$2
wan=$(ip -4 route get 1.1.1.1 | awk 'NR==1 {for(i=1;i<NF;i++) if($i=="dev") print $(i+1)}')
case "$wan" in ''|*[!a-zA-Z0-9_.-]*) exit 1 ;; esac
install -d -m 700 /etc/wireguard
cd /etc/wireguard
if ! test -s server.key; then
    wg genkey >server.key.tmp
    mv server.key.tmp server.key
fi
cat >wg0.conf.tmp <<CONFIG
[Interface]
PrivateKey = $(cat server.key)
Address = 10.66.0.1/24
ListenPort = $port
[Peer]
PublicKey = $peer
AllowedIPs = 10.66.0.2/32
CONFIG
mv wg0.conf.tmp wg0.conf

# Manage only this deployment's table. Replacing its rules is atomic.
cat >gravity.nft <<RULES
table inet gravity
flush table inet gravity
table inet gravity {
    chain input {
        type filter hook input priority filter; policy accept;
        iifname "wg0" drop
        ct state established,related accept
        iifname "$wan" tcp dport 22 accept
        iifname "$wan" udp dport $port accept
        iifname "$wan" udp sport 67 udp dport 68 accept
        iifname "$wan" drop
    }
    chain forward {
        type filter hook forward priority filter; policy drop;
        iifname "wg0" ip daddr { 169.254.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } drop
        iifname "wg0" oifname "$wan" ip saddr 10.66.0.2 accept
        iifname "$wan" oifname "wg0" ip daddr 10.66.0.2 ct state established,related accept
    }
    chain postrouting {
        type nat hook postrouting priority srcnat; policy accept;
        oifname "$wan" ip saddr 10.66.0.2 masquerade
    }
}
RULES
nft -c -f gravity.nft

# Vultr's Ubuntu image enables ufw. Its iptables-nft chains drop WireGuard and
# forwarded traffic whatever this table accepts, because every base chain on a
# hook must accept a packet. The gravity table is the only host firewall. The
# Vultr firewall group still restricts SSH to the manager.
if command -v ufw >/dev/null 2>&1; then
    ufw --force disable >/dev/null
fi
systemctl disable --now ufw.service >/dev/null 2>&1 || true

mkdir -p /etc/systemd/system/wg-quick@wg0.service.d
cat >/etc/systemd/system/wg-quick@wg0.service.d/firewall.conf <<'UNIT'
[Service]
ExecStartPre=/usr/sbin/nft -f /etc/wireguard/gravity.nft
UNIT
echo 'net.ipv4.ip_forward=1' >/etc/sysctl.d/99-gravity.conf
sysctl -q -p /etc/sysctl.d/99-gravity.conf
systemctl daemon-reload
systemctl enable wg-quick@wg0 >/dev/null
systemctl restart wg-quick@wg0
systemctl is-active --quiet wg-quick@wg0
test "$(sysctl -n net.ipv4.ip_forward)" = 1
test "$(wg show wg0 peers)" = "$peer"
test "$(wg show wg0 listen-port)" = "$port"
ip -4 route get 10.66.0.2 | grep -q 'dev wg0'
ip -4 route get 1.1.1.1 from 10.66.0.2 iif wg0 | grep -Fq "dev $wan"
nft -n list chain inet gravity input | grep -q "udp dport $port accept"
nft list chain inet gravity forward | grep -q 'ip saddr 10.66.0.2 accept'
nft list chain inet gravity postrouting | grep -q 'masquerade'
# No other table may drop or reject traffic, by policy or by rule.
nft list ruleset | awk '
    /^table / { other = ($2 " " $3 != "inet gravity") }
    other && /(policy (drop|reject)|[[:space:]](drop|reject)([[:space:]]|$))/ { found = 1 }
    END { exit found }'
wg show wg0 public-key

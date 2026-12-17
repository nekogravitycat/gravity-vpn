#!/bin/sh
# Imports a downloaded profile into a disposable WireGuard client container and
# checks handshake, exit IP, DNS and IPv6 handling. The client container gets
# NET_ADMIN. The manager container never does.
#
# Usage: tests/release/client-check.sh <profile.conf> <expected-server-ipv4>
set -eu
profile=$1
expected=$2
[ -r "$profile" ] || { echo "cannot read $profile" >&2; exit 2; }

exec docker run --rm -i \
  --cap-add NET_ADMIN \
  --sysctl net.ipv4.conf.all.src_valid_mark=1 \
  --sysctl net.ipv6.conf.all.disable_ipv6=0 \
  -e EXPECTED="$expected" \
  -v "$(cd "$(dirname "$profile")" && pwd)/$(basename "$profile")":/profile.conf:ro \
  alpine:3 sh -eu <<'CLIENT'
apk add -q --no-progress wireguard-tools-wg-quick iproute2 iptables curl bind-tools >/dev/null
trace() { curl -s -m 10 "$@" https://1.1.1.1/cdn-cgi/trace | sed -n 's/^ip=//p'; }
before=$(trace -4)
echo "direct egress: $before"
[ "$before" != "$EXPECTED" ] || { echo "FAIL egress already equals server"; exit 1; }

# wg-quick needs resolvconf for DNS=. Apply the profile DNS by hand, as a
# client without resolvconf would. Docker Desktop reports an MTU of 65535 on
# eth0, so pin the usual client default of 1420 instead of deriving it.
umask 077
mkdir -p /etc/wireguard
sed -e '/^DNS *=/d' -e 's/^\[Interface\]$/[Interface]\nMTU = 1420/' /profile.conf > /etc/wireguard/wg0.conf
dns=$(sed -n 's/^DNS *= *//p' /profile.conf)
if ! wg-quick up wg0 > /tmp/wg-quick.log 2>&1; then
  grep -v PrivateKey /tmp/wg-quick.log >&2
  echo "FAIL wg-quick up"
  exit 1
fi
printf 'nameserver %s\n' "$dns" > /etc/resolv.conf

# Checks below report each result instead of stopping at the first failure.
set +e
fail=0
check() { if [ "$2" = 0 ]; then echo "PASS $1"; else echo "FAIL $1"; fail=1; fi; }

after=$(trace -4 || true)
echo "tunnel egress: $after"
[ "$after" = "$EXPECTED" ]; check "IPv4 exit is the server public IP" $?

hs=$(wg show wg0 latest-handshakes | awk '{print $2}')
[ "${hs:-0}" -gt 0 ]; check "handshake completed" $?

ip route get 1.1.1.1 | grep -q 'dev wg0'
check "DNS server $dns routed through wg0" $?
resolver=$(dig +short +time=5 +tries=2 whoami.cloudflare CH TXT @"$dns" | tr -d '"')
echo "resolver sees: $resolver"
[ "$resolver" = "$EXPECTED" ]; check "DNS queries leave from the server" $?
answer=$(dig +short +time=5 +tries=2 example.com A)
[ -n "$answer" ]; check "name resolution works through the tunnel" $?

ip -6 route get 2606:4700:4700::1111 2>/dev/null | grep -q 'dev wg0'
check "IPv6 default route enters the tunnel" $?
rx0=$(wg show wg0 transfer | awk '{print $3}')
if curl -6 -s -m 8 -o /dev/null https://[2606:4700:4700::1111]/; then v6=1; else v6=0; fi
rx1=$(wg show wg0 transfer | awk '{print $3}')
check "IPv6 is blocked, not leaked" $v6
echo "wg transfer after IPv6 probe: tx bytes $rx0 -> $rx1"

wg-quick down wg0 >/dev/null 2>&1
exit $fail
CLIENT

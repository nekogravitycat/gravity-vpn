# Release verification

This record covers the integrated MVP checklist (#15), run on 2026-12-17 against a controlled Vultr account. Server IDs are shortened to eight characters. Server and administrator IP addresses are redacted. Each recorded exit IP was compared with the public IP the dashboard showed for that server.

## Environment

| Component | Version |
| --- | --- |
| Manager | commit `71d5d49` plus the fixes listed under Findings |
| Go | 1.27.5 |
| OpenTofu | 1.13.11, Vultr provider 2.34.1 |
| Guest image | Ubuntu 26.04 LTS x64, plan vc2-1c-1gb |
| Container runtime | Docker 29.10.1, Compose 5.8.1 (Docker Desktop, macOS arm64) |
| Access | Cloudflare Tunnel to `127.0.0.1:8080` and a self-hosted Access application for the whole hostname |
| VPN client | Alpine 3.25.1 container, wireguard-tools 1.0.20260223, kernel WireGuard |

The manager ran as the Compose stack from `compose.yaml` with `PUBLIC_ORIGIN` set to the Access hostname, and the Vultr key mounted as a Compose secret.

## Client check

[`tests/release/client-check.sh`](../tests/release/client-check.sh) imports a downloaded profile into a disposable container that has `NET_ADMIN`. The manager container never gets that capability. The script brings the tunnel up with `wg-quick` and checks the following:

- Handshake: `wg show` reports a latest handshake.
- Exit IP: `https://1.1.1.1/cdn-cgi/trace` reports the server's public IP and no longer the administrator's egress.
- DNS: the profile's resolver (1.1.1.1) is routed through `wg0`. `whoami.cloudflare` reports the server's IP as the query source, and ordinary names resolve.
- IPv6: the `::/0` route enters `wg0`. An IPv6 request to 2606:4700:4700::1111 fails, and the tunnel's transmit counter grows during the attempt, so the packet went into the tunnel and was dropped by the server rather than leaving outside it.

The client container has no IPv6 uplink of its own. The IPv6 check therefore proves routing into the tunnel and the server-side drop, not behavior on a dual-stack network. Docker Desktop reports an MTU of 65535 on the container uplink, so the script pins the common client default MTU of 1420 and omits `DNS=` in favor of writing `resolv.conf`, because the image has no `resolvconf`.

## Results

| Step | Server | Expected | Result |
| --- | --- | --- | --- |
| Create through the Access-protected UI | AGJIAOQK (nrt, 1h), QLJIDCBM (sgp, permanent with billing confirmation), R2BXGSYH (nrt, 1h) | Queued with 202, Ready, profile available | Pass. All three were created through the browser with an Access session |
| External client, each server | AGJIAOQK, QLJIDCBM, R2BXGSYH | Handshake, exit IP equals the server's IP, DNS through the server, IPv6 blocked | Pass, 7 of 7 checks each. The Tokyo and Singapore servers showed different exit IPs |
| TTL edits | R2BXGSYH | Extend, shorten, switch to permanent and back. Replay with the same key returns the original result. Same key with a changed body returns 409. A past deadline returns 400 | Pass |
| Manual deletion through the UI | R2BXGSYH | Confirmation dialog, Destroying with billing warning, then Destroyed. Other servers untouched | Pass |
| Expiry in the queue | GTDHHCYA (30 s TTL behind another job) | No resources created, cleanup confirmed, late download and edit return 409 | Pass. The server never left Queued |
| Expiry during deployment | ODCECWIE (90 s TTL) | Deployment stops at the next checkpoint, resources removed, no profile | Pass, labeled "Deployment failed" (see Findings) |
| Failed deployment rollback | KRF7ZIW4, manager started with a wrong `MANAGER_IPV4` | SSH verification times out, rollback removes the instance and firewall | Pass. SSH failed after 10 minutes and cleanup was confirmed 20 s later |
| Downtime across expiry | AGJIAOQK, deadline moved to 150 s, manager stopped | Both VPNs keep working while the manager is down. After restart, download and edit return 409 at once and cleanup catches up | Pass. Cleanup was confirmed about 15 s after restart |
| Permanent survives expiry scans | QLJIDCBM | Stays Ready across all scans and restarts until destroyed by hand | Pass |
| Failed destroy and manual retry | YCYN4MVI, manager recreated with an invalid key | Cleanup failed, `cleanup_risk`, billing warning, next retry time and a Retry cleanup button. After the real key is restored, Retry cleanup removes the server | Pass |
| Orphan check | Whole account | No instance or firewall group left | Pass. Vultr listed 0 instances and 0 firewall groups. No per-server workspace remained |

Nine billable instances were created in total, including three from the first attempt described under Findings. All were removed the same day.

## Access and isolation

Requests to `https://<access-hostname>` without an Access session all returned a 302 redirect to the team login page and never reached the origin. This covered `/`, `/api/servers`, a profile path, a POST with a matching `Origin`, a forged `Cf-Access-Jwt-Assertion` header and a forged `CF_Authorization` cookie. With an Access session, the same browser listed, created, edited and destroyed servers. Mutations sent to the loopback port with any other `Origin` returned 403.

The published port was bound to 127.0.0.1 only and was unreachable from the host's LAN address. The independent JWT check by Protect with Access on `cloudflared` is a tunnel setting and could not be exercised separately, because every public path already passes the Access edge. Confirm that setting in the dashboard as described in [deployment.md](deployment.md#4-cloudflare-tunnel).

The manager container ran as uid 10001 with `CapPrm`, `CapEff` and `CapBnd` all zero, `no-new-privileges`, no devices, no Docker socket and its own bridge network. It had no WireGuard interface. Both VPNs passed every client check while the manager container was stopped, which shows that client traffic does not pass through the manager.

## Findings

1. **ufw blocked all VPN traffic.** The first three servers completed setup, but no client could complete a handshake. The Vultr Ubuntu image enables ufw with only 22/tcp allowed. Its iptables-nft chains dropped UDP 51820 and forwarded traffic, whatever the `inet gravity` table accepted. Earlier live tests had only inspected the server side. `configure-wireguard.sh` now disables ufw and fails setup if any other nftables table can drop or reject traffic. The three affected servers were destroyed, and all later results come from the fixed build.
2. **Expiry during deployment read as a failure.** A deployment stopped by expiry or cancellation showed "Deployment failed". The worker now reports "Expired during deployment" or "Canceled during deployment". The rerun used the build before this change.
3. **Key rotation needs a recreated container.** Changing only `VULTR_API_KEY_PATH` and running `docker compose up -d` kept the old container and its old key. The deployment guide now says to use `--force-recreate`. The first failed-destroy attempt was invalid for this reason and was repeated with a new server.

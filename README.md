# Gravity VPN

Gravity VPN is a single-administrator Go service for on-demand WireGuard servers on Vultr. The HTTP API persists requests in SQLite. One background worker runs OpenTofu and configures guests over verified SSH. A separate scheduler queues expired deployments for removal.

**POST requests can now incur real charges.** A 202 response means an operation is queued. Stopping the manager stops automatic cleanup while VPS billing continues. Keep the service running and preserve the entire data directory until removal is confirmed.

## Deploy with Docker Compose

The recommended deployment is one container behind Cloudflare Tunnel and Cloudflare Access. The Vultr key is mounted as a Compose secret file, and the port is published on loopback only. Data lives in the `manager-data` volume.

```sh
cat > .env <<'EOF'
PUBLIC_ORIGIN=https://vpn.example.com
MANAGER_IPV4=203.0.113.10
VULTR_API_KEY_PATH=/etc/gravity-vpn/vultr_api_key
EOF
chmod 600 .env
docker login ghcr.io -u <github-user>   # token with read:packages
docker compose pull && docker compose up -d
```

CI publishes the image to `ghcr.io/nekogravitycat/gravity-vpn` (`:main`, version tags and `:sha-<commit>`). Run `docker compose up -d --build` to build from the checkout instead.

The integrated release checklist, its external client checks and its findings are recorded in [docs/release-verification.md](docs/release-verification.md). Read [docs/deployment.md](docs/deployment.md) before exposing the manager. It covers Tunnel and Access setup with Protect with Access on `cloudflared`, checks that unauthenticated and direct requests fail, the network-only `compose.tunnel.yaml` variant, backup, restore and safe removal.

## Run locally

Install OpenTofu on PATH and use the Go toolchain specified in `go.mod`. Supply exactly one of `VULTR_API_KEY_FILE` (a path to a protected file outside the repository) and `VULTR_API_KEY` (injected through the environment).

```sh
export VULTR_API_KEY_FILE=/run/secrets/vultr
export MANAGER_IPV4=192.0.2.1  # Replace with your actual public egress IPv4 address
go run ./cmd/server
```

Open [the dashboard](http://127.0.0.1:8080/). Run only one manager process per database.

A plain `go run` or `go build` embeds a small fallback page. To embed the Vue dashboard, build the frontend with pnpm and add the `frontend` build tag:

```sh
(cd web && pnpm install --frozen-lockfile && pnpm build)
go run -tags frontend ./cmd/server
```

For UI development, run the manager on port 8080 and `pnpm dev` in `web/`. Vite proxies `/api` to the manager. Set `PUBLIC_ORIGIN` to the Vite origin (for example `http://localhost:5173`) so that mutations pass the Origin check.

| Variable | Default | Purpose |
| --- | --- | --- |
| LISTEN_ADDR | 127.0.0.1:8080 | HTTP listener |
| PUBLIC_ORIGIN | http://127.0.0.1:8080 | Exact browser origin, including any nonstandard port, without a trailing slash |
| DATA_DIR | data | Private directory containing manager.db |
| MANAGER_IPV4 | Required | Stable public IPv4 for SSH access, without a prefix |
| WIREGUARD_PORT | 51820 | UDP listener on each VPS |
| MAX_TTL_SECONDS | 0 | Maximum finite lifetime from the time of each request, with zero disabling the limit |

Keep the listener private. Configure Cloudflare Tunnel and Access for the whole origin, including every API path, before exposing this service remotely. Set `PUBLIC_ORIGIN` to the external HTTPS origin. The application has no login system. The Origin check protects browser mutations and cannot authenticate a caller. Keep credentials, database files, backups and OpenTofu state out of the web root and Git.

## Worker, expiration and restart behavior

Only one manager may hold the data directory lock. On first upgrade from the queue-only build, never-started provision requests become canceled records with status `destroyed`. Their IDs and idempotency records remain available. New queued requests survive subsequent restarts.

The worker claims one job at a time. Due cleanup takes priority over creation. The scheduler scans every 30 seconds using backend Unix time. A TTL change that commits before expiration takes effect immediately, including a switch to permanent. Expiration immediately blocks profile access even before the next scan. An expired queued job skips creation.

Deployment has a 15-minute budget. Cancellation and expiry let an active apply finish writing state within this budget. The manager checks eligibility before apply, before SSH, during guest setup and when publishing ready. A failed deployment queues rollback in the same SQLite transaction that releases the deployment job.

Startup queues interrupted deployments for cleanup and resumes interrupted destruction. It never repeats an interrupted apply. Each cleanup checks local state and Vultr inventory before deletion. An ownership mismatch, provider outage or missing confirmation retains the workspace and marks the server at risk. Inspect the resource IDs, labels, tags and firewall associations in the correct account before resolving any mismatch. Keep the original state and never assign a different instance to an existing workspace.

A cleanup attempt has a five-minute budget. Failed cleanup sets `cleanup_failed`, keeps `cleanup_risk` true and exposes the next automatic attempt in `retry_at`. Retry intervals double from 30 seconds to a 15-minute cap. Repeating DELETE during backoff requests an immediate retry. Running cleanup cannot be duplicated. A finite deadline triggers cleanup, but queueing, provider delays, recovery and retries can extend billing.

## HTTP contract

All times are UTC Unix seconds. GET responses include `server_time`. Errors use a JSON `error` string.

| Method and path | Success |
| --- | --- |
| GET /api/regions | 200 with a regions array |
| GET /api/plans?region=nrt | 200 with a plans array |
| POST /api/servers | 202 with id and expires_at |
| GET /api/servers | 200 with a servers array |
| GET /api/servers/{id} | 200 with a server object |
| GET /api/servers/{id}/profile | 200 with a non-cacheable WireGuard .conf attachment for a ready, unexpired server |
| PATCH /api/servers/{id}/ttl | 200 with id and expires_at |
| DELETE /api/servers/{id} | 202 with id for cancellation, cleanup or retry |

The catalog requires an Ubuntu 26.04 LTS x64 image and intersects regional capacity with on-demand vc2 locations. It excludes free and IPv6-only variants. A valid region can have an empty plans array. The regions endpoint omits those regions. Creation checks the selection again before queuing. Provider availability can change after acceptance.

Send the exact configured `Origin` for POST, PATCH and DELETE. DELETE takes no body. POST and PATCH require one JSON object (up to 16 KiB) with an explicit `expires_at`. Use an integer in the future through year 9999, or JSON `null` for permanent operation. Queue time counts toward the deadline. PATCH replaces the deadline and can switch between finite and permanent. Once expired or scheduled for cleanup, a server cannot be revived.

Use a **fresh Idempotency-Key** for each POST or PATCH operation. Keys are global across both endpoints, contain 1–128 visible ASCII characters without spaces and remain in SQLite across restarts. Retry with the same key, target and fields, including the original timestamp. A successful replay returns the original result without applying it again. A changed operation under the same key returns 409. Failed validations do not reserve a key. Repeated DELETE requests share one pending cleanup job.

### Example session

**The POST example starts a billable VPS.** Choose a pair returned by the catalog. These shell examples use curl, jq and uuidgen.

```sh
base=http://127.0.0.1:8080
curl -fsS "$base/api/regions"
curl -fsS "$base/api/plans?region=nrt"

now=$(curl -fsS "$base/api/servers" | jq -r .server_time)
create_key=$(uuidgen)
payload=$(printf '{"region":"nrt","plan":"vc2-1c-1gb","expires_at":%s}' "$((now + 3600))")
created=$(curl -fsS "$base/api/servers" -H "Origin: $base" \
  -H "Idempotency-Key: $create_key" --json "$payload")
echo "$created"
id=$(echo "$created" | jq -r .id)
curl -fsS "$base/api/servers/$id"
```

Example creation and detail responses, with an abbreviated ID.

```json
{"id":"A7KM","expires_at":1800003600}
```

```json
{
  "server_time": 1800000001,
  "server": {
    "id": "A7KM", "region": "nrt", "plan": "vc2-1c-1gb",
    "status": "provisioning", "progress": "Queued", "error": "",
    "public_ip": "", "created_at": 1800000000, "expires_at": 1800003600,
    "overdue": false, "cleanup_risk": false, "cleanup_failed": false, "retry_at": null
  }
}
```

Permanent servers can continue incurring charges until removed. After confirming that choice, change the deadline and then queue cancellation.

```sh
edit_key=$(uuidgen)
curl -fsS -X PATCH "$base/api/servers/$id/ttl" -H "Origin: $base" \
  -H "Idempotency-Key: $edit_key" --json '{"expires_at":null}'
# {"id":"A7KM","expires_at":null}

curl -fsS -X DELETE "$base/api/servers/$id" -H "Origin: $base"
# {"id":"A7KM"}
```

Poll the detail endpoint for current state. A public IP identifies the server. It gives no indication of client connectivity. When `cleanup_risk` is true, show a continued billing warning until cleanup is confirmed. An overdue record can appear before a cleanup job is queued.

| HTTP status | Meaning |
| --- | --- |
| 400 | Invalid JSON, fields, deadline, key, region or plan |
| 403 | Origin absent or rejected |
| 404 | Unknown server or API path |
| 409 | Key conflict, late TTL change, or deletion of a destroyed server |
| 415 | POST or PATCH requires application/json |
| 502 | Vultr catalog request failed |

## Verification

```sh
go test -race ./...
go vet ./...
go mod verify
# Optional read-only public catalog smoke test, requiring current Tokyo capacity
LIVE_CATALOG=1 go test -count=1 -v ./internal/vultr -run TestLiveCatalog
```

Frontend checks run in `web/`:

```sh
pnpm build            # vue-tsc type check and production bundle
pnpm test             # deadline, clock skew and eligibility unit tests
pnpm test:e2e         # Playwright against mocked API responses
```

The default suite uses local fixtures and temporary databases. The optional smoke test uses public GET requests without a key. It does not verify account eligibility or deploy resources.

## Provisioning and cleanup

Install OpenTofu on PATH (tested with 1.13.11). The embedded module pins vultr/vultr 2.34.1 and includes its dependency lock file. Set `MANAGER_IPV4` to the manager's stable public egress IPv4 address without a prefix. Vultr allows SSH from that /32 and UDP on `WIREGUARD_PORT` (default 51820) from any IPv4 address. Ensure the manager can reach the Vultr API, the provider registry and TCP 22 on the guest.

1. The API validates the region and plan. The worker calls `Runner.Deploy` once for a fresh server ID. The operation selects the highest explicitly listed Ubuntu 26.04.x LTS x64 release and creates an isolated directory under `DATA_DIR/servers/<id>/`.
2. OpenTofu creates an instance, a firewall group and two rules. The runner verifies returned IDs and address against tagged Vultr inventory. It generates a fresh Ed25519 login key and a 32-byte bootstrap secret per deployment. Cloud-init receives the public key and the temporary secret. The guest generates its own host and WireGuard private keys.
3. The guest publishes a temporary HMAC over the domain prefix and Ed25519 wire-format host key. Go checks the proof, verifies the SSH handshake and saves the server ID, instance ID and host key before removing the bootstrap file and SSH addendum. A second login checks the persisted pin and removal of the marker. The standalone deployment test repeats `Guest.Configure` with the original directory and verified instance identity. The worker schedules rollback for interrupted setup. Missing trust material, changed keys or failed verification require rollback.
4. Configuration disables ufw, which the Vultr Ubuntu image enables and which would otherwise drop WireGuard and forwarded traffic. A dedicated `inet gravity` nftables table becomes the only host firewall: it accepts SSH, WireGuard and DHCP on the public interface and drops the rest. Configuration then validates the service, peer, firewall, forwarding, routing and NAT, and fails if any other table can drop or reject traffic. The client uses 10.66.0.2, DNS 1.1.1.1 and both default routes. IPv4 is masqueraded. The IPv6 route sends IPv6 into the tunnel, where the server accepts only the peer's IPv4 source and drops IPv6 forwarding. Use a client that honors both routes. Verify DNS and IPv6 behavior externally before relying on this setup. The manager never imports a profile or changes local routes.
5. A setup failure triggers bounded rollback. The worker calls `Runner.Destroy` for rollback, expiry, manual removal and retries. It checks ownership before destruction, checks for HTTP 404 on known instance and firewall IDs, then checks inventory for residual labels and tags. An uncertain result retains the workspace for investigation and retry. Never reapply a failed directory or remove its state to resolve a conflict. Billing may continue until cleanup succeeds.

Only the verified guest and its manager should have access to provisioning data. Initial enrollment trusts the Vultr control plane and guest image. Protect API access, user-data, metadata, cloud-init caches, process environments and the complete data directory including state and backups. The per-server directory is mode 0700 and key material and profiles are mode 0600. Removing the SSH addendum and manager bootstrap file leaves copies in user-data, caches and OpenTofu state. Do not enable provider debug logs, publish plan files or copy sensitive files into the static site. WireGuard private keys stay outside OpenTofu.

Download using `GET /api/servers/{id}/profile` through Access. A non-ready, expired or cleanup-pending server returns 409. An unknown ID returns 404. Import the downloaded file into an external WireGuard client and store it as a private key.

### Optional billable integration test

This test requires a controlled Vultr account, capacity in Tokyo and an approved budget for two vc2-1c-1gb instances. Set `VULTR_API_KEY_FILE` and `MANAGER_IPV4` first. Use a dedicated protected directory and let the test finish. An interrupted process can leave chargeable resources.

```sh
LIVE_DATA_DIR="$PWD/data/live" LIVE_DEPLOY=two-tokyo-instances \
  go test -timeout 40m -count=1 -v ./internal/infra -run '^TestLiveDeployment$'
```

The test repeats setup over pinned SSH, destroys the first deployment, verifies the second still works and cleans up. Inspect any retained deployment directories and confirm removal with Vultr. This test does not initiate a VPN connection.

### Verification on 2026-12-17

Go 1.27.5, OpenTofu 1.13.11 and Vultr provider 2.34.1 passed the live Tokyo test with two vc2-1c-1gb deployments. Both completed first login, pin persistence, SSH addendum removal, pinned reconnection, repeated WireGuard setup and profile generation. After removal of the first deployment the second passed another pinned configuration run. Direct ID checks and inventory queries confirmed both instances and both firewall groups were removed. The test did not exercise external VPN traffic, the HTTP worker queue or TTL scheduling.

The OpenTofu registry supplied checksums without provider signing keys. The darwin_arm64 and linux_amd64 ZIP checksums in the lock file matched the [upstream release checksums](https://github.com/vultr/terraform-provider-vultr/releases/download/v2.34.1/terraform-provider-vultr_2.34.1_SHA256SUMS).

### HTTP lifecycle test

The second opt-in test starts a real manager process on loopback, queues one billable Tokyo vc2-1c-1gb server through HTTP, checks the profile response in memory, shortens the deadline and stops the manager. It restarts against the same database after expiry and expects both download and TTL update to return 409. It waits for confirmed cleanup. Set the credentials and management IP above and allow the test to finish.

```sh
mkdir -p data/live
LIVE_DATA_DIR="$PWD/data/live" LIVE_LIFECYCLE=one-tokyo-instance \
  go test -timeout 35m -count=1 -v ./cmd/server -run '^TestLiveLifecycle$'
```

The live run on 2026-12-17 passed in 168 seconds. The manager confirmed that the instance and firewall group were absent and removed the per-server workspace. This test uses a separate SQLite database under the selected directory. Local fixtures cover interruption during apply, SSH and destroy, ownership conflicts, backoff, manual retries and races with deadline changes.

### Optional billable UI test

This Playwright test drives the dashboard against a running manager, normally the Compose stack. It creates one Tokyo vc2-1c-1gb server for one hour through the create dialog and waits for Ready. It downloads the profile, recreates the container with `docker compose up -d --force-recreate` and checks that the record and profile survived. It then extends the expiry to three hours, destroys the server through the confirmation dialog and waits for Destroyed. If an assertion fails, a cleanup hook requests deletion. Use a dedicated Compose project so the test cannot touch a production volume, and export the same Compose variables in the shell that runs it.

```sh
export COMPOSE_PROJECT_NAME=gravity-vpn-live LOCAL_PORT=18658 \
  PUBLIC_ORIGIN=http://127.0.0.1:18658 MANAGER_IPV4=203.0.113.10 \
  VULTR_API_KEY_PATH=/path/to/vultr.key
docker compose up -d --build --wait
(cd web && LIVE_UI=one-tokyo-instance LIVE_UI_ORIGIN=$PUBLIC_ORIGIN \
  pnpm exec playwright test -c playwright.live.config.ts)
docker compose down -v   # only after Vultr shows no gravity-* resources
```

The live run on 2026-12-17 passed in 2.8 minutes with Docker 29.10.1 and Compose 5.8.1. The Vultr API then listed no instances or firewall groups, and the server workspace had been removed. Separate local checks confirmed the following. The container runs as uid 10001 with all capabilities dropped. The key is read only from the secret file and does not appear in the container environment. The port is bound to loopback and is unreachable from the LAN address. A POST without Origin returns 403. Data survives `down` followed by `up --force-recreate`, and the restart policy restarts the manager after SIGTERM. Cloudflare Tunnel and Access were not exercised. Use the checks in [docs/deployment.md](docs/deployment.md#6-verify-protection) after setting them up.

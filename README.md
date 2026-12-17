# Gravity VPN

A single-administrator Go service for queuing on-demand VPN servers. This build covers issues #2–#5. It serves an English status page, queries the Vultr catalog and persists server requests in SQLite.

**No worker or expiry scheduler runs in this build.** A 202 response means the job is durable. No VPS is created or deleted, and no WireGuard profile is available. Use a disposable data directory for experiments so that future workers do not pick up test requests.

## Run locally

Use the Go toolchain specified in `go.mod`. Supply exactly one of `VULTR_API_KEY_FILE` (a path to a protected file outside the repository) and `VULTR_API_KEY` (injected through the environment).

```sh
export VULTR_API_KEY_FILE=/run/secrets/vultr
go run ./cmd/server
```

Open [the local status page](http://127.0.0.1:8080/). Run only one manager process per database.

| Variable | Default | Purpose |
| --- | --- | --- |
| LISTEN_ADDR | 127.0.0.1:8080 | HTTP listener |
| PUBLIC_ORIGIN | http://127.0.0.1:8080 | Exact browser origin, including any nonstandard port, without a trailing slash |
| DATA_DIR | data | Private directory containing manager.db |
| MAX_TTL_SECONDS | 0 | Maximum finite lifetime from the time of each request, with zero disabling the limit |

Keep the listener private. Configure Cloudflare Tunnel and Access for the whole origin, including every API path, before exposing this service remotely. Set `PUBLIC_ORIGIN` to the external HTTPS origin. The application has no login system. The Origin check protects browser mutations and cannot authenticate a caller. Keep credentials, database files, backups and future OpenTofu state out of the web root and Git.

## HTTP contract

All times are UTC Unix seconds. GET responses include `server_time`. Errors use a JSON `error` string.

| Method and path | Success |
| --- | --- |
| GET /api/regions | 200 with a regions array |
| GET /api/plans?region=nrt | 200 with a plans array |
| POST /api/servers | 202 with id and expires_at |
| GET /api/servers | 200 with a servers array |
| GET /api/servers/{id} | 200 with a server object |
| PATCH /api/servers/{id}/ttl | 200 with id and expires_at |
| DELETE /api/servers/{id} | 202 with id for cancellation, cleanup or retry |

The catalog requires an Ubuntu 26.04 LTS x64 image and intersects regional capacity with on-demand vc2 locations. It excludes free and IPv6-only variants. A valid region can have an empty plans array. The regions endpoint omits those regions. Creation checks the selection again before queuing. Provider availability can change after acceptance.

Send the exact configured `Origin` for POST, PATCH and DELETE. DELETE takes no body. POST and PATCH require one JSON object (up to 16 KiB) with an explicit `expires_at`. Use an integer in the future through year 9999, or JSON `null` for permanent operation. Queue time counts toward the deadline. PATCH replaces the deadline and can switch between finite and permanent. Once expired or scheduled for cleanup, a server cannot be revived.

Use a **fresh Idempotency-Key** for each POST or PATCH operation. Keys are global across both endpoints, contain 1–128 visible ASCII characters without spaces and remain in SQLite across restarts. Retry with the same key, target and fields, including the original timestamp. A successful replay returns the original result without applying it again. A changed operation under the same key returns 409. Failed validations do not reserve a key. Repeated DELETE requests share one pending cleanup job.

### Example session

Choose a pair returned by the catalog. These shell examples use curl, jq and uuidgen.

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
    "overdue": false, "cleanup_risk": false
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

The default suite uses local fixtures and temporary databases. The optional smoke test uses public GET requests without a key. It does not verify account eligibility or deploy resources.

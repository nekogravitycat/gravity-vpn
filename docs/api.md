# HTTP API

Times are UTC Unix seconds. GET responses include `server_time`. Errors use a JSON `error` string.

| Method and path | Success |
| --- | --- |
| `GET /api/regions` | 200, `regions` array |
| `GET /api/plans?region=nrt` | 200, `plans` array |
| `POST /api/servers` | 202, `id` and `expires_at` |
| `GET /api/servers` | 200, `servers` array |
| `GET /api/servers/{id}` | 200, `server` object |
| `GET /api/servers/{id}/profile` | 200, non-cacheable WireGuard `.conf` (ready, unexpired servers only) |
| `PATCH /api/servers/{id}/ttl` | 200, `id` and `expires_at` |
| `DELETE /api/servers/{id}` | 202, `id` (cancel, clean up or retry cleanup) |

## Requests

- POST, PATCH and DELETE require the exact configured `Origin`. DELETE takes no body.
- POST and PATCH take one JSON object (max 16 KiB) with an explicit `expires_at`: a future integer through year 9999, or `null` for permanent. Queue time counts toward the deadline. An expired or cleanup-pending server cannot be revived.
- POST and PATCH require an `Idempotency-Key` (1–128 visible ASCII characters, no spaces). Keys are global and persistent. Retry with the same key, target and fields to get the original result; a changed operation returns 409. Failed validations do not reserve a key.
- Repeated DELETEs share one pending cleanup job. During retry backoff, DELETE triggers an immediate retry.

The catalog only lists on-demand vc2 plans with Ubuntu 26.04 LTS x64, excluding free and IPv6-only variants. Regions without plans are omitted. Availability can change after a request is accepted.

## Errors

| Status | Meaning |
| --- | --- |
| 400 | Invalid JSON, fields, deadline, key, region or plan |
| 403 | Origin absent or rejected |
| 404 | Unknown server or API path |
| 409 | Key conflict, late TTL change, deletion of a destroyed server, or profile not available |
| 415 | POST or PATCH without `application/json` |
| 429 | POST would exceed `MAX_SERVERS`; servers awaiting cleanup still count |
| 502 | Vultr catalog request failed |

## Example

**The POST starts a billable VPS.** Requires curl, jq and uuidgen.

```sh
base=http://127.0.0.1:8080
now=$(curl -fsS "$base/api/servers" | jq -r .server_time)

# Create with a one-hour lifetime
id=$(curl -fsS "$base/api/servers" -H "Origin: $base" -H "Idempotency-Key: $(uuidgen)" \
  --json "{\"region\":\"nrt\",\"plan\":\"vc2-1c-1gb\",\"expires_at\":$((now + 3600))}" | jq -r .id)

# Poll
curl -fsS "$base/api/servers/$id"

# Make permanent
curl -fsS -X PATCH "$base/api/servers/$id/ttl" -H "Origin: $base" \
  -H "Idempotency-Key: $(uuidgen)" --json '{"expires_at":null}'

# Destroy
curl -fsS -X DELETE "$base/api/servers/$id" -H "Origin: $base"
```

A server object:

```json
{
  "id": "A7KM", "region": "nrt", "plan": "vc2-1c-1gb",
  "status": "provisioning", "progress": "Queued", "error": "",
  "public_ip": "", "created_at": 1800000000, "expires_at": 1800003600,
  "overdue": false, "cleanup_risk": false, "cleanup_failed": false, "retry_at": null
}
```

While `cleanup_risk` is true, the server may still be billing. `public_ip` does not imply client connectivity.

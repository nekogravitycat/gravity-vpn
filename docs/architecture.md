# Architecture

A Go service persists requests in SQLite. One background worker runs OpenTofu and configures guests over verified SSH. A scheduler queues expired servers for removal.

## Jobs and recovery

- One manager holds the data directory lock. The worker runs one job at a time, with due cleanup ahead of creation.
- The scheduler scans every 30 seconds. Expiry blocks profile access immediately, and an expired queued job skips creation.
- Deployment has a 15-minute budget. Cancellation and expiry let an active apply finish writing state. Eligibility is rechecked before apply, before SSH, during guest setup and before publishing ready.
- A failed deployment queues rollback in the same transaction that releases the job. On startup, interrupted deployments are queued for cleanup (an apply is never repeated) and interrupted destruction resumes.
- A cleanup attempt has a five-minute budget. Failures set `cleanup_failed` and retry with backoff from 30 seconds to 15 minutes.
- When upgrading from the queue-only build, never-started provision requests become `destroyed` records.

## Provisioning

Per-server data lives in `DATA_DIR/servers/<id>/` (directory 0700, keys and profiles 0600).

1. OpenTofu creates an instance, a firewall group and two rules (SSH from `MANAGER_IPV4/32`, UDP `WIREGUARD_PORT` from any IPv4). Returned IDs and address are verified against tagged Vultr inventory.
2. Each deployment gets a fresh Ed25519 login key and a 32-byte bootstrap secret, delivered through cloud-init. The guest generates its own host and WireGuard private keys; WireGuard keys never enter OpenTofu.
3. The guest publishes an HMAC over its host key. The manager verifies it, pins the host key, removes the bootstrap file and SSH addendum, then reconnects to confirm. Any verification failure triggers rollback.
4. The guest disables ufw and uses a dedicated `inet gravity` nftables table (SSH, WireGuard and DHCP in, the rest dropped). Setup fails if another table can drop or reject traffic.
5. The client gets 10.66.0.2, DNS 1.1.1.1 and both default routes. IPv4 is masqueraded. IPv6 enters the tunnel and is dropped by the server.

## Cleanup

Rollback, expiry, manual removal and retries share one path: check ownership, destroy, confirm HTTP 404 on known instance and firewall IDs, then check inventory for residual labels and tags. Ownership and inventory checks always read the live Vultr listings; only the region, plan and image catalog is cached.

An uncertain result (ownership mismatch, provider outage, missing confirmation) keeps the workspace and marks the server at risk. Inspect resource IDs, labels, tags and firewall associations in Vultr before resolving it. Never reapply a failed directory, remove its state or point it at a different instance.

## Security notes

- Initial enrollment trusts the Vultr control plane and guest image.
- The bootstrap secret remains in user-data, cloud-init caches and OpenTofu state after the on-guest files are removed. Protect API access, metadata and the complete data directory including backups.
- Do not enable provider debug logs or publish plan files.

# Deployment and recovery

This guide covers a single administrator running the manager with Docker Compose behind Cloudflare Tunnel and Cloudflare Access. The manager has no login system of its own. **Access is the only authentication layer**, so finish the Access setup before you create any server.

## What runs where

One container serves the Vue UI and the REST API on port 8080 from the same origin. It runs as uid 10001 with all capabilities dropped and `no-new-privileges`. It needs no Docker socket, privileged mode or `NET_ADMIN`. The image contains the manager binary and a pinned OpenTofu 1.13.11. The pinned Vultr provider is installed in the image, verified against the lock file at build time, and each deployment links to it, so OpenTofu never contacts the registry at runtime. The container needs outbound HTTPS to the Vultr API and outbound TCP 22 to new servers.

The named volume `manager-data` is mounted at `/data`:

```text
/data/
├── manager.db            SQLite records, jobs and idempotency keys
├── manager.lock          single-manager lock
└── servers/<server-id>/  OpenTofu state, SSH keys, host key pin and profile.conf
```

Everything in this volume is sensitive. It holds OpenTofu state, SSH private keys and WireGuard profiles with client private keys.

## Prerequisites

- A Linux host with Docker Engine and Compose v2.24 or later. Docker Desktop works for testing.
- A stable public egress IPv4 for the host. Vultr firewalls allow SSH only from this address.
- A Cloudflare zone and a Zero Trust team, plus `cloudflared`.
- A Vultr API key.

## 1. Store the Vultr API key

Compose mounts the key as a secret file at `/run/secrets/vultr_api_key`, and the manager reads it through `VULTR_API_KEY_FILE`. The key never appears in the container environment or in `docker inspect`.

Compose bind-mounts file secrets with their host ownership and mode. On Linux, make the file readable by the container user:

```sh
sudo install -d -m 0700 /etc/gravity-vpn
sudo install -o 10001 -g 10001 -m 0400 vultr.key /etc/gravity-vpn/vultr_api_key
shred -u vultr.key
```

Docker Desktop maps file ownership itself, so a `0600` file owned by your user works there. Keep the key outside the repository and outside any backup that is not encrypted.

The manager reads the key only at startup, and Compose does not recreate the container when only the secret's source path changes. After rotating the key, whether by replacing the file or pointing `VULTR_API_KEY_PATH` elsewhere, run `docker compose up -d --force-recreate`. Then check the mounted path with `docker inspect <container> --format '{{range .Mounts}}{{.Source}} {{end}}'`.

## 2. Configure and start

Create a `.env` file next to `compose.yaml` with mode `0600`. `.env*` files are ignored by Git and excluded from the build context.

```sh
PUBLIC_ORIGIN=https://vpn.example.com     # exact Access hostname, no trailing slash
MANAGER_IPV4=203.0.113.10                 # host public egress IPv4
VULTR_API_KEY_PATH=/etc/gravity-vpn/vultr_api_key
# LOCAL_PORT=8080
# MAX_TTL_SECONDS=0
# MAX_SERVERS=3
# WIREGUARD_PORT=51820
# IMAGE=ghcr.io/nekogravitycat/gravity-vpn:main
```

GitHub Actions publishes the image to `ghcr.io/nekogravitycat/gravity-vpn` after the tests pass: `:main` follows the main branch, a `v1.2.3` tag publishes `:1.2.3`, `:1.2` and `:latest`, and every build also gets `:sha-<commit>`. Pin `IMAGE` to a version or `sha-` tag for a production host. The repository is private, so the package is too: log the host in once with a personal access token (classic) that has only the `read:packages` scope.

```sh
docker login ghcr.io -u <github-user>     # paste the read:packages token
docker compose pull
docker compose up -d
docker compose ps        # PORTS must show 127.0.0.1:8080->8080/tcp
docker compose logs manager
```

The service uses `restart: unless-stopped`, so it comes back after a crash or host reboot. `stop_grace_period` is 50 seconds, which lets an active OpenTofu run finish writing state on shutdown.

`PUBLIC_ORIGIN` must match the browser origin exactly. The manager rejects POST, PATCH and DELETE requests from any other `Origin`. The UI therefore works only through the Access hostname. For a local check before the tunnel exists, temporarily set `PUBLIC_ORIGIN=http://127.0.0.1:8080`.

## 3. Keep the backend off the public network

Choose one of two layouts.

**Host cloudflared (default).** `compose.yaml` publishes the port only on `127.0.0.1`. Nothing outside the host can connect. Docker writes its own firewall rules for published ports and bypasses tools such as `ufw`. That is why the binding address matters: never change it to `0.0.0.0` or a bare `8080:8080`.

**cloudflared in a container.** `compose.tunnel.yaml` removes the published port entirely and attaches the manager to an existing Docker network, under the alias `gravity-vpn`:

```sh
docker network create gravity-tunnel
TUNNEL_NETWORK=gravity-tunnel docker compose -f compose.yaml -f compose.tunnel.yaml up -d
```

Run your `cloudflared` container on the same network and point the ingress service at `http://gravity-vpn:8080`. Do not attach any other untrusted container to that network.

## 4. Cloudflare Tunnel

Create a tunnel and route the hostname to the manager. With a locally managed tunnel, `~/.cloudflared/config.yml` looks like this:

```yaml
tunnel: <tunnel-uuid>
credentials-file: /etc/cloudflared/<tunnel-uuid>.json
ingress:
  - hostname: vpn.example.com
    service: http://127.0.0.1:8080      # http://gravity-vpn:8080 for the container layout
    originRequest:
      access:
        required: true
        teamName: <your-team-name>
        audTag:
          - <access-application-aud>
  - service: http_status:404
```

```sh
cloudflared tunnel route dns <tunnel-name> vpn.example.com
cloudflared tunnel run <tunnel-name>     # or install it as a service
```

For a tunnel managed in the dashboard, go to **Networks → Tunnels → your tunnel → Published application routes**. Edit the route and open **Additional application settings → Access**. Turn on **Protect with Access** and select the Access application.

## 5. Cloudflare Access

In **Zero Trust → Access → Applications**, add a **Self-hosted** application:

- Domain: `vpn.example.com` with **no path**, so the UI, `/api/*` and profile downloads are all covered. Do not add Bypass or Service Auth policies for subpaths.
- Policy: **Allow**, include only the administrator's email or identity group. Require MFA in the identity provider or with an Access policy rule.
- Session duration: keep it short, for example 24 hours.
- Copy the **Application Audience (AUD) tag** into `audTag` above.

With **Protect with Access** turned on, `cloudflared` checks the `Cf-Access-Jwt-Assertion` token itself. It drops any request that reaches the tunnel without a valid token for this application. That covers a misconfigured route or a second hostname pointing at the same tunnel.

## 6. Verify protection

Run these checks after every Cloudflare change and keep the output:

```sh
# Unauthenticated requests are redirected to the Access login, never served
curl -sI https://vpn.example.com/ | grep -iE '^(HTTP|location)'
curl -sI https://vpn.example.com/api/servers | grep -iE '^(HTTP|location)'
#   expected: HTTP/2 302 and location: https://<team>.cloudflareaccess.com/...

# A forged token is rejected
curl -s -o /dev/null -w '%{http_code}\n' \
  -H 'Cf-Access-Jwt-Assertion: invalid' https://vpn.example.com/api/servers
#   expected: 302 or 403, never 200

# Direct access to the host fails, from another machine
curl -m 5 http://<host-public-ip>:8080/api/servers
#   expected: connection refused or timeout

# On the host, the port is bound to loopback only (host cloudflared layout)
ss -ltn | grep ':8080'
#   expected: 127.0.0.1:8080 only
```

Then sign in through the browser and confirm that the server list loads and that a mutation works (for example **Edit expiry** on an existing server). A `403 Origin rejected` means `PUBLIC_ORIGIN` does not match the hostname.

## Operating notes

- **Stopping the manager pauses TTL cleanup, but Vultr keeps billing.** `docker compose stop`, `down`, a host shutdown or a crash loop all stop expiry and retries. The manager catches up on overdue cleanup when it starts again. Keep it running whenever servers exist.
- Stopping or removing the container never destroys VPS instances. Destroy servers from the UI.
- Run only one manager per volume. A second manager on a copy of the same data can destroy or replace servers the first one still tracks.
- Upgrade with `git pull && docker compose pull && docker compose up -d`. To build from the checkout instead, run `docker compose up -d --build`. The volume carries over.
- `MAX_SERVERS` caps servers that may still bill: every server not confirmed destroyed, including those awaiting or failing cleanup. Creating one more returns 429. Set a finite `MAX_TTL_SECONDS` too, so a forgotten server cannot run indefinitely.
- `docker compose logs manager` records each deployment and cleanup attempt with its server ID. A failed cleanup names the step that failed (`read state`, `check ownership`, `destroy`, `confirm absence`, `remove workspace`), and a failed OpenTofu run includes the tail of its error output with credentials redacted.
- A finite TTL starts cleanup. It does not stop billing at that exact second, and the UI warns while cleanup is pending or has failed.

## Backup

Back up the **entire** volume as one unit. A database without the matching `servers/` directories, or the reverse, cannot clean up servers safely. Stop the manager for a consistent SQLite copy and keep the stop short:

```sh
volume=$(docker volume ls -q --filter label=com.docker.compose.volume=manager-data \
  --filter label=com.docker.compose.project=$(basename "$PWD"))
umask 077
docker compose stop manager
docker run --rm -v "$volume":/data:ro -v "$PWD/backups":/backup debian:bookworm-slim \
  tar -C /data --numeric-owner -czf /backup/gravity-vpn-$(date -u +%Y%m%dT%H%MZ).tar.gz .
docker compose start manager
age -r <recipient> -o backups/<file>.tar.gz.age backups/<file>.tar.gz && shred -u backups/<file>.tar.gz
```

Treat backups like private keys. Encrypt them (the example uses `age`), store them offline or in a private bucket, and never commit them. Back up again after you create or destroy servers. An older backup lacks the state of newer servers.

## Restore

1. Make sure the old manager is stopped and will not start again.
2. On the target host, configure the key file and `.env` as above, then create an empty volume with `docker compose create`.
3. Extract the backup into it, keeping uid 10001 ownership:

   ```sh
   age -d -i <identity> backups/<file>.tar.gz.age | docker run --rm -i \
     -v "$volume":/data debian:bookworm-slim \
     tar -C /data --numeric-owner --same-owner -xzf -
   ```

4. Update `MANAGER_IPV4` if the egress address changed. Existing servers keep their old SSH firewall rule, but the manager does not need SSH to destroy them.
5. Run `docker compose up -d` and check the UI. Overdue servers are cleaned up on startup.
6. In the Vultr console, look for instances and firewall groups labeled `gravity-<id>` that the UI does not list. Servers created after the backup are orphaned and must be deleted by hand.

## Removing the deployment

**Keep the volume until every cloud resource is gone.** Deleting it while servers exist loses the state and keys needed to destroy them, and they keep billing.

1. Destroy every active server in the UI and wait until each appears under **History** as **Destroyed**.
2. In the Vultr console, confirm that no instance or firewall group labeled `gravity-*` remains.
3. Only then run `docker compose down -v` and delete any backups you no longer need.

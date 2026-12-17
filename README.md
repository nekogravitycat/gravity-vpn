# Gravity VPN

A single-administrator web app that creates WireGuard VPN servers on Vultr on demand. Pick a region, plan and lifetime, download the client profile, and the server is destroyed automatically when it expires.

## Deploy

You need Docker Compose, a Vultr API key, a stable public IPv4 and a Cloudflare zone for Tunnel and Access.

1. Store the Vultr API key in a file readable by uid 10001:

   ```sh
   sudo install -d -m 0700 /etc/gravity-vpn
   sudo install -o 10001 -g 10001 -m 0400 vultr.key /etc/gravity-vpn/vultr_api_key
   ```

2. Create `.env` next to `compose.yaml` (mode `0600`):

   ```sh
   PUBLIC_ORIGIN=https://vpn.example.com
   MANAGER_IPV4=203.0.113.10
   VULTR_API_KEY_PATH=/etc/gravity-vpn/vultr_api_key
   ```

3. Start the manager (the image is private, so log in with a `read:packages` token):

   ```sh
   docker login ghcr.io -u <github-user>
   docker compose pull && docker compose up -d
   ```

4. Put it behind Cloudflare Tunnel and Access.

See [docs/deployment.md](docs/deployment.md) for the full guide, including Access setup, backup, restore and removal.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PUBLIC_ORIGIN` | Required | Exact browser origin, no trailing slash |
| `MANAGER_IPV4` | Required | The host's public egress IPv4, the only address allowed to SSH into VPN servers |
| `VULTR_API_KEY_PATH` | Required | Host path of the Vultr API key file |
| `WIREGUARD_PORT` | `51820` | UDP port on each VPN server |
| `MAX_TTL_SECONDS` | `0` | Maximum server lifetime in seconds, `0` for no limit |
| `MAX_SERVERS` | `3` | Maximum servers not yet confirmed destroyed, `0` for no limit |
| `LOCAL_PORT` | `8080` | Loopback port published on the host |
| `IMAGE` | `ghcr.io/nekogravitycat/gravity-vpn:main` | Image to run |

## Important

- **There is no built-in login.** Never expose the manager without Cloudflare Access or equivalent authentication.
- **Servers cost real money.** If the manager is stopped, expired servers are not destroyed and Vultr keeps billing. If cleanup fails, check the Vultr console.
- **Do not delete the data volume while servers exist.** It holds the state and keys needed to destroy them.
- **Run only one manager per data volume.**
- **The data volume, backups and `.conf` profiles contain private keys.** Keep them private.
- **IPv6 is blocked inside the VPN.** Use a client that honors both the IPv4 and IPv6 default routes.

## Documentation

- [Deployment and recovery](docs/deployment.md)
- [HTTP API](docs/api.md)
- [Architecture](docs/architecture.md)
- [Development and testing](docs/development.md)
- [Release verification](docs/release-verification.md)

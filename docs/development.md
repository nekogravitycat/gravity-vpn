# Development and testing

## Run locally

Requires OpenTofu on PATH (tested with 1.13.11) and the Go version in `go.mod`. Set exactly one of `VULTR_API_KEY_FILE` (a protected file outside the repository) or `VULTR_API_KEY`.

```sh
export VULTR_API_KEY_FILE=/run/secrets/vultr
export MANAGER_IPV4=192.0.2.1   # your actual public egress IPv4
go run ./cmd/server             # http://127.0.0.1:8080/
```

Outside Compose, `LISTEN_ADDR` (default `127.0.0.1:8080`), `DATA_DIR` (default `data`) and `PUBLIC_ORIGIN` (default `http://127.0.0.1:8080`) are also configurable.

A plain build embeds a fallback page. To embed the Vue dashboard:

```sh
(cd web && pnpm install --frozen-lockfile && pnpm build)
go run -tags frontend ./cmd/server
```

For UI development, run the manager with `PUBLIC_ORIGIN=http://localhost:5173` and `pnpm dev` in `web/`. Vite proxies `/api` to the manager.

## Tests

```sh
go test -race ./...
go vet ./...
go mod verify
LIVE_CATALOG=1 go test -count=1 -v ./internal/vultr -run TestLiveCatalog   # optional, read-only, no key

cd web
pnpm build      # type check and bundle
pnpm test       # unit tests
pnpm test:e2e   # Playwright against a mocked API
```

## Billable tests

These create real Vultr instances in Tokyo (vc2-1c-1gb). Let them finish: an interrupted run can leave chargeable resources. The Go tests need `VULTR_API_KEY_FILE` and `MANAGER_IPV4`.

**Deployment** (two instances): SSH pinning, WireGuard setup, profile generation and isolated cleanup. Does not test VPN traffic.

```sh
LIVE_DATA_DIR="$PWD/data/live" LIVE_DEPLOY=two-tokyo-instances \
  go test -timeout 40m -count=1 -v ./internal/infra -run '^TestLiveDeployment$'
```

**HTTP lifecycle** (one instance): create over HTTP, expire while the manager is stopped, restart and confirm cleanup.

```sh
mkdir -p data/live
LIVE_DATA_DIR="$PWD/data/live" LIVE_LIFECYCLE=one-tokyo-instance \
  go test -timeout 35m -count=1 -v ./cmd/server -run '^TestLiveLifecycle$'
```

**UI** (one instance): create, download, recreate the container, extend and destroy through the dashboard. Use a dedicated Compose project so it cannot touch a production volume.

```sh
export COMPOSE_PROJECT_NAME=gravity-vpn-live LOCAL_PORT=18658 \
  PUBLIC_ORIGIN=http://127.0.0.1:18658 MANAGER_IPV4=203.0.113.10 \
  VULTR_API_KEY_PATH=/path/to/vultr.key
docker compose up -d --build --wait
(cd web && LIVE_UI=one-tokyo-instance LIVE_UI_ORIGIN=$PUBLIC_ORIGIN \
  pnpm exec playwright test -c playwright.live.config.ts)
docker compose down -v   # only after Vultr shows no gravity-* resources
```

End-to-end VPN client checks are described in [release-verification.md](release-verification.md).

## Provider lock file

The OpenTofu registry supplies checksums for vultr/vultr 2.34.1 without signing keys. The darwin_arm64 and linux_amd64 checksums in the lock file were verified against the [upstream release checksums](https://github.com/vultr/terraform-provider-vultr/releases/download/v2.34.1/terraform-provider-vultr_2.34.1_SHA256SUMS). Re-verify when upgrading the provider. The image build installs the provider with `tofu init -lockfile=readonly` into a filesystem mirror (`/usr/local/share/tofu/providers`, selected by `TF_CLI_CONFIG_FILE=/etc/tofurc`), so a checksum mismatch fails the build rather than a deployment. Outside the image, OpenTofu still downloads the provider per workspace.

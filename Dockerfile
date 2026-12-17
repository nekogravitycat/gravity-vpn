FROM node:26.15.0-bookworm-slim AS ui
WORKDIR /src/web
RUN npm install --global pnpm@12.29.0
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27.5-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -tags frontend -trimpath -ldflags="-s -w" -o /manager ./cmd/server

FROM ghcr.io/opentofu/opentofu:1.13.11-minimal AS tofu

# Install the Vultr provider once, verified against the lock file, so each
# deployment links to it instead of downloading its own copy from the registry.
FROM golang:1.27.5-bookworm AS providers
COPY --from=tofu /usr/local/bin/tofu /usr/local/bin/tofu
WORKDIR /src/infra
COPY infra/ ./
RUN mkdir /providers && TF_PLUGIN_CACHE_DIR=/providers CHECKPOINT_DISABLE=1 \
    tofu init -input=false -lockfile=readonly -backend=false -no-color \
    && find /providers -name '*.lock' -delete

FROM debian:bookworm-slim
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=tofu /usr/local/bin/tofu /usr/local/bin/tofu
COPY --from=providers /providers /usr/local/share/tofu/providers
COPY --from=backend /manager /usr/local/bin/manager
# Mirror only, no direct fallback: init never reaches the provider registry.
RUN printf '%s\n' 'provider_installation {' '  filesystem_mirror {' \
    '    path    = "/usr/local/share/tofu/providers"' \
    '    include = ["registry.opentofu.org/vultr/vultr"]' '  }' '}' >/etc/tofurc \
    && mkdir /data && chmod 700 /data && chown 10001:10001 /data
USER 10001:10001
ENV DATA_DIR=/data LISTEN_ADDR=0.0.0.0:8080 TF_CLI_CONFIG_FILE=/etc/tofurc
ENTRYPOINT ["/usr/local/bin/manager"]

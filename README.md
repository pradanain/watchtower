# Watchtower

Watchtower is a small, read-only homelab status dashboard. A dedicated collector reads a fixed set of host and Docker metrics; a separate web process serves the embedded responsive UI and proxies only the sanitized snapshot schema.

The local route is ready for the planned hostname `watchtower.pradanain.id`. This deployment declares only the Watchtower Traefik labels; DNS, Cloudflare Tunnel public-hostname configuration, and Cloudflare Access remain remote changes that are intentionally not managed here.

## Architecture

```text
browser -> Cloudflare Access -> Cloudflare Tunnel -> Traefik -> watchtower-web
                                                               |
                                                               `-> watchtower-metrics -> watchtower-collector
                                                                                       |-- Docker socket (read-only mount)
                                                                                       |-- host /proc and /sys (read-only)
                                                                                       `-- filesystem telemetry mounts (read-only)
```

The collector exposes exactly two `GET` endpoints inside the dedicated, Docker-internal network:

- `/healthz`
- `/snapshot`

It does not publish a host port and is not attached to `cloudflared-net`. The web container has no published host port, Docker socket, or host telemetry mounts; it alone joins `cloudflared-net` for Traefik routing. `/api/snapshot` decodes the collector response into the explicit Go model with unknown fields rejected before returning it to the browser. Docker environment, labels, commands, mount sources, credentials, and tokens are never represented in that model.

## Development and verification

Go 1.24 or newer:

```sh
gofmt -w ./cmd ./internal
go test ./...
go vet ./...
go build ./cmd/watchtower
```

Without a host Go installation, the multi-stage image performs format checking, tests, vetting, and compilation during build:

```sh
docker build --target verify -t watchtower:test .
docker build -t watchtower:local .
```

## Internal deployment

The host deployment file lives at `/srv/stacks/watchtower/compose.yml` and uses the local image `watchtower:local`. From that directory:

```sh
docker compose config --quiet
docker compose up -d
docker compose ps
```

Traefik discovers the ``Host(`watchtower.pradanain.id`)`` route on its existing `web` entrypoint and forwards it to port 8080 in `watchtower-web`. Cloudflare should later map the public hostname to the existing tunnel origin `http://traefik:80`, protected by a Cloudflare Access self-hosted application before public use.

No local configuration file or secret is required. Runtime configuration is limited to the mode, listener address, and internal collector origin defined directly in Compose.

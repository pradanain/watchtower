# Watchtower

Watchtower is the public, read-only monitoring center for this homelab. It reports current host, hardware, storage, and selected Docker service metrics, and performs persistent HTTP/HTTPS availability monitoring. Despite its name, it is not the `containrrr/watchtower` Docker updater.

The dashboard is intentionally public at `https://watchtower.pradanain.id`; it has no login or Cloudflare Access layer. Its browser APIs expose only explicit Go response models containing friendly hardware/service identity and aggregate telemetry. They never expose target URLs, Docker IDs or labels, container configuration, host/network identifiers, environment variables, credentials, or arbitrary filesystem data.

## Architecture

```text
browser -> Cloudflare Tunnel -> Traefik -> watchtower-web
                                              |-- watchtower-metrics -> watchtower-collector
                                              `-- watchtower-metrics -> watchtower-monitor -> watchtower-egress -> HTTP(S)

watchtower-collector -> Docker socket + host /proc, /sys, /, /storage, /backup (read-only)
watchtower-monitor   -> /storage/appdata/watchtower/watchtower.db (read/write)
```

- `watchtower-web` embeds the responsive UI and exposes only `GET /api/snapshot` and `GET /api/availability`. It has no Docker socket or host mount and is the only component on `cloudflared-net`.
- `watchtower-collector` exposes only `GET /healthz` and `GET /snapshot` on the internal metrics network. It collects current host metrics and a fixed allowlist of Docker containers; it stores no history.
- `watchtower-monitor` exposes only `GET /healthz` and `GET /availability` on the internal metrics network. It has no Docker socket, host telemetry mount, published port, or Traefik labels. A separate Watchtower-owned egress bridge gives it outbound HTTP/HTTPS connectivity.

All containers drop Linux capabilities, enable `no-new-privileges`, use a read-only root filesystem, have healthchecks, PID/resource limits, and publish no host ports. The collector runs as root only because the existing read-only host telemetry and Docker socket access require it; web runs as UID/GID 65532 and monitor uses the non-root deployment account UID/GID 1000 for its dedicated database directory.

## Metrics and hardware metadata

Host data comes from the read-only `/proc` and `/sys` mounts. Filesystem usage comes from `statfs`; Docker state, health, CPU, and memory come from the Docker API for a fixed container allowlist. CPU model and core/thread topology are discovered from host `cpuinfo`. Memory type and storage role/media/model/nominal capacity are explicit friendly configuration defaults for this host:

- DDR4 memory
- System: NVMe · V-GEN 256 GB (`/`)
- Storage: SSD · Samsung 870 EVO · 2 TB (`/storage`)
- Backup: HDD · WD WD10EZEX · 1 TB (`/backup`)

Nominal hardware capacity is presentation metadata; actual filesystem totals and usage always come from runtime metrics. No serial, WWN, UUID, or raw device identity is collected.

## Availability, incidents, and persistence

Targets are explicit deployment configuration, never browser input. Defaults are Portofolio, Seafile, Vaultwarden, and Watchtower; Seafile uses its public `/api2/ping/` endpoint because the root legitimately redirects to a protected login page. Every 60 seconds the monitor performs GET probes with a 10-second timeout, follows at most five HTTP(S) redirects, refuses HTTPS-to-HTTP downgrade redirects, records final HTTP status and latency, and treats status 200–399 as success. Response bodies are discarded and have no database column.

SQLite runs in WAL mode at:

```text
/storage/appdata/watchtower/watchtower.db
```

The schema contains `targets`, `probes`, and `incidents`. One or two consecutive failures produce a clearly defined `Degraded` state without an incident. The third consecutive failure confirms `Down` and opens one incident, starting at the first failure in that sequence. The next valid probe immediately closes it, records recovery time, and calculates duration. Uptime for 24 hours, 7 days, and 30 days is calculated only from actual probes. Until a window has sufficient historical coverage, the UI labels its observed duration instead of implying full-period coverage.

Probe rows are retained for 90 days. Recovered incidents are retained for 365 days; the dashboard shows incidents from the last 30 days plus any ongoing incident.

### Optional webhook

Set `WATCHTOWER_WEBHOOK_URL` in the deployment `.env` to receive JSON POST events for confirmed incidents and recoveries. With it unset, monitoring is unchanged. The URL is never logged or returned by an API. Do not commit `.env`; it and SQLite database/WAL/SHM files are ignored by Git.

## Development and build

Go 1.24.13 or newer:

```sh
gofmt -w ./cmd ./internal
go test ./...
go vet ./...
go build ./cmd/watchtower
docker build --target verify -t watchtower:test .
docker build -t watchtower:local .
docker compose config --quiet
```

The multi-stage Docker build repeats formatting, tests, vetting, and a static binary build. No database is copied into the image.

## Deployment and updates

The production Compose file is `/srv/stacks/watchtower/compose.yml`. Ensure `/storage/appdata/watchtower` exists with mode `0700` and ownership UID/GID 1000, then deploy only this stack:

```sh
docker compose -f /srv/stacks/watchtower/compose.yml config --quiet
docker compose -f /srv/stacks/watchtower/compose.yml up -d --no-deps monitor
docker compose -f /srv/stacks/watchtower/compose.yml up -d --no-deps collector
docker compose -f /srv/stacks/watchtower/compose.yml up -d --no-deps web
docker compose -f /srv/stacks/watchtower/compose.yml ps
```

For a routine update, build a versioned local image first, update the three Watchtower service image references together, validate Compose, and recreate only those services. Keep the previous image tag until validation finishes. To roll back, restore the previous Compose file/image tag and recreate only `monitor`, `collector`, and `web`; the SQLite bind mount remains intact.

Useful logs:

```sh
docker compose -f /srv/stacks/watchtower/compose.yml logs --tail=100 web collector monitor
docker inspect --format '{{json .State.Health}}' watchtower-web
docker inspect --format '{{json .State.Health}}' watchtower-collector
docker inspect --format '{{json .State.Health}}' watchtower-monitor
```

## Database backup

Back up the database together with other persistent application data. Because WAL is enabled, use SQLite's online backup command (or stop only `watchtower-monitor` briefly) rather than copying only `watchtower.db` while writes are active. Never commit the database, `-wal`, or `-shm` files.

## Troubleshooting

- Monitor unhealthy: check data-directory ownership, disk space, and monitor logs.
- Targets unavailable: check DNS/TLS/outbound connectivity from `watchtower-monitor`; do not add monitor to `cloudflared-net`.
- Collector unhealthy: check the read-only Docker socket and host telemetry mounts.
- Web partial-data warning: verify both internal health endpoints and membership in `watchtower-metrics`.
- Missing temperature: confirm a CPU package sensor is exposed under the mounted host `/sys`; the collector does not gain extra privilege solely to discover it.
- Short uptime coverage after first deploy: this is expected; the UI reports actual observed history and becomes full-window coverage over time.

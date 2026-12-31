# Watchtower

Watchtower is the sole monitoring platform for this homelab. Its public, read-only dashboard reports current host, hardware, storage, and application-stack health, and persists HTTP/HTTPS availability and incident history. It is not the `containrrr/watchtower` Docker updater.

The dashboard is public at `https://watchtower.pradanain.id`. It deliberately has no login, Cloudflare Access policy, Docker administration controls, shell, terminal, or file manager.

## Architecture

```text
browser -> Cloudflare Tunnel -> Traefik -> watchtower-web
                                              |-- watchtower-metrics -> watchtower-collector
                                              `-- watchtower-metrics -> watchtower-monitor -> watchtower-egress -> HTTP(S)

watchtower-collector -> Docker socket + host /proc, /sys, /, /storage, /backup (read-only)
watchtower-monitor   -> /storage/appdata/watchtower/watchtower.db (read/write)
```

- **Web** embeds and serves the UI, and proxies only the typed `GET /api/snapshot` and `GET /api/availability` responses. It is the only Watchtower component attached to `cloudflared-net`.
- **Collector** reads current host metrics and a fixed allowlist of Docker containers. It converts those containers into public application-level stacks and keeps only an eight-second in-memory cache.
- **Monitor** probes configured public HTTP(S) targets, records results and incidents in SQLite, and optionally sends generic webhook events. It has no Docker socket or host telemetry mount.

The three Watchtower containers have healthchecks, capability drops, `no-new-privileges`, read-only root filesystems, PID limits, and CPU/memory limits. Only the collector runs as root because the existing read-only host mounts and Docker socket require it.

## Docker stack model

The public dashboard is application-oriented rather than container-oriented:

- **Drive** aggregates Seafile App, MariaDB, Redis, and Memcached.
- **Watchtower** aggregates Web, Collector, and Monitor.
- **Portofolio**, **Traefik**, and **Cloudflared** are single-container stacks.

CPU and memory at stack level are the sums of all constituent containers. A multi-container stack is **Healthy** when its required components are healthy/running, **Degraded** when an optional component has failed or a required component is still starting, and **Down** when a required component is stopped, missing, or unhealthy. No numerical health score is used. Technical container identifiers are retained only inside the collector allowlist and are not included in browser JSON.

## Host and hardware metrics

Host data comes from the read-only `/proc` and `/sys` mounts. Filesystem usage comes from `statfs`; Docker state, health, CPU, and memory come from the Docker API. Friendly metadata for this host is:

- Lenovo IdeaCentre AIO 520-22IKU
- Intel Core i3-7020U, with core/thread topology detected from `cpuinfo`
- DDR4 memory
- System: M.2 NVMe · V-GEN 256 GB
- Storage: SATA SSD · Samsung 870 EVO 2 TB
- Backup: HDD · WD WD10EZEX 1 TB

Nominal hardware capacity is presentation metadata. Actual filesystem capacity and usage always come from runtime metrics and use binary units.

CPU package temperature uses conservative laptop thresholds defined once in `internal/collector/host.go`:

- **Good:** below 70°C
- **Warm:** 70°C through 79.9°C
- **Hot:** 80°C through 89.9°C
- **Critical:** 90°C and above

## Availability, incidents, and persistence

The configured targets are Portofolio (`https://pradanain.id`), Drive (`https://drive.pradanain.id`), and Watchtower (`https://watchtower.pradanain.id`). The Drive probe evaluates the root endpoint's initial redirect as a healthy response instead of following it into Cloudflare's interactive login challenge. Target URLs and probe behavior remain server-side; only friendly names are public.

Watchtower provides:

- host metrics;
- hardware metrics;
- storage monitoring;
- Docker stack health and container details;
- endpoint availability and latency;
- uptime history;
- incident and recovery tracking; and
- optional notifications.

Every 60 seconds the monitor performs a GET with a 10-second timeout. It follows at most five HTTP(S) redirects, refuses HTTPS-to-HTTP downgrade redirects, records timestamp, success/failure, final status code, and latency, and discards response bodies. One or two consecutive failures yield **Degraded** without an incident. The third failure confirms **Down** and opens an incident at the first failure; the next successful probe records recovery and duration.

Uptime for 24 hours, 7 days, and 30 days uses only real samples. The UI shows partial 24-hour coverage with its observed duration after one hour of data; incomplete 7-day and 30-day windows remain **Collecting** with their observed duration. Probe rows are retained for 90 days and recovered incidents for 365 days.

SQLite runs in WAL mode at:

```text
/storage/appdata/watchtower/watchtower.db
```

The bind mount survives image rebuilds and container recreation. Its schema contains only `targets`, `probes`, and `incidents`.

### Optional webhook

Set `WATCHTOWER_WEBHOOK_URL` only in the deployment `.env` to receive JSON incident and recovery events. An unset value leaves monitoring fully functional. The URL is never logged or returned to the browser, and `.env` is ignored by Git.

## Frontend

The frontend remains dependency-free HTML, CSS, and JavaScript embedded directly into the Go binary (`Watchtower Homelab`). It avoids heavy build chains and client frameworks while delivering a responsive status-page experience in both light and dark themes.

The UI is organized into four keyboard-accessible tabs (with URL hash sync and `hashchange` support) so operational metrics and infrastructure context do not overlap:

- **Overview:** live host summary (CPU, package temperature, memory, uptime/load) with semantic meter bars and session sparklines (24-point lightweight SVG), tiered storage cards showing used/free capacity, and stack health cards surfaced with 30-day uptime and latency.
- **Services:** single source of truth for live Docker stack status, resource sums, and expandable component cards for multi-container stacks.
- **Availability:** HTTP/HTTPS endpoint status with HTTP code badges, color-coded latency pills, 24h/7d/30d uptime mini-bars with sample counts, and 30-day incident history.
- **Architecture:** server-focused showcase covering host profile, encrypted ingress traffic flow, physical storage tiers (NVMe / SATA SSD / HDD), and operational/hardening practices—without exposing internal network names, container IDs, or private services.

Additional UX details:

- **Theme switcher:** `Auto / Dark / Light` toggle placed in the tab bar (persisted in `localStorage`) respecting OS preferences by default.
- **Smart polling:** eight-second polling with a manual refresh button, automatic pause while the browser tab is hidden (`document.visibilityState`), skeleton placeholders on initial load, and explicit stale/unavailable states when an API endpoint fails.
- **Accessibility & motion:** semantic landmarks, `aria-*` tab/accordion wiring, WCAG AA text contrast, `:focus-visible` outlines, and full `prefers-reduced-motion` support.

## Development and validation

Go 1.24 or newer:

```sh
gofmt -w ./cmd ./internal
go test ./...
go vet ./...
docker build --target verify -t watchtower:verify .
docker build -t watchtower:local .
docker compose config --quiet
```

The multi-stage Dockerfile repeats formatting, unit tests, vetting, and static binary compilation. No database, environment file, or generated secret enters the image.

## Deployment and updates

Production Compose lives at `/srv/stacks/watchtower/compose.yml`; persistent state lives at `/storage/appdata/watchtower` with UID/GID 1000 ownership.

```sh
docker build -t watchtower:local /home/pradanain/projects/watchtower
docker compose -f /srv/stacks/watchtower/compose.yml config --quiet
docker compose -f /srv/stacks/watchtower/compose.yml up -d --no-deps collector monitor web
docker compose -f /srv/stacks/watchtower/compose.yml ps
```

Only the Watchtower services should be recreated for an update. Do not restart Drive, Portofolio, Traefik, or Cloudflared.

Useful logs:

```sh
docker compose -f /srv/stacks/watchtower/compose.yml logs --tail=100 web collector monitor
docker inspect --format '{{json .State.Health}}' watchtower-web watchtower-collector watchtower-monitor
```

For rollback, retag the previous known-good Watchtower image as `watchtower:local`, restore the matching Compose file if it changed, and recreate only `collector`, `monitor`, and `web`. The database bind mount is unchanged.

## Database backup

Use SQLite's online backup command while the monitor is running:

```sh
sqlite3 /storage/appdata/watchtower/watchtower.db ".backup '/backup/databases/watchtower.db'"
```

Alternatively, stop only `watchtower-monitor` briefly before copying the database. Do not copy only the main database file while WAL writes are active.

## Public security

Browser-facing responses use explicit Go models and a proxy decoder that rejects unknown fields. They do not expose target URLs, internal or Tailscale IPs, MAC addresses, Docker IDs/labels/networks, environment variables, commands, mount sources, socket paths, credentials, secrets, serials, UUIDs, WWNs, or machine IDs. Storage mount paths are not part of the public response.

Static responses set a restrictive Content Security Policy, deny framing, use same-origin opener isolation, disable sensitive browser permissions, and allow no mutating API methods. Never commit `.env`, SQLite/WAL/SHM files, debug output, or generated secrets.

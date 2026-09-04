"use strict";

const POLL_MS = 8000;
const allowedStates = new Set([
  "operational", "attention", "unavailable", "online", "offline",
  "running", "healthy", "unhealthy", "starting", "restarting",
  "paused", "exited", "dead", "missing", "neutral"
]);

const byId = (id) => document.getElementById(id);
const text = (id, value) => { byId(id).textContent = value; };

function stateClass(value) {
  return allowedStates.has(value) ? value : "neutral";
}

function formatPercent(value) {
  return typeof value === "number" && Number.isFinite(value) ? `${value.toFixed(1)}%` : "Unavailable";
}

function formatTemp(value) {
  return typeof value === "number" && Number.isFinite(value) ? `${value.toFixed(1)}°C` : "Unavailable";
}

function formatBytes(value) {
  if (typeof value !== "number" || !Number.isFinite(value)) return "Unavailable";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let size = value;
  let unit = 0;
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024;
    unit += 1;
  }
  const digits = unit >= 3 ? 1 : 0;
  return `${size.toFixed(digits)} ${units[unit]}`;
}

function formatDuration(seconds) {
  if (typeof seconds !== "number" || seconds < 0) return "Unavailable";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  return `${minutes}m`;
}

function statusDot(state) {
  const dot = document.createElement("span");
  dot.className = `status-dot ${stateClass(state)}`;
  dot.setAttribute("aria-hidden", "true");
  return dot;
}

function renderOverall(overall) {
  const state = stateClass(overall?.state);
  byId("overall-dot").className = `status-dot ${state}`;
  text("overall-message", overall?.message || "Status unavailable");
}

function renderSystem(system) {
  text("cpu-value", formatPercent(system.cpu_percent));
  text("temperature-value", formatTemp(system.cpu_temperature_c));
  text("memory-value", formatPercent(system.memory?.percent));
  text("memory-detail", `${formatBytes(system.memory?.used_bytes)} of ${formatBytes(system.memory?.total_bytes)}`);
  text("uptime-value", formatDuration(system.uptime_seconds));
  text("load-value", `Load ${system.load_average.one.toFixed(2)} · ${system.load_average.five.toFixed(2)} · ${system.load_average.fifteen.toFixed(2)}`);
  text("hostname", system.hostname || "Hostname unavailable");
  text("os-name", system.os || "OS unavailable");
  text("swap-value", system.swap?.total_bytes > 0 ? `Swap ${formatPercent(system.swap.percent)}` : "Swap not configured");
}

function renderStorage(items) {
  const grid = byId("storage-grid");
  grid.replaceChildren();
  for (const item of items) {
    const card = document.createElement("article");
    card.className = "storage-card";

    const top = document.createElement("div");
    top.className = "storage-top";
    const identity = document.createElement("div");
    const name = document.createElement("span");
    name.className = "storage-name";
    name.textContent = item.name;
    const mount = document.createElement("span");
    mount.className = "storage-mount";
    mount.textContent = item.mount;
    identity.append(name, mount);
    const percent = document.createElement("span");
    percent.className = "storage-percent";
    percent.textContent = formatPercent(item.percent);
    top.append(identity, percent);

    const progress = document.createElement("progress");
    progress.max = 100;
    progress.value = Math.max(0, Math.min(100, item.percent || 0));
    progress.setAttribute("aria-label", `${item.name} used capacity`);

    const detail = document.createElement("div");
    detail.className = "storage-detail";
    const capacity = document.createElement("span");
    capacity.textContent = `${formatBytes(item.used_bytes)} used · ${formatBytes(item.available_bytes)} free`;
    const temperature = document.createElement("span");
    temperature.textContent = formatTemp(item.temperature_c);
    detail.append(capacity, temperature);
    card.append(top, progress, detail);
    grid.append(card);
  }
}

function renderServices(services) {
  const body = byId("services-body");
  body.replaceChildren();
  for (const service of services) {
    const row = document.createElement("tr");
    const nameCell = document.createElement("td");
    nameCell.className = "service-name";
    nameCell.textContent = service.name;
    const restarts = document.createElement("span");
    restarts.className = "service-restarts";
    restarts.textContent = `${service.restart_count} restart${service.restart_count === 1 ? "" : "s"}`;
    nameCell.append(restarts);

    const statusCell = document.createElement("td");
    const status = document.createElement("span");
    status.className = "status-cell";
    status.append(statusDot(service.health === "unhealthy" ? "unhealthy" : service.state));
    const statusCopy = document.createElement("span");
    statusCopy.textContent = service.state;
    if (service.health && service.health !== "not configured") {
      const health = document.createElement("span");
      health.className = "health-copy";
      health.textContent = ` · ${service.health}`;
      statusCopy.append(health);
    }
    status.append(statusCopy);
    statusCell.append(status);

    const uptime = document.createElement("td");
    uptime.className = "number-cell";
    uptime.textContent = service.state === "running" ? formatDuration(service.uptime_seconds) : "—";
    const cpu = document.createElement("td");
    cpu.className = "number-cell";
    cpu.textContent = formatPercent(service.cpu_percent);
    const memory = document.createElement("td");
    memory.className = "number-cell";
    memory.textContent = service.memory_bytes === null ? "Unavailable" : formatBytes(service.memory_bytes);
    row.append(nameCell, statusCell, uptime, cpu, memory);
    body.append(row);
  }
}

function renderNetwork(network) {
  const list = byId("network-list");
  list.replaceChildren();
  for (const [name, value] of [["Ethernet", network.ethernet], ["Tailscale", network.tailscale], ["Cloudflared", network.cloudflared]]) {
    const row = document.createElement("div");
    const term = document.createElement("dt");
    term.textContent = name;
    const detail = document.createElement("dd");
    detail.append(statusDot(value.state), document.createTextNode(value.detail));
    row.append(term, detail);
    list.append(row);
  }
}

async function refresh() {
  try {
    const response = await fetch("/api/snapshot", { cache: "no-store", headers: { Accept: "application/json" } });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const snapshot = await response.json();
    renderOverall(snapshot.overall);
    renderSystem(snapshot.system);
    renderStorage(snapshot.storage);
    renderServices(snapshot.services);
    renderNetwork(snapshot.network);
    const generated = new Date(snapshot.generated_at);
    text("freshness", `Updated ${generated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`);
    text("connection-state", `Connected · ${snapshot.cache_seconds}s cache`);
  } catch (error) {
    byId("overall-dot").className = "status-dot unavailable";
    text("overall-message", "Dashboard data unavailable");
    text("connection-state", "Connection interrupted");
    console.error("Watchtower refresh failed", error);
  }
}

refresh();
window.setInterval(refresh, POLL_MS);

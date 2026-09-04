"use strict";

const POLL_MS = 8000;
const allowedStates = new Set([
  "operational", "attention", "unavailable",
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

function renderOverall(services) {
  let state = "operational";
  let message = "All systems operational";
  if (services.some((service) => service.state !== "running" || ["unhealthy", "unavailable"].includes(service.health))) {
    state = "unavailable";
    message = "Service unavailable";
  } else if (services.some((service) => service.health === "starting")) {
    state = "attention";
    message = "Attention required";
  }
  byId("overall-dot").className = `status-dot ${state}`;
  text("overall-message", message);
}

function renderSystem(system) {
  text("cpu-value", formatPercent(system.cpu_percent));
  text("temperature-value", formatTemp(system.cpu_temperature_c));
  text("memory-value", formatPercent(system.memory?.percent));
  text("memory-detail", `${formatBytes(system.memory?.used_bytes)} of ${formatBytes(system.memory?.total_bytes)}`);
  text("uptime-value", formatDuration(system.uptime_seconds));
  text("load-value", `Load ${system.load_average.one.toFixed(2)} · ${system.load_average.five.toFixed(2)} · ${system.load_average.fifteen.toFixed(2)}`);
}

function renderStorage(items) {
  const grid = byId("storage-grid");
  grid.replaceChildren();
  for (const item of items) {
    const card = document.createElement("article");
    card.className = "storage-card";

    const top = document.createElement("div");
    top.className = "storage-top";
    const name = document.createElement("span");
    name.className = "storage-name";
    name.textContent = item.name;
    const percent = document.createElement("span");
    percent.className = "storage-percent";
    percent.textContent = formatPercent(item.percent);
    top.append(name, percent);

    const progress = document.createElement("progress");
    progress.max = 100;
    progress.value = Math.max(0, Math.min(100, item.percent || 0));
    progress.setAttribute("aria-label", `${item.name} used capacity`);

    const detail = document.createElement("div");
    detail.className = "storage-detail";
    detail.textContent = `${formatBytes(item.used_bytes)} used of ${formatBytes(item.total_bytes)}`;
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

    const cpu = document.createElement("td");
    cpu.className = "number-cell";
    cpu.textContent = formatPercent(service.cpu_percent);
    const memory = document.createElement("td");
    memory.className = "number-cell";
    memory.textContent = service.memory_bytes === null ? "Unavailable" : formatBytes(service.memory_bytes);
    row.append(nameCell, statusCell, cpu, memory);
    body.append(row);
  }
}

async function refresh() {
  try {
    const response = await fetch("/api/snapshot", { cache: "no-store", headers: { Accept: "application/json" } });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const snapshot = await response.json();
    renderOverall(snapshot.services);
    renderSystem(snapshot.system);
    renderStorage(snapshot.storage);
    renderServices(snapshot.services);
    const updated = new Date();
    text("freshness", `Updated ${updated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`);
    text("connection-state", "Connected");
  } catch (error) {
    byId("overall-dot").className = "status-dot unavailable";
    text("overall-message", "Dashboard data unavailable");
    text("connection-state", "Connection interrupted");
    console.error("Watchtower refresh failed", error);
  }
}

refresh();
window.setInterval(refresh, POLL_MS);

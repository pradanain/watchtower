"use strict";

const POLL_MS = 8000;
const allowedStates = new Set([
  "operational", "attention", "unavailable", "running", "healthy",
  "unhealthy", "down", "up", "degraded", "neutral"
]);

const byId = (id) => document.getElementById(id);
const text = (id, value) => { byId(id).textContent = value; };
let currentServices = [];
let currentAvailability = [];
let snapshotAvailable = false;
let availabilityAvailable = false;

function stateClass(value) {
  const normalized = String(value || "neutral").toLowerCase();
  return allowedStates.has(normalized) ? normalized : "neutral";
}

function formatPercent(value) {
  return typeof value === "number" && Number.isFinite(value) ? `${value.toFixed(1)}%` : "Unavailable";
}

function formatUptimePercent(value) {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  if (value === 100 || value === 0) return `${value.toFixed(0)}%`;
  return `${value.toFixed(2)}%`;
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
  if (minutes > 0) return `${minutes}m`;
  return "<1m";
}

function formatDate(value) {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "—";
  return parsed.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function statusDot(state) {
  const dot = document.createElement("span");
  dot.className = `status-dot ${stateClass(state)}`;
  dot.setAttribute("aria-hidden", "true");
  return dot;
}

function dockerStatus(service) {
  if (service.state !== "running") return { label: "Down", state: "down" };
  if (service.health === "healthy") return { label: "Healthy", state: "healthy" };
  if (service.health === "unhealthy") return { label: "Unhealthy", state: "unhealthy" };
  return { label: "Running", state: "running" };
}

function renderOverall() {
  const dockerProblem = currentServices.some((service) => ["Down", "Unhealthy"].includes(dockerStatus(service).label));
  const endpointProblem = currentAvailability.some((target) => target.status === "Down");
  const attention = currentAvailability.some((target) => target.status === "Degraded");
  let state = "operational";
  let message = "All systems operational";
  if (!snapshotAvailable && !availabilityAvailable) {
    state = "unavailable";
    message = "Dashboard data unavailable";
  } else if (!snapshotAvailable || !availabilityAvailable) {
    state = "attention";
    message = "Monitoring data partial";
  } else if (dockerProblem || endpointProblem) {
    state = "unavailable";
    message = "Service unavailable";
  } else if (attention) {
    state = "attention";
    message = "Endpoint verification pending";
  }
  byId("overall-dot").className = `status-dot ${state}`;
  text("overall-message", message);
}

function renderSystem(system) {
  const cpuSpec = system.cpu_cores > 0 && system.cpu_threads > 0 ? `${system.cpu_cores}C / ${system.cpu_threads}T` : "Core topology unavailable";
  text("cpu-model", system.cpu_model || "CPU identity unavailable");
  text("cpu-value", `${formatPercent(system.cpu_percent)} · ${cpuSpec}`);
  text("temperature-value", formatTemp(system.cpu_temperature_c));
  text("memory-value", formatPercent(system.memory?.percent));
  const memoryType = system.memory_type || "Memory type unavailable";
  text("memory-detail", `${formatBytes(system.memory?.used_bytes)} / ${formatBytes(system.memory?.total_bytes)} · ${memoryType}`);
  text("uptime-value", formatDuration(system.uptime_seconds));
  const load = system.load_average || {};
  text("load-value", `Load ${Number(load.one || 0).toFixed(2)} · ${Number(load.five || 0).toFixed(2)} · ${Number(load.fifteen || 0).toFixed(2)}`);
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

    const hardware = document.createElement("span");
    hardware.className = "storage-hardware";
    hardware.textContent = item.hardware || "Hardware identity unavailable";
    const mount = document.createElement("span");
    mount.className = "storage-mount";
    mount.textContent = item.mount_point || "—";

    const progress = document.createElement("progress");
    progress.max = 100;
    progress.value = Math.max(0, Math.min(100, item.percent || 0));
    progress.setAttribute("aria-label", `${item.name} used capacity`);

    const detail = document.createElement("div");
    detail.className = "storage-detail";
    detail.textContent = `${formatBytes(item.used_bytes)} / ${formatBytes(item.total_bytes)}`;
    card.append(top, hardware, mount, progress, detail);
    grid.append(card);
  }
}

function endpointForService(name) {
  return currentAvailability.find((target) => target.name === name);
}

function appendStatus(cell, label, state) {
  const status = document.createElement("span");
  status.className = "status-cell";
  status.append(statusDot(state));
  const copy = document.createElement("span");
  copy.textContent = label;
  status.append(copy);
  cell.append(status);
}

function renderServices(services) {
  currentServices = services;
  const body = byId("services-body");
  body.replaceChildren();
  for (const service of services) {
    const row = document.createElement("tr");
    const nameCell = document.createElement("td");
    nameCell.className = "service-name";
    nameCell.textContent = service.name;

    const statusCell = document.createElement("td");
    const status = dockerStatus(service);
    appendStatus(statusCell, status.label, status.state);

    const endpointCell = document.createElement("td");
    const endpoint = endpointForService(service.name);
    if (endpoint) appendStatus(endpointCell, endpoint.status, endpoint.status);
    else endpointCell.textContent = "—";

    const cpu = document.createElement("td");
    cpu.className = "number-cell";
    cpu.textContent = formatPercent(service.cpu_percent);
    const memory = document.createElement("td");
    memory.className = "number-cell";
    memory.textContent = service.memory_bytes === null ? "Unavailable" : formatBytes(service.memory_bytes);
    row.append(nameCell, statusCell, endpointCell, cpu, memory);
    body.append(row);
  }
}

function uptimeCell(windowData) {
  const cell = document.createElement("td");
  cell.className = "uptime-cell number-cell";
  const value = document.createElement("span");
  value.textContent = formatUptimePercent(windowData?.percent);
  cell.append(value);
  if (windowData?.percent !== null && !windowData?.complete) {
    const coverage = document.createElement("small");
    coverage.textContent = `${formatDuration(windowData.observed_seconds)} observed`;
    cell.append(coverage);
  }
  return cell;
}

function renderAvailability(snapshot) {
  currentAvailability = Array.isArray(snapshot.targets) ? snapshot.targets : [];
  const body = byId("availability-body");
  body.replaceChildren();
  for (const target of currentAvailability) {
    const row = document.createElement("tr");
    const name = document.createElement("td");
    name.className = "service-name";
    name.textContent = target.name;
    const status = document.createElement("td");
    appendStatus(status, target.status, target.status);
    if (target.status_code !== null) status.title = `Latest HTTP status: ${target.status_code}`;
    const latency = document.createElement("td");
    latency.className = "number-cell";
    latency.textContent = typeof target.latency_ms === "number" ? `${target.latency_ms} ms` : "—";
    row.append(name, status, latency, uptimeCell(target.uptime_24h), uptimeCell(target.uptime_7d), uptimeCell(target.uptime_30d));
    body.append(row);
  }
  if (currentAvailability.length === 0) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = 6;
    cell.className = "empty-row";
    cell.textContent = "No configured availability targets";
    row.append(cell);
    body.append(row);
  }
  renderIncidents(snapshot.incidents || []);
  renderServices(currentServices);
  renderOverall();
  const generated = new Date(snapshot.generated_at);
  text("availability-freshness", Number.isNaN(generated.getTime()) ? "Probe data available" : `Probe data ${generated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`);
}

function renderIncidents(incidents) {
  const body = byId("incidents-body");
  body.replaceChildren();
  if (incidents.length === 0) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = 4;
    cell.className = "empty-row";
    cell.textContent = "No incidents in the last 30 days";
    row.append(cell);
    body.append(row);
    return;
  }
  for (const incident of incidents) {
    const row = document.createElement("tr");
    const name = document.createElement("td");
    name.className = "service-name";
    name.textContent = incident.name;
    const started = document.createElement("td");
    started.textContent = formatDate(incident.started_at);
    const duration = document.createElement("td");
    const liveDuration = incident.status === "ongoing" ? Math.max(0, (Date.now() - new Date(incident.started_at).getTime()) / 1000) : incident.duration_seconds;
    duration.textContent = formatDuration(liveDuration);
    const recovery = document.createElement("td");
    recovery.textContent = incident.status === "ongoing" ? "Ongoing" : formatDate(incident.recovered_at);
    row.append(name, started, duration, recovery);
    body.append(row);
  }
}

async function fetchJSON(path) {
  const response = await fetch(path, { cache: "no-store", headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

async function refresh() {
  const results = await Promise.allSettled([fetchJSON("/api/snapshot"), fetchJSON("/api/availability")]);
  snapshotAvailable = results[0].status === "fulfilled";
  availabilityAvailable = results[1].status === "fulfilled";
  if (results[0].status === "fulfilled") {
    const snapshot = results[0].value;
    renderSystem(snapshot.system);
    renderStorage(snapshot.storage);
    renderServices(snapshot.services);
    const updated = new Date();
    text("freshness", `Updated ${updated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`);
  }
  if (results[1].status === "fulfilled") renderAvailability(results[1].value);
  if (results.every((result) => result.status === "fulfilled")) {
    text("connection-state", "Connected");
  } else {
    text("connection-state", "Partial data unavailable");
  }
  renderOverall();
}

refresh();
window.setInterval(refresh, POLL_MS);

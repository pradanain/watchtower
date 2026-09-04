"use strict";

const POLL_MS = 8000;
const PARTIAL_24H_MIN_SECONDS = 60 * 60;
const CRITICAL_STACKS = new Set(["Drive", "Portofolio", "Watchtower"]);
const allowedStates = new Set([
  "operational", "attention", "unavailable", "running", "healthy",
  "unhealthy", "down", "up", "degraded", "neutral", "good", "warm",
  "hot", "critical"
]);

const byId = (id) => document.getElementById(id);
const text = (id, value) => { byId(id).textContent = value; };
let currentStacks = [];
let currentAvailability = [];
let snapshotAvailable = false;
let availabilityAvailable = false;
const expandedStacks = new Set();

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

function appendStatus(cell, label, state) {
  const status = document.createElement("span");
  status.className = "status-cell";
  status.append(statusDot(state));
  const copy = document.createElement("span");
  copy.textContent = label;
  status.append(copy);
  cell.append(status);
}

function renderOverall() {
  const criticalStacks = currentStacks.filter((stack) => CRITICAL_STACKS.has(stack.name));
  const stackDown = criticalStacks.some((stack) => ["Down", "Unhealthy"].includes(stack.status));
  const stackAttention = criticalStacks.some((stack) => stack.status === "Degraded");
  const endpointDown = currentAvailability.some((target) => target.status === "Down");
  const endpointAttention = currentAvailability.some((target) => target.status === "Degraded");
  let state = "operational";
  let message = "All systems operational";
  if (!snapshotAvailable && !availabilityAvailable) {
    state = "unavailable";
    message = "Dashboard data unavailable";
  } else if (!snapshotAvailable || !availabilityAvailable) {
    state = "attention";
    message = "Monitoring data partial";
  } else if (stackDown || endpointDown) {
    state = "unavailable";
    message = "Service unavailable";
  } else if (stackAttention || endpointAttention) {
    state = "attention";
    message = "Attention required";
  }
  byId("overall-dot").className = `status-dot ${state}`;
  text("overall-message", message);
}

function renderSystem(system) {
  const cpuSpec = system.cpu_cores > 0 && system.cpu_threads > 0 ? `${system.cpu_cores}C / ${system.cpu_threads}T` : "Core topology unavailable";
  text("cpu-value", formatPercent(system.cpu_percent));
  text("cpu-detail", `${system.cpu_model || "CPU identity unavailable"} · ${cpuSpec}`);
  text("temperature-value", formatTemp(system.cpu_temperature_c));
  const thermal = system.cpu_thermal_state || "Unavailable";
  const thermalNode = byId("temperature-state");
  thermalNode.textContent = thermal;
  thermalNode.className = `thermal-state ${stateClass(thermal)}`;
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
    const percent = document.createElement("strong");
    percent.className = "storage-percent";
    percent.textContent = formatPercent(item.percent);
    top.append(name, percent);
    const hardware = document.createElement("span");
    hardware.className = "storage-hardware";
    hardware.textContent = item.hardware || "Hardware identity unavailable";
    const progress = document.createElement("progress");
    progress.max = 100;
    progress.value = Math.max(0, Math.min(100, item.percent || 0));
    progress.setAttribute("aria-label", `${item.name}: ${formatPercent(item.percent)} used`);
    const detail = document.createElement("div");
    detail.className = "storage-detail";
    detail.textContent = `${formatBytes(item.used_bytes)} / ${formatBytes(item.total_bytes)}`;
    card.append(top, hardware, progress, detail);
    grid.append(card);
  }
}

function endpointForStack(name) {
  return currentAvailability.find((target) => target.name === name);
}

function setCellLabel(cell, label) {
  cell.dataset.label = label;
  return cell;
}

function renderStacks(stacks) {
  currentStacks = Array.isArray(stacks) ? stacks : [];
  const body = byId("stacks-body");
  body.replaceChildren();
  currentStacks.forEach((stack, index) => {
    const components = Array.isArray(stack.components) ? stack.components : [];
    const expandable = components.length > 0;
    const row = document.createElement("tr");
    row.className = "stack-row";
    const nameCell = setCellLabel(document.createElement("td"), "Stack");
    nameCell.classList.add("stack-name");
    if (expandable) {
      const detailID = `stack-detail-${index}`;
      const toggle = document.createElement("button");
      toggle.className = "stack-toggle";
      toggle.type = "button";
      toggle.setAttribute("aria-expanded", "false");
      toggle.setAttribute("aria-controls", detailID);
      const label = document.createElement("span");
      label.textContent = stack.name;
      const chevron = document.createElement("span");
      chevron.className = "chevron";
      chevron.textContent = "⌄";
      chevron.setAttribute("aria-hidden", "true");
      toggle.append(label, chevron);
      nameCell.append(toggle);
      toggle.addEventListener("click", () => {
        const detail = byId(detailID);
        const expanded = toggle.getAttribute("aria-expanded") === "true";
        toggle.setAttribute("aria-expanded", String(!expanded));
        detail.hidden = expanded;
        if (expanded) expandedStacks.delete(stack.name);
        else expandedStacks.add(stack.name);
      });
    } else {
      nameCell.textContent = stack.name;
    }
    const statusCell = setCellLabel(document.createElement("td"), "Status");
    appendStatus(statusCell, stack.status, stack.status);
    const endpointCell = setCellLabel(document.createElement("td"), "Endpoint");
    const endpoint = endpointForStack(stack.name);
    if (endpoint) appendStatus(endpointCell, endpoint.status, endpoint.status);
    else endpointCell.textContent = "—";
    const cpu = setCellLabel(document.createElement("td"), "CPU");
    cpu.classList.add("number-cell");
    cpu.textContent = formatPercent(stack.cpu_percent);
    const memory = setCellLabel(document.createElement("td"), "Memory");
    memory.classList.add("number-cell");
    memory.textContent = stack.memory_bytes === null ? "Unavailable" : formatBytes(stack.memory_bytes);
    row.append(nameCell, statusCell, endpointCell, cpu, memory);
    body.append(row);

    if (expandable) {
      const detailRow = document.createElement("tr");
      detailRow.className = "stack-detail-row";
      detailRow.id = `stack-detail-${index}`;
      detailRow.hidden = !expandedStacks.has(stack.name);
      const toggle = nameCell.querySelector(".stack-toggle");
      toggle.setAttribute("aria-expanded", String(expandedStacks.has(stack.name)));
      const detailCell = document.createElement("td");
      detailCell.colSpan = 5;
      const list = document.createElement("ul");
      list.className = "component-list";
      for (const component of components) {
        const item = document.createElement("li");
        const componentName = document.createElement("span");
        componentName.textContent = component.name;
        const componentStatus = document.createElement("span");
        appendStatus(componentStatus, component.status, component.status);
        item.append(componentName, componentStatus);
        list.append(item);
      }
      detailCell.append(list);
      detailRow.append(detailCell);
      body.append(detailRow);
    }
  });
  if (currentStacks.length === 0) {
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.colSpan = 5;
    cell.className = "empty-row";
    cell.textContent = "No stack metrics available";
    row.append(cell);
    body.append(row);
  }
  renderStackSummary();
  renderOverall();
}

function renderStackSummary() {
  const summary = byId("stack-summary");
  summary.replaceChildren();
  for (const name of CRITICAL_STACKS) {
    const stack = currentStacks.find((item) => item.name === name);
    const item = document.createElement("article");
    item.className = "stack-summary-item";
    const label = document.createElement("strong");
    label.textContent = name;
    const state = document.createElement("span");
    appendStatus(state, stack?.status || "Unavailable", stack?.status || "Unavailable");
    item.append(label, state);
    summary.append(item);
  }
}

function uptimeCell(windowData, windowName) {
  const cell = setCellLabel(document.createElement("td"), windowName);
  cell.classList.add("uptime-cell", "number-cell");
  const value = document.createElement("span");
  const observed = Number(windowData?.observed_seconds || 0);
  const showPartial24H = windowName === "24h" && observed >= PARTIAL_24H_MIN_SECONDS;
  value.textContent = windowData?.complete || showPartial24H ? formatUptimePercent(windowData?.percent) : "Collecting";
  cell.append(value);
  if (!windowData?.complete && observed > 0) {
    const coverage = document.createElement("small");
    coverage.textContent = `${formatDuration(observed)} observed`;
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
    const name = setCellLabel(document.createElement("td"), "Service");
    name.classList.add("service-name");
    name.textContent = target.name;
    const status = setCellLabel(document.createElement("td"), "Status");
    appendStatus(status, target.status, target.status);
    if (target.status_code !== null) status.title = `Latest HTTP status: ${target.status_code}`;
    const latency = setCellLabel(document.createElement("td"), "Latency");
    latency.classList.add("number-cell");
    latency.textContent = typeof target.latency_ms === "number" ? `${target.latency_ms} ms` : "—";
    row.append(name, status, latency, uptimeCell(target.uptime_24h, "24h"), uptimeCell(target.uptime_7d, "7d"), uptimeCell(target.uptime_30d, "30d"));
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
  renderStacks(currentStacks);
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
    const name = setCellLabel(document.createElement("td"), "Service");
    name.classList.add("service-name");
    name.textContent = incident.name;
    const started = setCellLabel(document.createElement("td"), "Started");
    started.textContent = formatDate(incident.started_at);
    const duration = setCellLabel(document.createElement("td"), "Duration");
    const liveDuration = incident.status === "ongoing" ? Math.max(0, (Date.now() - new Date(incident.started_at).getTime()) / 1000) : incident.duration_seconds;
    duration.textContent = formatDuration(liveDuration);
    const recovery = setCellLabel(document.createElement("td"), "Recovery");
    recovery.textContent = incident.status === "ongoing" ? "Ongoing" : formatDate(incident.recovered_at);
    row.append(name, started, duration, recovery);
    body.append(row);
  }
}

function activateTab(button, updateHash = true) {
  for (const tab of document.querySelectorAll('[role="tab"]')) {
    const selected = tab === button;
    tab.setAttribute("aria-selected", String(selected));
    tab.tabIndex = selected ? 0 : -1;
    byId(tab.getAttribute("aria-controls")).hidden = !selected;
  }
  if (updateHash) history.replaceState(null, "", `#${button.dataset.tab}`);
}

function configureTabs() {
  const tabs = Array.from(document.querySelectorAll('[role="tab"]'));
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => activateTab(tab));
    tab.addEventListener("keydown", (event) => {
      let next = index;
      if (event.key === "ArrowRight") next = (index + 1) % tabs.length;
      else if (event.key === "ArrowLeft") next = (index - 1 + tabs.length) % tabs.length;
      else if (event.key === "Home") next = 0;
      else if (event.key === "End") next = tabs.length - 1;
      else return;
      event.preventDefault();
      tabs[next].focus();
      activateTab(tabs[next]);
    });
  });
  const requested = location.hash.slice(1);
  const initial = tabs.find((tab) => tab.dataset.tab === requested);
  if (initial) activateTab(initial, false);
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
    renderStacks(snapshot.stacks);
    const updated = new Date();
    text("freshness", `Updated ${updated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`);
  }
  if (results[1].status === "fulfilled") renderAvailability(results[1].value);
  renderOverall();
}

configureTabs();
refresh();
window.setInterval(refresh, POLL_MS);

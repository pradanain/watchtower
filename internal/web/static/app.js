"use strict";

const POLL_MS = 8000;
const PARTIAL_24H_MIN_SECONDS = 60 * 60;
const MAX_SPARKLINE_POINTS = 24;
const THEME_KEY = "watchtower-theme";
const THEME_ORDER = ["system", "dark", "light"];
const THEME_META = {
  system: { icon: "◐", label: "Auto", title: "Theme: System" },
  dark: { icon: "☾", label: "Dark", title: "Theme: Dark" },
  light: { icon: "☀", label: "Light", title: "Theme: Light" }
};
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
let hasSnapshotEver = false;
let hasAvailabilityEver = false;
let lastSnapshotAt = null;
let lastAvailabilityAt = null;
let isRefreshing = false;
const expandedStacks = new Set();
const sparklineHistory = { cpu: [], temperature: [] };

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

function appendStatus(cell, label, state, httpCode = null) {
  const status = document.createElement("span");
  status.className = "status-cell";
  status.append(statusDot(state));
  const copy = document.createElement("span");
  copy.textContent = label;
  status.append(copy);
  if (typeof httpCode === "number") {
    const code = document.createElement("span");
    code.className = "http-code";
    code.textContent = String(httpCode);
    status.append(code);
  }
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

function setMeter(id, percent, state) {
  const node = byId(id);
  if (!node) return;
  const clamped = typeof percent === "number" && Number.isFinite(percent)
    ? Math.max(0, Math.min(100, percent))
    : 0;
  node.style.width = `${clamped.toFixed(1)}%`;
  node.className = stateClass(state);
}

function usageState(percent) {
  if (typeof percent !== "number" || !Number.isFinite(percent)) return "neutral";
  if (percent >= 90) return "critical";
  if (percent >= 75) return "hot";
  if (percent >= 55) return "warm";
  return "good";
}

function latencyState(ms) {
  if (typeof ms !== "number" || !Number.isFinite(ms)) return "neutral";
  if (ms >= 800) return "critical";
  if (ms >= 350) return "warm";
  return "good";
}

function pushSparkline(key, value) {
  if (typeof value !== "number" || !Number.isFinite(value)) return;
  const series = sparklineHistory[key];
  series.push(value);
  if (series.length > MAX_SPARKLINE_POINTS) series.shift();
}

function renderSparkline(id, values, state, bounds = null) {
  const svg = byId(id);
  if (!svg) return;
  svg.replaceChildren();
  if (!values || values.length < 2) return;
  const width = 64;
  const height = 20;
  const pad = 2;
  const minVal = bounds ? bounds.min : Math.min(...values);
  const maxVal = bounds ? bounds.max : Math.max(...values);
  const span = Math.max(maxVal - minVal, 1);
  const stepX = (width - pad * 2) / (values.length - 1);
  const points = values.map((val, idx) => {
    const x = pad + idx * stepX;
    const norm = Math.max(0, Math.min(1, (val - minVal) / span));
    const y = height - pad - norm * (height - pad * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  const line = document.createElementNS("http://www.w3.org/2000/svg", "polyline");
  line.setAttribute("points", points.join(" "));
  line.setAttribute("fill", "none");
  line.setAttribute("class", `sparkline-stroke ${stateClass(state)}`);
  svg.append(line);
}

function renderSystem(system) {
  const cpuSpec = system.cpu_cores > 0 && system.cpu_threads > 0 ? `${system.cpu_cores}C / ${system.cpu_threads}T` : "Core topology unavailable";
  const cpuState = usageState(system.cpu_percent);
  text("cpu-value", formatPercent(system.cpu_percent));
  text("cpu-detail", `${system.cpu_model || "CPU identity unavailable"} · ${cpuSpec}`);
  setMeter("cpu-meter", system.cpu_percent, cpuState);
  pushSparkline("cpu", system.cpu_percent);
  renderSparkline("cpu-sparkline", sparklineHistory.cpu, cpuState, { min: 0, max: Math.max(25, ...sparklineHistory.cpu) });

  text("temperature-value", formatTemp(system.cpu_temperature_c));
  const thermal = system.cpu_thermal_state || "Unavailable";
  const thermalNode = byId("temperature-state");
  thermalNode.textContent = thermal;
  thermalNode.className = `thermal-state ${stateClass(thermal)}`;
  const tempPercent = typeof system.cpu_temperature_c === "number" && Number.isFinite(system.cpu_temperature_c)
    ? ((system.cpu_temperature_c - 20) / 75) * 100
    : 0;
  setMeter("temperature-meter", tempPercent, thermal);
  pushSparkline("temperature", system.cpu_temperature_c);
  renderSparkline("temperature-sparkline", sparklineHistory.temperature, thermal);

  text("memory-value", formatPercent(system.memory?.percent));
  const memoryType = system.memory_type || "Memory type unavailable";
  text("memory-detail", `${formatBytes(system.memory?.used_bytes)} / ${formatBytes(system.memory?.total_bytes)} · ${memoryType}`);
  setMeter("memory-meter", system.memory?.percent, usageState(system.memory?.percent));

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
    const usedSpan = document.createElement("span");
    usedSpan.textContent = `${formatBytes(item.used_bytes)} / ${formatBytes(item.total_bytes)}`;
    detail.append(usedSpan);
    if (typeof item.total_bytes === "number" && typeof item.used_bytes === "number" && item.total_bytes >= item.used_bytes) {
      const freeSpan = document.createElement("span");
      freeSpan.className = "storage-free";
      freeSpan.textContent = `${formatBytes(item.total_bytes - item.used_bytes)} free`;
      detail.append(freeSpan);
    }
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
    const endpoint = endpointForStack(name);
    const item = document.createElement("article");
    item.className = "stack-summary-item";
    const meta = document.createElement("div");
    meta.className = "stack-summary-meta";
    const label = document.createElement("strong");
    label.textContent = name;
    meta.append(label);
    const parts = [];
    if (typeof endpoint?.latency_ms === "number" && Number.isFinite(endpoint.latency_ms)) {
      parts.push(`${endpoint.latency_ms} ms`);
    }
    const uptime30d = endpoint?.uptime_30d;
    const has30d = Boolean(uptime30d?.complete) && typeof uptime30d?.percent === "number" && Number.isFinite(uptime30d.percent);
    if (has30d) {
      parts.push(`${formatUptimePercent(uptime30d.percent)} 30d`);
    } else if (typeof endpoint?.uptime_24h?.percent === "number" && Number.isFinite(endpoint.uptime_24h.percent) && endpoint.uptime_24h.observed_seconds >= PARTIAL_24H_MIN_SECONDS) {
      parts.push(`${formatUptimePercent(endpoint.uptime_24h.percent)} 24h`);
    }
    if (parts.length > 0) {
      const stats = document.createElement("span");
      stats.className = "stack-summary-stats number-cell";
      stats.textContent = parts.join(" · ");
      meta.append(stats);
    }
    const state = document.createElement("span");
    appendStatus(state, stack?.status || (hasSnapshotEver ? "Unavailable" : "Pending"), stack?.status || "Unavailable");
    item.append(meta, state);
    summary.append(item);
  }
}

function uptimeCell(windowData, windowName) {
  const cell = setCellLabel(document.createElement("td"), windowName);
  cell.classList.add("uptime-cell", "number-cell");
  const stack = document.createElement("div");
  stack.className = "uptime-stack";
  const observed = Number(windowData?.observed_seconds || 0);
  const showPartial24H = windowName === "24h" && observed >= PARTIAL_24H_MIN_SECONDS;
  const hasPercent = Boolean(windowData?.complete || showPartial24H) && typeof windowData?.percent === "number" && Number.isFinite(windowData.percent);
  const value = document.createElement("span");
  value.textContent = hasPercent ? formatUptimePercent(windowData.percent) : "Collecting";
  stack.append(value);
  if (hasPercent) {
    const bar = document.createElement("span");
    bar.className = "uptime-bar";
    bar.setAttribute("aria-hidden", "true");
    const fill = document.createElement("i");
    const pct = Math.max(0, Math.min(100, windowData.percent));
    fill.style.width = `${pct.toFixed(2)}%`;
    fill.className = pct >= 99.5 ? "good" : pct >= 95 ? "warm" : "critical";
    bar.append(fill);
    stack.append(bar);
  }
  const samples = Number(windowData?.samples || 0);
  if (!windowData?.complete && observed > 0) {
    const coverage = document.createElement("small");
    coverage.textContent = `${formatDuration(observed)} observed`;
    stack.append(coverage);
  } else if (samples > 0) {
    const checks = document.createElement("small");
    checks.textContent = `${samples.toLocaleString()} checks`;
    stack.append(checks);
  }
  cell.append(stack);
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
    appendStatus(status, target.status, target.status, target.status_code);
    if (target.last_probe_at) status.title = `Last probe: ${formatDate(target.last_probe_at)}`;
    const latency = setCellLabel(document.createElement("td"), "Latency");
    latency.classList.add("number-cell");
    if (typeof target.latency_ms === "number") {
      const pill = document.createElement("span");
      pill.className = `latency-pill ${latencyState(target.latency_ms)}`;
      pill.textContent = `${target.latency_ms} ms`;
      latency.append(pill);
    } else {
      latency.textContent = "—";
    }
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
  const syncFromHash = () => {
    const requested = location.hash.slice(1);
    const matched = tabs.find((tab) => tab.dataset.tab === requested);
    if (matched) activateTab(matched, false);
  };
  syncFromHash();
  window.addEventListener("hashchange", syncFromHash);
}

function applyTheme(mode) {
  const normalized = THEME_META[mode] ? mode : "system";
  if (normalized === "system") document.documentElement.removeAttribute("data-theme");
  else document.documentElement.setAttribute("data-theme", normalized);
  const meta = THEME_META[normalized];
  const button = byId("theme-toggle");
  if (button) {
    button.title = meta.title;
    button.setAttribute("aria-label", `Color theme: ${meta.label}. Click to switch`);
  }
  const icon = byId("theme-icon");
  if (icon) icon.textContent = meta.icon;
  const label = byId("theme-label");
  if (label) label.textContent = meta.label;
}

function configureTheme() {
  let current = "system";
  try {
    const saved = localStorage.getItem(THEME_KEY);
    if (THEME_META[saved]) current = saved;
  } catch { /* ignore storage errors */ }
  applyTheme(current);
  const button = byId("theme-toggle");
  if (!button) return;
  button.addEventListener("click", () => {
    const nextIndex = (THEME_ORDER.indexOf(current) + 1) % THEME_ORDER.length;
    current = THEME_ORDER[nextIndex];
    try { localStorage.setItem(THEME_KEY, current); } catch { /* ignore */ }
    applyTheme(current);
  });
}

async function fetchJSON(path) {
  const response = await fetch(path, { cache: "no-store", headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

function renderTableMessage(bodyID, colspan, message) {
  const body = byId(bodyID);
  if (!body) return;
  body.replaceChildren();
  const row = document.createElement("tr");
  const cell = document.createElement("td");
  cell.colSpan = colspan;
  cell.className = "empty-row";
  cell.textContent = message;
  row.append(cell);
  body.append(row);
}

function renderSnapshotError() {
  if (hasSnapshotEver) {
    const freshness = byId("freshness");
    freshness.classList.add("is-stale");
    freshness.textContent = `Stale · last updated ${lastSnapshotAt.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`;
    return;
  }
  const freshness = byId("freshness");
  freshness.classList.add("is-stale");
  freshness.textContent = "Snapshot unavailable";
  const storageGrid = byId("storage-grid");
  storageGrid.replaceChildren();
  const empty = document.createElement("div");
  empty.className = "empty-panel";
  empty.textContent = "Storage telemetry unavailable";
  storageGrid.append(empty);
  renderStackSummary();
  renderTableMessage("stacks-body", 5, "Stack metrics unavailable");
}

function renderAvailabilityError() {
  const freshness = byId("availability-freshness");
  freshness.classList.add("is-stale");
  if (hasAvailabilityEver) {
    freshness.textContent = `Stale · last probe ${lastAvailabilityAt.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`;
    return;
  }
  freshness.textContent = "Probe data unavailable";
  renderTableMessage("availability-body", 6, "Availability probe data unavailable");
  renderTableMessage("incidents-body", 4, "Incident history unavailable");
}

async function refresh(manual = false) {
  if (isRefreshing) return;
  isRefreshing = true;
  const button = byId("refresh-button");
  if (button && manual) button.classList.add("spinning");
  try {
    const results = await Promise.allSettled([fetchJSON("/api/snapshot"), fetchJSON("/api/availability")]);
    snapshotAvailable = results[0].status === "fulfilled";
    availabilityAvailable = results[1].status === "fulfilled";
    if (snapshotAvailable) {
      hasSnapshotEver = true;
      lastSnapshotAt = new Date();
      const snapshot = results[0].value;
      renderSystem(snapshot.system);
      renderStorage(snapshot.storage);
      renderStacks(snapshot.stacks);
      const freshness = byId("freshness");
      freshness.classList.remove("is-stale");
      freshness.textContent = `Updated ${lastSnapshotAt.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}`;
    } else {
      renderSnapshotError();
    }
    if (availabilityAvailable) {
      hasAvailabilityEver = true;
      lastAvailabilityAt = new Date();
      byId("availability-freshness").classList.remove("is-stale");
      renderAvailability(results[1].value);
    } else {
      renderAvailabilityError();
    }
    renderOverall();
  } finally {
    isRefreshing = false;
    if (button) window.setTimeout(() => button.classList.remove("spinning"), 320);
  }
}

configureTheme();
configureTabs();
const refreshButton = byId("refresh-button");
if (refreshButton) refreshButton.addEventListener("click", () => refresh(true));
refresh();
window.setInterval(() => {
  if (!document.hidden) refresh();
}, POLL_MS);
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) refresh();
});

"use strict";

const REFRESH_MS = 5000;
const PAGE_LIMIT = 100;
const endpointNames = ["signalRules", "labelRules", "policies", "events", "deliveries"];
const state = Object.fromEntries(endpointNames.map((name) => [name, { list: [], total: 0, error: "" }]));
let refreshTimer;

const byId = (id) => document.getElementById(id);
const text = (value) => String(value ?? "");
const escapeHTML = (value) => text(value).replace(/[&<>'"]/g, (character) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;" })[character]);
const formatTime = (milliseconds) => milliseconds ? new Date(milliseconds).toLocaleString() : "—";
const compactJSON = (value) => JSON.stringify(value ?? {}, null, 2);

function requestHeaders() {
  return { "x-external-user-id": byId("identity").value.trim() };
}

async function api(path) {
  const response = await fetch(path, { headers: requestHeaders(), cache: "no-store" });
  const envelope = await response.json().catch(() => null);
  if (!response.ok || !envelope || envelope.code !== 0) {
    throw new Error(envelope?.message || `HTTP ${response.status}`);
  }
  return envelope.data;
}

function queryPaths() {
  const eventQuery = new URLSearchParams({ limit: PAGE_LIMIT });
  const deliveryQuery = new URLSearchParams({ limit: PAGE_LIMIT });
  for (const id of ["source", "type", "label"]) {
    const value = byId(id).value.trim();
    if (value) eventQuery.append(id, value);
  }
  const status = byId("status").value;
  if (status) deliveryQuery.set("status", status);
  return {
    signalRules: "/v1/signal-rules",
    labelRules: "/v1/label-rules",
    policies: "/v1/action-rules",
    events: `/v1/events?${eventQuery}`,
    deliveries: `/v1/deliveries?${deliveryQuery}`,
  };
}

async function loadEndpoint(name, path) {
  try {
    const data = await api(path);
    state[name] = { list: data.list || [], total: Number(data.total ?? data.list?.length ?? 0), error: "" };
  } catch (error) {
    state[name].error = error instanceof Error ? error.message : "Request failed";
  }
}

const IDENTITY_STORAGE_KEY = "event-hub-identity";

// Toggles the in-page notice that asks the operator for a caller identity.
function showIdentityNotice(visible) {
  byId("identity-notice").hidden = !visible;
}

// Keeps the operator's caller identity in this browser so a reload reuses it.
function rememberIdentity(value) {
  const identity = value.trim();
  try {
    if (identity) window.localStorage.setItem(IDENTITY_STORAGE_KEY, identity);
    else window.localStorage.removeItem(IDENTITY_STORAGE_KEY);
  } catch (error) {
    console.warn("Caller identity could not be remembered", error);
  }
}

// Reads the remembered caller identity, or an empty string when none is stored.
function readRememberedIdentity() {
  try {
    return window.localStorage.getItem(IDENTITY_STORAGE_KEY) || "";
  } catch (error) {
    console.warn("Caller identity could not be read", error);
    return "";
  }
}

// Clears the rendered panels so no earlier identity's data stays on screen.
function resetView() {
  for (const name of endpointNames) state[name] = { list: [], total: 0, error: "" };
  for (const id of ["rules-total", "policies-total", "events-total", "deliveries-total"]) byId(id).textContent = "—";
  for (const id of ["rules-count", "policies-count", "events-count", "deliveries-count"]) byId(id).textContent = "";
  for (const id of ["rules-list", "policies-list", "events-list", "deliveries-list"]) byId(id).innerHTML = "";
  for (const panel of ["rules", "policies", "events", "deliveries"]) showError(panel, "");
}

async function refresh() {
  const identity = byId("identity").value.trim();
  if (!identity) {
    byId("refresh-status").textContent = "Enter a caller identity to load data";
    byId("live-dot").className = "live-dot";
    showIdentityNotice(true);
    resetView();
    return;
  }
  showIdentityNotice(false);
  byId("refresh-status").textContent = "Refreshing…";
  await Promise.all(Object.entries(queryPaths()).map(([name, path]) => loadEndpoint(name, path)));
  render();
  const failed = endpointNames.filter((name) => state[name].error).length;
  byId("refresh-status").textContent = failed ? `${failed} panel${failed === 1 ? "" : "s"} failed · retrying in 5s` : `Updated ${new Date().toLocaleTimeString()} · every 5s`;
  byId("live-dot").className = failed ? "live-dot error-state" : "live-dot ok";
}

function searched(records) {
  const term = byId("search").value.trim().toLocaleLowerCase();
  if (!term) return records;
  return records.filter((record) => JSON.stringify(record).toLocaleLowerCase().includes(term));
}

function renderRuleCard(rule, kind) {
  const details = { conditions: rule.conditions || [], labels: rule.labels || undefined, priority: rule.priority };
  return `<section class="record"><div class="record-head"><h3>${escapeHTML(rule.name || rule.rule_id || "Unnamed rule")}</h3><span class="badge ${rule.enabled ? "enabled" : ""}">${rule.enabled ? "enabled" : "disabled"}</span></div><span class="tag">${escapeHTML(kind)}</span><pre>${escapeHTML(compactJSON(details))}</pre></section>`;
}

function renderPolicyCard(policy) {
  const details = { conditions: policy.conditions || [], channel_id: policy.channel_id };
  return `<section class="record"><div class="record-head"><h3>${escapeHTML(policy.name || policy.action_rule_id || "Unnamed policy")}</h3><span class="badge ${policy.enabled ? "enabled" : ""}">${policy.enabled ? "enabled" : "disabled"}</span></div><pre>${escapeHTML(compactJSON(details))}</pre></section>`;
}

function showError(panel, message) {
  const element = byId(`${panel}-error`);
  element.hidden = !message;
  element.textContent = message ? `API error: ${message}` : "";
}

function renderCards() {
  const rules = searched([
    ...state.signalRules.list.map((rule) => ({ ...rule, _kind: "signal" })),
    ...state.labelRules.list.map((rule) => ({ ...rule, _kind: "label / tag" })),
  ]);
  const policies = searched(state.policies.list);
  byId("rules-list").innerHTML = rules.length ? rules.map((rule) => renderRuleCard(rule, rule._kind)).join("") : '<p class="empty">No matching rules</p>';
  byId("policies-list").innerHTML = policies.length ? policies.map(renderPolicyCard).join("") : '<p class="empty">No matching policies</p>';
  byId("rules-count").textContent = `${rules.length} shown`;
  byId("policies-count").textContent = `${policies.length} shown`;
  const rulesTotal = state.signalRules.total + state.labelRules.total;
  byId("rules-total").textContent = rulesTotal;
  byId("policies-total").textContent = state.policies.total;
  showError("rules", state.signalRules.error || state.labelRules.error);
  showError("policies", state.policies.error);
}

function renderEvents() {
  const rows = state.events.list.map((event) => `<tr><td>${escapeHTML(formatTime(event.create_at_ms))}</td><td><strong>${escapeHTML(event.source)}</strong><br>${escapeHTML(event.type)}</td><td>${(event.labels || []).map((label) => `<span class="tag">${escapeHTML(label.key)}=${escapeHTML(label.value)}</span>`).join("") || "—"}</td><td>${escapeHTML(event.subject || "—")}</td><td><code>${escapeHTML(event.event_id)}</code></td></tr>`);
  byId("events-list").innerHTML = rows.join("") || '<tr><td colspan="5" class="empty">No matching events</td></tr>';
  byId("events-count").textContent = `${state.events.list.length} of ${state.events.total}`;
  byId("events-total").textContent = state.events.total;
  showError("events", state.events.error);
}

function renderDeliveries() {
  const rows = state.deliveries.list.map((delivery) => `<tr><td>${escapeHTML(formatTime(delivery.update_at_ms))}</td><td><span class="badge ${escapeHTML(delivery.status)}">${escapeHTML(delivery.status)}</span></td><td><code>${escapeHTML(delivery.action_rule_id)}</code></td><td><code>${escapeHTML(delivery.event_id)}</code></td><td>${escapeHTML(delivery.attempts)}</td><td>${escapeHTML(delivery.last_error || "—")}</td></tr>`);
  byId("deliveries-list").innerHTML = rows.join("") || '<tr><td colspan="6" class="empty">No matching policy triggers</td></tr>';
  byId("deliveries-count").textContent = `${state.deliveries.list.length} of ${state.deliveries.total}`;
  byId("deliveries-total").textContent = state.deliveries.total;
  showError("deliveries", state.deliveries.error);
}

function render() {
  renderCards();
  renderEvents();
  renderDeliveries();
}

function scheduleRefresh() {
  window.clearInterval(refreshTimer);
  refreshTimer = window.setInterval(refresh, REFRESH_MS);
}

byId("query-form").addEventListener("submit", (event) => {
  event.preventDefault();
  refresh();
  scheduleRefresh();
});
byId("search").addEventListener("input", renderCards);
byId("identity").value = readRememberedIdentity();
byId("identity").addEventListener("input", (event) => rememberIdentity(event.target.value));
byId("identity").addEventListener("change", (event) => rememberIdentity(event.target.value));
render();
refresh();
scheduleRefresh();

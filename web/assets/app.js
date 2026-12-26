"use strict";

const REFRESH_MS = 5000;
const PAGE_LIMIT = 100;
const endpointNames = ["signalRules", "labelRules", "policies", "events", "deliveries"];
const state = Object.fromEntries(endpointNames.map((name) => [name, { list: [], total: 0, error: "" }]));
let refreshTimer;
let facetsIdentity = "";
let detailEventId = "";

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
  const resultStatus = byId("result_status").value;
  if (resultStatus) deliveryQuery.set("result_status", resultStatus);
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

// Replaces the options of one filter dropdown, keeping the current selection
// when it is still present. The first option is always the empty "all" choice.
function fillSelect(id, allLabel, values) {
  const select = byId(id);
  const selected = select.value;
  select.innerHTML = `<option value="">${escapeHTML(allLabel)}</option>` +
    values.map((value) => `<option value="${escapeHTML(value)}">${escapeHTML(value)}</option>`).join("");
  select.value = values.includes(selected) ? selected : "";
}

// Loads the distinct filter values once per identity and fills the dropdowns.
// The facets endpoint is bounded, so this is one small request per identity
// rather than a scan of the whole event table in the browser.
async function loadFacets(identity) {
  if (identity === facetsIdentity) return;
  try {
    const facets = await api("/v1/events/facets");
    fillSelect("source", "All sources", facets.sources || []);
    fillSelect("type", "All types", facets.types || []);
    fillSelect("label", "All tags", (facets.labels || []).map((label) => `${label.key}=${label.value}`));
    facetsIdentity = identity;
  } catch (error) {
    console.warn("Event filter values could not be loaded", error);
  }
}

// Clears the filter dropdowns back to their "all" option.
function resetFacets() {
  fillSelect("source", "All sources", []);
  fillSelect("type", "All types", []);
  fillSelect("label", "All tags", []);
  facetsIdentity = "";
}

// Opens the detail modal for one event, reading the full record from the API.
async function openEventDetail(eventId) {
  detailEventId = eventId;
  byId("event-detail-modal").hidden = false;
  document.body.classList.add("modal-open");
  byId("event-detail-title").textContent = eventId;
  byId("event-detail-body").innerHTML = "";
  showError("event-detail", "");
  byId("event-detail-close").focus();
  try {
    const event = await api(`/v1/events/${encodeURIComponent(eventId)}`);
    if (detailEventId !== eventId) return;
    renderEventDetail(event);
  } catch (error) {
    if (detailEventId !== eventId) return;
    showError("event-detail", error instanceof Error ? error.message : "Request failed");
  }
}

// Renders the full event record, including its payload, in the detail panel.
function renderEventDetail(event) {
  const fields = [
    ["Event ID", event.event_id],
    ["Cloud event ID", event.cloud_event_id],
    ["Source", event.source],
    ["Type", event.type],
    ["Intake path", event.intake_path],
    ["Signal rule", event.signal_rule_id || "—"],
    ["Subject", event.subject || "—"],
    ["Created", formatTime(event.create_at_ms)],
    ["Updated", formatTime(event.update_at_ms)],
  ];
  const rows = fields.map(([name, value]) => `<tr><th>${escapeHTML(name)}</th><td>${escapeHTML(value ?? "—")}</td></tr>`).join("");
  const tags = (event.labels || []).map((label) => `<span class="tag">${escapeHTML(label.key)}=${escapeHTML(label.value)}</span>`).join("") || "—";
  const payload = event.data ? prettyJSON(event.data) : "—";
  byId("event-detail-body").innerHTML =
    `<div class="table-wrap"><table><tbody>${rows}<tr><th>Tags</th><td>${tags}</td></tr></tbody></table></div>` +
    `<h3>Data</h3><pre>${escapeHTML(payload)}</pre>`;
}

// Formats the stored payload string for display, falling back to the raw text
// when it is not valid JSON.
function prettyJSON(value) {
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch (error) {
    return value;
  }
}

// Closes the detail modal and forgets which event it showed.
function closeEventDetail() {
  detailEventId = "";
  byId("event-detail-modal").hidden = true;
  document.body.classList.remove("modal-open");
  byId("event-detail-body").innerHTML = "";
  showError("event-detail", "");
}

const IDENTITY_STORAGE_KEY = "event-hub-identity";

// Turns the identity field into a dropdown when the deployment configured a
// caller identity list. The service stores no identity, so the list comes from
// deployment configuration; an empty list leaves the free-text field in place.
// A remembered identity that is not in the list is kept as an option so the
// operator's own browser value is never silently dropped.
function upgradeIdentityToSelect(identities) {
  const input = byId("identity");
  if (!identities.length || input.tagName === "SELECT") return;
  const select = document.createElement("select");
  select.id = input.id;
  select.name = input.name;
  select.innerHTML = `<option value="">Select caller identity</option>` +
    identities.map((value) => `<option value="${escapeHTML(value)}">${escapeHTML(value)}</option>`).join("");
  const remembered = readRememberedIdentity();
  if (remembered && !identities.includes(remembered)) {
    select.insertAdjacentHTML("beforeend", `<option value="${escapeHTML(remembered)}">${escapeHTML(remembered)}</option>`);
  }
  select.value = remembered;
  input.replaceWith(select);
  select.addEventListener("change", (event) => rememberIdentity(event.target.value));
}

// Reads the deployment's configured caller identities once at startup.
async function loadIdentities() {
  try {
    const response = await fetch("/ui/identities.json", { cache: "no-store" });
    if (!response.ok) return;
    const body = await response.json();
    upgradeIdentityToSelect(Array.isArray(body.identities) ? body.identities : []);
  } catch (error) {
    console.warn("Configured caller identities could not be loaded", error);
  }
}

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
  resetFacets();
  closeEventDetail();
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
  await loadFacets(identity);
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
  const rows = state.events.list.map((event) => `<tr><td>${escapeHTML(formatTime(event.create_at_ms))}</td><td><strong>${escapeHTML(event.source)}</strong><br>${escapeHTML(event.type)}</td><td>${(event.labels || []).map((label) => `<span class="tag">${escapeHTML(label.key)}=${escapeHTML(label.value)}</span>`).join("") || "—"}</td><td>${escapeHTML(event.subject || "—")}</td><td><code>${escapeHTML(event.event_id)}</code></td><td><button type="button" class="detail-button" data-event-id="${escapeHTML(event.event_id)}">Detail</button></td></tr>`);
  byId("events-list").innerHTML = rows.join("") || '<tr><td colspan="6" class="empty">No matching events</td></tr>';
  byId("events-count").textContent = `${state.events.list.length} of ${state.events.total}`;
  byId("events-total").textContent = state.events.total;
  showError("events", state.events.error);
}

// Renders the outcome of the triggered action as a badge. An empty value means
// no attempt has run yet, so it is shown as a dash rather than as a failure.
function resultBadge(resultStatus) {
  if (!resultStatus) return "—";
  return `<span class="badge result-${escapeHTML(resultStatus)}">${escapeHTML(resultStatus)}</span>`;
}

function renderDeliveries() {
  const rows = state.deliveries.list.map((delivery) => `<tr><td>${escapeHTML(formatTime(delivery.update_at_ms))}</td><td><span class="badge ${escapeHTML(delivery.status)}">${escapeHTML(delivery.status)}</span></td><td>${resultBadge(delivery.result_status)}</td><td><code>${escapeHTML(delivery.action_rule_id)}</code></td><td><code>${escapeHTML(delivery.event_id)}</code></td><td>${escapeHTML(delivery.attempts)}</td><td>${escapeHTML(delivery.last_error || "—")}</td><td class="result-cell">${escapeHTML(delivery.result || "—")}</td></tr>`);
  byId("deliveries-list").innerHTML = rows.join("") || '<tr><td colspan="8" class="empty">No matching policy triggers</td></tr>';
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
byId("events-list").addEventListener("click", (event) => {
  const button = event.target.closest(".detail-button");
  if (button) openEventDetail(button.dataset.eventId);
});
byId("event-detail-close").addEventListener("click", closeEventDetail);
byId("event-detail-modal").addEventListener("click", (event) => {
  if (event.target.closest("[data-modal-close]")) closeEventDetail();
});
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && !byId("event-detail-modal").hidden) closeEventDetail();
});
byId("identity").value = readRememberedIdentity();
byId("identity").addEventListener("input", (event) => rememberIdentity(event.target.value));
byId("identity").addEventListener("change", (event) => rememberIdentity(event.target.value));
render();
loadIdentities().then(() => {
  refresh();
  scheduleRefresh();
});

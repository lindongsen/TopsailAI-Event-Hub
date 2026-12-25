// Drives the Event Hub dashboard in headless Chrome over CDP and asserts the two
// reading aids: the event source, type, and tag filters are dropdowns filled
// from GET /v1/events/facets, and the Detail action on an event row shows the
// full record, including its payload, from GET /v1/events/{id}.
//
// The check needs a service whose store already holds at least one event with a
// label, because a dropdown with no options and a detail panel with no row
// cannot prove anything. It never writes to the store.
//
// Usage: node tests/e2e/check_dashboard_filters_and_detail.mjs <base-url> [identity]
import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const base = process.argv[2] || "http://127.0.0.1:8005";
const identity = process.argv[3] || "operator";
const pageURL = `${base.replace(/\/$/, "")}/ui/`;
const debugPort = 9335;
const profile = mkdtempSync(join(tmpdir(), "eh-ui-"));
const chrome = spawn(
  "google-chrome",
  [
    `--remote-debugging-port=${debugPort}`,
    `--user-data-dir=${profile}`,
    "--headless=new",
    "--no-sandbox",
    "--disable-gpu",
    "--no-first-run",
    "--no-default-browser-check",
    "about:blank",
  ],
  { stdio: ["ignore", "pipe", "pipe"] },
);

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function wsUrl() {
  for (let attempt = 0; attempt < 60; attempt++) {
    try {
      const info = await (await fetch(`http://127.0.0.1:${debugPort}/json/version`)).json();
      if (info.webSocketDebuggerUrl) return info.webSocketDebuggerUrl;
    } catch {}
    await sleep(200);
  }
  throw new Error("Chrome did not expose a CDP endpoint");
}

class CDP {
  constructor(socket) {
    this.socket = socket;
    this.id = 0;
    this.pending = new Map();
    socket.addEventListener("message", (event) => {
      const message = JSON.parse(event.data);
      if (message.id && this.pending.has(message.id)) {
        const entry = this.pending.get(message.id);
        this.pending.delete(message.id);
        message.error ? entry.reject(new Error(JSON.stringify(message.error))) : entry.resolve(message.result);
      }
    });
  }
  send(method, params = {}, sessionId) {
    const id = ++this.id;
    const message = { id, method, params };
    if (sessionId) message.sessionId = sessionId;
    this.socket.send(JSON.stringify(message));
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }));
  }
}

const socket = new WebSocket(await wsUrl());
await new Promise((resolve, reject) => {
  socket.addEventListener("open", resolve);
  socket.addEventListener("error", reject);
});
const cdp = new CDP(socket);
const { targetInfos } = await cdp.send("Target.getTargets");
const target = targetInfos.find((entry) => entry.type === "page");
const { sessionId } = await cdp.send("Target.attachToTarget", { targetId: target.targetId, flatten: true });
for (const method of ["Page.enable", "Runtime.enable", "Input.enable", "DOM.enable"]) {
  await cdp.send(method, {}, sessionId).catch(() => {});
}
const evaluate = async (expression) =>
  (await cdp.send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true }, sessionId)).result.value;
const goto = async (url) => {
  await cdp.send("Page.navigate", { url }, sessionId);
  await sleep(2500);
};

const results = [];
function check(name, condition, detail) {
  results.push({ name, pass: Boolean(condition), detail });
  console.log(`${condition ? "PASS" : "FAIL"} ${name} ${detail}`);
}

await goto(pageURL);
await evaluate(`localStorage.setItem("event-hub-identity", ${JSON.stringify(identity)}); true`);
await goto(pageURL);

const filters = JSON.parse(
  await evaluate(`JSON.stringify({
    source: { tag: document.getElementById("source").tagName, options: [...document.getElementById("source").options].map((o) => o.value) },
    type: { tag: document.getElementById("type").tagName, options: [...document.getElementById("type").options].map((o) => o.value) },
    label: { tag: document.getElementById("label").tagName, options: [...document.getElementById("label").options].map((o) => o.value) },
  })`),
);
for (const [name, filter] of Object.entries(filters)) {
  check(
    `${name} filter is a dropdown filled from the stored events`,
    filter.tag === "SELECT" && filter.options.length > 1 && filter.options[0] === "",
    JSON.stringify(filter.options.slice(0, 6)),
  );
}

const rows = JSON.parse(
  await evaluate(`JSON.stringify({
    count: document.querySelectorAll("#events-list .detail-button").length,
    firstId: document.querySelector("#events-list .detail-button")?.dataset.eventId || "",
  })`),
);
check("event rows carry a Detail action", rows.count > 0 && rows.firstId !== "", JSON.stringify(rows));

await evaluate(`document.querySelector("#events-list .detail-button").click(); true`);
await sleep(1200);
const detail = JSON.parse(
  await evaluate(`JSON.stringify({
    modalHidden: document.getElementById("event-detail-modal").hidden,
    dialogRole: document.getElementById("event-detail-panel").getAttribute("role"),
    ariaModal: document.getElementById("event-detail-panel").getAttribute("aria-modal"),
    backdrop: Boolean(document.querySelector("#event-detail-modal .modal-backdrop")),
    title: document.getElementById("event-detail-title").textContent,
    body: document.getElementById("event-detail-body").textContent,
    error: document.getElementById("event-detail-error").textContent,
  })`),
);
check(
  "Detail opens a modal dialog for the clicked event",
  detail.modalHidden === false && detail.dialogRole === "dialog" && detail.ariaModal === "true" &&
    detail.backdrop === true && detail.title === rows.firstId && detail.error === "",
  JSON.stringify({ modalHidden: detail.modalHidden, dialogRole: detail.dialogRole, title: detail.title, error: detail.error }),
);
check(
  "Detail shows the event payload",
  detail.body.includes("Data") && detail.body.length > 80,
  `bodyLength=${detail.body.length}`,
);

await evaluate(`document.getElementById("event-detail-close").click(); true`);
await sleep(200);
const closed = await evaluate(`document.getElementById("event-detail-modal").hidden`);
check("Close hides the detail modal", closed === true, `hidden=${closed}`);

await evaluate(`document.querySelector("#events-list .detail-button").click(); true`);
await sleep(1200);
await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); true`);
await sleep(200);
const escaped = await evaluate(`document.getElementById("event-detail-modal").hidden`);
check("Escape closes the detail modal", escaped === true, `hidden=${escaped}`);

await evaluate(`document.querySelector("#events-list .detail-button").click(); true`);
await sleep(1200);
await evaluate(`document.querySelector("#event-detail-modal .modal-backdrop").click(); true`);
await sleep(200);
const backdropClosed = await evaluate(`document.getElementById("event-detail-modal").hidden`);
check("Backdrop click closes the detail modal", backdropClosed === true, `hidden=${backdropClosed}`);

chrome.kill();
const failed = results.filter((entry) => !entry.pass).length;
console.log(`\n${results.length - failed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);

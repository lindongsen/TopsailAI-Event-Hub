// Drives the Event Hub dashboard in headless Chrome over CDP and asserts the
// caller identity control: a deployment that configured
// EVENT_HUB_DASHBOARD_IDENTITIES gets a dropdown filled from
// GET /ui/identities.json, choosing an option remembers it and loads data, and a
// reload keeps the choice; a deployment with no configured list keeps the
// free-text field.
//
// Usage: node tests/e2e/check_identity_dropdown.mjs <configured-base-url> <unconfigured-base-url> [identity]
import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const configuredBase = (process.argv[2] || "http://127.0.0.1:18006").replace(/\/$/, "");
const unconfiguredBase = (process.argv[3] || "http://127.0.0.1:18005").replace(/\/$/, "");
const identity = process.argv[4] || "operator";
const debugPort = 9336;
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
const snapshot = () =>
  evaluate(`JSON.stringify({
    tag: document.getElementById("identity").tagName,
    value: document.getElementById("identity").value,
    options: [...document.getElementById("identity").options || []].map((o) => o.value),
    stored: localStorage.getItem("event-hub-identity"),
    events: document.getElementById("events-total").textContent,
    noticeHidden: document.getElementById("identity-notice").hidden,
  })`);

const results = [];
function check(name, condition, detail) {
  results.push({ name, pass: Boolean(condition), detail });
  console.log(`${condition ? "PASS" : "FAIL"} ${name} ${detail}`);
}

const configuredURL = `${configuredBase}/ui/`;
const unconfiguredURL = `${unconfiguredBase}/ui/`;

await goto(configuredURL);
const configured = JSON.parse(await snapshot());
check(
  "configured deployment turns the identity field into a dropdown",
  configured.tag === "SELECT" && configured.options.includes(identity) && configured.options[0] === "",
  JSON.stringify(configured.options),
);
check(
  "the dropdown starts empty and loads nothing",
  configured.value === "" && configured.events === "—" && configured.noticeHidden === false,
  JSON.stringify({ value: configured.value, events: configured.events }),
);

await evaluate(`(() => {
  const select = document.getElementById("identity");
  select.value = ${JSON.stringify(identity)};
  select.dispatchEvent(new Event("change", { bubbles: true }));
  return true;
})()`);
// The change listener only remembers the identity; the five-second refresh
// timer is what loads the data, so wait past one interval.
await sleep(6500);
const chosen = JSON.parse(await snapshot());
check(
  "choosing an option remembers it and loads data",
  chosen.stored === identity && chosen.events !== "—" && chosen.noticeHidden === true,
  JSON.stringify({ stored: chosen.stored, events: chosen.events }),
);

await goto(configuredURL);
const reloaded = JSON.parse(await snapshot());
check(
  "reload keeps the chosen identity in the dropdown",
  reloaded.tag === "SELECT" && reloaded.value === identity && reloaded.events !== "—",
  JSON.stringify({ value: reloaded.value, events: reloaded.events }),
);

await evaluate(`localStorage.clear(); true`);
await goto(unconfiguredURL);
const unconfigured = JSON.parse(await snapshot());
check(
  "unconfigured deployment keeps the free-text identity field",
  unconfigured.tag === "INPUT" && unconfigured.value === "" && unconfigured.events === "—",
  JSON.stringify({ tag: unconfigured.tag, value: unconfigured.value }),
);

chrome.kill();
const failed = results.filter((entry) => !entry.pass).length;
console.log(`\n${results.length - failed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);

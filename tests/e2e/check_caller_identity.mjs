// Drives the Event Hub dashboard in headless Chrome over CDP and asserts the
// caller identity behaviour: a typed identity is remembered and reused on
// reload, an empty identity loads nothing and shows the notice, and no
// default identity is prefilled.
//
// Usage: node tests/e2e/check_caller_identity.mjs <base-url> [identity]
import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const base = process.argv[2] || "http://127.0.0.1:8005";
const identity = process.argv[3] || "operator";
const pageURL = `${base.replace(/\/$/, "")}/ui/`;
const debugPort = 9334;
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
  await sleep(2200);
};
const snapshot = () =>
  evaluate(`JSON.stringify({
    value: document.getElementById("identity").value,
    stored: localStorage.getItem("event-hub-identity"),
    noticeHidden: document.getElementById("identity-notice").hidden,
    noticeText: document.getElementById("identity-notice").textContent.slice(0, 40),
    status: document.getElementById("refresh-status").textContent,
    events: document.getElementById("events-total").textContent,
    deliveries: document.getElementById("deliveries-total").textContent,
  })`);

const results = [];
function check(name, condition, detail) {
  results.push({ name, pass: Boolean(condition), detail });
  console.log(`${condition ? "PASS" : "FAIL"} ${name} ${detail}`);
}

await goto(pageURL);
const initial = JSON.parse(await snapshot());
check("first load has no identity and loads nothing", initial.value === "" && initial.events === "—", JSON.stringify(initial));
check("first load shows the identity notice", initial.noticeHidden === false && initial.noticeText.includes("Caller identity is empty"), initial.noticeText);

await evaluate(`document.getElementById("identity").focus()`);
await cdp.send("Input.insertText", { text: identity }, sessionId);
await sleep(200);
const typed = JSON.parse(await snapshot());
check("typing without blur stores the identity", typed.stored === identity, JSON.stringify(typed));

await goto(pageURL);
const reloaded = JSON.parse(await snapshot());
check("reload reuses the identity and loads data", reloaded.value === identity && reloaded.events !== "—" && reloaded.deliveries !== "—", JSON.stringify(reloaded));
check("notice is hidden once the identity is present", reloaded.noticeHidden === true, "noticeHidden=" + reloaded.noticeHidden);

await evaluate(`localStorage.clear(); true`);
await goto(pageURL);
const cleared = JSON.parse(await snapshot());
check("clearing the store returns to the notice and no data", cleared.value === "" && cleared.events === "—" && cleared.noticeHidden === false, JSON.stringify(cleared));

chrome.kill();
const failed = results.filter((entry) => !entry.pass).length;
console.log(`\n${results.length - failed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);

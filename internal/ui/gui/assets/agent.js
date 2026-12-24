// An agent shows its work in this window. hopsesh's MCP server sends an intent from a
// closed list (show a screen, read the window, mark it); this module does it through the
// window's own navigation, and only when moving costs the person nothing. It never takes
// the keyboard focus and never dismisses a dialog. The screens and their parameters are
// declared once, in internal/core/appview/screens.go; SCREENS below is how the window
// opens each and reads it back (a test opens every declared screen).
import { api, on, h, fill, $, view, state, go, current, entries, copyEntry, toast, fail, when, dialog } from "./core.js";
import { isOpen } from "./menu.js";
import { showEntry, reveal, render as renderSessions } from "./sessions.js";
import { currentTab } from "./settings.js";
import { picked } from "./machines.js";

// ---- "Do not move me": one signal, asked by every intent that would navigate ---------
let pointerDown = false, editedOn = "";
document.addEventListener("pointerdown", () => { pointerDown = true; }, true);
for (const ev of ["pointerup", "pointercancel"]) document.addEventListener(ev, () => { pointerDown = false; }, true);
window.addEventListener("blur", () => { pointerDown = false; });
// Edits on a page with a Save button are lost by leaving it.
document.addEventListener("input", (ev) => { if (view.contains(ev.target) && ev.target.id !== "list-filter") editedOn = routeKey(); }, true);
document.addEventListener("click", (ev) => { if (/^Save\b/.test(ev.target.closest?.("button")?.textContent?.trim() || "")) editedOn = ""; }, true);

export function held() {
  if (document.querySelector("dialog[open]")) return "a dialog is open";
  if (isOpen()) return "a menu is open";
  if (pointerDown || document.body.classList.contains("resizing") || document.body.classList.contains("status-resizing")) return "the person is mid-gesture";
  const a = document.activeElement;
  if (document.hasFocus() && a && (/^(INPUT|TEXTAREA|SELECT|IFRAME)$/.test(a.tagName) || a.isContentEditable)) return a.tagName === "IFRAME" ? "the person is in the terminal" : "the person is typing";
  if (editedOn && editedOn === routeKey() && [...view.querySelectorAll("button")].some((b) => /^Save\b/.test(b.textContent.trim()) && !b.disabled)) return "this page has unsaved changes";
  return "";
}

// ---- The screens: how the window opens each, and reads it back -----------------------
const findEntry = (p) => {
  if (!p.session) return null;
  const all = entries();
  return all.find((e) => e.key === p.session && (!p.machine || e.machine === p.machine))
    || (p.machine ? copyEntry(p.machine, p.session) : null)
    || state.scan?.groups.flatMap((g) => g.entries.flatMap((e) => e.copies || [])).find((c) => c.key === p.session && (!p.machine || c.machine === p.machine)) || null;
};

export const SCREENS = {
  sessions: {
    // check says what is missing before anything moves.
    check(p) {
      if ((p.scope === "machine" || p.scope === "cloud") && !p.place) return "scope " + p.scope + " needs place";
      if (p.machine && !p.session) return "machine selects a session only with session";
      if (p.session && !findEntry(p)) return `session ${p.session}${p.machine ? " on " + p.machine : ""} is not in the window's list yet; it appears after the next scan`;
      return "";
    },
    async open(p) {
      if (p.scope) state.scope = p.scope === "machine" || p.scope === "cloud" ? { kind: p.scope, value: p.place } : { kind: p.scope };
      if (current !== "sessions") await go("sessions"); else if (p.scope) renderSessions();
      const e = findEntry(p);
      if (e) { showEntry(e); reveal(); }
    },
    read() {
      const p = {};
      if (state.scope && state.scope.kind !== "all") { p.scope = state.scope.kind; if (state.scope.value) p.place = state.scope.value; }
      if (state.sel) { p.machine = state.sel.machine; p.session = state.sel.key; }
      return p;
    },
  },
  activity: {
    async check(p) {
      if (p.job) {
        state.jobs = await api("AgentJobs");
        if (!state.jobs.jobs.some((j) => j.id === p.job)) return `no work ${p.job} running or just finished`;
      }
      if (!p.entry) return "";
      state.activity = await api("Activity");
      return state.activity.items.some((x) => x.id === p.entry) ? "" : `no change ${p.entry} in Activity`;
    },
    async open(p) {
      await go("activity");
      shownEntry = p.entry || ""; shownJob = p.job || "";
      const row = (p.entry && [...view.querySelectorAll("[data-entry]")].find((r) => r.dataset.entry === p.entry))
        || (p.job && [...view.querySelectorAll("[data-job]")].find((r) => r.dataset.job === p.job));
      if (row) { row.scrollIntoView({ block: "center" }); row.classList.remove("flash"); void row.offsetWidth; row.classList.add("flash"); }
    },
    read() { const p = {}; if (shownEntry) p.entry = shownEntry; if (shownJob) p.job = shownJob; return p; },
  },
  settings: {
    check() { return ""; },
    async open(p) { await go("settings", p.tab || currentTab(), p.machine); },
    read() {
      const p = { tab: currentTab() };
      if ((p.tab === "machines" || p.tab === "clouds") && picked()) p.machine = picked();
      return p;
    },
  },
  accounts: { check() { return ""; }, async open() { await go("accounts"); }, read() { return {}; } },
};
let shownEntry = "", shownJob = "";

// viewNow is what the window shows, as the screen list names it.
export function viewNow() {
  const s = SCREENS[current];
  if (current !== "activity") shownEntry = shownJob = "";
  const why = held();
  return { screen: current, params: s ? s.read() : {}, held: !!why, why };
}
// screenKey names the place marks belong to: the screen, and a Settings page.
export const screenKey = () => current + (current === "settings" ? "/" + currentTab() : "");
const routeKey = () => { const s = SCREENS[current]; return JSON.stringify([current, s ? s.read() : null]); };

// Go keeps the last report for programs that ask what the window shows.
let reported = "";
function report() {
  if (!current) return;
  const v = viewNow(), sig = JSON.stringify(v);
  if (sig === reported) return;
  reported = sig;
  api("ReportView", v).catch(() => {});
}
setInterval(report, 700);

// ---- Intents --------------------------------------------------------------------------
// Other modules add what they do: look and mark (marks.js).
export const intents = {
  async show(i) {
    const s = SCREENS[i.screen];
    if (!s) return { verdict: "not_found", detail: "this window has no screen " + i.screen };
    const p = i.params || {};
    const missing = await s.check(p);
    if (missing) return { verdict: "not_found", detail: missing };
    const why = held();
    if (why) return { verdict: "held", detail: why };
    return { verdict: "ok", act: () => s.open(p) };
  },
};

async function handle(i) {
  if (i.intent === "link") { if (started) openLinked().catch(fail); return; }
  const fn = intents[i.intent];
  let plan;
  try { plan = fn ? await fn(i) : { verdict: "not_found", detail: "this window does not know " + i.intent }; }
  catch (e) { plan = { verdict: "not_found", detail: String(e?.message || e) }; }
  // Take first, act second: nothing moves or is drawn unless the answer was accepted.
  if (!await api("TakeIntent", i.id, plan.verdict, plan.detail || "", viewNow())) return;
  let result = { answer: "ok", detail: "" };
  try { Object.assign(result, (await plan.act()) || {}); }
  catch (e) { result = { answer: "not_found", detail: String(e?.message || e) }; }
  result.view = viewNow();
  reported = JSON.stringify(result.view);
  await api("IntentDone", i.id, result);
}
on("hopsesh:agent-intent", (i) => { handle(i).catch(() => {}); });

// openRoute opens a route's text ("sessions?session=…") from inside the window: a button
// beside finished work.
export async function openRoute(text) {
  const [screen, query = ""] = text.split("?");
  const s = SCREENS[screen];
  if (!s) return;
  const p = Object.fromEntries(new URLSearchParams(query));
  const missing = await s.check(p);
  if (missing) { toast("Not here yet: " + missing + "."); return; }
  await s.open(p);
}

// A hopsesh://show link the person clicked: the same routes, and nothing but navigation.
async function openLinked(route) {
  if (!route) route = (await api("AgentState")).route;
  const s = route && SCREENS[route.screen];
  if (!s) return;
  const p = route.params || {};
  const missing = await s.check(p);
  const why = held();
  if (why) { toast(`The link was not opened: ${why}.`); return; }
  await s.open(missing ? {} : p);
  if (missing) toast("The link's target is not here: " + missing + ".");
}

// ---- The bar: who is connected to this window, and what it did ------------------------
export const LEVELS = [["off", "nothing"], ["result", "results"], ["checkpoints", "checkpoints"], ["steps", "every step"]];
let level = "checkpoints";
const bar = $("#agent-bar");
let link = null, started = false;
function drawBar() {
  bar.hidden = !link;
  document.body.classList.toggle("agent-linked", !!link);
  if (!link) return;
  fill(bar,
    h("span", { class: "agent-dot", "aria-hidden": "true" }),
    h("span", { class: "agent-who" }, h("b", {}, link.client || "An agent"), " is showing its work in this window"),
    h("span", { class: "agent-doing", id: "agent-doing" }, link.doing || ""),
    h("span", { class: "spacer" }),
    h("label", { class: "agent-level" }, "Shows ",
      h("select", { id: "agent-level", "aria-label": "How much agents show of their work", onchange: (ev) => api("SetShowLevel", ev.target.value).then(() => { level = ev.target.value; }).catch(fail) },
        LEVELS.map(([v, t]) => h("option", { value: v, selected: level === v }, t)))),
    marksOn ? h("button", { class: "btn small", id: "agent-clear", onclick: () => document.dispatchEvent(new CustomEvent("agent-clear-marks")) }, "Clear marks") : null,
    h("button", { class: "btn small", id: "agent-log", onclick: () => showLog().catch(fail) }, "What it did"));
}
on("hopsesh:agent-link", async (l) => { link = l || null; if (link) level = await api("ShowLevel").catch(() => level); drawBar(); });
let marksOn = 0;
document.addEventListener("agent-marks", (ev) => { if (!!ev.detail !== !!marksOn) { marksOn = ev.detail; drawBar(); } marksOn = ev.detail; });

const ANSWERS = { ok: "done", hidden: "done while the window was not in front", held: "not shown: you were busy here", not_found: "not found", forbidden: "refused", unsupported: "refused: another version", no_view: "no window", timeout: "no answer in time" };
async function showLog() {
  const { log } = await api("AgentState");
  const d = dialog(h("h2", {}, "What agents did in this window"),
    h("p", { class: "muted" }, "Everything an agent asked of this window through hopsesh's MCP server, newest first. The same lines are in hopsesh's audit log."),
    h("div", { class: "agent-log", role: "list" }, log.length ? log.slice().reverse().map((e) => h("div", { class: "agent-log-line", role: "listitem" },
      h("span", { class: "muted" }, when(e.time)),
      h("span", {}, h("b", {}, e.client || "An agent"), ` · ${e.intent}${e.route ? " " + e.route : ""}`),
      h("span", { class: "muted" }, (ANSWERS[e.answer] || e.answer) + (e.detail ? ": " + e.detail : "")))) : h("div", { class: "empty" }, "Nothing yet.")),
    h("div", { class: "dlg-foot" }, h("button", { class: "btn primary", onclick: () => d.close() }, "Close")));
}

// startAgent runs once the window shows its first screen.
export async function startAgent() {
  report();
  const s = await api("AgentState");
  level = await api("ShowLevel");
  link = s.link; drawBar();
  started = true;
  if (s.route) await openLinked(s.route);
}

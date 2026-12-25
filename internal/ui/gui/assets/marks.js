// The agent's whiteboard: marks drawn over this window (a pointer, an outline, an arrow, a
// note, numbered steps, a freehand stroke), and reading what the window shows. Marks live
// in this module's memory only: nothing is saved, nothing is restored. The layer takes no
// input (clicks, drags, scrolling and typing pass through to the app); only a mark's own
// close button accepts a click. It sits above the content and below the app's dialogs and
// menus, and never over the agent's bar. A mark's text is drawn as plain text.
import { api, on, h, $, view, current } from "./core.js";
import { isOpen } from "./menu.js";
import { rowByKey } from "./listview.js";
import { intents, held, screenKey } from "./agent.js";

const SVG = "http://www.w3.org/2000/svg";
const svg = (tag, attrs = {}, ...kids) => { const e = document.createElementNS(SVG, tag); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v); e.append(...kids); return e; };
const layer = h("div", { id: "agent-marks", role: "region", "aria-label": "The agent's marks" });
const live = h("div", { class: "sr-only", "aria-live": "polite" });
document.body.append(layer, live);

const MAX_ON_SCREEN = 40, WAIT = 2500;
const marks = new Map(); // id -> { spec, el, node, until, client }
let shownOn = "", owner = "";

// ---- Finding what a mark is on --------------------------------------------------------
const KINDS = {
  tab: '[role="tab"]',
  menuitem: '[role="menuitem"], .pop-item',
  column: '[role="columnheader"], th',
  heading: 'h1, h2, h3, h4, [role="heading"]',
  field: 'input:not([type="hidden"]), textarea, select, [role="switch"], [role="checkbox"], [role="radio"], [role="combobox"]',
  row: '[role="row"], [role="treeitem"], .row, .line-item, [role="listitem"], .mrow',
  link: 'a[href], [role="link"]',
  button: 'button, [role="button"]',
};
KINDS.toolbar = '[role="toolbar"] button, .titlebar button, .toolbar button';
KINDS.any = Object.values(KINDS).join(", ");
const mine = (el) => !!el.closest("#agent-marks, #agent-bar");
function visible(el) {
  if (mine(el) || el.closest("[hidden]")) return false;
  const r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden";
}
// clipped: the element is scrolled out of what its list or pane shows.
function clipped(el) {
  const r = el.getBoundingClientRect();
  for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
    if (!/auto|scroll|hidden/.test(getComputedStyle(p).overflowY + getComputedStyle(p).overflowX)) continue;
    const c = p.getBoundingClientRect();
    if (r.bottom <= c.top + 2 || r.top >= c.bottom - 2 || r.right <= c.left + 2 || r.left >= c.right - 2) return true;
  }
  return false;
}
const squash = (s) => (s || "").replace(/\s+/g, " ").trim();
// label is what a person reads on a control: never what a field holds.
export function label(el) {
  let l = el.getAttribute("aria-label") || "";
  if (!l && el.getAttribute("aria-labelledby")) l = el.getAttribute("aria-labelledby").split(/\s+/).map((id) => document.getElementById(id)?.textContent || "").join(" ");
  if (!l && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName)) l = (el.id && document.querySelector(`label[for="${CSS.escape(el.id)}"]`)?.textContent) || el.closest("label")?.textContent || el.placeholder || el.title || el.name || "";
  if (!l) l = el.textContent || el.title || "";
  return squash(l).slice(0, 80);
}
function byText(t) {
  const want = squash(t.text).toLowerCase();
  const all = [...document.querySelectorAll(KINDS[t.kind || "any"] || KINDS.any)].filter(visible).map((el) => [el, label(el).toLowerCase()]);
  const exact = all.filter(([, l]) => l === want);
  // Exact before partial; among partial ones the shortest label.
  const found = exact.length || t.exact ? exact : all.filter(([, l]) => l.includes(want)).sort((a, b) => a[1].length - b[1].length);
  return { el: found[Math.max(0, (t.nth || 1) - 1)]?.[0] || null, matches: found.length };
}
function byID(id) {
  if (id.startsWith("session:")) {
    const rest = id.slice(8), cut = rest.indexOf("/");
    // session:<machine>/<agent>/<id>, or session:<agent>/<id> for the copy on any machine.
    const row = (cut > 0 && rowByKey(view, rest.slice(0, cut) + "\0" + rest.slice(cut + 1)))
      || [...view.querySelectorAll(".row")].find((r) => r.dataset.key?.split("\0")[1] === rest) || null;
    return { el: row && visible(row) ? row : null, matches: row ? 1 : 0 };
  }
  const q = CSS.escape(id);
  const el = [document.getElementById(id), ...document.querySelectorAll(`[data-id="${q}"], [data-entry="${q}"], [data-machine="${q}"], [data-tab="${q}"], [data-notice="${q}"], [data-check="${q}"]`)].find((e) => e && visible(e));
  return { el: el || null, matches: el ? 1 : 0 };
}
const find = (t) => (t.id ? byID(t.id) : byText(t));
// stableName is the id a look gives a control, when it has one a mark can name.
function stableName(el) {
  if (el.classList.contains("row") && el.dataset.key) return "session:" + el.dataset.key.replace("\0", "/");
  return el.id || el.dataset.id || el.dataset.entry || el.dataset.machine || el.dataset.tab || "";
}

// ---- Drawing ----------------------------------------------------------------------------
const area = () => { const r = view.getBoundingClientRect(); return { x: r.left, y: r.top, w: r.width, h: r.height }; };
// boxOf is where a mark is, in the layer's own coordinates; null: its target is not there.
function boxOf(m) {
  const L = layer.getBoundingClientRect();
  if (m.spec.target) {
    if (!m.el || !m.el.isConnected || !visible(m.el)) m.el = find(m.spec.target).el;
    if (!m.el || clipped(m.el)) return null; // scrolled away: the mark waits for it
    const r = m.el.getBoundingClientRect();
    return { x: r.left - L.left, y: r.top - L.top, w: r.width, h: r.height };
  }
  const a = area();
  if (m.spec.at) return { x: a.x - L.left + m.spec.at[0] * a.w - 18, y: a.y - L.top + m.spec.at[1] * a.h - 18, w: 36, h: 36 };
  if (m.spec.shape === "stroke") return { x: a.x - L.left, y: a.y - L.top, w: a.w, h: a.h };
  return { x: a.x - L.left + a.w / 2 - 1, y: a.y - L.top + 6, w: 2, h: 2, free: true };
}
const place = (el, x, y, w, hgt) => { el.style.left = x + "px"; el.style.top = y + "px"; if (w !== undefined) { el.style.width = w + "px"; el.style.height = hgt + "px"; } };

function build(m) {
  const s = m.spec;
  const node = h("div", { class: `amark amark-${s.shape} amark-${s.color || "accent"}`, "data-mark": s.id, role: "note", "aria-label": `${m.client || "The agent"}: ${s.text || s.shape}` });
  const close = h("button", { class: "amark-x", "aria-label": "Remove this mark", title: "Remove this mark", onclick: () => { remove([s.id]); } }, "×");
  m.parts = {};
  if (["outline", "highlight", "underline", "circle"].includes(s.shape)) m.parts.shape = h("div", { class: "amark-shape" });
  if (s.shape === "arrow" || s.shape === "stroke") {
    m.parts.svg = svg("svg", { class: "amark-svg" });
    m.parts.line = svg(s.shape === "stroke" ? "polyline" : "line", { class: "amark-line" });
    m.parts.svg.append(m.parts.line);
    if (s.shape === "arrow") { m.parts.head = svg("polygon", { class: "amark-head" }); m.parts.svg.append(m.parts.head); }
  }
  if (s.shape === "pointer") {
    m.parts.cursor = svg("svg", { class: "amark-cursor", width: 22, height: 22, viewBox: "0 0 22 22" }, svg("path", { d: "M3 2l15 8-7 1.6L8 19z" }));
    m.parts.name = h("span", { class: "amark-name" }, m.client || "Agent");
  }
  if (s.shape === "step") m.parts.badge = h("span", { class: "amark-badge" }, String(s.number || 1));
  // The text is a text node: no markup, no links.
  m.parts.note = h("div", { class: "amark-note" }, s.text ? h("span", {}, s.text) : null, close);
  if (!s.text) m.parts.note.classList.add("amark-note-bare");
  if (!s.text && s.shape === "pointer") m.parts.note.hidden = true; // a pointer comes and goes with the agent
  node.append(...["shape", "svg", "cursor", "name", "badge", "note"].map((k) => m.parts[k]).filter(Boolean));
  return node;
}

function position(m) {
  const b = boxOf(m), s = m.spec, p = m.parts;
  m.node.hidden = !b;
  if (!b) return;
  const L = layer.getBoundingClientRect();
  const pad = s.shape === "circle" ? 9 : 4;
  if (p.shape) {
    if (s.shape === "underline") place(p.shape, b.x, b.y + b.h + 1, b.w, 3);
    else place(p.shape, b.x - pad, b.y - pad, b.w + 2 * pad, b.h + 2 * pad);
  }
  let side = s.side || (s.shape === "arrow" ? "right" : "bottom");
  // Keep the note on screen: flip to the side with room.
  if (side === "bottom" && b.y + b.h + 70 > L.height) side = "top";
  if (side === "right" && b.x + b.w + 240 > L.width) side = "left";
  if (side === "top" && b.y < 60) side = "bottom";
  if (side === "left" && b.x < 240) side = "right";
  const gap = s.shape === "arrow" ? 58 : 10;
  const cx = b.x + b.w / 2, cy = b.y + b.h / 2;
  const anchor = { top: [cx, b.y - gap], bottom: [cx, b.y + b.h + gap], left: [b.x - gap, cy], right: [b.x + b.w + gap, cy] }[side];
  if (p.svg) {
    place(p.svg, 0, 0, L.width, L.height);
    if (s.shape === "stroke") p.line.setAttribute("points", s.points.map(([x, y]) => `${b.x + x * b.w},${b.y + y * b.h}`).join(" "));
    else {
      const tip = { top: [cx, b.y - 5], bottom: [cx, b.y + b.h + 5], left: [b.x - 5, cy], right: [b.x + b.w + 5, cy] }[side];
      p.line.setAttribute("x1", anchor[0]); p.line.setAttribute("y1", anchor[1]); p.line.setAttribute("x2", tip[0]); p.line.setAttribute("y2", tip[1]);
      const ang = Math.atan2(tip[1] - anchor[1], tip[0] - anchor[0]), a = 9;
      p.head.setAttribute("points", [[0, 0], [-a, a / 2], [-a, -a / 2]].map(([x, y]) => `${tip[0] + x * Math.cos(ang) - y * Math.sin(ang)},${tip[1] + x * Math.sin(ang) + y * Math.cos(ang)}`).join(" "));
    }
  }
  if (p.cursor) { place(p.cursor, cx - 3, cy - 2); place(p.name, cx + 16, cy + 14); }
  if (p.badge) place(p.badge, b.x - 11, b.y - 11);
  const n = p.note;
  n.dataset.side = b.free ? "free" : side;
  const w = n.offsetWidth, hh = n.offsetHeight;
  let x = side === "left" ? anchor[0] - w : side === "right" ? anchor[0] : anchor[0] - w / 2;
  let y = side === "top" ? anchor[1] - hh : side === "bottom" ? anchor[1] : anchor[1] - hh / 2;
  if (p.cursor && side === "bottom") y += 22;
  if (s.shape === "stroke" && !s.target) { x = b.x + s.points[0][0] * b.w; y = b.y + s.points[0][1] * b.h - hh - 6; }
  // A mark without words: its close button sits on the corner of what it marks.
  if (!s.text && s.shape !== "stroke") { x = b.x + b.w - 5; y = b.y - 13; }
  place(n, Math.max(4, Math.min(x, L.width - w - 4)), Math.max(4, Math.min(y, L.height - hh - 4)));
}

// The layer covers the window (a title bar button can be marked); the agent's bar is
// above it, so no mark covers the bar.
function layout() {
  for (const m of marks.values()) { try { position(m); } catch { m.node.hidden = true; } }
}
new ResizeObserver(() => { if (marks.size) layout(); }).observe(view);
function changed() {
  layer.hidden = marks.size === 0;
  document.dispatchEvent(new CustomEvent("agent-marks", { detail: marks.size }));
}
function remove(ids) {
  for (const id of ids || [...marks.keys()]) { marks.get(id)?.node.remove(); marks.delete(id); }
  changed();
}
export const clearMarks = () => remove();
export const markCount = () => marks.size;

// What wipes them: another screen, the agent going, Esc, each mark's time, its own button,
// the bar's "Clear marks", and the agent's clear.
setInterval(() => {
  if (!marks.size) return;
  if (screenKey() !== shownOn) { remove(); return; }
  const now = Date.now(), late = [...marks.values()].filter((m) => now > m.until).map((m) => m.spec.id);
  if (late.length) remove(late);
  layout();
}, 250);
for (const ev of ["scroll", "resize"]) window.addEventListener(ev, () => { if (marks.size) layout(); }, { capture: true, passive: true });
document.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && marks.size && !document.querySelector("dialog[open]") && !isOpen()) remove(); }, true);
document.addEventListener("agent-clear-marks", () => remove());
on("hopsesh:agent-link", (l) => { if (!l) remove(); });

// ---- The intents ------------------------------------------------------------------------
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
intents.mark = async (i) => {
  const body = i.body || {};
  if (body.op === "clear") return { verdict: "ok", act: () => { remove(body.ids?.length ? body.ids : null); return { body: { cleared: true, on_screen: marks.size } }; } };
  // A screen that is still loading gets a short while; then each mark says found or not.
  const start = Date.now();
  let found;
  for (;;) {
    found = body.marks.map((s) => (s.target ? find(s.target) : { el: null, matches: 0 }));
    if (body.marks.every((s, n) => !s.target || found[n].el) || Date.now() - start > WAIT) break;
    await sleep(120);
  }
  const usable = body.marks.filter((s, n) => !s.target || found[n].el);
  const report = () => body.marks.map((s, n) => {
    const r = { id: s.id, found: !s.target || !!found[n].el };
    if (s.target) r.matches = found[n].matches;
    const m = marks.get(s.id), b = m && boxOf(m);
    if (b) r.box = [Math.round(b.x), Math.round(b.y), Math.round(b.w), Math.round(b.h)];
    return r;
  });
  if (!usable.length) return { verdict: "not_found", detail: "none of the marks' targets is on the screen: " + body.marks.map((s) => s.target?.text || s.target?.id).filter(Boolean).join(", ") };
  return { verdict: "ok", act: () => {
    if (body.op === "replace" || owner !== i.client || screenKey() !== shownOn) remove();
    owner = i.client; shownOn = screenKey();
    const quiet = !held();
    body.marks.forEach((s, n) => {
      if (s.target && !found[n].el) return;
      marks.get(s.id)?.node.remove();
      if (!marks.has(s.id) && marks.size >= MAX_ON_SCREEN) remove([marks.keys().next().value]);
      const m = { spec: s, el: found[n].el, client: i.client, until: Date.now() + (s.ttl_s || 120) * 1000 };
      // A target is scrolled into view only when that costs the person nothing.
      if (m.el && quiet) m.el.scrollIntoView({ block: "nearest", inline: "nearest" });
      m.node = build(m);
      layer.append(m.node);
      marks.set(s.id, m);
      if (s.text) live.textContent = `${i.client || "The agent"}: ${s.text}`;
    });
    changed(); layout();
    return { body: { marks: report(), on_screen: marks.size } };
  } };
};
intents.clear = async () => ({ verdict: "ok", act: () => { remove(); return { body: { cleared: true, on_screen: 0 } }; } });

// look: what the window shows. The owner's decision is that an agent may read all of it;
// a password field's content is the one thing never returned.
const secret = (el) => el.type === "password" || el.autocomplete === "current-password" || el.autocomplete === "new-password";
function controls(content) {
  const out = [], seen = new Set();
  for (const kind of ["tab", "menuitem", "column", "heading", "field", "row", "link", "button"]) {
    for (const el of document.querySelectorAll(KINDS[kind])) {
      if (out.length >= 400) return out;
      if (seen.has(el) || !visible(el)) continue;
      seen.add(el);
      const r = el.getBoundingClientRect();
      const c = { kind, label: label(el), box: [Math.round(r.left), Math.round(r.top), Math.round(r.width), Math.round(r.height)] };
      const id = stableName(el);
      if (id) c.id = id;
      if (el.disabled || el.getAttribute("aria-disabled") === "true") c.disabled = true;
      for (const [attr, name] of [["aria-selected", "selected"], ["aria-checked", "checked"], ["aria-expanded", "expanded"], ["aria-current", "current"]]) if (el.getAttribute(attr) === "true" || (attr === "aria-current" && el.getAttribute(attr))) c[name] = true;
      if (el.closest('[role="toolbar"], .titlebar, .toolbar')) c.in = "toolbar";
      if (el.closest("dialog[open]")) c.in = "dialog";
      if (content && kind === "field" && "value" in el) c.value = secret(el) ? "(not read: a password field)" : String(el.type === "checkbox" || el.type === "radio" ? el.checked : el.value).slice(0, 200);
      if (!c.label && c.value === undefined) continue;
      out.push(c);
    }
  }
  return out;
}
intents.look = async (i) => ({ verdict: "ok", act: async () => {
  const want = i.body || {}, body = { window: [window.innerWidth, window.innerHeight], marks: marks.size };
  const dlg = document.querySelector("dialog[open]");
  if (dlg) body.dialog = squash(dlg.getAttribute("aria-label") || dlg.querySelector("h1, h2, h3")?.textContent || "open");
  if (want.controls) body.controls = controls(!!want.content);
  if (want.content) {
    body.text = (view.innerText || "").slice(0, 40000);
    if (dlg) body.dialog_text = (dlg.innerText || "").slice(0, 10000);
    const shown = await api("TerminalScreen").catch(() => null);
    if (shown) body.terminal = shown;
    body.terminal_tabs = (await api("TerminalTabs").catch(() => [])).map((t) => ({ id: t.id, title: t.title, kind: t.kind, command: t.command, agent: t.agent, machine: t.machine, state: t.state, waiting: !!t.attention }));
  }
  return { body };
} });

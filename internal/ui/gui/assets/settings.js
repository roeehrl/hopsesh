// The Settings screen, in tabs: General, Machines (one machine, everything about it:
// hopsesh, the command, hooks and skill), Clouds, Desktop presence, Agents, History,
// Terminal, Updates.
import { api, on, h, fill, view, state, screen, go, loading, toast, fail, dialog, agentBadge, sys, cliHow, icon, ask, count, current, loadError, navigationID, errText, agentInfo, localAgents, words } from "./core.js";
import { LEVELS } from "./agent.js";
import { desktopSettings } from "./desktop-settings.js";
import { installGuarded, waitingFor, cancelDeferred, onDeferred } from "./term.js";
import { withCLI, loadHookHealth } from "./guard.js";
import { bindMachines, machinesPanel, cloudsPanel, pickMachine } from "./machines.js";

const SKILL_TEXT = {
  absent: ["Not installed", "st-ended"],
  current: ["Installed, up to date", "st-idle"],
  stale: ["Out of date", "st-warn"],
  modified: ["Installed, edited by you", "st-warn"],
  foreign: ["Another skill named hopsesh", "st-warn"],
  broken: ["Damaged", "st-error"],
};
const CLI_TEXT = {
  missing: ["Not installed", "st-ended"],
  ours: ["Installed, runs this app's hopsesh", "st-idle"],
  "other-app": ["Points to another copy of hopsesh.app", "st-warn"],
  dangling: ["Broken link: the app moved or was removed", "st-error"],
  standalone: ["A separately installed hopsesh is there", "st-warn"], // Windows: comes first on PATH
  foreign: ["Points to a different program", "st-warn"],
};
const CAPS = {
  live: "sees open sessions", stop: "quits open sessions", account: "knows its account",
  sanitize: "moves between accounts", read: "continues in other agents", write: "takes sessions from other agents",
  "native-replay": "replays commands natively", integrate: "can use the hopsesh skill", fork: "can fork", "remote-control": "remote control",
  app: "desktop app", import: "has its own importer", "post-install": "registers moved sessions",
  preview: "previews conversations", rename: "renames sessions",
  "cloud-list": "cloud list", "cloud-send": "cloud send", "cloud-fetch": "cloud bring", "cloud-follow": "follow-up", "cloud-archive": "cloud archive",
};

// cloudRow is one of an agent's clouds: what hopsesh can do there, in blue chips.
function cloudRow(a, c) {
  const order = ["cloud-list", "cloud-send", "cloud-fetch", "cloud-follow", "cloud-archive"];
  const caps = [...c.capabilities].sort((x, y) => order.indexOf(x) - order.indexOf(y)).map((cp) => cp === "cloud-list" && c.partial ? ["cloud list: only what hopsesh knows", "can part"] : [CAPS[cp] || cp, "can cl"]);
  const note = !caps.length ? `hopsesh does not reach ${c.title} yet.`
    : c.partial ? `${a.name} has no list command; Find in ${a.name} shows the rest. Archive is on the vendor's site only.`
    : c.fidelity === "native" ? "The whole conversation comes back." : "";
  return h("div", { class: "cloud-row" }, h("span", { style: "font-size:12.5px;font-weight:500" }, c.title),
    h("div", { style: "display:flex;gap:5px;flex-wrap:wrap" }, caps.map(([t, cls]) => h("span", { class: cls }, t))),
    note ? h("span", { class: "muted", style: "font-size:12px" }, note) : null);
}

let showLevel = "checkpoints";
let tab = "general";
export const currentTab = () => tab;
let s = null, saving = false;
let checkingUpdate = false, updateError = "", installing = "";

const chip = ([text, cls]) => h("span", { class: "chip " + cls }, text);
const title = (t, desc) => h("div", { style: "display:flex;flex-direction:column;gap:2px;min-width:0;flex:1 1 300px" }, h("span", { style: "font-weight:500" }, t), desc ? h("span", { class: "muted", style: "font-size:12px" }, desc) : null);
const card = (...kids) => h("section", { class: "card" }, h("div", { class: "dlg-body" }, kids));

// Refresh shared defaults before acknowledging a save: the user can immediately
// leave Settings and open a plan, which captures defaults from state.info.
async function run(fn, done) {
  if (saving) return;
  saving = true; render();
  try {
    await fn();
    state.info = await api("Info");
    if (done) toast(done);
  } catch (e) { fail(e); }
  saving = false;
  await load();
}

function save(patch) {
  if (saving) return;
  // Apply the privacy switch before navigating away: returning to Sessions must
  // never briefly reveal a preview while SaveSettings/Info are still in flight.
  if (patch.previews !== undefined) state.info.previews = patch.previews;
  Object.assign(s, patch);
  return run(() => api("SaveSettings", Object.assign({ appearance: s.appearance, layout: s.layout, original: s.original, syncCode: s.syncCode, pushSource: s.pushSource, updateCheck: s.updateCheck || "off", appIcons: s.appIcons, previews: s.previews }, patch)), "Saved");
}

function toggle(key, label, desc) {
  return h("label", { class: "opt" }, h("input", { type: "checkbox", checked: s[key], onchange: (e) => save({ [key]: e.target.checked }) }),
    h("span", {}, h("b", {}, label), h("span", { class: "muted" }, desc)));
}

function general() {
  return [
    card(h("span", { class: "sec-h" }, "Hopping sessions"),
      h("div", { class: "set-row" }, title("Repos folder", s.reposDir),
        h("button", { class: "btn", onclick: async () => { const d = await api("ChooseFolder", "Where should hopsesh clone repositories?").catch(fail); if (d) run(() => api("SetReposDir", d), "Saved"); } }, "Change…")),
      h("div", { class: "set-row" }, title("Clone layout", "Where a repository goes inside the repos folder."),
        h("select", { "aria-label": "Clone layout", onchange: (e) => save({ layout: e.target.value }) },
          h("option", { value: "flat", selected: s.layout === "flat" }, "<repos>/<name>"), h("option", { value: "ghq", selected: s.layout === "ghq" }, "<repos>/<host>/<owner>/<name>"))),
      h("div", { class: "set-row" }, title("When a session moves, the original", "Blocked: the copy left behind refuses new prompts until you move the session back, so moving back stays a clean return (recommended). Warned: you can still continue it, but the copies may diverge. Moving back always clears this; you can also remove it from one original."),
        seg("When a session moves, the original", s.original || "block", [["block", "Is blocked"], ["advise", "Shows a warning"], ["off", "Is left alone"]], (v) => save({ original: v }))),
      toggle("syncCode", "Bring the code along", "Fetch the session's commit (from the other machine if it isn't pushed) and fast-forward a clean checkout."),
      toggle("pushSource", "Push unpushed commits on the other machine first", "Off: commits are fetched straight from the other machine."),
      toggle("setUpIntegrations", "Add hooks and skill when hopsesh is set up on a machine", "Off: hopsesh asks first. Each machine's hooks and skill are in Machines.")),
    card(h("span", { class: "sec-h" }, "Agents in this window"),
      h("div", { class: "set-row" }, title("An agent shows its work here", "An agent connected through hopsesh's MCP server brings this window to what it does and points at it. Nothing: only when you ask it to. Results: once, when something is finished. Checkpoints: also when work starts and when it fails. Every step: each step, with a note."),
        seg("An agent shows its work here", showLevel, LEVELS.map(([v, t]) => [v, t[0].toUpperCase() + t.slice(1)]), async (v) => { try { await api("SetShowLevel", v); showLevel = v; toast("Saved"); } catch (e) { fail(e); } render(); }))),
    card(h("span", { class: "sec-h" }, "Appearance"),
      h("div", { class: "set-row" }, title("Color scheme", "Choose the look for Hopsesh, Quick access and the built-in terminal. System follows your device's appearance."),
        h("select", { "aria-label": "Color scheme", disabled: saving, onchange: e => save({ appearance: e.target.value }) },
          ["system", "light", "dark"].map(mode => h("option", { value: mode, selected: s.appearance === mode }, mode[0].toUpperCase() + mode.slice(1))))),
      toggle("appIcons", "Show each agent's own app icon", "When the agent's desktop app is installed here, its icon pictures the agent; otherwise hopsesh's own mark does."),
      toggle("previews", "Show conversation previews", "The inspector shows the end of the selected session's conversation, with Markdown formatting, read on its machine. Turn it off when you share your screen.")),
    card(h("span", { class: "sec-h" }, sys.Here),
      h("div", { class: "set-row" }, title("Receiving sessions", state.info.receive ? "On: your other machines can send sessions here." : `Off: ${sys.here} refuses sessions sent from other machines.`),
        h("button", { class: "btn", onclick: () => { tab = "machines"; render(); } }, "Machines…")),
      s.localNetworkGated ? h("div", { class: "set-row" }, title("Local network access", "macOS asks before hopsesh reaches machines on your local network. Machines on Tailscale don't need it."),
        h("button", { class: "btn", onclick: () => api("OpenLocalNetworkSettings").catch(fail) }, "Privacy & Security…")) : null,
      h("div", { class: "set-row" }, title("Settings", s.configDir), h("button", { class: "btn", onclick: () => api("Reveal", s.configDir).catch(fail) }, "Show")),
      h("div", { class: "set-row" }, title("Logs, undo and audit", s.stateDir), h("button", { class: "btn", onclick: () => api("Reveal", s.stateDir).catch(fail) }, "Show"))),
  ];
}

const experimental = (name) => `hopsesh's ${name} support is new: some of what it does is checked only against the versions it was tested with`;

// kindWords is a kind's name within a sentence: lower case ("voice conversations"), but
// a name that starts with its agent's keeps it ("Antigravity app conversations").
const kindWords = (a, k) => k.name.startsWith(a.name) ? k.name : k.name.charAt(0).toLowerCase() + k.name.slice(1);
function agents() {
  return s.agents.map((a) => {
    const caps = a.capabilities || [];
    const set = (enabled, rc, imp, done) => run(() => api("SetAgent", a.id, enabled, rc, imp), done);
    return card(
      h("div", { class: "set-row" },
        agentBadge(a.id, a.name),
        title(a.name, a.version ? `${a.version}${a.runtime === "app" ? " (built into the desktop app)" : ""} on ${sys.here}${a.folder ? " · " + a.folder : ""}` : `Not installed on ${sys.here}`),
        a.stability === "experimental" ? h("span", { class: "chip st-warn", title: experimental(a.name) }, "experimental") : null,
        h("button", { class: "switch", role: "switch", "aria-checked": a.enabled ? "true" : "false", "aria-label": `${a.name} on`,
          onclick: () => set(!a.enabled, a.remoteControl, a.import, a.enabled ? `${a.name} is off` : `${a.name} is on`) })),
      h("div", { style: "display:flex;gap:5px;flex-wrap:wrap" }, caps.filter((c) => !c.startsWith("cloud-")).map((c) => CAPS[c] || c).sort().map((c) => h("span", { class: "cap" }, c))),
      (a.clouds || []).map((c) => cloudRow(a, c)),
      // The chip's meaning as text too: a tooltip reaches neither the keyboard nor touch.
      a.stability === "experimental" ? h("span", { class: "muted", style: "font-size:12px" }, "Experimental: " + experimental(a.name) + ".") : null,
      a.tested?.length ? h("span", { class: "muted", style: "font-size:12px" }, "Tested with " + a.tested.join(", ")) : null,
      a.app ? h("span", { class: "muted", style: "font-size:12px" }, `Desktop app installed on ${sys.here}: ${a.app}`) : null,
      a.enabled && caps.includes("remote-control") ? h("label", { class: "opt" }, h("input", { type: "checkbox", checked: a.remoteControl, onchange: (e) => set(true, e.target.checked, a.import, "Saved") }),
        h("span", {}, h("b", {}, `Turn on Remote Control for sessions hopped into ${a.name}`), h("span", { class: "muted" }, "Reach them from your phone or other machines. Needs the agent's own subscription login."))) : null,
      a.enabled && caps.includes("import") ? h("label", { class: "opt" }, h("input", { type: "checkbox", checked: a.import, onchange: (e) => set(true, a.remoteControl, e.target.checked, "Saved") }),
        h("span", {}, h("b", {}, `Continue in ${a.name} with its own importer`), h("span", { class: "muted" }, "Instead of hopsesh's conversion, when it can read the other agent; hopsesh still adds its briefing. The plan can change it each time."))) : null,
      a.enabled ? (a.kinds || []).map((k) => h("label", { class: "opt" }, h("input", { type: "checkbox", checked: k.shown, onchange: (e) => run(() => api("SetAgentKind", a.id, k.id, e.target.checked), "Saved · applies at the next scan") }),
        h("span", {}, h("b", {}, `Show ${kindWords(a, k)}`), h("span", { class: "muted" }, k.note + " Hidden by default.")))) : null);
  });
}

// terminal is Settings → Terminal: where sessions and steps open, the user's terminal app,
// and the hopsesh Terminal window.
let ds = null, desktopError = null;
function desktop() { if (desktopError) return [loadError(desktopError, load)]; return ds ? [desktopSettings({...ds,os:state.info.os})] : [h("p", {}, "Reading desktop settings…")]; }
let ts = null, terminalError = "", loadSequence = 0;
// The terminal has its own layout/group controls. Reflect committed preferences
// without rebuilding Settings or dropping focus from an in-progress form edit.
on("hopsesh:terminal-preferences", prefs => {
  if (!ts) return;
  for (const [key, label] of [["placement", "Terminal placement"], ["grouping", "Group terminal tabs"]]) {
    ts[key] = prefs[key];
    document.querySelectorAll(`[role="radiogroup"][aria-label="${label}"] [role="radio"]`).forEach(button => {
      button.setAttribute("aria-checked", String(button.dataset.value === prefs[key]));
    });
  }
});
async function setTerm(patch) {
  if (saving) return;
  saving = true;
  const next = Object.assign({ app: ts.app, where: ts.where, font: ts.font, fontSize: ts.fontSize, scrollback: ts.scrollback, keepTabs: ts.keepTabs,
    grouping: ts.grouping, notify: ts.notify, closeEnded: ts.closeEnded, screenReader: ts.screenReader, systemConsole: ts.systemConsole }, patch);
  ts = Object.assign({}, ts, patch); // reflect this change while the form is locked
  render();
  try { await api("SetTerminalSettings", next); toast("Saved"); } catch (e) { fail(e); }
  ts = await api("TerminalSettings").catch(() => ts);
  state.info = await api("Info").catch(() => state.info);
  saving = false;
  if (current === "settings") render(); // unless the user went on meanwhile
}
function seg(label, value, choices, onpick) {
  return h("div", { class: "seg", role: "radiogroup", "aria-label": label },
    choices.map(([v, text]) => h("button", { role: "radio", "data-value": v, "aria-checked": value === v ? "true" : "false", onclick: () => onpick(v) }, text)));
}
const SHIELD = "M12 3 5 6v6c0 4.2 2.9 7.6 7 9 4.1-1.4 7-4.8 7-9V6z";
function terminal() {
  if (terminalError) return [loadError(terminalError, loadTerminal)];
  if (!ts) return [h("div", { class: "loading", role: "status" }, "Reading the terminal settings…")];
  const name = ts.name || sys.terminal;
  const installed = (ts.apps || []).filter((a) => a.installed);
  const iterm = installed.some((a) => a.id === "iterm2");
  const sw = (key, label, desc) => h("label", { class: "opt" }, h("input", { type: "checkbox", checked: ts[key], onchange: (e) => setTerm({ [key]: e.target.checked }) }),
    h("span", {}, h("b", {}, label), h("span", { class: "muted" }, desc)));
  return [
    h("span", { class: "muted", style: "font-size:12.5px" }, `Where hopsesh runs ${words([...agentNames(), "your shell"])} when you resume, bring back, hand off or sign in.`),
    card(h("span", { class: "sec-h" }, "Terminal workspace"),
      h("div", {class:"set-row"}, title("Placement", "Move the view of the same running programs. Separate window remains the default until you choose a panel."),
        seg("Terminal placement", ts.placement, [["bottom","Bottom panel"],["right","Right panel"],["separate","Separate window"]], async v => { try { await api("TerminalPlacement",v); } catch(e){fail(e);} })),
      h("div", {class:"set-row"}, title("Group terminal tabs", "Conversation families contain verified forks. Copies across machines or agents remain on their conversation branch."),
        seg("Group terminal tabs",ts.grouping,[["family","Family"],["session","Session"],["none","None"]],v=>setTerm({grouping:v})))),
    card(h("span", { class: "sec-h" }, "Where sessions open"),
      h("div", { class: "set-row" }, title("Resume sessions, hand-offs and bring-backs", `Hand-offs, bring-backs and sign-ins use Hopsesh Terminal unless you choose ${name}, because hopsesh needs to see how they end. Every tab keeps Open in my terminal.`),
        seg("Where sessions open", ts.where, [["here", "In this window"], ["terminal", `In ${name}`]], (v) => setTerm({ where: v }))),
      h("span", { class: "muted", style: "font-size:12px" }, (ts.where === "terminal" ? `${name} keeps running after hopsesh quits.` : "In this window: a Hopsesh Terminal tab in your chosen panel or separate window. Its program ends when hopsesh quits.")
        + " This is where a session first resumes; a session's Resume menu picks another place, and hopsesh remembers it for that agent."),
      h("div", { class: "set-row" }, title("My terminal", `Where Open in my terminal goes. Now: ${ts.name}.`),
        h("select", { "aria-label": "My terminal", onchange: (e) => setTerm({ app: e.target.value }) },
          h("option", { value: "", selected: !ts.app }, `Automatic (${ts.name})`),
          installed.map((a) => h("option", { value: a.id, selected: ts.app === a.id }, a.name)))),
      iterm ? h("span", { class: "muted", style: "font-size:12px" }, "iTerm2: hopsesh opens a new tab in its front window, labels it with the session, and shows a session's tab instead of opening it twice. It never types into iTerm2 or reads it.") : null,
      state.info?.desktopManaged ? h("div",{class:"set-row"},title("When the main window closes", "Desktop presence controls keeping the app running. Quitting always asks before ending active terminal programs."),h("button",{class:"btn",onclick:()=>go("settings","desktop")},"Desktop presence…")) : sw("keepTabs", "Keep tabs when the window closes", "Used when Desktop presence has no explicit close preference. Closing the window hides it while programs keep running. Quitting hopsesh ends every program in its tabs; hopsesh asks first. For work that must outlive hopsesh, use Open in my terminal."),
      sw("closeEnded", "Close a tab when its program ends", "When it ends well (a hand-off's step once hopsesh has its link). A program that failed keeps its tab, so you can read why."),
      sw("notify", "Tell me when a program waits for me", sys.mac
        ? "A notification when a tab you can't see waits for your answer. hopsesh writes the text; it never shows what the program printed. A program says it's waiting by ringing the terminal's bell or sending a notification; Claude Code does so only if you turn on its terminal bell (/config → Notifications), and hopsesh never changes an agent's settings for you."
        : "The terminal's taskbar button flashes when a tab you can't see waits for your answer. A program says it's waiting by ringing the terminal's bell or sending a notification; Claude Code does so only if you turn on its terminal bell (/config → Notifications).")),
    card(h("span", { class: "sec-h" }, "Look"),
      h("div", { class: "set-row" }, title("Font", `Fonts with box-drawing characters draw ${words(agentNames())} best. Empty: the system's monospace font.`),
        h("input", { class: "field", "aria-label": "Font", list: "term-fonts", value: ts.font, placeholder: sys.mac ? "SF Mono" : sys.win ? "Cascadia Mono" : "monospace", onchange: (e) => setTerm({ font: e.target.value.trim() }) }),
        h("datalist", { id: "term-fonts" }, ["SF Mono", "Menlo", "Monaco", "Cascadia Mono", "Cascadia Code", "Consolas", "JetBrains Mono", "Fira Code", "IBM Plex Mono", "Source Code Pro"].map((f) => h("option", { value: f })))),
      h("div", { class: "set-row" }, title("Size", `${sys.mac ? "⌘= and ⌘-" : "Ctrl+= and Ctrl+-"} in the terminal change it too.`),
        h("select", { "aria-label": "Font size", onchange: (e) => setTerm({ fontSize: Number(e.target.value) }) },
          Array.from({ length: 16 }, (_, i) => i + 9).map((n) => h("option", { value: n, selected: ts.fontSize === n }, `${n} pt`)))),
      h("div", { class: "set-row" }, title("Colors", `The terminal follows the app's light or dark look. Programs that ask for the background color get the real one, so ${words(agentNames())} pick a matching theme.`),
        h("span", { class: "ro-val", role: "status", "aria-label": "Colors: follow the app (not a setting)", title: "The only choice for now" }, "Follow the app")),
      h("div", { class: "set-row" }, title("Scrollback", "Kept in memory only, and gone when the tab closes."),
        h("select", { "aria-label": "Scrollback", onchange: (e) => setTerm({ scrollback: Number(e.target.value) }) },
          (ts.scrollbacks || []).map((n) => h("option", { value: n, selected: ts.scrollback === n }, `${n.toLocaleString("en")} lines`))))),
    card(h("span", { class: "sec-h" }, "Accessibility"),
      h("div", { class: "set-row" }, title("Screen reader mode", `Makes the terminal's text readable line by line and announces new output. Automatic turns it on while ${sys.mac ? "VoiceOver" : sys.win ? "Narrator or another screen reader" : "a screen reader"} runs.`),
        seg("Screen reader mode", ts.screenReader, [["", "Automatic"], ["on", "On"], ["off", "Off"]], (v) => setTerm({ screenReader: v })))),
    sys.win ? card(h("span", { class: "sec-h" }, "On Windows"),
      h("label", { class: "opt" }, h("input", { type: "checkbox", checked: !ts.systemConsole, disabled: !ts.bundled, onchange: (e) => setTerm({ systemConsole: !e.target.checked }) }),
        h("span", {}, h("b", {}, "Use the bundled console host (recommended)"), h("span", { class: "muted" }, ts.bundled
          ? `hopsesh carries Microsoft's newer console host for its tabs; ${words(agentNames())} draw correctly with it. Turn it off only if a security tool blocks it.`
          : "This copy of hopsesh has no bundled console host, so tabs use Windows' own.")))) : null,
    card(h("span", { class: "sec-h" }, "Safety"),
      [["Programs can never read your clipboard.", "Pasting is always something you do."],
        ["hopsesh never types into a program.", "It starts the command; you answer every question, including Claude Code's trust question."],
        ["Sign-in and shell tabs are never recorded.", "hopsesh never reads your sign-in tokens."],
        ["Nothing a terminal shows is written to disk,", "to the activity log or to crash reports."],
        ["Links open only after you confirm them.", "Only web links (http and https) open from a terminal, and hopsesh shows you the whole address first."]]
        .map(([b, t]) => h("div", { class: "safety" }, icon(SHIELD, 15), h("span", {}, h("b", {}, b), " ", h("span", { class: "muted" }, t))))),
  ];
}

function skill() {
  const sk = s.skill || {}, copies = sk.copies || [], rules = sk.rules || [];
  const addRules = h("input", { type: "checkbox" });
  const install = (force, withRules, done) => run(() => withCLI(() => api("InstallSkill", force, withRules)), done);
  const acts = [];
  if (sk.state === "absent") acts.push(h("button", { class: "btn primary", onclick: () => install(false, addRules.checked, "Installed the hopsesh skill") }, "Install the skill"));
  if (sk.state === "stale" || sk.state === "broken") acts.push(h("button", { class: "btn primary", onclick: () => install(false, addRules.checked, "Updated the hopsesh skill") }, sk.state === "broken" ? "Repair" : "Update"));
  if (sk.state === "modified") acts.push(h("button", { class: "btn", onclick: () => install(true, false, "Replaced it; your version is kept as a backup") }, "Replace with hopsesh's version"));
  if (sk.state === "foreign") acts.push(h("button", { class: "btn", onclick: () => install(true, addRules.checked, "Replaced it; the old one is kept as a backup") }, "Replace it (keeps a backup)"));
  if (sk.state && sk.state !== "absent" && sk.state !== "foreign") acts.push(h("button", { class: "btn", onclick: () => run(() => api("RemoveSkill", sk.state === "modified"), "Removed the hopsesh skill") }, "Remove"));
  acts.push(h("button", { class: "btn", onclick: preview }, "What it tells your agents"));
  const missing = rules.filter((r) => !r.present);
  // An agent folder whose rules hopsesh's protection plugin applies (OpenCode's): without
  // the plugin there, or with one the agent doesn't load, they are written but do nothing.
  const pluginOf = (r) => (s.noticeHooks || []).find((x) => x.plugin && x.agent === r.agentId && (r.profile ? x.profile === r.profile : !x.profileLabel));
  const unapplied = rules.filter((r) => { const x = r.present && pluginOf(r); return x && (!x.installed || x.trust?.state === "missing"); });
  const why = [...new Set(unapplied.map((r) => pluginOf(r).installed ? "isn't loaded" : "isn't installed"))].sort().join(" or ");
  return [card(
    h("div", { class: "set-row" }, title("The hopsesh skill", "Teaches each installed agent to find your sessions, hop one here, continue it in another agent or send it on. It shows you the plan and acts only after you say yes."),
      chip(SKILL_TEXT[sk.state] || [sk.state, ""])),
    copies.map((cp) => h("div", { class: "item" }, h("span", { class: "badge " + (cp.status.state === "current" ? "ok" : cp.status.state === "absent" ? "warn" : "err") }, cp.status.state === "current" ? "✓" : "!"),
      h("div", { style: "display:flex;flex-direction:column;gap:2px;min-width:0" }, h("span", {}, (cp.agents || []).join(", ") + " · " + (SKILL_TEXT[cp.status.state] || [cp.status.state])[0]),
        h("span", { class: "muted mono", style: "font-size:11px;overflow-wrap:anywhere" }, cp.dir),
        cp.status.state === "stale" ? h("span", { class: "muted", style: "font-size:12px" }, `Installed by hopsesh ${cp.status.installedVersion || "(older)"}; this is ${s.version}.`) : null,
        cp.status.state === "modified" ? h("span", { class: "muted", style: "font-size:12px" }, `You edited ${(cp.status.changedFiles || []).join(", ")}, so hopsesh leaves it alone.`) : null))),
    ["absent", "stale", "broken", "foreign"].includes(sk.state) ? h("label", { class: "opt" }, addRules,
      h("span", {}, h("b", {}, "Let agents run read-only hopsesh commands without asking"), h("span", { class: "muted" }, "Listing and planning; hopping a session always asks. Adds rules to each agent's settings."))) : null,
    rules.length && !missing.length ? h("span", { class: "muted", style: "font-size:12px" }, "Read-only hopsesh commands are allowed in " + rules.map((r) => r.agent).join(" and ") + "; hops ask.")
      : missing.length && (sk.state === "current" || sk.state === "modified") ? h("div", { class: "set-row" },
        h("span", { class: "muted", style: "font-size:12px" }, missing.map((r) => r.agent).join(" and ") + " ask you before every hopsesh command."),
        h("button", { class: "btn", onclick: () => install(sk.state === "modified", true, "Agents can now list and plan without asking; hops still ask") }, "Allow read-only commands")) : null,
    unapplied.length ? h("span", { class: "warn", style: "font-size:12px" }, `${unapplied.map((r) => r.agent).join(" and ")} ${unapplied.length === 1 ? "applies" : "apply"} these rules through hopsesh's plugin, which ${why}, so they have no effect there yet. ${why.includes("loaded") ? "Protection hooks (Settings › Machines) says why." : "Install the plugin under Protection hooks (Settings › Machines)."}`) : null,
    h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" }, acts),
    h("span", { class: "muted mono", style: "font-size:11px" }, `runs ${s.skillBin}`))];
}

// hopsesh's MCP server in each agent's MCP settings: the same actions as the command line's
// hopsesh mcp status, install and remove.
const MCP_TEXT = {
  absent: ["Not installed", "st-ended"], current: ["Installed", "st-idle"], stale: ["Points at another hopsesh", "st-warn"],
  foreign: ["Another server named hopsesh", "st-warn"], broken: ["Settings file can't be read", "st-error"], unmanaged: ["Added by the agent itself", ""],
};
function mcp() {
  const copies = s.mcp || [], state = s.mcpState || "absent";
  if (!copies.length) return [];
  const managed = copies.filter((c) => c.state !== "unmanaged"), own = copies.filter((c) => c.state === "unmanaged");
  // What a call left alone is told at once; the list shows the rest.
  const act = (method, force, done) => run(async () => {
    const out = await withCLI(() => api(method, force));
    const failed = (out || []).filter((c) => c.error);
    if (failed.length) throw new Error(failed.map((c) => `${c.agent}: ${c.error}`).join("; "));
  }, done);
  const acts = [];
  if (state === "absent") acts.push(h("button", { class: "btn primary", onclick: () => act("InstallMCP", false, "Added hopsesh's MCP server; start a new session in your agent to use it") }, "Install the MCP server"));
  if (state === "stale") acts.push(h("button", { class: "btn primary", onclick: () => act("InstallMCP", false, "Updated hopsesh's MCP server") }, "Update"));
  if (state === "current" && own.length) acts.push(h("button", { class: "btn", onclick: () => act("InstallMCP", false, "Added hopsesh's MCP server") }, "Add to " + own.map((c) => c.agent).join(" and ")));
  if (state === "foreign") acts.push(h("button", { class: "btn", onclick: () => act("InstallMCP", true, "Replaced it; the settings file is kept as a backup") }, "Replace it (keeps a backup)"));
  if (managed.some((c) => c.state === "current" || c.state === "stale")) acts.push(h("button", { class: "btn", onclick: () => act("RemoveMCP", false, "Removed hopsesh's MCP server") }, "Remove"));
  const line = (c) => c.state === "unmanaged" ? h("span", { class: "muted mono", style: "font-size:11px;overflow-wrap:anywhere" }, (c.manual || []).join(" "))
    : h("span", { class: "muted mono", style: "font-size:11px;overflow-wrap:anywhere" }, c.path);
  const note = (c) => c.state === "unmanaged" ? c.reason + ". Install runs the agent's own command above."
    : c.state === "broken" ? c.detail
    : c.state === "foreign" || c.state === "stale" ? "It starts " + [c.command, ...(c.args || [])].join(" ")
    : "";
  return [card(
    h("div", { class: "set-row" }, title("The hopsesh MCP server", "Lets each installed agent use hopsesh directly, as tools. Reading runs at once; anything that changes something asks you first, and a password is typed in a terminal window, never given to the agent."),
      chip(MCP_TEXT[state] || [state, ""])),
    copies.map((c) => h("div", { class: "item" }, h("span", { class: "badge " + (c.state === "current" ? "ok" : c.state === "absent" || c.state === "unmanaged" ? "warn" : "err") }, c.state === "current" ? "✓" : c.state === "unmanaged" ? "·" : "!"),
      h("div", { style: "display:flex;flex-direction:column;gap:2px;min-width:0" }, h("span", {}, c.agent + " · " + (MCP_TEXT[c.state] || [c.state])[0]),
        line(c), note(c) ? h("span", { class: "muted", style: "font-size:12px" }, note(c)) : null))),
    h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" }, acts),
    h("span", { class: "muted", style: "font-size:12px" }, "Agents read their MCP servers when a session starts. The skill tells them to use these tools first."))];
}

function cli() {
  const c = s.cli || {};
  const acts = [];
  if (c.cannotInstall && c.state !== "ours") acts.push(h("span", { class: "muted", style: "font-size:12px" }, c.cannotInstall));
  else if (["missing", "other-app", "dangling"].includes(c.state)) acts.push(h("button", { class: "btn primary", onclick: () => run(() => api("InstallCLI", false), "The hopsesh command now runs this app's version") },
    c.state === "missing" ? "Install command" : c.state === "dangling" ? "Repair" : "Use this app's version"));
  else if (c.state === "standalone" || c.state === "foreign") {
    acts.push(h("span", { class: "muted", style: "font-size:12px;flex-basis:100%" },
      `You have hopsesh ${c.version || ""}${c.version ? " " : ""}at `, h("span", { class: "mono" }, c.target || c.path), `, installed separately. Use this app's instead${sys.win ? "" : " (the old one is kept as a backup)"}, or keep both: updating hopsesh then updates both, and Machines shows when they differ.`));
    acts.push(h("button", { class: "btn", onclick: () => run(() => api("InstallCLI", true), sys.win ? "New terminal windows now run this app's hopsesh" : "Replaced; the previous one is kept as a backup") },
      sys.win ? "Use this app's first" : "Use this app's (keeps a backup)"));
  }
  if (["ours", "other-app", "dangling"].includes(c.state)) acts.push(h("button", { class: "btn", onclick: () => run(() => api("UninstallCLI"), "Removed the hopsesh command") }, "Uninstall command"));
  return [card(
    h("div", { class: "set-row" }, title("The hopsesh command", `${cliHow()}, so any terminal, your agents and your other machines can run it. It updates with the app.`), chip(CLI_TEXT[c.state] || [c.state, ""])),
    c.target && !sys.win ? h("span", { class: "muted mono", style: "font-size:11px;overflow-wrap:anywhere" }, `${c.path} → ${c.target}`) : null,
    h("div", { style: "display:flex;gap:8px;flex-wrap:wrap;align-items:center" }, acts),
    !c.dirOnPath && !sys.win ? h("div", { class: "item" }, h("span", { class: "badge warn" }, "!"),
      h("div", { style: "display:flex;flex-direction:column;gap:6px;min-width:0" }, h("span", {}, "~/.local/bin is not on your PATH"),
        h("span", { class: "muted", style: "font-size:12px" }, c.pathAdded ? `hopsesh added it to ${c.profile}; new terminal windows pick it up.` : `Add this line to ${c.profile}, or let hopsesh add it:`),
        c.pathAdded ? null : h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" }, h("div", { class: "term", style: "flex:1 1 260px" }, c.pathLine),
          h("button", { class: "btn", onclick: async () => { await api("CopyText", c.pathLine); toast("Copied"); } }, "Copy"),
          h("button", { class: "btn", onclick: () => run(() => api("AddCLIToPath"), "Added; open a new terminal window") }, "Add it for me")))) : null,
    c.resolves ? h("span", { class: "muted", style: "font-size:12px" }, `In ${sys.terminal}, hopsesh runs `, h("span", { class: "mono" }, c.resolves)) : null)];
}

function updates() {
  const u = checkingUpdate || updateError ? null : state.update;
  return [card(
    h("div", { class: "set-row" }, title(`hopsesh ${s.version}`, checkingUpdate ? "Checking GitHub for the newest release…" : u?.newer ? `hopsesh ${u.latest} is available.` : u?.latest ? "This is the newest version." : ""),
      u?.newer && u.canInstall && waitingFor() === "update" ? [h("span", { class: "muted", role: "status" }, "Installs once the agents in your tabs finish their turns"),
        h("button", { class: "btn", onclick: cancelDeferred }, "Don't wait"), h("button", { class: "btn", onclick: () => { cancelDeferred(); installUpdate(u); } }, "Install now…")] : null,
      u?.newer && u.canInstall && waitingFor() !== "update" ? h("button", { class: "btn primary", disabled: !!installing, onclick: () => installUpdate(u) }, installing || "Install and restart") : null,
      u?.newer ? h("button", { class: u.canInstall ? "btn" : "btn primary", onclick: () => api("OpenURL", u.url).catch(fail) }, "See what's new") : null,
      h("button", { class: "btn", disabled: checkingUpdate, onclick: checkUpdateNow }, checkingUpdate ? "Checking…" : "Check now")),
    updateError ? h("div", { role: "alert", class: "warn" }, updateError) : null,
    h("label", { class: "opt" }, h("input", { type: "checkbox", checked: s.updateCheck === "on", onchange: (e) => save({ updateCheck: e.target.checked ? "on" : "off" }) }),
      h("span", {}, h("b", {}, "Check GitHub once a day for new versions"), h("span", { class: "muted" }, "Only the release list is fetched; nothing about you is sent."))))];
}

async function checkUpdateNow() {
  if (checkingUpdate) return;
  checkingUpdate = true; updateError = "";
  ++state.updateCheckRevision;
  state.update = null;
  render();
  try { state.update = await api("LatestRelease"); }
  catch (e) { updateError = errText(e); fail(e); }
  finally { checkingUpdate = false; render(); }
}

// installUpdate installs the new version over this app (the backend verifies it first),
// which then reopens, with the sessions its tabs ran.
async function installUpdate(u) {
  await installGuarded(u.latest, (t) => { installing = t; render(); });
  render();
}
onDeferred(() => render());

async function preview() {
  try {
    const text = await api("SkillPreview");
    const d = dialog(h("h2", { style: "margin:0;font-size:16px" }, "What the skill tells your agents"),
      h("div", { class: "brief", style: "max-height:60vh" }, text),
      h("div", { class: "dlg-foot" }, h("button", { class: "btn", onclick: () => d.close() }, "Close")));
  } catch (e) { fail(e); }
}

// history is Settings → History: how much conversation a transfer carries into the
// destination's context, and the resources reading and preserving history may use.
let hs = null, historyError = "";
const kib = (n) => n >= 1000 ? `${Math.round(n / 1000)}k` : String(n);
const mib = (n) => n >= 1024 ? `${n / 1024} GB` : `${n} MB`;
async function setHistory(patch) {
  if (saving) return;
  saving = true;
  const next = Object.assign({ contextBudget: hs.contextBudget, older: hs.older, readMemoryMB: hs.readMemoryMB, recordMB: hs.recordMB, archiveMB: hs.archiveMB, lineageMB: hs.lineageMB, nativeFileMB: hs.nativeFileMB }, patch);
  hs = Object.assign({}, hs, patch);
  render();
  try { await api("SetHistorySettings", next); toast("Saved"); } catch (e) { fail(e); }
  hs = await api("HistorySettings").catch(() => hs);
  saving = false;
  if (current === "settings") render();
}
function sizeRow(key, label, desc, choices, defBytes) {
  const def = defBytes / (1 << 20);
  const value = hs[key] || def;
  return h("div", { class: "set-row" }, title(label, desc),
    h("select", { "aria-label": label, onchange: (e) => setHistory({ [key]: Number(e.target.value) }) },
      [...new Set([...choices, value])].sort((a, b) => a - b).map((n) => h("option", { value: n, selected: value === n }, mib(n) + (n === def ? " (default)" : "")))));
}
function history() {
  if (historyError) return [loadError(historyError, loadHistory)];
  if (!hs) return [h("div", { class: "loading", role: "status" }, "Reading the history settings…")];
  const d = hs.defaults;
  return [
    h("span", { class: "muted", style: "font-size:12.5px" }, "When a session continues in another agent, hopsesh gives the destination a bounded working context and keeps the complete conversation in a portable archive the agent can consult."),
    card(h("span", { class: "sec-h" }, "Handoff context"),
      h("div", { class: "set-row" }, title("Context budget", "Automatic uses up to 30% of the destination model's context, less what the session already holds. A smaller budget leaves the agent more room to work; it can never exceed what the model allows."),
        h("select", { "aria-label": "Context budget", onchange: (e) => setHistory({ contextBudget: Number(e.target.value) }) },
          hs.contextBudgets.map((n) => h("option", { value: n, selected: (hs.contextBudget || 0) === n }, n ? `Up to ${kib(n)} (estimate)` : "Automatic (recommended)")))),
      h("div", { class: "set-row" }, title("Older conversation", "What happens to history that does not fit. Either way, nothing is lost: omitted history stays in the portable archive, and the agent is told it was left out."),
        seg("Older conversation", hs.older || "extract", [["extract", "Extract + recent turns"], ["recent", "Recent turns only"]], (v) => setHistory({ older: v }))),
      h("span", { class: "muted", style: "font-size:12px" }, (hs.older === "recent"
        ? "Recent turns only: the destination gets the newest complete turns and a note saying how many older entries were left out."
        : "Extract: the latest native summary or earlier briefing, recent requests and the last agent reply, condensed and labeled as an extract (not an AI summary), then the recent turns.")
        + " Sizes are conservative upper estimates, not exact token counts.")),
    card(h("span", { class: "sec-h" }, "Resources (advanced)"),
      h("span", { class: "muted", style: "font-size:12px" }, "Limits that keep a very large session from exhausting memory or disk. When one is reached, the transfer stops before anything is written, names the limit, and leaves the source and any existing destination unchanged. History is never silently truncated."),
      sizeRow("readMemoryMB", "Reading memory", "Conversation a native transcript may hold in memory while hopsesh reads it.", hs.readMemoryMBs, d.readBytes),
      sizeRow("recordMB", "Largest record", "One native record (a single message or tool result). Cannot exceed reading memory.", hs.recordMBs, d.recordBytes),
      sizeRow("archiveMB", "Portable archive", "The preserved archive, including earlier transfers. Also the disk it may use per session.", hs.archiveMBs, d.archiveBytes),
      sizeRow("lineageMB", "Movement ledger", "Saved transfer history and return checkpoints. Raising this limit preserves the complete ledger; nothing is truncated.", hs.lineageMBs, d.lineageBytes),
      sizeRow("nativeFileMB", "Native file checks", "Whole native files read to verify forks, recover an interrupted write, or check a staged copy.", hs.nativeFileMBs, d.nativeFileBytes)),
  ];
}
async function loadHistory() {
  historyError = ""; hs = null;
  try { hs = await api("HistorySettings"); } catch (e) { historyError = errText(e); }
  if (current === "settings" && tab === "history") render();
}

// This machine's command, skill and protection hooks are shown on its page in Machines.
const machines = () => machinesPanel({ here: () => [...cli(), ...skill(), ...mcp(), noticeSetup()] });
const TABS = [["general", "General", general], ["machines", "Machines", machines], ["clouds", "Clouds", cloudsPanel], ["desktop", "Desktop presence", desktop], ["agents", "Agents", agents], ["history", "History", history], ["terminal", "Terminal", terminal], ["updates", "Updates", updates]];
// Tabs that became part of This machine's page in Machines.
const HERE_TABS = ["hooks", "skill", "mcp", "cli"];

// The machine tab needs room for a list beside details.
const WIDE = ["machines"];
bindMachines(() => current === "settings" && ["machines", "clouds"].includes(tab), () => render());

function render() {
  if (current !== "settings") return;
  const page = view.querySelector(".page");
  const scrollTop = page?.getAttribute("aria-labelledby") === "tab-" + tab ? page.scrollTop : 0;
  const [, name, body] = TABS.find((t) => t[0] === tab);
  fill(view, h("div", { class: "three" },
    h("nav", { class: "tabs", role: "tablist", "aria-label": "Settings", "aria-orientation": "vertical" },
      TABS.map(([id, label]) => h("button", { class: "tab", role: "tab", id: "tab-" + id, "aria-selected": tab === id ? "true" : "false", tabindex: tab === id ? "0" : "-1",
        onclick: () => { tab = id; render(); view.querySelector("#tab-" + id).focus(); },
        onkeydown: (e) => {
          const i = TABS.findIndex((t) => t[0] === tab);
          const n = e.key === "ArrowDown" ? i + 1 : e.key === "ArrowUp" ? i - 1 : -1;
          if (n >= 0 && n < TABS.length) { e.preventDefault(); tab = TABS[n][0]; render(); view.querySelector("#tab-" + tab).focus(); }
        } }, label)),
      h("button", {class:"tab",onclick:()=>go("accounts")}, "Accounts"),
      h("span", { class: "spacer" })),
    h("div", { class: "page", role: "tabpanel", "aria-labelledby": "tab-" + tab }, h("div", { class: "page-in", style: WIDE.includes(tab) ? "max-width:1180px" : "max-width:760px" }, h("h1", {}, name), saving ? h("p", { role: "status" }, "Saving changes…") : null, h("fieldset", { class: "settings-fields", disabled: saving, "aria-busy": String(saving) }, body())))));
  view.querySelector(".page").scrollTop = scrollTop;
}

async function loadTerminal() {
  terminalError = ""; ts = null;
  if (current === "settings" && tab === "terminal") render();
  const n = loadSequence, visit = navigationID();
  try { const result = await api("TerminalSettings"); if (n !== loadSequence || visit !== navigationID()) return; ts = result; }
  catch (e) { if (n !== loadSequence || visit !== navigationID()) return; terminalError = errText(e); }
  if (current === "settings" && tab === "terminal") render();
}
async function load() {
  const n = ++loadSequence, visit = navigationID();
  const [settings, desktop] = await Promise.allSettled([api("Settings"), api("DesktopSettings")]);
  if (n !== loadSequence || visit !== navigationID() || current !== "settings") return;
  if (settings.status === "rejected") { fill(view, loadError(settings.reason, load)); return; }
  s = settings.value;
  showLevel = await api("ShowLevel").catch(() => showLevel);
  ds = desktop.status === "fulfilled" ? desktop.value : null;
  desktopError = desktop.status === "rejected" ? desktop.reason : null;
  render();
  await Promise.all([loadTerminal(), loadHistory()]);
}

screen("settings", async (which, pick) => {
  if (HERE_TABS.includes(which)) { which = "machines"; pick = "here"; }
  if (which) tab = which;
  if (pick) pickMachine(pick);
  if (!s) loading("Reading the settings…");
  await load();
});

// agentNames name the agents on machines, for sentences.
const agentNames = () => localAgents(true).map((a) => a.name);
const agentName = (id) => agentInfo(id)?.name || id;

// hookName is the agent's name, with the account only when the agent has several here.
function hookName(hook, hooks) {
  const name = agentName(hook.agent);
  return hooks.filter((x) => x.agent === hook.agent).length > 1 ? `${name} (${hook.profileLabel || hook.profile || "default account"})` : name;
}

// installHooks reports each item's own failure (the call itself succeeds when one agent
// cannot take the hook).
const installHooks = (id, profile) => withCLI(() => api("InstallNoticeHooks", id, profile)).then((res) => {
  const bad = (res || []).filter((x) => x.result === "failed" || id && x.result === "unsupported");
  if (bad.length) throw new Error(bad.map((x) => `${agentName(x.agent)}: ${x.reason}`).join("; "));
  return res;
});

function noticeSetup() {
  const hooks = s.noticeHooks || [];
  const off = s.original === "off";
  // trustWords is what the agent says of an installed hook: trusted (Codex) or loaded (a
  // plugin: OpenCode's), with the checks that failed and let it go on (a hook fails open).
  const trustWords = (hook) => {
    const t = hook.trust, app = agentName(hook.agent);
    if (!t) return "";
    const failed = t.failures ? ` · ${t.failures} failed check${t.failures === 1 ? "" : "s"}` : "";
    if (hook.plugin) return (t.state === "trusted" ? " · loaded by " + app : t.state === "missing" ? " · not loaded by " + app : " · not confirmed loaded yet") + failed;
    // An agent with no approval step for hooks (Antigravity) runs one as soon as it is
    // there: nothing was approved, so it does not read "trusted".
    if (t.state === "trusted" && !agentInfo(hook.agent)?.hookReview) return ` · ${app} runs it without asking` + failed;
    return (t.state === "trusted" ? " · trusted by the agent" : t.state === "needs-review" ? " · waiting for your approval in the agent" : t.state === "disabled" ? " · turned off in the agent" : t.state === "missing" ? " · not seen by the agent" : " · trust not verified") + failed;
  };
  const noun = (hook) => hook.plugin ? "plugin" : "hook";
  const plugins = [...new Set(hooks.filter((x) => x.plugin).map((x) => agentName(x.agent)))];
  return card(h("span", {class:"sec-h"}, "Protection hooks"),
    h("span", {class:"muted"}, "Blocking and warnings work through a small hook each agent runs before a prompt. The hooks run the hopsesh command."
      + plugins.map((n) => ` In ${n} it is a plugin, which ${n} loads by itself: it refuses a blocked session's tool calls (${n} can't refuse a prompt) and tells the agent why.`).join("")
      + localAgents().filter((a) => a.hookReview).map((a) => ` ${a.name} runs a new hook only after you approve it in ${a.name} (/hooks); hopsesh checks and tells you, and never approves hooks for you.`).join("")),
    s.noticeHooksError && s.cliReady ? h("span", {class:"warn"}, s.noticeHooksError) : null,
    !s.cliReady ? h("span", {class:"warn"}, "The hopsesh command is not installed; installing a hook installs it first.") : null,
    ...hooks.map(hook => h("div", {class:"set-row"},
      title(hookName(hook, hooks) + (hook.plugin ? " plugin" : ""), `${hook.installed ? "Installed" : "Not installed"}${hook.installed ? trustWords(hook) : ""}${hook.outdated ? " · out of date" : ""}${hook.reason ? " · " + hook.reason : ""}`),
      hook.trust && hook.trust.state !== "trusted" && hook.trust.fix ? h("span", {class:"muted",style:"font-size:12px"}, hook.trust.fix) : null,
      (hook.trust?.failures || hook.trust?.state === "missing") && hook.trust.detail ? h("span", {class:"muted",style:"font-size:12px"}, hook.trust.detail) : null,
      hook.installed && hook.outdated ? h("button", {class:"btn primary",disabled:off,onclick:()=>run(()=>installHooks(hook.agent,hook.profile),"Plugin updated")}, "Update plugin") : null,
      // Installed, but the agent doesn't run it (and its own settings don't leave it out):
      // installing it again may fix it.
      hook.installed && !hook.outdated && hook.trust?.state === "missing" && !hook.trust.excluded ? h("button", {class:"btn primary",disabled:off,onclick:()=>run(()=>installHooks(hook.agent,hook.profile),hook.plugin ? "Plugin installed again" : "Hook installed again")}, `Install ${noun(hook)} again`) : null,
      hook.installed ? h("button", {class:"btn",onclick:()=>run(()=>api("RemoveNoticeHooks",hook.agent,hook.profile),hook.plugin ? "Plugin removed" : "Hook removed")}, "Remove " + noun(hook))
      : h("button", {class:"btn",disabled:!hook.supported || off,onclick:()=>run(()=>installHooks(hook.agent,hook.profile),hook.plugin ? "Plugin installed" : "Hook installed")}, "Install " + noun(hook)))),
    h("div", {style:"display:flex;gap:8px;flex-wrap:wrap"},
      h("button", {class:"btn",disabled:off,onclick:()=>run(()=>installHooks("",""),"Hooks installed")}, "Install all hooks"),
      h("button", {class:"btn",onclick:()=>run(()=>loadHookHealth(true))}, "Check again")));
}

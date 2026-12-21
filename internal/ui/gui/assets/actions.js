// What can be done with a session, in one vocabulary where the preposition says what
// changes: Resume in ‹place› (the program it runs in), Show in ‹place› (nothing), Bring to
// this Mac… and Send to ‹machine›… (the machine), Continue with ‹agent›… (the agent), Hand
// off to ‹cloud›… (to a cloud). model(e) is a session's whole action row: its status line,
// the primary (a split button whose menu lists the other places), Move ▾ and ⋯; the row's
// button, ↩, ⌘↩ and the palette all come from it.
import { refreshSelection } from "./sessions.js";
import { changeDirDialog } from "./cd-dialog.js";
import { role, removeBlock, restoreBlock, isOldCopy, askOldCopy, onContinueOld, destination, movedTo } from "./guard.js";
import { go, api, state, sys, here, agentInfo, agentShort, agentHas, localAgents, appPlace, isAppPlace, words, cloudOf, cloudTitle, toast, fail, errText, cap, entries, count, ago, h, icon, ICONS, agentBadge, pending, onMachine } from "./core.js";
import { returnActions, returnChooser, showMovementDestination, deleteOldCopy, cleanupCopies } from "./returns.js";
import { planFor, chooseTarget, bringLive } from "./plan.js";
import { tabs, resume, showTerminal, moveToTerminal, openShell, associateShell, signIn } from "./term.js";
import { planHandoff } from "./handoff.js";
import { planHop } from "./hop.js";

export const key = (e) => e.machine + "\u0000" + e.key;

// liveOf is how a session runs now: what presence last read (every few seconds), else
// the scan's.
export function liveOf(e) {
  return state.presence?.[key(e)] || { live: e.live, status: e.status, needs: e.needs, app: e.app, places: e.places || [], remoteControl: e.remoteControl, remoteUrl: e.remoteUrl };
}

// appWord names an agent's desktop app: "Claude" for Claude Code.
export const appWord = (e) => liveOf(e).app || agentShort(e.agent, e.agentName);

// placeName is a place for people: "hopsesh Terminal", "iTerm2", "VS Code", "Claude app".
export function placeName(p, e) {
  switch (p.kind) {
    case "hopsesh": return "hopsesh Terminal";
    case "iterm2": return "iTerm2";
    case "terminal": return "Terminal";
    case "wt": return "Windows Terminal";
    case "ide": return p.app || "an editor";
    case "tmux": return "tmux";
    case "ssh": return "an ssh login";
  }
  if (isAppPlace(p.kind)) {
    // An app with one shared process for every session is shown, never quit.
    const a = agentInfo(p.kind.slice(0, -4)), name = a?.appName || a?.short || p.kind.slice(0, -4);
    return a?.desktop?.shared ? `${liveOf(e || {}).app || name} desktop` : `${name} app`;
  }
  // A terminal inside another agent's desktop app (OpenCode desktop's terminal panel).
  // Its product name ("OpenCode desktop"), so it doesn't read as the session continued in
  // that agent.
  if (p.in) { const a = agentInfo(p.in); return a?.desktop?.product || (a?.appName ? a.appName + " desktop" : agentShort(p.in)); }
  return e?.app ? `${e.app} app` : "Unknown window";
}

// sessionTabs are the live hopsesh Terminal tabs that run a session (its own, and a
// bring-back's that saved it), waiting ones first.
export function sessionTabs(e) {
  return [...tabs.values()].filter((t) => (t.kind === "session" || t.kind === "bring") && t.key && t.machine === e.machine && t.key === e.key && t.state !== "exited")
    .sort((a, b) => (b.attention ? 1 : 0) - (a.attention ? 1 : 0));
}

// placesOf is where a session on this machine is open: hopsesh's own tabs (the window
// knows them), then what presence found (terminal apps, the agent's app, editors, tmux,
// ssh). Unknown hosts retain liveness without claiming a particular window.
export function placesOf(e) {
  if (e.cloud || e.machine !== here()) return [];
  const out = [];
  const ts = sessionTabs(e);
  if (ts.length) out.push({ kind: "hopsesh", count: ts.length, waiting: ts.some((t) => t.attention), tabs: ts });
  const lv = liveOf(e);
  if (lv.live) for (const p of lv.places || []) out.push(Object.assign({}, p, { waiting: p.waiting || (lv.needs && !ts.length && (lv.places || []).length === 1) }));
  if (lv.live && !ts.length && !(lv.places || []).length) out.push({ kind: lv.app ? appPlace(e.agent) : "unknown", count: 1, waiting: !!lv.needs });
  return out;
}
export const placeCount = (ps) => ps.reduce((n, p) => n + (p.count || 1), 0);

// canShow: hopsesh can bring that place forward (tmux and ssh: it can't).
const canShow = (p) => p.kind !== "unknown" && p.kind !== "tmux" && p.kind !== "ssh" && !(p.kind === "ide" && !sys.mac);

// show brings a place forward: a tab of the hopsesh Terminal window, the terminal app's
// tab (found only now, by FindTab), the agent's app, or the editor.
export function showPlace(e, p) {
  switch (p.kind) {
    case "hopsesh": return showTerminal(p.tabs[0].id);
    case "ide": return api("ShowPlace", p.app).catch((err) => toast(cap(errText(err))));
  }
  if (isAppPlace(p.kind)) return api("ShowApp", e.machine, e.key).catch((err) => toast(cap(errText(err))));
  return api("ShowEntry", e.machine, e.key).catch((err) => toast(`Couldn't show “${e.title}”: ${errText(err)}`));
}

// remoteDefault is whether Remote Control is to start for every session continued in this
// agent (its setting in Settings › Agents).
export const remoteDefault = (agent) => !!(state.info?.agents || []).find((a) => a.id === agent)?.remoteControl;

// watchRemote follows a session just opened in the agent's desktop app, which can't be
// told to start Remote Control: it says when the session connects (someone turned on its
// switch, or the app did), or, after half a minute without, how to turn it on.
export function watchRemote(machine, k, title) {
  const started = Date.now();
  const tick = () => {
    const lv = state.presence?.[machine + "\u0000" + k];
    if (lv?.live && lv.remoteControl === "on") return toast(`Remote Control is on for “${title}”`, lv.remoteUrl ? { label: "Open its page", run: () => api("OpenURL", lv.remoteUrl).catch(fail) } : null);
    if (Date.now() - started < 30_000) return setTimeout(tick, 2000);
    if (lv?.live && lv.remoteControl === "off")
      toast(`“${title}” isn't on Remote Control: ${lv.app || "the app"} doesn't connect a session it is handed. Turn on its Remote Control switch there.`,
        { label: `Show in ${lv.app || "the app"}`, run: () => api("ShowApp", machine, k).catch((err) => toast(cap(errText(err)))) });
  };
  setTimeout(tick, 2000);
}

// resumePlaces are where a session on this machine can resume, with what each means.
export function resumePlaces(e) {
  const desktopOnlyStore = e.store === "antigravity" || e.agent === "grok";
  const cliNote = e.agent === "grok" ? "Grok Build conversations open in the Grok Build desktop app" : desktopOnlyStore ? "Desktop app sessions cannot resume from CLI; move to agy CLI first" : "";
  const out = [{ id: "here", disabled: desktopOnlyStore, why: cliNote, name: "hopsesh Terminal", note: cliNote || "Tab ends when hopsesh quits" },
    { id: "terminal", disabled: desktopOnlyStore, why: cliNote, name: sys.terminal, note: cliNote || "Keeps running after hopsesh quits" }];
  if (agentInfo(e.agent)?.capabilities?.includes("app")) out.push({ id: "app", disabled:e.canApp===false, why:e.appWhy, name: `${agentShort(e.agent, e.agentName)} app`, note: e.appWhy || `Opens this conversation in the ${agentShort(e.agent, e.agentName)} app` });
  return out;
}

// defaultPlace is where an agent's sessions resume: as last chosen from a Resume menu,
// else Settings → Terminal's choice.
export function defaultPlace(e) {
  const ids = resumePlaces(e).filter(p=>!p.disabled).map((p) => p.id);
  const p = state.info?.places?.[e.agent];
  const pref = state.info?.where === "terminal" ? "terminal" : "here";
  return p && ids.includes(p) ? p : ids.includes(pref) ? pref : (ids[0] || pref);
}

// resumeIn resumes a session in a place; picked from the menu, the place becomes the
// agent's default. A copy a move left behind asks first, unless this is a move back to it
// (returning: a verified return, the same conversation or newer there).
export function resumeIn(e, place, remember = false, returning = false) {
  if (isOldCopy(e) && !returning) return continueOldCopy(e);
  return pending(`Opening ${e.title}`, () => resumeOnce(e, place, remember), `resume:${key(e)}`);
}

// continueOldCopy continues a copy a move left behind, only once asked (askOldCopy):
// here, its block removed first; on another machine, through hopsesh there, which removes
// its own block first. "Go to the active copy" there selects the active copy instead.
export async function continueOldCopy(e) {
  const choice = await askOldCopy(e);
  if (choice === "go") return showMovementDestination(e.departure, selectFn);
  if (choice !== "continue") return;
  if (e.machine !== here())
    return pending(`Opening ${e.title} on ${e.machine}`, () => onMachine(e, "ContinueOriginalAnyway").catch(fail), `remote:${key(e)}`);
  if (e.guard?.mode === "block" || e.guard?.mode === "advise") {
    try { await api("ReleaseOriginal", e.machine, e.key); } catch (err) { fail(err); return; }
  }
  await pending(`Opening ${e.title}`, () => resumeOnce(e, defaultPlace(e), false), `resume:${key(e)}`);
  refreshSelection();
}
onContinueOld(continueOldCopy);
async function resumeOnce(e, place, remember) {
  if (remember && place !== defaultPlace(e)) {
    try {
      await api("SetPlace", e.agent, place);
      state.info.places = Object.assign({}, state.info.places, { [e.agent]: place });
    } catch (err) { fail(err); }
  }
  if (place === "app") return api("ResumeEntry", e.machine, e.key, true).then(() => remoteDefault(e.agent) && watchRemote(e.machine, e.key, e.title)).catch(fail);
  return resume(e, place);
}

// cloudBlock says why a cloud's sessions cannot be brought here now ("" when they can).
export function cloudBlock(c) {
  if (!c) return "This cloud is not in use here.";
  if (!c.allowed) return `hopsesh leaves ${c.title} alone until you allow it.`;
  if (!c.fetchable) return `hopsesh cannot bring ${c.title} sessions here yet.`;
  if (c.status === "ready" || c.status === "cli-old") return "";
  return cap(c.error && c.status === "signed-out" ? c.error.replace(/^.*?: /, "") : c.hint || c.error || c.status);
}

// noCode says why a code-only cloud's session has no code to bring yet ("" when it has).
function noCode(e, cl) {
  if (!(cl.codeDown || []).length) return `hopsesh can't bring the code of ${cl.title} sessions here yet.`;
  if (e.cloud.branch || cl.codeDown.includes("diff")) return "";
  return `${cl.title} has not pushed a branch for this session yet.`;
}

// newestCopy is the entry of a session's newest copy elsewhere, when it is listed.
function newestCopy(e) {
  const c = (e.copies || []).find((x) => x.newest && !(x.machine === e.machine && x.key === e.key));
  if (!c) return [null, null];
  return [c, entries().find((x) => x.machine === c.machine && x.key === c.key) || null];
}

const whereWord = (machine) => (machine === here() ? sys.here : machine);
const IN_TAB = "End it in hopsesh Terminal first";

// select is the list's selection (sessions.js sets it), for "Go to the newer copy".
let selectFn = () => {};
export function onSelect(fn) { selectFn = fn; }
export function selectDestination(e) { selectFn(e); }

// model is a session's actions and the words around them.
export function model(e) {
  return e.cloud ? cloudModel(e) : isOldCopy(e) ? oldCopyModel(e) : localModel(e);
}

// oldCopyModel is what an old copy offers: the active copy first; continuing this one
// only through the question; nothing that moves, brings or plans from it (those would
// make a third copy), and no Move ▾.
function oldCopyModel(e) {
  const local = e.machine === here(), g = e.guard || {};
  const m = { primary: null, chevron: [], fix: null, caption: "", move: [], more: more(e, local), places: local ? placesOf(e).filter((p) => p.kind !== "unknown") : [], twice: false, chevronLabel: "Other choices", returns: [] };
  m.primary = { id: "destination", label: `Go to the active copy ${destination(e)}`, short: "Go to the active copy", run: () => showMovementDestination(e.departure, selectFn) };
  const presence = local ? "" : (state.scan?.machines || []).find((x) => x.name === e.machine)?.presence;
  const why = local ? "" : !agentInfo(e.agent)?.local ? `hopsesh can't continue ${e.agentName} sessions on ${e.machine}`
    : presence === "login" ? "" : { ssh: `Needs hopsesh on ${e.machine}: set it up in Machines`, older: `Update hopsesh on ${e.machine} first (Machines)`, installed: `hopsesh on ${e.machine} isn't running in a login session` }[presence] || `hopsesh on ${e.machine} isn't reached now`;
  // Not awaited: the question is not work in progress (what follows it shows its own).
  m.chevron.push({ id: "continue-old", label: "Continue this old copy anyway…", sub: why ? "" : "Not recommended: the two copies diverge", danger: true, disabled: !!why, why, run: () => { continueOldCopy(e); } });
  if (local && g.mode === "block") m.chevron.push({ id: "remove-block", label: "Remove block…", sub: "Continue here; moving back then needs a comparison", run: () => removeBlock(e, () => refreshSelection()) });
  if (local && g.mode === "released") m.chevron.push({ id: "restore-block", label: "Block again", sub: "Until you move the session back", run: () => restoreBlock(e, () => refreshSelection()) });
  if ((local || (e.agent !== "antigravity" && e.agent !== "grok")) && !e.cloud && e.departure?.status !== "forked") {
    m.chevron.push({ id: "delete-old", label: "Delete old copy…", sub: "Permanently remove this old copy from disk", danger: true, run: () => { deleteOldCopy(e); } });
  }
  return m;
}

function localModel(e) {
  const local = e.machine === here();
  const lv = liveOf(e);
  const m = { primary: null, chevron: [], fix: null, caption: "", move: [], more: more(e, local), places: [], twice: false, chevronLabel: "Other places" };
  const resumeItem = (p, older = false) => ({ id: "resume:" + p.id, label: `Resume ${older ? "this older copy " : ""}in ${p.name}`, sub: p.note, disabled:!!p.disabled, why:p.why, run: () => resumeIn(e, p.id, true),
    icon: p.id === "app" ? agentBadge(e.agent, e.agentName) : icon(p.id === "here" ? ["M3 4h18v16H3z", "m7 10 3 2.5L7 15M12 15h5"] : ["M3 4h18v16H3z", "M3 9h18"], 16) });
  if (local) {
    const places = placesOf(e);
    m.places = places.filter(p => p.kind !== "unknown");
    const n = placeCount(places);
    const tab = places.find((p) => p.kind === "hopsesh");
    const moved = e.departure || e.movement;
    const guardedDeparture = e.guard?.mode === "block" && moved?.machine && moved?.key;
    if (places.length && !guardedDeparture) {
      const first = tab || places.find(canShow) || places[0];
      const show = (p) => ({ id: "show:" + p.kind, label: canShow(p) ? (p.kind === "ide" ? `Show ${placeName(p, e)}` : isAppPlace(p.kind) && agentInfo(p.kind.slice(0, -4))?.desktop?.shared ? `Open in ${placeName(p, e)}` : `Show in ${placeName(p, e)}`) : `Running in ${placeName(p, e)}`, short: "Show",
        disabled: !canShow(p) || (isAppPlace(p.kind) && !e.canApp), why: (isAppPlace(p.kind) && !e.canApp) ? e.appWhy : canShow(p) ? "" : `hopsesh can't show a session in ${placeName(p, e)}`, run: () => showPlace(e, p) });
      m.primary = show(first);
      if (n >= 2) {
        m.twice = true;
        m.chevron = places.filter((p) => p !== first).map(show);
        m.caption = "Two copies writing one session can interleave; close one.";
      } else if (tab) {
        m.chevron = [{ id: "move-terminal", label: `Move to ${sys.terminal}…`, sub: "Ends it here and runs it there", run: () => moveToTerminal(tab.tabs[0]) }];
        m.chevronLabel = "Move it";
      } else if (first.kind === "ide") m.caption = sys.mac ? `hopsesh can't pick the tab inside ${placeName(first, e)}` : `hopsesh can't show a session in ${placeName(first, e)}`;
      else if (first.kind === "tmux" || first.kind === "ssh") { m.primary = null; m.caption = `Running in ${placeName(first, e)}; hopsesh can't show it`; }
      else if (first.kind === "unknown") {
        // Open somewhere hopsesh can't see (or its program is left over): it can still be
        // resumed in a place of your choice.
        const ps = resumePlaces(e), d = ps.find((p) => p.id === defaultPlace(e)) || ps[0];
        m.primary = { id: "resume:" + d.id, label: `Resume in ${d.name}`, short: "Resume", run: () => resumeIn(e, d.id) };
        m.chevron = ps.filter((p) => p !== d).map((p) => resumeItem(p));
        m.chevronLabel = "Resume elsewhere";
        m.caption = first.in ? `It runs in a terminal inside ${placeName(first, e)}, which hopsesh can't show. If you resume it elsewhere, close it there first: two copies writing one session can interleave.`
          : "Its window could not be identified. If it is still open somewhere, close it there first: two copies writing one session can interleave.";
      }
      else if (isAppPlace(first.kind)) m.caption = e.canApp ? "Opens this conversation in the desktop app" : e.appWhy;
    } else if ((e.departure || e.movement)?.machine && (e.departure || e.movement)?.key) {
      const n = e.departure || e.movement;
      const there = n.cloud || n.agentName || n.agent;
      m.primary = { id: "destination", label: `Open in ${there}`, short: `Open in ${there}`, run: () => showMovementDestination(n, selectFn) };
      m.chevron = resumePlaces(e).map(p => resumeItem(p));
      if (e.guard?.mode === "block" && e.machine === here()) m.chevron.push({ id: "remove-block", label: "Remove block…", sub: "Continue here; moving back then needs a comparison", run: () => removeBlock(e, () => refreshSelection()) });
      if (e.guard?.mode === "released" && e.machine === here()) m.chevron.push({ id: "restore-block", label: "Block again", sub: "Until you move the session back", run: () => restoreBlock(e, () => refreshSelection()) });
      m.chevronLabel = "Other choices";
    } else if (/^(moved|continued|prepared|previously continued)/.test(lv.status || "")) {
      const [c, newer] = newestCopy(e);
      const other = !c ? "" : c.machine === e.machine ? `the copy in ${c.agentName} is newer` : `the copy on ${c.machine} is newer`;
      m.primary = { id: "newer", label: "Go to the newer copy", short: "Go to newer", disabled: !newer, why: newer ? "" : "The newer copy isn't in the list", run: () => newer && selectFn(newer) };
      const p = resumePlaces(e).find((x) => x.id === defaultPlace(e));
      m.chevron = [{ id: "resume-anyway", label: "Resume this copy anyway…", sub: `In ${p.name}${other ? " · " + other : ""}`, run: () => resumeIn(e, p.id) }];
      m.chevronLabel = "Other choices";
    } else if (!e.hereNewest) {
      const [c, newer] = newestCopy(e);
      if (c && newer) m.primary = { id: "bring-newest", label: `Bring newest from ${whereWord(c.machine)}…`, short: "Bring…", run: () => planFor(newer, { target: "" }) };
      else m.primary = { id: "bring-newest", label: "Bring the newest copy…", short: "Bring…", disabled: true, why: "The newest copy is on a machine that isn't reached now" };
      m.chevron = resumePlaces(e).map((p) => resumeItem(p, true));
      m.chevronLabel = "Resume this older copy";
    } else if (e.agent === "grok" && !e.canApp) {
      m.primary = { id: "resume:app", label: `Resume in ${agentShort(e.agent, e.agentName)} app`, short: "Open", disabled: true, why: e.appWhy || "Grok Build desktop app was not found on this machine", run: () => {} };
      m.caption = e.appWhy || "Grok Build desktop app was not found on this machine.";
    } else if (e.store === "antigravity") {
      const cliStore = (e.stores || []).find((s) => s.id !== e.store);
      if (cliStore) {
        m.primary = { id: "store:" + cliStore.id, label: `Move to ${cliStore.name}…`, short: `Move to ${cliStore.name}`, run: () => planFor(e, { target: "", targetStore: cliStore.id }) };
        m.caption = `Stored in ${e.storeLabel || "Antigravity app"} (no CLI launch). Move to ${cliStore.name} to resume in terminal, or open directly in Antigravity.`;
      }
    } else {
      const ps = resumePlaces(e);
      const d = ps.find((p) => p.id === defaultPlace(e)) || ps[0];
      m.primary = { id: "resume:" + d.id, label: `Resume in ${d.name}`, short: "Resume", disabled: !!d.disabled, why: d.why, run: () => resumeIn(e, d.id) };
      m.chevron = ps.filter((p) => p !== d).map((p) => resumeItem(p));
      m.chevronLabel = "Resume elsewhere";
    }
    m.move = moveGroups(e, true, !!tab);
  } else {
    const presence = (state.scan?.machines || []).find((x) => x.name === e.machine)?.presence;
    const bring = { id: "bring", label: `Bring to ${sys.here}…`, short: "Bring…", run: () => (lv.live && presence === "login" ? bringLive(e) : planFor(e, { target: "" })) };
    // A session on a machine with hopsesh in its login session continues right there (its
    // sign-in works there) and is worked in here.
    const there = { id: "continue-there", label: `Continue on ${e.machine}`, short: `Continue on ${e.machine}`, sub: "Runs there, with its files and sign-in; you work in it here",
      run: () => pending(`Opening ${e.title} on ${e.machine}`, () => onMachine(e).catch(fail), `remote:${key(e)}`) };
    if (presence === "login" && agentInfo(e.agent)?.local) {
      m.primary = there;
      m.chevron = [bring];
      m.chevronLabel = "Other choices";
    } else {
      m.primary = bring;
      const why = { ssh: `Needs hopsesh on ${e.machine}: set it up in Machines`, older: `Update hopsesh on ${e.machine} first (Machines)`, installed: `hopsesh on ${e.machine} isn't running in a login session` }[presence];
      if (why) { m.chevron = [{ ...there, disabled: true, why }]; m.chevronLabel = "Other choices"; }
    }
    if (lv.live) m.caption = `Still open on ${e.machine}; later messages there stay there`;
    m.move = moveGroups(e, false, false);
  }
  if(local && e.contextOverflow) {
    m.caption="The agent reported a context limit. The original is preserved; prepare a bounded continuation to recover.";
    if(!sessionTabs(e).length && !lv.live) m.fix={label:"Create bounded continuation…",run:()=>planFor(e,{target:e.agent,bounded:true,targetProfile:e.profile?.id||""})};
  }
  m.returns = returnActions(e, (destination, {showOnly=false}={}) => {
    if (destination.machine !== here()) return selectFn(destination);
    const places = placesOf(destination);
    const show = places.find(canShow);
    if (show) return showPlace(destination, show);
    if (showOnly || liveOf(destination).live) return selectFn(destination);
    return resumeIn(destination, defaultPlace(destination), false, true);
  });
  if (m.returns.length) {
    // A matching return takes the place of a generic local-agent continuation.
    const agents = new Set(m.returns.filter(a => a.candidate.local).map(a => a.candidate.agent));
    for (const group of m.move) group.items = group.items.filter(a => !a.id?.startsWith("continue:") || !agents.has(a.id.slice(9)));
    m.move.unshift({heading:"Return",items:m.returns});
    const promoted = m.returns.length === 1 ? m.returns[0] : {id:"return",label:"Choose where to move back…",run:()=>returnChooser(m.returns)};
    if (!(e.guard?.mode === "block" && (e.departure || e.movement)) && !lv.live && !sessionTabs(e).length && !e.contextOverflow) {
      m.chevron = [m.primary, ...m.chevron].filter(Boolean);
      m.primary = promoted;
      m.chevronLabel = "Other actions";
    }
  }
  return m;
}

function cloudModel(e) {
  const cl = cloudOf(e.machine);
  const why = cloudBlock(cl);
  const m = { primary: null, chevron: [], fix: null, caption: "", move: [], more: more(e, false), places: [], twice: false, chevronLabel: "Other ways to bring it" };
  const bring = (target, label) => ({ id: "bring" + (target ? ":" + target : ""), label, short: "Bring…", run: () => planFor(e, { target }) });
  if (cl?.codeOnly) {
    const no = why || noCode(e, cl);
    m.primary = { id: "code", label: "Get the code…", short: "Get the code…", disabled: !!no, why: no, run: () => planFor(e, { target: "", codeOnly: true }) };
    if (no) m.caption = no;
  } else if (e.bringIn) {
    m.primary = bring(e.bringIn.id, `Bring to ${sys.here}…`);
    m.chevron = e.continueIn.map((t) => bring(t.id, `Bring to ${sys.here} into ${t.name}…`));
  } else if (cl && !cl.codeOnly && !agentInfo(e.agent)?.capabilities?.includes("write")) {
    const no = `No agent here takes its messages: install ${words(localAgents().filter((a) => a.capabilities?.includes("write")).map((a) => a.name), " or ")}, or get the code only.`;
    m.primary = { id: "bring", label: `Bring to ${sys.here}…`, short: "Bring…", disabled: true, why: why || no, run: () => {} };
    m.caption = why || no;
  } else {
    m.primary = bring("", `Bring to ${sys.here}…`);
    m.chevron = e.continueIn.map((t) => bring(t.id, `Bring to ${sys.here} into ${t.name}…`));
  }
  if (!cl?.codeOnly && (cl?.codeDown || []).length) {
    const diffDown = cl.codeDown[0] === "diff";
    m.chevron.push({ id: "code", label: "Get the code only…", disabled: !(e.cloud.branch || diffDown), why: e.cloud.branch || diffDown ? "" : "hopsesh doesn't know its branch yet: bring it with its conversation once",
      run: () => planFor(e, { target: "", codeOnly: true }) });
  }
  if (why) {
    // Blocked: the primary waits, and a button beside it fixes what blocks it.
    m.primary = Object.assign({}, m.primary, { disabled: true, why });
    m.chevron = m.chevron.map((x) => Object.assign({}, x, { disabled: true, why }));
    m.caption = why;
    if (cl && !cl.allowed) m.fix = { label: "Turn on", run: () => turnOnCloud(cl) };
    else if (cl && cl.status === "signed-out") m.fix = { label: "Sign in", run: () => signIn(cl) };
  }
  const hops = (e.hop || []).filter((t) => cloudOf(t.cloud)?.allowed).map((t) => handItem(t, () => planHop(e, t.cloud)));
  if (hops.length) m.move.push({ heading: "Cloud", items: [...hops, note(`It comes to ${sys.here} first; the next cloud gets a briefing.`)] });
  return m;
}

let turnOnCloud = () => {};
export function onTurnOn(fn) { turnOnCloud = fn; }

// handItem is "Hand off to ‹cloud›…", disabled with its reason when the cloud can't take
// it now.
function handItem(t, run) {
  const ok = t.ok;
  const plain = (x) => String(x || "").replace(/`/g, "");
  return { id: "handoff:" + t.cloud, label: `Hand off to ${t.title}…`, disabled: !ok, why: ok ? "" : cap(plain(t.why)), sub: ok ? [t.note, ...(t.limits || []).slice(0, 1)].filter(Boolean).map(plain).join(" · ") : "", title: t.cloud, icon: icon(ICONS.cloud, 16),
    chip: cloudOf(t.cloud)?.experimental ? h("span", { class: "chip st-warn mini" }, "experimental") : null, run };
}

// note is a line of words at the end of a menu's group.
const note = (text) => ({ node: h("div", { class: "pop-note", role: "presentation" }, text) });

// moveGroups is Move ▾: Machine, Agent and Cloud, each item visible, a disabled one with
// its reason.
function moveGroups(e, local, inTab) {
  const out = [];
  const block = (it) => (inTab ? Object.assign(it, { disabled: true, why: IN_TAB }) : it);
  const storeItems = (e.stores || []).filter((s) => s.id !== e.store).map((s) => block({
    id: "store:" + s.id,
    label: `Move to ${s.name}…`,
    sub: s.note || "",
    icon: agentBadge(e.agent, e.agentName),
    run: () => planFor(e, { target: "", targetStore: s.id }),
  }));
  if (storeItems.length) out.push({ heading: "Store", items: storeItems });
  const machine = [];
  if (agentInfo(e.agent)?.local) machine.push(block({ id: "targets", label: "Choose where it continues…", sub: "Any machine, folder and tool, with who it runs as there", icon: icon(ICONS.here, 16), run: () => chooseTarget(e) }));
  if (local) {
    const peers = state.scan?.peers || [];
    for (const p of peers) machine.push(block({ id: "send:" + p, label: `Send to ${p}…`, icon: icon(ICONS.here, 16), run: () => planFor(e, { target: "", sendTo: p }) }));
    if (!peers.length) machine.push({ id: "send", label: "Send to another machine…", icon: icon(ICONS.here, 16), disabled: true, why: "No other machine with hopsesh is reached" });
  } else machine.push({ id: "bring", label: `Bring to ${sys.here}…`, icon: icon(ICONS.here, 16), run: () => planFor(e, { target: "" }) });
  out.push({ heading: "Machine", items: machine });
  if (agentInfo(e.agent)?.accounts) out.push({heading:"Account",items:[block({id:"account",label:local ? "Move to another account…" : `Move to an account on ${sys.here}…`,sub:local ? "Choose a profile and review the portable conversation" : `Bring this session from ${e.machine} into a profile on ${sys.here}`,run:()=>planFor(e,{target:e.agent})})]});
  if (local && agentHas(e.agent, "read") && agentHas(e.agent, "write")) out.push({heading:"Context recovery",items:[block({id:"bounded",label:"Create bounded continuation…",sub:"Keep the original and archive; prepare a smaller working context on this branch",run:()=>planFor(e,{target:e.agent,bounded:true,targetProfile:e.profile?.id||""})})]});
  const agents = (e.continueIn || []).map((t) => block({ id: "continue:" + t.id, label: `Continue with ${t.name}${local ? "" : " on " + sys.here}…`, icon: agentBadge(t.id, t.name), run: () => planFor(e, { target: t.id }),
    chip: t.experimental ? h("span", { class: "chip st-warn mini" }, "experimental") : null,
    sub: t.experimental ? `hopsesh's ${t.name} support is new: checked only against the versions it was tested with` : undefined }));
  if (agents.length) out.push({ heading: "Agent", items: agents });
  const clouds = (e.handoff || []).filter((t) => cloudOf(t.cloud)?.allowed).map((t) => block(handItem(t, () => planHandoff(e, t.cloud, t.bundle))));
  if (clouds.length) out.push({ heading: "Cloud", items: [...clouds, note("A cloud gets a briefing, not this conversation.")] });
  return out;
}

// more is ⋯: the session's folder, its file, its command and id, a new title, the
// transcript.
function more(e, local) {
  const onlyHere = local ? "" : `Only for sessions on ${sys.here}`;
  const out = [];
  if (!e.cloud) {
    if(local && [...tabs.values()].some(t=>t.kind==="shell" && t.state!=="exited")) out.push({id:"associate-shell",label:"Organize a shell with this conversation…",run:()=>associateShell(e)});
    out.push({ id: "shell", label: "Open a shell in its folder", disabled: !local, why: onlyHere, run: () => openShell(e) });
    // An agent that keeps sessions in a database (OpenCode) has no file to show.
    if (!agentInfo(e.agent)?.virtual) out.push({ id: "reveal", label: sys.mac ? "Reveal in Finder" : sys.win ? "Show in Explorer" : "Show in Files", disabled: !local, why: onlyHere,
      run: () => api("RevealEntry", e.machine, e.key).catch(fail) });
    out.push({ id: "copy-command", label: "Copy resume command", disabled: !local, why: onlyHere, run: async () => {
      try { await api("CopyText", await api("ResumeCommand", e.machine, e.key)); toast("Copied the resume command"); } catch (err) { fail(err); }
    } });
  }
  if (!e.cloud) out.push({ id: "copy-link", label: "Copy hopsesh link", run: async () => {
    try { await api("CopyText", await api("SessionLink", e.machine, e.key)); toast("Copied the link: it opens this session in hopsesh"); } catch (err) { fail(err); }
  } });
  out.push({ id: "copy-id", label: "Copy session ID", run: async () => { await api("CopyText", e.cloud ? e.cloud.id : e.session || e.key.split("/").pop()); toast("Copied the session ID"); } });
  if (!e.cloud) {
    out.push({ id: "rename", label: "Rename…", disabled: !e.canRename, why: e.canRename ? "" : `hopsesh can't rename ${e.agentName} sessions`, run: () => renameFn(e) });
    const cdWhy = isOldCopy(e) ? `This copy moved to ${movedTo(e)}: change the active copy's folder instead`
      : e.canChangeDir ? "" : e.machine === here() ? `hopsesh can't change the folder of ${e.agentName} sessions` : `Set up hopsesh on ${e.machine} to change folders there`;
    out.push({ id: "cd", label: "Change folder…", disabled: !!cdWhy, why: cdWhy, run: () => changeDirDialog(e) });
    out.push({ id: "cleanup", label: "Clean up old copies…", disabled: !(e.relationship || e.departure), why: e.relationship || e.departure ? "" : "This session was never moved, so it has no old copies",
      run: () => { cleanupCopies(e); } });
    out.push({ id: "transcript", label: "Open transcript", disabled: !e.canPreview || !state.info?.previews,
      why: !e.canPreview ? `hopsesh can't read ${e.agentName} transcripts` : !state.info?.previews ? "Conversation previews are off (Settings → General)" : "", run: () => transcriptFn(e) });
  } else {
    const host = (e.cloud.url.match(/^https:\/\/([^/]+)/) || [])[1] || "its site";
    out.push({ id: "open-site", label: `Open on ${host} ↗`, run: () => api("OpenURL", e.cloud.url).catch(fail) });
    out.push({ id: "archive", label: "Archive", disabled: true, why: `${e.agentName} archives only on ${host}` });
  }
  return out;
}

let renameFn = () => {}, transcriptFn = () => {};
export function onInspector(rename, transcript) { renameFn = rename; transcriptFn = transcript; }

// actionsFor lists a session's actions flat, the primary first (the palette, ↩).
export function actionsFor(e) {
  const m = model(e);
  const out = [];
  if (m.primary && !m.primary.disabled) out.push(m.primary);
  for (const it of m.chevron) if (!it.disabled) out.push(it);
  for (const g of m.move) for (const it of g.items) if (it.run && !it.disabled && !out.some((x) => x.id === it.id)) out.push(it);
  for (const it of m.more) if (!it.disabled) out.push(it);
  return out;
}

// statusOf is a session's state for its row: [kind, words].
const CLOUD_STATES = { running: ["running", "Running"], idle: ["idle", "Idle"], done: ["done", "Done"], failed: ["error", "Failed"],
  archived: ["ended", "Archived"], unknown: ["unknown", "State not known"] };
// known keeps each session's last settled status, so a background read (whose rows are
// "checking" until presence answers) shows what was known instead of flickering.
const known = new Map();
export function statusOf(e) {
  const st = statusNow(e);
  const k = key(e);
  if (st[0] === "unknown" && st[1] === "Checking status" && known.has(k)) return known.get(k);
  if (!(st[0] === "unknown" && st[1] === "Checking status")) known.set(k, st);
  return st;
}
function statusNow(e) {
  if (e.cloud) {
    if(e.cached)return ["unknown","Checking status"];
    const st = CLOUD_STATES[e.cloud.state];
    if (st && e.cloud.state !== "unknown") return st;
    const host = (e.cloud.url.match(/^https:\/\/([^/]+)/) || [])[1];
    return ["unknown", host ? `Status on ${host}` : CLOUD_STATES.unknown[1]];
  }
  // An old copy is where the session was, whatever runs it still (the indicators say so).
  if (isOldCopy(e)) return ["moved", `Moved to ${movedTo(e)}`];
  const lv = liveOf(e);
  const ts = e.machine === here() ? sessionTabs(e) : [];
  if (ts.length) return ts.some((t) => t.attention) ? ["needs", "Waiting for you"] : ["working", "Working"];
  if (lv.needs) return ["needs", "Needs you"];
  if (lv.live) return /idle/i.test(lv.status) ? ["idle", "Idle"] : ["working", "Working"];
  if (e.cached && !state.presence?.[key(e)]) return ["unknown", "Checking status"];
  const r = role(e);
  if (r && e.departure) return ["moved", r.short];
  if (/^(moved|continued|prepared|previously continued)/.test(lv.status || "")) return ["moved", cap((lv.status || "").replace(/^continued /, "previously continued "))];
  return ["ended", "Ended"];
}

// statusKey is a session's state as the Status filter and grouping know it: needs,
// working, idle, moved, ended or unknown (a cloud whose state its vendor doesn't tell).
export function statusKey(e) {
  if (e.cloud) {
    switch (e.cloud.state) {
      case "running": return "working";
      case "idle": return "idle";
      case "done": case "failed": case "archived": return "ended";
    }
    return "unknown";
  }
  const k = statusOf(e)[0];
  return k === "needs" || k === "working" || k === "idle" || k === "moved" || k === "unknown" ? k : "ended";
}

// statusLine is the inspector's status line: [dot kind, the state and where it runs,
// the rest]. "Working in iTerm2", "this Mac · 3 min ago".
export function statusLine(e) {
  const [k, words] = statusOf(e);
  if (e.cloud) {
    const cl = cloudOf(e.machine);
    const t = cloudTitle(e.machine);
    const first = e.history?.[0];
    const lead = { running: `Running in ${t}`, idle: `Idle in ${t}`, done: `Done in ${t}`, error: `Failed in ${t}`, ended: `Archived in ${t}` }[k] || `In ${t}`;
    return [k, lead, first ? `started ${ago(first.when)}` : e.lastActive ? ago(e.lastActive) : "", cl];
  }
  const ps = placesOf(e);
  const n = placeCount(ps);
  const where = e.machine === here() ? sys.here : e.machine;
  if (isOldCopy(e)) return ["away", "Moved away", `last used on ${where} ${ago(e.lastActive)}`];
  if (n >= 2) return ["needs", `${k === "needs" ? "Waiting for you" : k === "idle" ? "Idle" : "Working"} in ${count(ps.length > 1 ? ps.length : n, "place")}`, `${where} · ${ago(e.lastActive)}`, null, true];
  if (ps.length) {
    const p = ps[0];
    const lead = k === "needs" ? "Waiting for you" : k === "idle" ? "Idle" : "Working";
    return [k, `${lead} in ${placeName(p, e)}`, `${where} · ${ago(e.lastActive)}`];
  }
  const lv = liveOf(e);
  if (lv.live && e.machine !== here()) return [k, `${k === "needs" ? "Waiting for you" : k === "idle" ? "Idle" : "Working"} on ${e.machine}`, ago(e.lastActive)];
  if (k === "moved") { const n = e.departure || e.movement; return [k, words, n && Date.parse(n.checkedAt) > 0 ? `checked ${ago(n.checkedAt)}` : ago(e.lastActive)]; }
  if (!e.hereNewest && e.machine === here()) {
    const [c] = newestCopy(e);
    if (c) return ["ended", "Older copy", `newest on ${whereWord(c.machine)}`];
  }
  return [k, words, `${where} · ${ago(e.lastActive)}`];
}

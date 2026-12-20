// The plan sheet (what a hop, continuation or send will do, with its choices), its
// progress, and the Done screen.
import { api, on, h, fill, view, state, screen, go, current, toast, fail, errText, cap, agentChip, here, $, count, sys, keys, cloudChip, cloudOf, manyAccounts, ownerShown, onMachine, asking } from "./core.js";
import { openMenu, closeAll } from "./menu.js";
import { undo } from "./activity.js";
import { openResult, where as opensIn } from "./term.js";
import { sessionExitHelp } from "./session-exit.js";
import { conflictReview } from "./conflict-review.js";
import { heldBack, refused, isRefusal } from "./guard.js";
import { watchRemote } from "./actions.js";

const sheet = $("#sheet");
let cur = null; // { e, target, sendTo, opts, plan, busy, applying, cancelled, prog }

sheet.addEventListener("cancel", (ev) => {
  if (cur?.applying) {
    ev.preventDefault();
    return;
  }
  if (cur) {
    ev.preventDefault();
    cancelPlan();
  }
});

function showInitialPlanProgress(c, heading) {
  c.prog?.stop();
  const prog = startMoveProgress(heading, { onCancel: cancelPlan, cancelLabel: "Cancel" });
  c.prog = prog;
  fill(sheet, h("div", { class: "sheet-in" },
    h("div", { class: "sheet-body plan-loading-body" },
      h("div", { class: "plan-loading-box" }, prog.box))));
  if (!sheet.open) sheet.showModal();
}

function cancelPlan() {
  const c = cur;
  if (!c) { sheet.close(); return; }
  c.cancelled = true;
  c.revision = (c.revision || 0) + 1;
  c.busy = false;
  c.prog?.stop();
  c.prog = null;
  cur = null;
  api("CancelPlan").catch(() => {});
  sheet.close();
}

function cancelApply(btn) {
  if (btn) {
    btn.disabled = true;
    btn.textContent = "Stopping…";
  }
  api("CancelApply").catch(() => {});
}

function defaults() {
  const d = state.info.defaults;
  return { worktree: "auto", remoteControl: false, notify: d.movementNotices !== false, fork: false, redact: false, clone: false, targetDir: "", reposDir: "",
    syncCode: d.syncCode, push: d.pushSource, stopLocal: false, app: false, conflict: "", targetStore: "",
    withChildren: true, withForks: false, skipLive: false,
    fidelity: "history", native: false, note: "", go: false, carryRules: false, ruleFiles: [], via: "", codeOnly: false, append: false, contextBudget: 0, older: "" };
}

// planFor opens the sheet for a session: target "" keeps its agent, sendTo pushes it;
// codeOnly brings a cloud session's branch alone.
export async function planFor(e, { target = "", sendTo = "", codeOnly = false, targetProfile = "", targetStore = "", targetSession = "", bounded = false, fork = false, returnCandidate = null, launch = "" }) {
  // Nothing is planned from a copy a move left behind: that would make a third copy.
  if (heldBack(e)) return;
  cur = { e, target, sendTo, opts: Object.assign(defaults(), { operationId: crypto.randomUUID() }, { codeOnly, targetProfile, targetStore, targetSession, bounded, fork, newReplica: fork || returnCandidate?.status === "missing", conflict: "" }), returnCandidate, plan: null, busy: false, applying: false, cancelled: false, prog: null };
  showInitialPlanProgress(cur, sendTo ? `Asking hopsesh on ${sendTo} to plan it…` : "Working out the plan…");
  const c=cur;
  c.launch = launch || state.info.places?.[target || e.agent] || opensIn();
  try {c.profiles = e.cloud?[]:await api("AccountDestinations", sendTo, target || e.agent);} catch (err) { if (cur === c) problem(errText(err), { label: "Try again", run: () => planFor(e, { target, sendTo, codeOnly, targetProfile, targetSession, bounded, fork, returnCandidate }) }); return; }
  if(cur!==c)return;
  if(!c.returnCandidate && !c.opts.targetProfile && c.profiles.length && !c.profiles.some(p=>p.default)) {
    fill(sheet,h("div",{class:"sheet-in"},h("div",{class:"sheet-body"},h("h2",{},"Choose a destination account"),
      ...c.profiles.map(p=>h("button",{class:"btn",onclick:()=>{c.opts.targetProfile=p.id;return replan()}},`${p.name} · ${p.account?.email||p.agent}`))),
      h("div",{class:"sheet-foot"},h("button",{class:"btn",onclick:cancelPlan},"Cancel"))));return;
  }
  await replan();
}

// chooseTarget shows where a session can continue (machine, folder and tool), who it runs
// as in each, what carries over and what becomes of the copy left behind; the chosen one
// opens the plan sheet.
export async function chooseTarget(e) {
  if (heldBack(e)) return;
  fill(sheet, h("div", { class: "sheet-in" }, h("div", { class: "loading", role: "status", style: "min-height:200px" }, "Looking at where it can continue…")));
  if (!sheet.open) sheet.showModal();
  let ts;
  try { ts = await api("MoveTargets", e.machine, e.key); } catch (err) { problem(errText(err)); return; }
  let pick = ts.find((t) => !t.disabled && !t.here) || null;
  const carriesTone = (t) => ({ everything: "ok", conversation: "warn" }[t.carries] || "muted");
  const leftWords = (t) => ({ blocked: "Blocked until you move back", advised: "Warns before it's continued", unprotected: "Not protected", kept: "Left as it is" }[t.left] || t.left);
  const label = (t) => t.local ? sys.Here : t.machine;
  const go = h("button", { class: "btn primary", id: "go-target" });
  const sync = () => {
    go.disabled = !pick;
    go.textContent = !pick ? "Choose a place" : pick.here ? (pick.local ? "Continue it where it is" : `Continue it on ${pick.machine}`) : `Move to ${label(pick)}${pick.folder !== "default" ? " · " + pick.folder : ""}${pick.store ? " (" + pick.opensIn + ")" : pick.tool === "app" ? " in " + pick.opensIn : ""}`;
    for (const r of sheet.querySelectorAll(".target")) r.classList.toggle("on", r.dataset.i === String(ts.indexOf(pick)));
  };
  const rows = ts.map((t, i) => h("label", { class: "target" + (t.disabled ? " off" : ""), "data-i": String(i), "aria-disabled": t.disabled ? "true" : null },
    h("input", { type: "radio", name: "target", disabled: t.disabled, checked: t === pick, "aria-label": `${label(t)} ${t.folder}`, onchange: () => { pick = t; sync(); } }),
    h("span", { class: "tc" }, h("b", {}, label(t) + (t.folder && t.folder !== "default" ? " · " + t.folder : "")), h("span", { class: "sub mono" }, t.path || "")),
    h("span", { class: "tc" }, h("span", {}, t.opensIn), t.opensNote ? h("span", { class: "sub" }, t.opensNote) : null),
    t.disabled ? h("span", { class: "tc wide muted" }, t.why) : [
      h("span", { class: "tc" }, t.runsAs || h("span", { class: "muted" }, "Unknown")),
      h("span", { class: "tc" }, t.here ? h("span", { class: "ok" }, "It's here: nothing moves") : [h("span", { class: carriesTone(t) }, { everything: "Everything", conversation: "The conversation", unknown: "Unknown" }[t.carries]), t.carriesWhy ? h("span", { class: "sub" }, t.carriesWhy) : null]),
      h("span", { class: "tc" }, t.here ? h("span", { class: "muted" }, "—") : [h("span", { class: t.left === "unprotected" ? "warn" : t.left === "blocked" ? "ok" : "" }, leftWords(t)), t.leftWhy ? h("span", { class: "sub" }, t.leftWhy) : null])]));
  go.onclick = async () => {
    const t = pick;
    if (!t) return;
    if (t.here) {
      sheet.close();
      if (t.local) return import("./actions.js").then((a) => a.resumeIn(e, t.tool === "app" ? "app" : a.defaultPlace(e)));
      return onMachine(e).catch(fail);
    }
    await planFor(e, { target: "", sendTo: t.local ? "" : t.machine, targetProfile: t.profile, targetStore: t.store || "", launch: t.tool === "app" ? "app" : "" });
  };
  fill(sheet, h("div", { class: "sheet-in" },
    h("div", { class: "sheet-body" }, h("h2", {}, `Move “${e.title}”`),
      h("span", { class: "label" }, "Where it continues"),
      h("div", { class: "targets", role: "radiogroup", "aria-label": "Where it continues" },
        h("div", { class: "target head", "aria-hidden": "true" }, h("span", {}), h("span", {}, "Machine · folder"), h("span", {}, "Opens in"), h("span", {}, "Runs as"), h("span", {}, "What carries over"), h("span", {}, "The copy left behind")),
        rows.length ? rows : h("div", { class: "empty" }, "No other place: add a machine, or an account folder."))),
    h("div", { class: "sheet-foot" }, h("span", { class: "muted", style: "flex:1 1 200px;font-size:12.5px" }, "Nothing is deleted on either machine."),
      h("button", { class: "btn", onclick: cancelPlan }, "Cancel"), go)));
  sync();
}

// bringLive is bringing a session that is working on another machine with hopsesh running:
// wait until its turn ends (then bring it), or join it there instead of copying.
export function bringLive(e) {
  if (heldBack(e)) return;
  let waiting = false;
  const status = h("span", { class: "muted", role: "status", style: "font-size:12.5px" });
  const wait = async () => {
    if (waiting) return;
    waiting = true;
    fill(status, `Waiting for it to finish on ${e.machine}…`);
    for (;;) {
      try { await api("ScanMachine", e.machine); state.scan = await api("ScanSnapshot"); } catch {}
      const now = (state.scan?.groups || []).flatMap((g) => g.entries).find((x) => x.machine === e.machine && x.key === e.key);
      if (!sheet.open || !waiting) return;
      if (now && !now.live) { waiting = false; return planFor(now, { target: "" }); }
      await new Promise((r) => setTimeout(r, 10000));
    }
  };
  fill(sheet, h("div", { class: "sheet-in" },
    h("div", { class: "sheet-body" }, h("h2", {}, `Bring “${e.title}” from ${e.machine}`),
      h("div", { role: "note", class: "banner warn" }, `It's working on ${e.machine} right now (hopsesh there sees it). Bringing it takes a snapshot; whatever ${e.machine} writes after that stays only on ${e.machine}.`),
      h("div", { class: "choices" },
        h("button", { class: "btn choice", "data-busy-label": "Wait until it's idle", onclick: wait }, h("b", {}, "Wait until it's idle, then bring it"), h("span", { class: "muted" }, `hopsesh checks ${e.machine} until the turn ends.`)),
        h("button", { class: "btn choice", "data-busy-label": `Join it on ${e.machine}`, onclick: () => { waiting = false; sheet.close(); onMachine(e).catch(fail); } }, h("b", {}, `Join it on ${e.machine} instead`), h("span", { class: "muted" }, "Shows it here when hopsesh runs it there; nothing moves.")),
        h("button", { class: "btn choice", "data-busy-label": "Bring the snapshot now", onclick: () => { waiting = false; planFor(e, { target: "" }); } }, h("b", {}, "Bring the snapshot now"), h("span", { class: "muted" }, `What ${e.machine} writes later stays there.`))),
      status),
    h("div", { class: "sheet-foot" }, h("span", { class: "spacer" }), h("button", { class: "btn", onclick: () => { waiting = false; sheet.close(); } }, "Cancel"))));
  if (!sheet.open) sheet.showModal();
}

// planPicked opens the sheet for a cloud session that is not a row: id "" leaves the
// choice to the vendor's own picker, in a new worktree of the checkout chosen here.
export async function planPicked(cloud, id, checkout, target = "") {
  cur = { e: null, picked: { cloud, id, checkout }, target, sendTo: "", opts: Object.assign(defaults(), { operationId: crypto.randomUUID() }, { targetDir: checkout }), plan: null, busy: false, applying: false, cancelled: false, prog: null };
  showInitialPlanProgress(cur, "Working out the plan…");
  await replan();
}

let planning = Promise.resolve();
async function replan() {
  const c = cur;
  if (!c || c.cancelled) return;
  const cancelPrev = c.planInFlight ? api("CancelPlan").catch(() => {}) : null;
  const revision = c.revision = (c.revision || 0) + 1;
  c.busy = true;
  let replanProg = null;
  if (c.plan) {
    const btn = sheet.querySelector("#go");
    if (btn) { btn.disabled = true; btn.firstChild.textContent = "Updating the plan…"; }
    const foot = sheet.querySelector(".sheet-foot");
    sheet.querySelector(".replan-progress")?.remove();
    if (foot) {
      replanProg = startMoveProgress("Updating the plan…");
      replanProg.box.classList.add("replan-progress");
      foot.prepend(replanProg.box);
    }
  } else if (!c.prog) {
    showInitialPlanProgress(c, c.sendTo ? `Asking hopsesh on ${c.sendTo} to plan it…` : "Working out the plan…");
  }
  try {
    const request = planning.then(async () => {
      if (cancelPrev) await cancelPrev;
      if (cur !== c || c.cancelled || c.revision !== revision) return null;
      c.planInFlight = true;
      try {
        return await (c.picked ? api("PlanPicked", c.picked.cloud, c.picked.id, c.opts.targetDir || c.picked.checkout, c.target, c.opts)
          : c.sendTo ? api("PushPlan", c.e.key, c.sendTo, c.target, c.opts) : api("Plan", c.e.machine, c.e.key, c.target, c.opts));
      } finally {
        if (cur === c && c.revision === revision) c.planInFlight = false;
      }
    });
    planning = request.catch(() => {});
    const p = await request;
    if (cur !== c || c.cancelled || c.revision !== revision || !p) return;
    const newConflict = !!p.conflict && !c.plan?.conflict;
    c.plan = p;
    if (p.graph?.nodes?.length > 1 || p.graph?.sharedNotes?.length > 0 || p.subagents > 0 || p.sourceEntry?.forks > 0) c.hadGraph = true;
    if(c.recoveryNotice && (p.blockers||[]).some(b=>/destination copy is open/.test(b))) c.recoveryNotice='The original session started running again. End it before adding the new work.';
if(p.sourceEntry && c.e) c.e={...c.e,...p.sourceEntry};
    if(!c.sendTo && p.kind!=="fetch") {
      if(c.launch==="app"&&!p.can.app){c.launch=opensIn();c.launchNotice=p.can.appWhy||"Desktop opening is unavailable for this destination.";}
      const app=c.launch==="app";
      if(c.opts.app!==app || (app && c.opts.go)){c.opts.app=app;if(app)c.opts.go=false;return replan();}
    }
    c.busy = false;
    c.prog?.stop();
    c.prog = null;
    const scrollTop=newConflict ? 0 : sheet.querySelector('.sheet-body')?.scrollTop||0;
    render();
    const body=sheet.querySelector('.sheet-body');if(body)body.scrollTop=scrollTop;
  } catch (err) {
    if (cur !== c || c.cancelled || c.revision !== revision) return;
    c.busy = false;
    c.prog?.stop();
    c.prog = null;
    if (c.e && isRefusal(err)) { sheet.close(); refused(err, c.e); return; }
    if (cur === c) problem(errText(err), { label: "Try again", run: replan });
  } finally {
    if (replanProg) {
      replanProg.stop();
      replanProg.box.remove();
    }
  }
}

const set = (k, v) => { cur.opts[k] = v; return replan(); };

function reviewSeparate() {
  // Keep the pinned original while replanning: the core decides a separate
  // branch from fresh evidence, rather than bypassing destination validation.
  return set("conflict", "keep-both");
}

async function endOriginal() {
  const c=cur;
  if (!c?.plan?.endDestinationToken || c.busy || c.applying) return;
  const token=c.plan.endDestinationToken;
  c.busy=true;
  sheet.querySelector('.sheet-body').inert=true;
  const status=sheet.querySelector('#end-original');
  if(status){status.disabled=true;status.textContent='Ending original session…';}
  try {
    await api('EndReturnDestination',token);
    if(cur!==c)return;
    c.recoveryNotice='Original session ended. Review the refreshed plan before adding your new work.';
    await replan();
  } catch(err) {
    if(cur!==c)return;
    // Even a failed stop may have saved final work. The consumed plan is unusable.
    c.busy=false;c.plan=null;
    problem(errText(err),{label:'Check again and review',run:replan});
  } finally {
    if(cur===c){const body=sheet.querySelector('.sheet-body');if(body)body.inert=false;}
  }
}

function problem(msg, back) {
  if (/history\.lineage_mb|lineage exceeds \d+ bytes/.test(msg)) {
    const limit = msg.match(/\((\d+) MiB/)?.[1];
    msg = `The saved movement history reached its size limit${limit ? ` (${limit} MiB)` : ""}. Increase “Movement ledger” in Settings → History → Resources, then review the transfer again. Existing history has not been truncated.`;
    back = {label:"Open history settings",run:()=>{sheet.close();go("settings","history");}};
  }
  fill(sheet, h("div", { class: "sheet-in" },
    h("div", { class: "sheet-body" }, h("div", { class: "item" }, h("span", { class: "badge err" }, "✕"), h("div", { class: "err", style: "line-height:1.5" }, msg))),
    h("div", { class: "sheet-foot" }, h("span", { class: "spacer" }),
      back ? h("button", { class: "btn", onclick: back.run }, back.label) : null,
      h("button", { class: "btn primary", onclick: () => sheet.close() }, "Close"))));
}

function item(kind, title, desc, ...extra) {
  return h("div", { class: "item" }, h("span", { class: "badge " + kind }, kind === "ok" ? "✓" : kind === "err" ? "✕" : "!"),
    h("div", { style: "display:flex;flex-direction:column;gap:6px;min-width:0" }, h("div", {}, title), desc ? h("div", { class: "muted", style: "font-size:12px" }, desc) : null, ...extra));
}

// plain drops the command-line advice from a plan's message; the sheet offers buttons.
const plain = (s) => cap(s.split(/;\s*/).filter((x) => !/--[a-z]/.test(x)).join("; ").replace(/\s*\([^)]*--[a-z][^)]*\)/g, ""));

function check(label, key, desc, value = cur.opts[key], to = (on) => on, disabled = false) {
  return h("label", { class: "opt" + (disabled ? " off" : "") }, h("input", { type: "checkbox", checked: value, disabled, "data-opt": key, "data-busy-label": label, onchange: (ev) => set(key, to(ev.target.checked)) }),
    h("span", {}, h("b", {}, label), desc ? h("span", { class: "muted" }, desc) : null));
}

async function chooseFolder() {
  const d = await api("ChooseFolder", "Where should the session continue?").catch(fail);
  if (d) { cur.opts.targetDir = d; cur.opts.clone = false; return replan(); }
}

function summary(p) {
 const profiles=cur.profiles||[];
 const chosen=profiles.find(x=>x.id===cur.opts.targetProfile)||profiles.find(x=>x.default);
 // A profile is a folder: whoever signs in to it last is its account now. Name it by the
 // folder and say who is signed in, so its label never changes with a login.
 const signedIn=x=>x?.account?.email||x?.account?.label;
 const now=x=>!x?.account?"sign-in not checked":x.account.loggedIn===false?"signed out":signedIn(x)?`signed in as ${signedIn(x)} now`:"signed in, email unavailable";
 const source=cur.e?.profile, owner=cur.e?.owner;
 // The session's own account is the one its record names, never the folder's sign-in now.
 const ran=ownerShown(cur.e)||(owner?.recorded?signedIn(source)||"Account not identified":"Account not recorded");
 const accountChoice=profiles.length?h("div",{class:"transfer-accounts"},
  h("div",{},h("span",{class:"sec-h"},"Source account"),h("b",{title:owner?.recorded?"The account the agent recorded for this session":"The agent did not record which account ran this session"},ran),
   h("span",{class:"muted"},source?`In ${source.name||p.sourceProfile||p.fromAgent}, ${now(source)}`:"")),
  h("span",{class:"account-arrow","aria-hidden":"true"},"→"),
  h("div",{},h("span",{class:"sec-h"},"Destination account"),
   !cur.returnCandidate&&profiles.length>1?h("select",{"aria-label":"Destination account",onchange:ev=>{cur.opts.targetSession="";return set("targetProfile",ev.target.value)}},
    profiles.map(x=>h("option",{value:x.id,selected:chosen?.id===x.id},`${x.name}${signedIn(x)?' · '+signedIn(x):''}`)))
   :h("b",{},chosen?.name||"Account not identified"),h("span",{class:"muted"},chosen?`${cap(now(chosen))}${chosen.default?' · Default profile':''}`:"Account not identified"))):null;
 const summaryBody=summaryContent(p);
 return h("div",{},cur.returnCandidate ? h("details",{class:"return-destination-identity"},h("summary",{},`Original destination: ${cur.returnCandidate.agentName}${manyAccounts(cur.returnCandidate.agent) && cur.returnCandidate.profileLabel ? " (" + cur.returnCandidate.profileLabel + ")" : ""} on ${cur.returnCandidate.machine}`),
  h("code",{},cur.opts.targetSession || "New session; the original is preserved")) : null,accountChoice,summaryBody);
}
function summaryContent(p) {
 if (p.conflict && (p.blockers || []).length && !cur.opts.conflict) return h("div", {class:"summary", "aria-label":"What changes"}, "Return paused. No session will change until you review a plan and confirm it.");
 if(p.resumeHere) return h("div",{class:"summary","aria-label":"What changes"},"Nothing is copied. The session continues where it is, under the account signed in here now.");
 if(p.noWork) return h("div",{class:"summary","aria-label":"What changes"},"Conversation already synchronized. Update lineage receipts; 0 new messages, 0 transfers.");
 if(p.destinations?.length) {return h("label",{class:"summary"},"Choose the destination session",h("select",{onchange:ev=>set("targetSession",ev.target.value)},h("option",{value:""},"Select a session…"),p.destinations.map(s=>h("option",{value:`${s.key.agent}${s.key.profile?"@"+s.key.profile:""}/${s.key.session}`},`${s.title || s.key.session} · ${s.key.session}`))))}
  const cont = p.continue, r = p.repo, there = p.machine ? `on ${p.machine}` : "here";
  const add = [], chg = [];
  if (cont) {
    if (cont.relation === "append") add.push(`new work added to “${cont.appendTo}”`);
    else if (cont.relation === "new") add.push(`1 new ${p.agent} session ${there}`);
    if (p.nativeCopy) add.push(`1 ${p.nativeCopy.agent} copy kept ${there}`);
  } else add.push(`1 ${p.agent} session ${there}`);
  const clones = r.action === "clone" ? 1 : (r.members || []).filter((m) => m.action === "clone").length;
  if (clones) add.push(count(clones, "clone"));
  if (r.worktree) add.push("1 worktree");
  if (p.graph) {
    const subs = (p.graph.nodes || []).filter((n, i) => i > 0 && !n.skipped).length;
    if (subs) add.push(count(subs, "sub-session"));
    if (p.graph.sharedNotes?.length) add.push(count(p.graph.sharedNotes.length, "shared note"));
  }
  if (p.setAside) chg.push(`${count(p.setAside, "older copy", "older copies")} set aside`);
  if (p.stopHere) chg.push("1 quit here first");
  return h("div", { class: "summary", "aria-label": "What changes" },
    add.map((x) => h("span", { class: "add" }, "+ " + x)), chg.map((x) => h("span", { class: "chg" }, "~ " + x)),
    h("span", { class: "none" }, "0 removed"), h("span", { class: "spacer" }), h("span", { class: "muted" }, "Undo any time from Activity"));
}

// boxes splits a conversion report into what is carried, changed and left out.
function boxes(p) {
  const c = p.continue, rep = c.report;
  const carried = rep.method === "vendor-import" ? ["History converted by the agent’s importer", "Hopsesh briefing added"] : rep.fidelity === "note" ? ["A briefing only"] : rep.stepsSummarised || rep.entriesOmitted ? ["Bounded history", "Full portable text in the archive"] : [count(rep.messages, "message"),
    rep.nativeCalls ? `${count(rep.nativeCalls, "command")} as ${p.agent}'s own, ${count(rep.toolCalls - rep.nativeCalls, "tool call")} as text` : `${count(rep.toolCalls, "tool call")}, as text`];
  const changed = [rep.outputsShortened && `${count(rep.outputsShortened, "long output")} shortened`, rep.stepsSummarised && `${count(rep.stepsSummarised, "older entry", "older entries")} condensed into a labeled extract`,
    rep.entriesOmitted && `${count(rep.entriesOmitted, "older entry", "older entries")} left out (kept in the archive)`, rep.userBudget && `Context budget lowered to ${rep.userBudget.toLocaleString()}`,
    rep.briefShortened && "Briefing shortened to fit", rep.pathsMapped && `${count(rep.pathsMapped, "path")} mapped to ${p.machine || "this machine"}`, rep.redactions && `${count(rep.redactions, "likely secret")} redacted`,
    rep.attachmentsAsPlaceholders && `${count(rep.attachmentsAsPlaceholders, "attachment")} as placeholders`].filter(Boolean);
  const lost = rep.method === "vendor-import" ? ["Vendor import fidelity has not been verified"] : rep.reasoningDropped ? [count(rep.reasoningDropped, "reasoning block"), `private to ${c.from}`] : ["Nothing"];
  const box = (cls, title, lines) => h("div", { class: "box " + cls }, h("b", {}, title), lines.map((l, i) => h("span", { class: i ? "muted" : "" }, l)));
  return h("div", { class: "three-boxes" }, box("kept", "Carried over", carried), box("changed", "Changed", changed.length ? changed : ["Nothing"]), box("lost", "Left out", lost));
}

// contextChoice overrides Settings → History for this transfer only.
function contextChoice(o) {
  const budgets = state.info?.contextBudgets || [0, 16000, 32000, 64000, 128000, 256000];
  return h("div", { style: "display:flex;align-items:center;gap:10px;flex-wrap:wrap" },
    h("span", { class: "muted", style: "font-size:12.5px" }, "This transfer:"),
    h("select", { "aria-label": "Context budget for this transfer", onchange: (e) => set("contextBudget", Number(e.target.value)) },
      budgets.map((n) => h("option", { value: n, selected: (o.contextBudget || 0) === n }, n ? `Budget up to ${Math.round(n / 1000)}k` : "Budget from Settings"))),
    h("div", { class: "seg", role: "radiogroup", "aria-label": "Older conversation for this transfer" },
      [["", "Older: from Settings"], ["extract", "Extract + recent"], ["recent", "Recent turns only"]].map(([v, t]) => h("button", { role: "radio", "aria-checked": (o.older || "") === v ? "true" : "false", onclick: () => set("older", v) }, t))));
}

function conversation(p) {
  const c = p.continue, o = cur.opts;
  const relation = {
    new: null,
    append: `The ${p.agent} session “${c.appendTo}” here gets only the new work since it was left; its own part stays exactly as it was.`,
    same: "Nothing new on either side.", behind: "Only the destination conversation has new work; open it to continue.", diverged: null,
  }[c.relation];
  const note = h("textarea", { class: "field", rows: 2, id: "note", placeholder: "What you were doing, what's next" });
  note.value = o.note;
  note.onchange = () => set("note", note.value);
  const imported = o.via === "import";
  return h("section", { class: "sec", style: "border:0;padding:0;gap:10px" },
    h("div", { style: "display:flex;align-items:center;gap:12px;flex-wrap:wrap" }, h("span", { class: "sec-h" }, "The conversation"), h("span", { class: "spacer" }),
      imported ? null : h("div", { class: "seg", role: "radiogroup", "aria-label": "What to carry" },
        [["history", "History + bounded context"], ["note", "Briefing only"]].map(([v, t]) => h("button", { role: "radio", "aria-checked": o.fidelity === v ? "true" : "false", onclick: () => set("fidelity", v) }, t)))),
    relation ? item("ok", relation, "") : null,
    item("ok", `${c.report.method === "vendor-import" ? "Import input upper estimate" : "Working context"}: ${c.report.usedTokens.toLocaleString()} / ${c.report.budgetTokens.toLocaleString()} upper estimate`, `${c.report.capacity?.source || "Conservative static check"}. A successful model continuation has not been observed.`),
    c.report.archive ? item("ok", c.report.archiveRecords ? `Portable history preserved separately · ${count(c.report.archiveRecords, "record")}` : "Portable history preserved separately", c.report.archive) : null,
    c.report.oldestIncluded && (c.report.stepsSummarised || c.report.entriesOmitted) ? item("ok", "Working context starts at", `“${c.report.oldestIncluded}”`) : null,
    imported || o.fidelity === "note" ? null : contextChoice(o),
    imported ? item("ok", `${p.agent}'s own importer converts the conversation`, "hopsesh adds its briefing at the end and keeps the rest of the plan.") : boxes(p),
    h("label", { for: "note", style: "font-size:12.5px" }, `A note for ${p.agent} (optional)`), note,
    h("details", {}, h("summary", { style: "cursor:pointer;font-size:12.5px" }, `What ${p.agent} is told`),
      h("div", { style: "display:flex;flex-direction:column;gap:6px;margin-top:8px" },
        h("button", { class: "btn small", style: "align-self:flex-end", onclick: async () => { await api("CopyText", c.briefing); toast("Copied"); } }, "Copy"),
        h("div", { class: "brief" }, c.briefing))),
    instructionPicker(p),
    h("div", { class: "opts-grid" },
      p.can.import && !o.bounded ? check(`Let ${p.agent}'s own importer convert it`, "via", "Instead of hopsesh's conversion; hopsesh still adds its briefing.", imported, (on) => (on ? "import" : "")) : null,
      p.can.native && !imported && !o.bounded ? check(`Replay shell commands as ${p.agent}'s own`, "native", "Experimental: exact commands and outputs instead of text.") : null));
}

function instructionPicker(p) {
 const files=p.continue.instructions||[], selected=files.filter(f=>f.selected), c=cur;
 const pick=(path,on)=>{const paths=new Set(files.filter(f=>f.selected).map(f=>f.path));if(on)paths.add(path);else paths.delete(path);c.opts.ruleFiles=[...paths];c.opts.carryRules=paths.size>0;return replan()};
 return h("details",{class:"instruction-picker",open:!!c.rulesExpanded,ontoggle:ev=>{if(ev.target.isConnected)c.rulesExpanded=ev.target.open}},
  h("summary",{},`Source instructions · ${selected.length} of ${files.length} files selected`),
  h("p",{class:"muted"},"Choose which source files to quote in the handoff briefing. Destination instruction files are never created or overwritten."),
  h("p",{class:"muted"},"On a return trip, earlier snapshots remain conversation history. Your original instruction files stay in place; edits are not synchronized back. Review the files again for each transfer."),
  files.length?h("label",{class:"opt"},h("input",{type:"checkbox",checked:files.some(f=>!f.error)&&files.filter(f=>!f.error).every(f=>f.selected),onchange:ev=>{c.opts.ruleFiles=ev.target.checked?files.filter(f=>!f.error).map(f=>f.path):[];return set("carryRules",ev.target.checked)}}),h("span",{},"Include all listed instruction files")):h("p",{},"No supported instruction files found."),
  files.map(f=>h("div",{class:"instruction-file"},h("label",{class:"opt"},h("input",{type:"checkbox",checked:f.selected,disabled:!!f.error,'aria-label':`Include ${f.path}`,onchange:ev=>pick(f.path,ev.target.checked)}),h("span",{},h("b",{class:"mono"},f.path),h("span",{class:"muted"},`${f.scope} · ${sourcePlace(p)} · ${f.bytes.toLocaleString()} bytes${f.shortened?' · Preview and carried text shortened':''}`))),
   f.error?h("p",{class:"err"},f.error):h("details",{},h("summary",{},"View instructions"),h("pre",{class:"instruction-text"},f.text)))),
  h("p",{class:"muted"},"Shows declared global files and instruction files in the session’s project directory. Imported files, parent-directory rules, skills, settings and automatic memory are not included. The briefing may shorten selected text to fit; review “What the agent is told” above."));
}
const sourcePlace=p=>p.sourceHost===here()?`${p.sourceHost} (${sys.here})`:p.sourceHost;
function launchControl(p,blocked) {
 const canLaunch = p.canLaunch !== false;
 const enabled=canLaunch&&!p.machine&&(!p.noWork||p.resumeHere)&&p.kind!=="fetch", c=cur;
 const label=place=>place==='app'?`${p.agent} app`:place==='here'?'Hopsesh Terminal':sys.terminal;
 const choices=[{id:'app',label:`Open in ${p.agent} app`,disabled:!p.can.app,why:p.can.appWhy||(!p.can.app?'Desktop opening is unavailable':null)},{id:'here',label:'Open in Hopsesh Terminal'},{id:'terminal',label:`Open in ${sys.terminal}`}];
 return h("div",{class:"launch-choice"},c.launchNotice?h("span",{class:"muted launch-notice"},c.launchNotice):null,
  !canLaunch && p.targetStoreLabel && !p.machine && !p.resumeHere ? h("span", {class:"muted launch-notice"}, `Places the conversation in ${p.targetStoreLabel}; open it there after transfer.`) : null,
  enabled && p.continue && c.launch === "app" ? h("span", {class:"muted launch-notice"}, `Opens the conversation only. Send your next message in ${p.agent} to start a turn.`) : null,
  h("div",{class:"split transfer-launch"},
  h("button",{class:"btn primary big",id:"go",disabled:blocked,onclick:apply},h("span",{},h("span",{},verb(p)),enabled?h("small",{},`Open in ${label(c.launch||opensIn())}`):null),h("span",{class:"kbd"},keys("mod+enter"))),
  enabled?h("button",{class:"btn primary big split-chevron",disabled:!!c.busy||!!c.applying,'aria-label':'Choose where to open the continued session','aria-haspopup':'menu','aria-expanded':'false',onclick:ev=>openMenu(ev.currentTarget,choices.map(choice=>({...choice,radio:(c.launch||opensIn())===choice.id,run:async()=>{await api('SetPlace',c.target||c.e.agent,choice.id);state.info.places||={};state.info.places[c.target||c.e.agent]=choice.id;c.launch=choice.id;c.launchNotice='';await replan();sheet.querySelector('#go')?.focus()}})),{label:'Open continued session in',align:'end',width:300})},'▾'):null));
}

function storeChoice(p) {
  const stores = p.targetStores || [];
  if (stores.length < 2 || p.resumeHere) return null;
  return h("section", { class: "sec", "aria-label": "Destination store", style: "gap:8px" },
    h("div", { style: "display:flex;align-items:center;gap:10px;flex-wrap:wrap" },
      h("span", { class: "sec-h" }, "Destination store"),
      h("span", { class: "spacer" }),
      h("div", { class: "seg", role: "radiogroup", "aria-label": "Destination store" },
        stores.map((s) => h("button", {
          type: "button",
          role: "radio",
          "aria-checked": (p.targetStore || "") === s.id ? "true" : "false",
          title: s.note || s.name,
          onclick: () => { cur.opts.targetSession = ""; return set("targetStore", s.id); },
        }, s.name)))));
}

function planEdgeLabel(edge, isRoot) {
  if (isRoot) return "root";
  return { subagent: "subagent", "side-session": "side-session", fork: "branch", teammate: "teammate" }[edge] || edge || "sub-session";
}

function sessionTree(p) {
  const g = p.graph, o = cur.opts;
  if (!g && !(p.subagents > 0) && !(cur.e?.forks > 0) && !cur.hadGraph && o.withChildren !== false && !o.withForks) return null;
  const nodes = g?.nodes || [];
  const hasLiveChild = nodes.some((n, i) => i > 0 && n.live) || (p.blockers || []).some((b) => /^sub-session .* is open on /.test(b));
  const opts = [
    check("Include sub-sessions", "withChildren", "Bring spawned subagents and side-sessions together with this conversation."),
    check("Include branched sessions", "withForks", "Also bring linked sibling branches of this session."),
    (o.skipLive || hasLiveChild) ? check("Skip open sub-sessions", "skipLive", "Leave open child sub-sessions behind instead of blocking.") : null,
  ].filter(Boolean);
  const treeList = nodes.length ? h("div", { class: "plan-tree", "aria-label": "Planned session tree nodes" },
    nodes.map((n, i) => h("div", { class: "plan-tree-node" + (n.skipped ? " skipped" : ""), style: `--depth:${Math.min(n.depth || 0, 4)}` },
      h("span", { class: "edge-badge" }, planEdgeLabel(n.edge, i === 0)),
      h("span", { class: "pt-title", title: n.title || n.name || n.sourceId }, n.title || n.name || n.sourceId),
      n.live ? h("span", { class: "chip st-warn" }, "Live") : null,
      h("span", { class: "action-pill " + (n.skipped ? "skip" : n.action || "new") }, n.skipped ? `skipped: ${n.skipReason || "excluded"}` : (n.action || "new")),
      (n.gitBranch || (n.sourceCwd && n.sourceCwd !== p.sourceCwd)) ? h("span", { class: "pt-meta mono muted" }, [n.gitBranch, n.sourceCwd && n.sourceCwd !== p.sourceCwd ? n.sourceCwd : ""].filter(Boolean).join(" · ")) : null)))
    : (o.withChildren === false ? h("span", { class: "muted", style: "font-size:12px" }, "Only the root session will be transferred. Child sub-sessions stay where they are.") : null);
  const notesList = g?.sharedNotes?.length ? h("div", { class: "muted", style: "font-size:12px" }, `${count(g.sharedNotes.length, "shared note")}: ${g.sharedNotes.join(", ")}`) : null;
  return h("section", { class: "sec", "aria-label": "Session tree", style: "gap:10px" },
    h("span", { class: "sec-h" }, "Session tree"),
    h("div", { class: "opts-grid" }, opts),
    treeList,
    notesList);
}

// sameFolder: the session stays in its folder on this machine (another agent here).
const sameFolder = (p) => !p.machine && p.sourceCwd === p.targetCwd && p.sourceHost === here();

function repository(p) {
  const r = p.repo, o = cur.opts, there = p.machine ? `on ${p.machine}` : "here";
  if (sameFolder(p)) return h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, "Repository and code"),
    item("ok", "The same folder", p.targetCwd + (r.sourceBranch ? `, on ${r.sourceBranch}` : "")));
  const out = [];
  if (r.action === "use") out.push(item("ok", `Found ${there} at ${r.localPath}` + (r.localBranch ? ` (on ${r.localBranch})` : ""), r.identity ? `Matched by its remote, ${r.identity}.` : ""));
  if (r.action === "clone") out.push(item("ok", `Will clone into ${r.localPath}`, `From ${r.remote}.`));
  if (r.action === "dir") out.push(item("ok", `Continues in ${r.localPath}`, "The folder you chose.", p.machine ? null : h("button", { class: "btn small", style: "align-self:flex-start", onclick: chooseFolder }, "Choose another folder…")));
  if (r.action === "needs-clone") {
    const dest = h("input", { class: "field mono", style: "flex:1 1 260px", value: r.localPath, "aria-label": "Clone into" });
    out.push(item("warn", `Not found ${there}`, `Matched by its remote, ${r.identity}. hopsesh looked in your repos folder and the usual places.`,
      h("div", { style: "display:flex;gap:8px;align-items:center;flex-wrap:wrap" }, h("span", { class: "muted", style: "font-size:12px" }, "Clone into"), dest,
        h("button", { class: "btn primary small", onclick: () => { o.clone = true; o.reposDir = dest.value.replace(/[/\\][^/\\]+[/\\]?$/, ""); return replan(); } }, "Clone for me"),
        p.machine ? null : h("button", { class: "btn small", onclick: chooseFolder }, "I already have it…"))));
  }
  if (r.action === "workspace") out.push(...workspace(p, there));
  if (r.action === "none") out.push(p.sourceCwd === p.targetCwd ? item("ok", "The same folder", "The session stays where it was started.")
    : item("warn", "No repository to match", "The folder has no git remote, so hopsesh cannot find or clone it.", p.machine ? null : h("button", { class: "btn small", style: "align-self:flex-start", onclick: chooseFolder }, "Choose a folder…")));
  if (r.sourceBranch) {
    const where = r.sourceAgentWorktree ? "an agent worktree" : r.sourceInWorktree ? "a git worktree" : "the main folder";
    out.push(item("ok", `Branch ${r.sourceBranch}, in ${where} on ${p.sourceHost}`,
      r.worktree ? `A matching worktree is created ${there}: ${r.worktree}` : r.sourceInWorktree ? `It continues in the main checkout ${there}.` : "",
      h("label", { style: "display:flex;gap:8px;align-items:center;font-size:12px" }, h("span", { class: "muted" }, "Worktree"),
        h("select", { onchange: (ev) => set("worktree", ev.target.value) },
          [["auto", "Recreate one if the session used one"], ["create", "Always use a worktree on this branch"], ["main", "Use the main checkout"]].map(([v, t]) => h("option", { value: v, selected: o.worktree === v }, t))))));
  }
  if (r.unpushed) out.push(p.syncFromSource || p.push
    ? item("ok", `${count(r.unpushed, "unpushed commit")} ${r.unpushed === 1 ? "comes" : "come"} along`, p.push ? `Pushed on ${p.sourceHost} first.` : `Fetched straight from ${p.sourceHost}.`)
    : item("warn", `${count(r.unpushed, "unpushed commit")} ${r.unpushed === 1 ? "stays" : "stay"} on ${p.sourceHost}`, "Turn on “Bring the code” below to fetch them."));
  if (r.dirty) out.push(item("warn", `${count(r.dirty, "uncommitted file")} ${r.dirty === 1 ? "stays" : "stay"} on ${p.sourceHost}`, "Commit them there to bring them."));
  if (p.sync) out.push(item("ok", "Code: " + p.sync, ""));
  if (p.stopHere) out.push(item("warn", "The copy open here is quit first", "It gets the normal quit signal and saves its session before the newer copy replaces it."));
  return h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, "Repository and code"), out);
}

// repoName is a repository's folder name on the source machine (course-core).
const repoName = (m) => (m.sourceMain || m.sourceTop || "").split(/[\\/]/).filter(Boolean).pop() || m.identity;

// workspace: a folder holding repositories rather than being one. It continues in the same
// folder; each repository is found here or cloned into it.
function workspace(p, there) {
  const r = p.repo, o = cur.opts, ms = r.members || [];
  const out = [item("ok", `Continues in ${r.localPath}`, `On ${p.sourceHost} this folder holds ${count(ms.length, "repository", "repositories")}. Each one is found ${there} or cloned into it; other folders in it, such as worktrees, stay on ${p.sourceHost}.`,
    p.machine ? null : h("button", { class: "btn small", style: "align-self:flex-start", onclick: chooseFolder }, "Choose another folder…"))];
  for (const m of ms) {
    const name = repoName(m), left = [];
    if (m.unpushed) left.push(count(m.unpushed, "unpushed commit"));
    if (m.dirty) left.push(count(m.dirty, "uncommitted file"));
    const behind = left.length ? ` ${left.join(" and ")} ${m.unpushed + m.dirty === 1 ? "stays" : "stay"} on ${p.sourceHost}.` : "";
    if (m.action === "use") out.push(item(left.length ? "warn" : "ok", `${name}: found ${there} at ${m.localPath}` + (m.localBranch ? ` (on ${m.localBranch})` : ""), `Matched by its remote, ${m.identity}.` + behind));
    if (m.action === "clone") out.push(item(left.length ? "warn" : "ok", `${name}: will clone into ${m.localPath}`, `From ${m.remote}.` + behind));
    if (m.action === "needs-clone") out.push(item("warn", `${name}: not found ${there}`, `Matched by its remote, ${m.identity}. hopsesh looked in this folder, your repos folder and the usual places.` + behind));
  }
  if (ms.some((m) => m.action === "needs-clone")) out.push(h("button", { class: "btn primary small", style: "align-self:flex-start", onclick: () => { o.clone = true; return replan(); } },
    `Clone ${ms.filter((m) => m.action === "needs-clone").map(repoName).join(" and ")} for me`));
  return out;
}

// blocker turns a reason the plan cannot go ahead into words and the buttons that fix it.
function blocker(p, b) {
  const o = cur.opts, cont = p.continue;
  if (/destination copy is open/.test(b)) return item("err", `End the original ${p.agent} session before adding new work`,
    `${sessionExitHelp()} ${p.endDestinationToken ? 'Hopsesh can ask only this original session to exit, including its open terminal and desktop instances. This interrupts any work it is running; other conversations are unaffected. Its saved history is preserved. You will review a fresh plan before anything is added.' : 'Ending this session from Hopsesh is unavailable for this destination. End it using your agent’s session controls or terminal exit command, then check again. If your desktop app has no session exit control, quit that app; this also ends its other running conversations.'}`,
    h("div",{style:"display:flex;gap:8px;flex-wrap:wrap"},
      h("button", {class:"btn small",disabled:cur.busy,onclick:()=>replan()}, "Check again")));
  if (p.reviewNewSession && /^the original destination session is not here any more/.test(b)) return item("err", `The original ${p.agent} session is no longer on this ${sys.mac ? "Mac" : "computer"}`,
    `It may have been deleted or archived in ${p.agent}. hopsesh can continue this conversation in a new ${p.agent} session instead, on the same branch; nothing else changes.`,
    h("button", {class:"btn small primary",onclick:()=>{Object.assign(cur.opts,{targetSession:"",fork:false,newReplica:true,conflict:""});return replan();}}, `Continue in a new ${p.agent} session`));
  if (p.reviewNewSession && /cannot update the original session across agent or account profiles/.test(b)) return item("err", "The original session cannot be updated across these agent or account profiles",
    "This does not mean you changed accounts. Hopsesh cannot verify native compatibility for updating the original file across these profiles. Review a fresh session on the same lineage branch; both existing sessions will be preserved. Independent work still requires a separate fork.",
    h("button", {class:"btn small",onclick:()=>{Object.assign(cur.opts,{targetSession:"",fork:false,newReplica:true,conflict:""});return replan();}}, "Review new session on the same branch"));
  if (p.historyChanged && /^this conversation's history no longer matches/.test(b)) return item("err", "This conversation changed since hopsesh last moved it",
    `Hopsesh can't line its history up with what it recorded then (${p.historyChanged}), so it can't continue the same conversation line. It can take it as a separate conversation from where it is now; the copies made before stay as they are.`,
    h("button", { class: "btn small primary", style: "align-self:flex-start", disabled: cur.busy, onclick: () => set("conflict", "keep-both") }, "Continue as a separate conversation"));
  if (/^--via import only/.test(b)) return item("err", `${p.agent}'s importer only starts a new session`, "", h("button", { class: "btn small", style: "align-self:flex-start", onclick: () => set("via", "") }, "Use hopsesh's conversion instead"));
  if (/^--via import reads/.test(b)) return item("err", `${p.agent}'s importer needs ${cont.from} installed here`, "", h("button", { class: "btn small", style: "align-self:flex-start", onclick: () => set("via", "") }, "Use hopsesh's conversion instead"));
  if (p.continue && p.conflict && (b.startsWith(p.conflict) || /^destination has independent work/.test(b))) return null; // Explained with evidence in the comparison above.
  if (p.conflict && b.startsWith(p.conflict)) return item("err", "This destination has changed since the transfer", "Review the outcome before proceeding. Canceling leaves both copies unchanged.",
    h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" },
      h("button", { class: "btn small", onclick: () => set("conflict", "keep-both") }, "Review a separate session"),
      cont || cur.returnCandidate ? null : h("button", { class: "btn small", onclick: () => set("conflict", "replace") }, "Replace the copy here"),
      h("button", { class: "btn small", onclick: () => sheet.close() }, "Cancel transfer — change neither copy")));
  if (/^sub-session .* is open on .*; close it, pass --skip-live/.test(b)) return item("err", plain(b), "", h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" },
    h("button", { class: "btn primary small", onclick: () => set("skipLive", true) }, "Skip open sub-sessions"),
    h("button", { class: "btn small", onclick: () => replan() }, "Check again")));
  if (/open on this machine|running on this machine/.test(b)) return item("err", plain(b), "", h("button", { class: "btn primary small", style: "align-self:flex-start", onclick: () => set("stopLocal", true) }, "Quit it and continue"));
  if (/--to\b/.test(b) && !p.machine) return item("err", plain(b), "", h("button", { class: "btn small", style: "align-self:flex-start", onclick: chooseFolder }, "Choose a folder…"));
  return item("err", plain(b), "");
}

function checks(p) {
  const r = p.repo;
  const shown = /unpushed commit\(s\) and|holds \d+ repositories on|, outside .*; paths in the conversation point there|ran in a worktree on branch|what does not carry over|do not carry over to|uncommitted file\(s\) stay behind/;
  const guarded = (w) => (p.cannotProtect || []).length && /^the original on .* (can't be blocked or warned|won't be protected)/.test(w);
  const warnings = (p.warnings || []).filter((w) => !shown.test(w) && !guarded(w) && !(p.continue && p.conflict && w.startsWith(p.conflict))).map((w) => item("warn", plain(w), ""));
  const blockers = (p.blockers || []).filter((b) => !(r.action === "needs-clone" && /is not cloned/.test(b)) && !(r.action === "workspace" && / not cloned on this machine/.test(b))).map((b) => blocker(p, b)).filter(Boolean);
  if (!warnings.length && !blockers.length) return null;
  return h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, blockers.length ? "Before it can go ahead" : "Worth knowing"), blockers, warnings);
}

function options(p) {
  const r = p.repo, o = cur.opts, cont = p.continue;
  const opts = [
    r.sourceHead && !sameFolder(p) ? check("Bring the code to the session's commit", "syncCode", "Fetches if needed; fast-forwards only a clean checkout on the same branch.") : null,
    r.unpushed && r.sourceUpstream && !sameFolder(p) ? check(`Push ${count(r.unpushed, "commit")} on ${p.sourceHost} first`, "push", "With that machine's own git credentials.") : null,
    cont && (p.machine || cur.launch !== "app") ? check("Send “Continue” when opening", "go", `The terminal launch sends the first message to ${p.agent}. Progress appears in the agent.`) : null,
    p.can.remoteControl ? check("Turn on Remote Control", "remoteControl", `Reach it from your phone or other machines, as ${p.newName}.`) : null,
    guardOption(p),
    check("Redact likely secrets", "redact", "In this copy only."),
  ];
  return h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, "Options"), h("div", { class: "opts-grid" }, opts),
    null);
}

// guardOption is "Block the original" (or "Warn in the original"). When the machine the
// session leaves can't do it (no hopsesh, one too old to read where the session went, or
// no hook in that agent folder), it stays in view but off: focusable, with the reasons
// and the fixes beneath it, never only a tooltip.
function guardOption(p) {
  const advise = state.info?.defaults?.original === "advise";
  const label = advise ? "Warn in the original" : "Block the original until you move back";
  const desc = advise ? "Until you move back, the copy left behind warns before you continue there (through the agent's hopsesh hook)."
    : "The copy left behind refuses new prompts until you move the session back, so moving back stays a clean return (through the agent's hopsesh hook). Off: the original is left alone.";
  const why = p.cannotProtect || [];
  if (!why.length) return check(label, "notify", desc);
  const host = p.sourceHost || "that machine";
  const id = "guard-why";
  const box = h("input", { type: "checkbox", checked: false, "aria-disabled": "true", "aria-labelledby": "guard-label", "aria-describedby": id, "data-opt": "notify",
    onclick: (ev) => { ev.preventDefault(); }, onkeydown: (ev) => { if (ev.key === " ") ev.preventDefault(); } });
  const update = why.some((w) => /blocking needs|isn't installed there/.test(w));
  return h("div", { class: "opt off guard-off" }, box,
    h("span", {}, h("b", { id: "guard-label" }, label),
      h("div", { id, class: "guard-why" },
        h("span", {}, `Not available: on ${host}, `),
        h("ul", {}, why.map((w) => h("li", {}, w))),
        h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" },
          update ? h("button", { class: "btn small", onclick: () => go("settings", "machines", host) }, /isn't installed/.test(why.join(" ")) ? `Set up hopsesh on ${host}…` : `Update ${host}…`) : null,
          h("button", { class: "btn small", onclick: () => go("settings", "machines", host) }, "Machine details")),
        h("span", { class: "muted", style: "font-size:12px" }, "The original stays as it is; you can still close it there yourself."))));
}

function paths(p) {
  if (!p.mappings.length) return null;
  return h("details", { class: "sec" }, h("summary", { style: "cursor:pointer;font-size:12.5px" }, `${count(p.mappings.length, "folder")} mapped to ${p.machine || "this machine"}`),
    h("div", { class: "maprow", style: "margin-top:8px" }, p.mappings.flatMap((m) => [h("span", {}, m.from), h("span", { style: "color:var(--accent)" }, "→"), h("span", {}, m.to)])),
    h("span", { class: "muted", style: "font-size:11.5px" }, p.continue ? "Paths in the conversation are mapped too." : "Signed and encrypted content, message ids and the session id are never changed."));
}

function verb(p) {
 if (p.resumeHere) return "Continue here";
 if (p.noWork) return "Sync lineage receipts";
 if (p.continue && p.conflict && cur.opts.conflict === "keep-both") return `Create separate ${p.agent} session`;
  if (p.machine) return `Send to ${p.machine}`;
  if (p.continue) return `Continue in ${p.agent}`;
  if (p.targetStoreLabel && p.targetStore && p.targetStore !== p.sourceStore) return `Move to ${p.targetStoreLabel}`;
  return p.repo.action === "clone" || (p.repo.members || []).some((m) => m.action === "clone") ? "Clone and hop here" : "Hop here";
}

function render() {
  const p = cur.plan;
  if (p.kind === "fetch") return renderFetch(p);
  const there = p.machine ? `on ${p.machine}` : `on ${sys.here}`;
  const title = p.machine ? `Send “${p.title}” to ${p.machine}` : p.continue ? `Continue “${p.title}” in ${p.agent}` : (p.targetStoreLabel && p.targetStore !== p.sourceStore) ? `Move “${p.title}” to ${p.targetStoreLabel}` : `Bring “${p.title}” here`;
  const blocked = (p.blockers || []).length > 0;
  const endOriginalFirst = !!p.endDestinationToken;
  const conflict = !!p.continue && !!p.conflict;
  const reviewConflict = conflict && cur.opts.conflict !== "keep-both";
  fill(sheet, h("div", { class: "sheet-in" },
    h("header", { class: "sheet-head" },
      h("h2", { id: "sheet-title" }, title),
      h("div", { class: "fromto" },
        agentChip(p.sourceAgent, p.fromAgent), p.sourceStoreLabel ? h("span", { class: "chip" }, p.sourceStoreLabel) : null, h("span", {}, `on ${sourcePlace(p)}`), h("span", { class: "mono muted", style: "font-size:11.5px" }, p.sourceCwd),
        h("span", { style: "color:var(--accent)", "aria-label": "to" }, "→"),
        agentChip(p.continue ? cur.target : p.sourceAgent, p.agent), p.targetStoreLabel ? h("span", { class: "chip" }, p.targetStoreLabel) : null, h("span", {}, there), h("span", { class: "mono muted", style: "font-size:11.5px" }, p.targetCwd)),
      summary(p)),
    h("div", { class: "sheet-body" }, cur.recoveryNotice ? h("p",{role:"status",class:"notice"},cur.recoveryNotice) : null,
      conflict ? conflictReview(p, {separate: !reviewConflict}) : null,
      endOriginalFirst ? checks(p) : null, storeChoice(p), p.continue ? conversation(p) : null, sessionTree(p), repository(p), !endOriginalFirst ? checks(p) : null, options(p), paths(p)),
    h("footer", { class: "sheet-foot" },
      h("span", { class: "muted", style: "font-size:12px;flex:1 1 260px" }, reviewConflict
        ? "Reviewing a separate session changes nothing. Both existing conversations stay intact."
        : conflict ? `Creates a separate ${p.agent} session from ${p.fromAgent}. The existing destination conversation is unchanged.` : endOriginalFirst
        ? "Ends only the original session. Saved history stays intact. You review again before adding new work."
        : `New work is added only when you ${p.continue ? "continue" : p.machine ? "send it" : "hop"}. The original on ${p.machine ? sys.here : sourcePlace(p)} is never deleted.`),
      h("button", { class: "btn", onclick: cancelPlan }, conflict ? "Cancel return" : "Cancel"),
      reviewConflict ? h("button", {id:"review-separate",class:"btn primary big",disabled:cur.busy,onclick:reviewSeparate},`Review separate ${p.agent} session`)
        : endOriginalFirst ? h("button",{id:"end-original",class:"btn primary big",disabled:cur.busy,onclick:endOriginal},"End original session and check again") : launchControl(p,blocked))));
}

function fmtDuration(sec) {
  const s = Math.max(0, Math.round(sec));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60), r = s % 60;
  return r ? `${m}m ${r}s` : `${m}m`;
}

function startMoveProgress(heading, { onCancel = null, cancelLabel = "Cancel" } = {}) {
  const startedAt = Date.now();
  let pct = 0, hasPct = false;
  const meta = h("span", { class: "move-progress-meta mono muted" }, "0s elapsed");
  const fillBar = h("div", { class: "move-progress-bar is-indeterminate" });
  const track = h("div", { class: "move-progress", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": "100", "aria-label": heading }, fillBar);
  const steps = h("span", { class: "mono muted move-progress-step" }, "starting…");
  const cancelBtn = onCancel ? h("button", { type: "button", class: "btn small", onclick: (ev) => {
    const b = ev.currentTarget;
    b.disabled = true;
    b.textContent = cancelLabel === "Stop" ? "Stopping…" : "Cancelling…";
    onCancel(b);
  } }, cancelLabel) : null;
  const box = h("div", { role: "status", class: "move-progress-box" },
    h("div", { class: "move-progress-head" }, h("b", {}, heading), h("span", { class: "move-progress-actions" }, meta, cancelBtn)),
    track,
    steps);
  const refreshMeta = () => {
    const elapsedSec = (Date.now() - startedAt) / 1000;
    if (!hasPct) {
      meta.textContent = elapsedSec >= 1 ? `${fmtDuration(elapsedSec)} elapsed` : "starting…";
      return;
    }
    if (pct >= 100) {
      meta.textContent = `100% · ${fmtDuration(elapsedSec)}`;
      return;
    }
    if (pct >= 98) {
      meta.textContent = `${pct}% · finishing up…`;
      return;
    }
    if (pct >= 5 && elapsedSec >= 2) {
      const remSec = elapsedSec * ((100 - pct) / pct);
      meta.textContent = `${pct}% · ~${fmtDuration(remSec)} remaining`;
    } else {
      meta.textContent = `${pct}% · ${fmtDuration(elapsedSec)} elapsed`;
    }
  };
  const timer = setInterval(refreshMeta, 1000);
  const offText = on("hopsesh:progress", (s) => {
    steps.textContent = String(s);
    if (String(s) === "done") {
      hasPct = true;
      pct = 100;
      fillBar.classList.remove("is-indeterminate");
      fillBar.style.width = "100%";
      track.setAttribute("aria-valuenow", "100");
      refreshMeta();
    }
  });
  const offDetail = on("hopsesh:progress-detail", (u) => {
    if (!u || typeof u !== "object") return;
    if (u.label) steps.textContent = String(u.label);
    if (typeof u.percent === "number") {
      hasPct = true;
      pct = Math.max(pct, Math.min(100, Math.round(u.percent)));
      fillBar.classList.remove("is-indeterminate");
      fillBar.style.width = `${pct}%`;
      track.setAttribute("aria-valuenow", String(pct));
      refreshMeta();
    }
  });
  return { box, stop: () => { clearInterval(timer); offText(); offDetail(); } };
}

async function apply() {
  closeAll(false);
  const c = cur;
  if (!c?.plan || c.busy || c.applying || (c.plan.blockers || []).length) return;
  if (c.plan.kind === "fetch") return applyFetch(c);
  c.applying = true;
  sheet.querySelector(".sheet-body").inert = true;
  const heading = c.sendTo ? `Sending to ${c.sendTo}…` : c.plan.continue ? `Continuing in ${c.plan.agent}…` : "Copying, rewriting and checking…";
  const prog = startMoveProgress(heading, { onCancel: cancelApply, cancelLabel: "Stop" });
  fill(sheet.querySelector(".sheet-foot"), prog.box);
  try {
    const d = await api(c.sendTo ? "PushApply" : "Apply");
    cur = null; // the plan stays for OpenResult
    state.stale = true;
    sheet.close();
    if (c.plan.resumeHere) { await openResult((c.launch||opensIn())==='app'?'':(c.launch||opensIn()), d.agent || c.plan.agent); return; }
    c.opts.launch = c.launch;
    go("done", d, c.plan, c.opts);
    if(!d.machine&&!d.noWork&&c.launch&&c.plan.canLaunch!==false&&d.command) await openResult(c.launch==='app'?'':c.launch, d.agent);
  } catch (err) {
    c.applying = false;
    const msg = errText(err);
    problem(/context canceled/i.test(msg) ? "Transfer stopped." : msg, { label: "Back to the plan", run: () => replan() });
  } finally {
    prog.stop();
  }
}

// ---- Bringing a session from a cloud ----
const FID = { native: ["Full", "ok"], text: ["Lossy", "warn"], code: ["Code only", "warn"], brief: ["Lossy", "warn"] };

function renderFetch(p) {
  const outside = opensIn() === "terminal"; // the user chose their terminal app for steps
  const f = p.fetch, o = cur.opts;
  const blocked = (p.blockers || []).length > 0;
  // A cloud-only agent (Copilot, Amp) has no sessions here: its messages go into one of
  // the agents here, the one it came from by default (bringIn).
  const into = cur.e && cur.e.bringIn;
  const own = into || { id: p.sourceAgent, name: p.fromAgent };
  const targets = [own, ...((cur.e && cur.e.continueIn) || [])];
  const target = targets.find((t) => t.id === (cur.target || own.id)) || own;
  const [fidLabel, fidKind] = f.codeOnly ? ["Code only", "warn"] : f.continueIn && !into ? ["Lossy", "warn"] : FID[f.fidelity] || ["Lossy", "warn"];
  const add = [];
  const noun = f.noun || "session";
  if (!f.codeOnly) add.push(f.append ? `the cloud's work added to “${f.original.title}”` : `1 ${p.agent} session here`);
  add.push("1 worktree");
  if (f.codeOnly || f.diff) add.push("1 branch");
  const kv = (label, ...value) => [h("dt", {}, label), h("dd", {}, ...value)];
  const checks = (f.checks || []).map((c) => checkItem(p, c));
  fill(sheet, h("div", { class: "sheet-in" },
    h("header", { class: "sheet-head" },
      h("h2", { id: "sheet-title" }, f.codeOnly ? `Bring the code of “${p.title}” here from ${f.cloudTitle}` : `Bring “${p.title}” here from ${f.cloudTitle}`),
      h("div", { class: "fromto" },
        cloudChip(f.cloud), f.session ? h("span", { class: "mono", style: "font-size:12px" }, f.session) : h("span", { class: "muted" }, `chosen in ${p.fromAgent}'s own picker`),
        h("span", { style: "color:var(--accent)", "aria-label": "to" }, "→"),
        f.codeOnly ? null : agentChip(target.id, target.name), h("span", {}, `on ${here()} (${sys.here}), in a new worktree`)),
      h("div", { class: "summary", "aria-label": "What changes" },
        add.map((x) => h("span", { class: "add" }, "+ " + x)), h("span", { class: "none" }, `The cloud ${noun} is not changed`),
        h("span", { class: "spacer" }), h("span", { class: "muted" }, "Undo any time from Activity"))),
    h("div", { class: "sheet-body" },
      f.codeOnly ? null : h("section", { class: "sec", style: "border:0;padding:0;gap:12px" },
        h("div", { style: "display:flex;align-items:center;gap:10px;flex-wrap:wrap" }, h("span", { class: "sec-h" }, "The conversation"), h("span", { class: "spacer" }),
          targets.length > 1 ? [h("span", { class: "muted", style: "font-size:12px" }, into ? "Write it into" : "Continue in"),
            h("div", { class: "seg", role: "radiogroup", "aria-label": into ? "Write it into" : "Continue in" }, targets.map((t) => h("button", { role: "radio", "aria-checked": t.id === target.id ? "true" : "false",
              onclick: () => { cur.target = t.id === own.id && !into ? "" : t.id; return replan(); } }, t.name)))] : null),
        h("div", { class: "fid " + fidKind }, h("b", {}, fidLabel), h("span", {}, f.conversation)),
        !f.continueIn && targets.length > 1 && f.terminal ? h("span", { class: "muted", style: "font-size:12px" }, `In ${targets[1].name} instead: copied by ${p.fromAgent}, then converted (tool calls become text).`) : null,
        f.write ? h("span", { class: "muted", style: "font-size:12px" }, `hopsesh writes it as a new ${f.writer} session (${count(f.messages, "message")}), in the worktree with the ${noun}'s code.`) : null),
      h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, "Repository and code"),
        h("dl", { class: "kv wide" },
          kv("Repository", f.repo ? h("span", { class: "mono", style: "font-size:12px" }, f.repo) : h("span", { class: "muted" }, "Not known yet"),
            f.checkout ? h("span", { class: "muted mono", style: "font-size:11.5px" }, " · " + f.checkout) : null,
            " ", h("button", { class: "link", onclick: chooseCheckout }, f.checkout ? "Another checkout…" : "Choose its checkout…")),
          f.diff ? kv("Started from", f.cloudBranch ? h("span", { class: "mono", style: "font-size:12px" }, f.cloudBranch) : h("span", { class: "muted" }, "Not known: the patch goes on the checkout's HEAD"),
            f.branchState === "pushed" ? h("span", { class: "muted" }, " · fetched into " + f.ref) : null)
          : kv("Cloud branch", f.cloudBranch ? h("span", { class: "mono", style: "font-size:12px" }, f.cloudBranch)
            : f.write ? h("span", { class: "muted" }, (cloudOf(f.cloud)?.codeDown || []).length ? "None yet: only the messages come" : `None: the code stays in ${f.cloudTitle}`)
            : h("span", { class: "muted" }, `The session's own; ${p.fromAgent} fetches and checks it out`),
            f.branchState === "pushed" ? h("span", { class: "muted" }, " · fetched into " + f.ref) : null),
          f.worktree ? kv("New worktree", h("span", { class: "mono", style: "font-size:12px" }, f.worktree)) : null,
          kv("Local branch", f.diff ? [h("span", { class: "mono", style: "font-size:12px" }, f.localBranch || `hopsesh/from/${f.cloud}/${f.session}`), h("span", { class: "muted" }, ` · the ${noun}'s patch${f.changes ? " (" + f.changes + ")" : ""}, committed`)]
            : f.fastForward ? [h("span", { class: "mono", style: "font-size:12px" }, f.localBranch), h("span", { class: "muted" }, " is here already: it moves forward to the cloud's work")]
            : f.localBranch && f.localBranch !== f.cloudBranch ? [h("span", { class: "mono", style: "font-size:12px" }, f.localBranch), h("span", { class: "muted" }, " renamed from " + f.cloudBranch)]
            : f.rename ? h("span", {}, "A claude/… branch is renamed to ", h("span", { class: "mono", style: "font-size:12px" }, `hopsesh/from/${f.cloud}/…`)) : h("span", { class: "muted" }, "Kept as the cloud names it")),
          f.base ? kv("Starts at", h("span", { class: "ok", style: "font-weight:600" }, "✓ "), f.baseNote || h("span", { class: "mono" }, f.base.slice(0, 7))) : null),
        f.command ? h("div", { class: "runbox" }, h("span", { style: "font-size:12px;font-weight:500" }, outside ? `Runs in ${sys.terminal}` : "Runs in a tab of the hopsesh Terminal window"), h("span", { class: "mono", style: "font-size:11.5px;overflow-wrap:anywhere" }, f.command),
          f.note ? h("span", { class: "warn", id: "copy-note", style: "font-size:12px" }, f.note + ".") : null) : null),
      h("section", { class: "sec", style: "gap:10px" }, h("span", { class: "sec-h" }, "Options"),
        cloudOf(f.cloud)?.codeOnly ? h("span", { class: "muted", style: "font-size:12px" }, `Only the code comes from ${f.cloudTitle}; its conversation stays there for now.`)
        : !(cloudOf(f.cloud)?.codeDown || []).length ? h("span", { class: "muted", style: "font-size:12px" }, `${f.cloudTitle} brings no code here; only its messages come.`)
        : f.diff ? check("Get the code only, without the conversation", "codeOnly", `The ${noun}'s patch, committed on a new branch in a new worktree.`)
        : f.cloudBranch || o.codeOnly ? check("Fetch the cloud branch only, without the conversation", "codeOnly", "Into a new worktree; nothing runs in a terminal.")
          : h("label", { class: "opt", style: "cursor:default" }, h("input", { type: "checkbox", disabled: true }),
            h("span", {}, h("b", { class: "muted" }, "Fetch the cloud branch only, without the conversation"), h("span", { class: "muted" }, "hopsesh knows its branch once it has been brought with its conversation."))),
        f.canAppend ? check(`Add the cloud's work to “${f.original.title}” instead`, "append", "It is as it was handed off, so only the new turns are added; its own turns stay exactly as they were.") : null),
      checks.length ? h("section", { class: "sec", style: "gap:8px" }, h("span", { class: "sec-h" }, "Checks"), checks) : null,
      (f.loss || []).length ? h("details", { class: "sec" }, h("summary", { style: "cursor:pointer;font-size:12.5px" }, "What stays in the cloud"),
        h("ul", { style: "margin:6px 0 0;padding-left:18px;font-size:12.5px" }, f.loss.map((l) => h("li", {}, cap(l))))) : null),
    h("footer", { class: "sheet-foot" },
      h("span", { class: "muted", style: "font-size:12px;flex:1 1 260px" }, f.codeOnly ? "The code comes into a new worktree; your checkout stays as it is."
        : !f.terminal ? "Nothing runs in a terminal; your checkout stays as it is."
        : outside ? `${p.fromAgent} copies it in ${sys.terminal}; hopsesh picks it up when it appears.`
        : `${p.fromAgent} copies it in a tab of the hopsesh Terminal window; hopsesh picks it up when it appears.`),
      h("button", { class: "btn", onclick: cancelPlan }, "Cancel"),
      f.terminal && !f.codeOnly ? h("button", { class: "btn", disabled: blocked, onclick: () => { cur.where = outside ? "here" : "terminal"; apply(); } }, outside ? "Bring it to this window instead" : `Bring here in ${sys.terminal}`) : null,
      h("button", { class: "btn primary big", id: "go", disabled: blocked, onclick: () => { cur.where = f.terminal ? (outside ? "terminal" : "here") : ""; apply(); } },
        h("span", {}, f.codeOnly ? "Get the code" : f.terminal && outside ? `Bring here in ${sys.terminal}` : "Bring here"), h("span", { class: "kbd" }, keys("mod+enter"))))));
}

function checkItem(p, c) {
  const kind = c.state === "err" ? "err" : c.state === "warn" ? "warn" : "ok";
  const fix = [];
  if (/^You continued the local session/.test(c.text) && kind === "err") fix.push(h("button", { class: "btn primary small", onclick: () => set("conflict", "keep-both") }, "Keep both"));
  if (/choose its checkout here/.test(c.text)) fix.push(h("button", { class: "btn small", onclick: chooseCheckout }, "Choose its checkout…"));
  if (/no code to bring/.test(c.text) && cur.opts.codeOnly) fix.push(h("button", { class: "btn small", onclick: () => set("codeOnly", false) }, "Bring the conversation only"));
  if (/claude\.ai login/.test(c.text)) fix.push(h("span", { class: "muted", style: "font-size:12px" }, "Run ", h("span", { class: "mono" }, "claude /login"), ", then Refresh"));
  if (/ChatGPT login/.test(c.text)) fix.push(h("span", { class: "muted", style: "font-size:12px" }, "Run ", h("span", { class: "mono" }, "codex login"), ", then Refresh"));
  return item(kind, cap(c.text), "", fix.length ? h("div", { style: "display:flex;gap:8px;flex-wrap:wrap;align-items:center" }, fix) : null);
}

// chooseCheckout picks the repository checkout a cloud session comes into.
async function chooseCheckout() {
  const c = cur;
  const ks = await api("Checkouts");
  if (cur !== c || !sheet.open) return;
  const sel = h("select", { style: "width:100%", "aria-label": "Repository" }, ks.map((k) => h("option", { value: k.path }, `${k.name} · ${k.identity}`)));
  const box = h("div", { class: "item" }, sel, h("button", { class: "btn small", onclick: () => { cur.opts.targetDir = sel.value; return replan(); } }, "Use it"),
    h("button", { class: "btn small", onclick: async () => { const d = await api("ChooseFolder", "The repository's checkout").catch(fail); if (d) { cur.opts.targetDir = d; return replan(); } } }, "Another folder…"));
  sheet.querySelector(".sheet-body")?.prepend(box);
}

async function applyFetch(c) {
  c.applying = true;
  sheet.querySelector(".sheet-body").inert = true;
  const prog = startMoveProgress("Preparing the worktree…");
  fill(sheet.querySelector(".sheet-foot"), prog.box);
  try {
    const d = await api("Apply");
    cur = null;
    state.stale = true;
    sheet.close();
    if (d.fetch.outcome === "waiting") await openResult(c.where || "");
    go("brought", d.fetch, c.plan);
  } catch (err) {
    c.applying = false;
    problem(errText(err), { label: "Back to the plan", run: () => replan() });
  } finally {
    prog.stop();
  }
}

sheet.addEventListener("cancel", (ev) => { if (cur?.applying) ev.preventDefault(); });
sheet.addEventListener("close", () => { if (cur && !cur.applying) { cur = null; api("ClosePlan").catch(() => {}); } });
sheet.addEventListener("keydown", (ev) => {
  if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); apply(); }
});

// ---- Done ----
function happened(d, p) {
  const out = [];
  if(d.noWork) {out.push(item("ok","Lineage receipts synchronized","0 new messages, 0 transfers. The existing conversation is ready to open."));}
  else if (d.kind === "continue") {
    const rep = p.continue.report;
    out.push(item("ok", `${d.agent} session written`, rep.method === "vendor-import" ? "Vendor-imported history plus briefing; model continuation not yet verified." : rep.fidelity === "note" ? "With a briefing only." : `${count(rep.messages, "message")}, ${count(rep.toolCalls, "tool call")}.`));
    if (p.nativeCopy) out.push(item("ok", `The ${p.nativeCopy.agent} session is kept ${d.machine ? "on " + d.machine : "here"} too`, `Coming back to ${p.nativeCopy.agent} later adds only the new work to it.`));
  } else {
    out.push(item("ok", `${count(d.files, "file")}, ${d.bytes} copied`, `${count(d.paths, "path")} rewritten.`));
  }
  if (d.graph?.nodes?.length > 1) out.push(item("ok", `Session tree: ${count(d.graph.nodes.length, "session")} written`, d.graph.notePaths?.length ? `${count(d.graph.notePaths.length, "shared note")} copied.` : ""));
  if (d.cloned) out.push(item("ok", "Repository cloned", ""));
  if (d.worktree) out.push(item("ok", "Worktree created", d.worktree));
  if (d.secrets) out.push(item(d.redacted ? "ok" : "warn", `${count(d.secrets, "likely secret")} ${d.redacted ? "redacted" : "found in the copy"}`, ""));
  if (d.stopped) out.push(item("ok", "Quit the copy that was open here", ""));
  if (d.pushError) out.push(item("warn", `Could not push on ${d.sourceHost}`, d.pushError));
  else if (d.pushed) out.push(item("ok", `Pushed the session's branch on ${d.sourceHost}`, ""));
  if (d.syncNote) out.push(item(["up-to-date", "fast-forwarded", "ahead"].includes(d.syncState) ? "ok" : "warn", "Code: " + d.syncNote, ""));
  for (const w of d.warnings || []) out.push(item("warn", cap(w), ""));
  return out;
}

screen("done", (d, p, o) => {
  const where = d.machine ? `on ${d.machine}` : `on ${sys.here}`;
  const resultPlace=o.launch==='here'||o.launch==='terminal'?o.launch:opensIn();
  const open = () => (d.inApp ? api("OpenResult", "").then(() => d.remoteControlInApp && watchRemote(here(), d.key, d.title)).catch(fail) : openResult(resultPlace, d.agent));
  const other = () => openResult(resultPlace === "terminal" ? "here" : "terminal", d.agent);
  const copy = async () => { await api("CopyText", d.command); toast("Copied"); };
  const doUndo = async () => { if (await undo(d.journal, d.title)) go("sessions", true); };
  fill(view, h("div", { class: "page" }, h("div", { class: "page-in", style: "max-width:720px" },
    h("div", { style: "display:flex;gap:14px;align-items:center" }, h("span", { class: "badge ok", style: "width:40px;height:40px;font-size:20px" }, "✓"),
      h("div", {}, h("h1", {}, d.noWork ? `“${d.title}” is already synchronized` : d.kind === "continue" ? `“${d.title}” is prepared for ${d.agent}` : `“${d.title}” is ${d.machine ? "on " + d.machine : "here"}`),
        h("div", { class: "muted" }, `${cap(where)}, in `, h("span", { class: "mono" }, p.targetCwd)))),
    d.continuationHint ? h("div", { class: "card continuation-hint", role: "status" }, h("div", { class: "dlg-body" }, d.continuationHint)) : null,
    h("div", { class: "card" }, h("div", { class: "dlg-body" },
      d.machine && d.remoteLogin && d.remoteKey ? h("div", { style: "display:flex;gap:8px;flex-wrap:wrap;align-items:center" },
        h("button", { class: "btn primary", onclick: async () => { try { if (await asking(d.agent, () => api("OpenOnMachine", d.machine, d.remoteKey), () => api("AllowServiceRestart", d.machine, d.remoteKey))) sheet.close(); } catch (e) { fail(e); } } }, `Open it on ${d.machine}, here`),
        h("span", { class: "muted", style: "font-size:12.5px" }, `It runs on ${d.machine}, in your login session there; you work in it here. Or run this there:`)) :
      d.machine ? h("b", {}, `Start it on ${d.machine}`)
      : (!d.inApp && !d.command) ? h("div", { style: "display:flex;gap:8px;flex-wrap:wrap;align-items:center" },
        h("b", {}, d.targetStoreLabel ? `Open it in ${d.targetStoreLabel}.` : "Conversation prepared."),
        h("button", { class: "btn big", onclick: async () => { const sid = (d.key || "").split("/").pop() || d.key; await api("CopyText", sid); toast("Copied the session ID"); } }, "Copy session ID"))
      : h("div", { style: "display:flex;gap:8px;flex-wrap:wrap" },
        h("button", { class: "btn primary big", id: "open", onclick: open }, d.inApp ? `Open in the ${d.agent} app` : resultPlace === "terminal" ? `Resume in ${sys.terminal}` : "Resume in hopsesh Terminal", h("span", { class: "kbd" }, "↩")),
        d.inApp ? null : h("button", { class: "btn big", onclick: other }, resultPlace === "terminal" ? "Resume in hopsesh Terminal" : `Resume in ${sys.terminal}`),
        h("button", { class: "btn big", onclick: copy }, "Copy the command")),
      d.command ? h("div", { style: "display:flex;gap:8px;align-items:flex-start" }, h("div", { class: "term", style: "flex:1" }, d.command), d.machine ? h("button", { class: "btn", onclick: copy }, "Copy") : null) : null,
      // Only hopsesh's own open asks; the command, run there by hand, doesn't.
      d.restartsService ? h("span", { class: "warn", style: "font-size:12px" }, d.machine && !(d.remoteLogin && d.remoteKey)
        ? `Running this command on ${d.machine} now restarts ${d.agent}'s background service there (see below), without asking.`
        : `Opening it now restarts ${d.agent}'s background service (see below); hopsesh asks before it does.`) : null,
      h("span", { class: "muted", style: "font-size:12px" }, d.noWork ? "Opens the existing session; no new conversation or briefing was written." : d.kind === "continue" ? "Hopsesh prepared the history and briefing. Import notices are written by Hopsesh, not by the destination agent."
        : `Its first message tells ${d.agent} where the session came from and asks it to check the repository and files before going on.`))),
    h("section", { class: "card" }, h("div", { class: "dlg-body" }, h("span", { class: "sec-h" }, "What happened"), happened(d, p),
      p.continue && !d.noWork ? h("details", {}, h("summary", { style: "cursor:pointer;font-size:12.5px" }, "Show the loss report"), h("div", { style: "margin-top:10px" }, boxes(p))) : null)),
    d.notice ? h("section", { class: "card" }, h("div", { class: "dlg-body" }, h("b", {}, "The original"),
      h("span", { class: "muted", style: "font-size:12px" }, "What the copy left behind says until you move back. Sessions shows whether its agent's hook can enforce it."),
      h("div", { style: "display:flex;gap:8px;align-items:flex-start" }, h("div", { class: "term", style: "flex:1" }, d.notice),
        h("button", { class: "btn", onclick: async () => { await api("CopyText", d.notice); toast("Copied"); } }, "Copy")))) : null,
    h("div", { style: "display:flex;gap:10px;align-items:center;flex-wrap:wrap" },
      h("button", { class: "btn", title: d.machine ? `Undoes both machines: the copy on ${d.machine} and the record here` : "", onclick: doUndo }, "Undo", h("span", { class: "kbd" }, keys("mod+alt+Z"))),
      h("span", { class: "muted", style: "font-size:12px" }, "Undo stays in Activity for as long as nothing happens on top of it. ",
        h("button", { class: "link", onclick: () => api("Reveal", d.auditDir).catch(fail) }, "Audit log"))))));
  view.querySelector("#open")?.focus();
});

// On the Done screen, Esc goes back to the sessions.
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape" && current === "done" && !document.querySelector("dialog[open]")) go("sessions", true);
});

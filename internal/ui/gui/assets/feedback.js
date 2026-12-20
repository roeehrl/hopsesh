// User-initiated work only. Background RPCs never generate a global spinner.
// Keep feedback outside the initiating control: menus close and rows can re-render.
const active = new Map();
const tracked = new WeakSet();
export function pending(label, work, key = Symbol()) {
  if (active.has(key)) return active.get(key);
  const note = document.createElement('div');
  note.className = 'operation-status';
  note.setAttribute('role', 'status');
  note.setAttribute('aria-live', 'polite');
  note.textContent = `${label.replace(/[.…]+$/, '')}…`;
  document.body.append(note);
  const timer = setTimeout(() => { note.textContent += ' Still working…'; layout(); }, 15000);
  // Defer work until the key is registered; keyboard and pointer entry points share it.
  const result = Promise.resolve().then(work).finally(() => {
    clearTimeout(timer);
    note.remove();
    active.delete(key);
    layout();
  });
  active.set(key, result);
  tracked.add(result);
  layout();
  return result;
}
function layout() {
  let bottom = 16;
  for (const note of document.querySelectorAll('.operation-status')) {
    note.style.bottom = `${bottom}px`;
    bottom += note.getBoundingClientRect().height + 8;
  }
}

const SKIP_BUSY_TEXT = '.chip, .kbd, .pop-s, .pop-n, .muted, .sub, [aria-hidden="true"]';

function readableText(node) {
  if (!node) return '';
  const primary = node.querySelector?.('.pop-t, .menu-t');
  const root = primary || node;
  const parts = [];
  const walk = (n) => {
    if (n.nodeType === 3) {
      const t = n.nodeValue.trim();
      if (t) parts.push(t);
      return;
    }
    if (n.nodeType !== 1 || n.matches?.(SKIP_BUSY_TEXT)) return;
    for (const child of n.childNodes) walk(child);
  };
  walk(root);
  return parts.join(' ');
}

function trimLabel(text, max = 100) {
  const s = String(text || '').trim().replace(/\s+/g, ' ');
  if (s.length <= max) return s;
  const cut = s.slice(0, max);
  const sp = cut.lastIndexOf(' ');
  return (sp > 20 ? cut.slice(0, sp) : cut).replace(/[.…,;:\s]+$/, '');
}

// Declarative DOM handlers must return their work. Only asynchronous click/change/
// submit handlers participate; synchronous navigation, typing and polling stay quiet.
export function feedback(el, fn, report) {
  let running = false;
  return function (event) {
    if (running) { event.preventDefault(); return; }
    const submit = el.matches('form') ? el.querySelector('button[type=submit], input[type=submit]') : null;
    const raw = el.dataset.busyLabel || readableText(submit) || el.getAttribute('aria-label') ||
      (el.matches('input,select') ? readableText(el.closest('label')) || 'Saving changes' : readableText(el)) || 'Working';
    const label = trimLabel(raw) || 'Working';
    const controls = el.matches('form') ? [...el.querySelectorAll('input,select,textarea,button[type=submit]')] : [el];
    const disabled = controls.map(c => c.disabled);
    let result;
    try { result = fn.call(this, event); } catch (err) { report(err); return; }
    if (!result?.then) return result;
    running = true;
    el.setAttribute('aria-busy', 'true');
    el.classList.add('is-pending');
    submit?.classList.add('is-pending');
    const announcement = document.createElement('span');
    announcement.className = 'visually-hidden';
    announcement.setAttribute('role', 'status');
    announcement.textContent = label + ' — in progress';
    el.after(announcement);
    for (const c of controls) if ('disabled' in c) c.disabled = true;
    return (tracked.has(result) ? result : pending(label, () => result)).catch(report).finally(() => {
      running = false;
      el.removeAttribute('aria-busy');
      el.classList.remove('is-pending');
      submit?.classList.remove('is-pending');
      announcement.remove();
      controls.forEach((c, i) => { if ('disabled' in c) c.disabled = disabled[i]; });
    });
  };
}

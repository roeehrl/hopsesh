import { test, expect, type Page } from "@playwright/test";
import { fresh, menu, row } from "./helpers";

// The agent's whiteboard and reading: marks are drawn only on what is there, take no
// input, follow their target, are wiped by everything that should wipe them, and what a
// look returns never holds a password field's content.
let last = 0;
async function intent(page: Page, body: Record<string, unknown>) {
  if (body.intent === "show") {
    const wait = last + 1100 - Date.now();
    if (wait > 0) await page.waitForTimeout(wait);
    last = Date.now();
  }
  const r = await page.request.post("/intent", { data: { client: "Test Agent", ...body } });
  expect(r.ok(), await r.text()).toBeTruthy();
  return r.json();
}
const show = (page: Page, screen: string, params: Record<string, string> = {}) => intent(page, { intent: "show", screen, params });
const mark = (page: Page, body: Record<string, unknown>) => intent(page, { intent: "mark", body });
const look = (page: Page, body: Record<string, unknown>) => intent(page, { intent: "look", body });
const marks = (page: Page) => page.locator("#agent-marks .amark");
const firstSession = (page: Page) => page.evaluate(async () => { const x = (await import("/core.js" as string)).entries()[2]; return { machine: x.machine, key: x.key, title: x.title }; });

test.beforeEach(async ({ page }) => { await fresh(page); });

test("marks land on their targets, by label and by id, and say what was found", async ({ page }) => {
  const e = await firstSession(page);
  const a = await mark(page, { marks: [
    { id: "row", shape: "outline", target: { id: `session:${e.machine}/${e.key}` }, text: "This is the session I moved" },
    { id: "refresh", shape: "arrow", target: { text: "Refresh", kind: "button" } },
    { id: "ptr", shape: "pointer", target: { text: "All sessions", kind: "heading", exact: true } },
    { id: "s1", shape: "step", at: [0.5, 0.5], text: "First" },
    { id: "free", shape: "note", text: "Done: 3 sessions moved" },
    { id: "line", shape: "stroke", points: [[0.1, 0.9], [0.3, 0.8], [0.5, 0.9]], color: "red" },
    { id: "gone", shape: "circle", target: { text: "No such control anywhere" } },
  ] });
  expect(a.answer, a.detail).toBe("ok");
  const res = Object.fromEntries(a.body.marks.map((m: any) => [m.id, m]));
  expect(res.row.found && res.refresh.found && res.ptr.found && res.s1.found && res.free.found).toBe(true);
  expect(res.gone.found).toBe(false);
  await expect(marks(page)).toHaveCount(6);
  // The outline is around the row it names.
  await expect.poll(async () => {
    const target = await row(page, e.title).first().boundingBox();
    const shape = await page.locator('.amark[data-mark="row"] .amark-shape').boundingBox();
    return !!target && !!shape && Math.abs(shape.x - target.x) < 8 && Math.abs(shape.y - target.y) < 8 && Math.abs(shape.width - target.width) < 14;
  }).toBe(true);
  // The arrow points at the title bar's button, and its line is drawn.
  const btn = (await page.getByRole("button", { name: "Refresh" }).first().boundingBox())!;
  const line = (await page.locator('.amark[data-mark="refresh"] .amark-line').boundingBox())!;
  expect(line.width + line.height).toBeGreaterThan(30);
  expect(Math.abs(line.y + line.height / 2 - (btn.y + btn.height / 2))).toBeLessThan(40);
  expect((await page.locator('.amark[data-mark="line"] .amark-line').boundingBox())!.width).toBeGreaterThan(200);
  // The pointer carries the agent's name; text is plain text.
  await expect(page.locator('.amark[data-mark="ptr"] .amark-name')).toHaveText("Test Agent");
  await mark(page, { marks: [{ id: "html", shape: "note", text: '<img src=x onerror="window.pwned=1"><a href="https://example.com">x</a>' }] });
  await expect(page.locator('.amark[data-mark="html"]')).toContainText("<img src=x");
  expect(await page.locator("#agent-marks img, #agent-marks a").count()).toBe(0);
  expect(await page.evaluate(() => (window as any).pwned)).toBeUndefined();
  // The bar offers to clear them; nothing is under the bar or the title bar.
  await mark(page, { marks: [{ id: "over", shape: "highlight", target: { id: "agent-doing" } }, { id: "wide", shape: "stroke", points: [[0, 0], [1, 0], [1, 1]] }] });
  expect(await page.evaluate(() => { const r = document.querySelector("#agent-bar")!.getBoundingClientRect(); return !!document.elementFromPoint(r.left + 40, r.top + r.height / 2)!.closest("#agent-bar"); })).toBe(true);
  await expect(page.locator('.amark[data-mark="over"]')).toHaveCount(0);
  await page.getByRole("button", { name: "Clear marks" }).click();
  await expect(marks(page)).toHaveCount(0);
});

test("a mark whose target is not there draws nothing", async ({ page }) => {
  const a = await mark(page, { marks: [{ shape: "outline", target: { text: "No such control anywhere" } }] });
  expect(a.answer).toBe("not_found");
  await expect(marks(page)).toHaveCount(0);
  // Never the agent's own bar or marks, and never a field by what it holds.
  await mark(page, { marks: [{ id: "n", shape: "note", text: "zebra crossing" }] });
  await page.locator("#list-filter").fill("giraffe");
  for (const text of ["zebra crossing", "is showing its work", "giraffe"]) {
    const miss = await mark(page, { marks: [{ id: "x", shape: "outline", target: { text } }] });
    expect(miss.answer, text).toBe("not_found");
  }
  await expect(marks(page)).toHaveCount(1);
});

test("the layer takes no input: clicks, typing, scrolling and menus pass through", async ({ page }) => {
  const e = await firstSession(page);
  await mark(page, { marks: [
    { id: "hl", shape: "highlight", target: { id: `session:${e.machine}/${e.key}` }, text: "Under this mark" },
    { id: "big", shape: "stroke", points: [[0, 0], [1, 1], [0, 1], [1, 0]] },
    { id: "f", shape: "outline", target: { id: "list-filter" } },
  ] });
  await expect(marks(page)).toHaveCount(3);
  // Marking took no focus and moved nothing.
  expect(await page.evaluate(() => document.activeElement?.tagName)).toBe("BODY");
  // A click on the marked row selects it.
  await row(page, e.title).first().click();
  await expect(page.locator("#inspector")).toContainText(e.title);
  // Double click, context menu and hover reach the row; typing reaches the field.
  const hit = await page.evaluate(() => { const r = document.querySelector('.amark[data-mark="hl"] .amark-shape')!.getBoundingClientRect(); const el = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)!; return !el.closest("#agent-marks") && !!el.closest(".row"); });
  expect(hit).toBe(true);
  await page.locator("#list-filter").click();
  await page.keyboard.type("abc");
  await expect(page.locator("#list-filter")).toHaveValue("abc");
  await page.locator("#list-filter").fill("");
  // Scrolling the list under the layer works, and the mark follows its row.
  const tree = page.locator(".tree").first();
  await expect(page.locator('.amark[data-mark="hl"] .amark-shape')).toBeVisible();
  const before = (await page.locator('.amark[data-mark="hl"] .amark-shape').boundingBox())!.y;
  await tree.hover();
  await page.mouse.wheel(0, 30);
  await expect.poll(async () => (await page.locator('.amark[data-mark="hl"] .amark-shape').boundingBox())?.y ?? before).not.toBe(before);
  // The list may still be scrolling when it is measured: the mark settles on its row.
  await expect.poll(async () => {
    const rowBox = await row(page, e.title).first().boundingBox();
    const hlBox = await page.locator('.amark[data-mark="hl"] .amark-shape').boundingBox();
    return rowBox && hlBox ? Math.abs(rowBox.y - hlBox.y) : 0;
  }).toBeLessThan(8);
  // Scrolled out of the list, the mark goes with its row, and comes back with it.
  await page.mouse.wheel(0, 3000);
  await expect(page.locator('.amark[data-mark="hl"]')).toBeHidden();
  await page.mouse.wheel(0, -6000);
  await expect(page.locator('.amark[data-mark="hl"] .amark-shape')).toBeVisible();
  // Only a mark's close button takes a click.
  await page.locator('.amark[data-mark="hl"] .amark-x').click();
  await expect(marks(page)).toHaveCount(2);
});

test("marks follow a resize and are wiped by Esc, another screen, clear, their time and replace", async ({ page }) => {
  const one = { marks: [{ id: "a", shape: "outline", target: { text: "Refresh", kind: "button" }, text: "Here" }] };
  await mark(page, one);
  const x1 = (await page.locator('.amark[data-mark="a"] .amark-shape').boundingBox())!.x;
  await page.setViewportSize({ width: 1000, height: 700 });
  await expect.poll(async () => (await page.locator('.amark[data-mark="a"] .amark-shape').boundingBox())!.x).not.toBe(x1);
  const btn = await page.getByRole("button", { name: "Refresh" }).first().boundingBox();
  expect(Math.abs((await page.locator('.amark[data-mark="a"] .amark-shape').boundingBox())!.x - btn!.x)).toBeLessThan(8);
  await page.setViewportSize({ width: 1280, height: 820 });

  await page.keyboard.press("Escape");
  await expect(marks(page)).toHaveCount(0);

  await mark(page, one);
  await expect(marks(page)).toHaveCount(1);
  await show(page, "activity");
  await expect(marks(page)).toHaveCount(0);
  await show(page, "sessions");

  await mark(page, one);
  expect((await mark(page, { op: "clear" })).answer).toBe("ok");
  await expect(marks(page)).toHaveCount(0);

  await mark(page, { marks: [{ id: "t", shape: "note", text: "Short-lived", ttl_s: 2 }] });
  await expect(marks(page)).toHaveCount(1);
  await expect(marks(page)).toHaveCount(0, { timeout: 5000 });

  await mark(page, one);
  await mark(page, { marks: [{ id: "b", shape: "note", text: "Second" }] });
  await expect(marks(page)).toHaveCount(2);
  await mark(page, { op: "replace", marks: [{ id: "c", shape: "note", text: "Only this" }] });
  await expect(marks(page)).toHaveCount(1);
  await expect(marks(page)).toContainText("Only this");
  // A dialog stays above the marks and can be answered.
  await menu(page, "palette");
  await expect(page.locator("#palette")).toBeVisible();
  await page.locator("#palette input").first().fill("act");
  await page.keyboard.press("Escape");
  await expect(marks(page)).toHaveCount(1);
  // Nothing of them is left in a reload.
  await page.reload();
  await expect(page.getByRole("heading", { name: "All sessions" })).toBeVisible({ timeout: 30_000 });
  await expect(marks(page)).toHaveCount(0);
});

test("only shapes, colours and sizes from the closed lists", async ({ page }) => {
  for (const bad of [
    { marks: [{ shape: "click", at: [0.5, 0.5] }] },
    { marks: [{ shape: "note", text: "x", color: "#f00" }] },
    { marks: [{ shape: "note", text: "x".repeat(300) }] },
    { marks: [{ shape: "note", text: "x", html: "<b>x</b>" }] },
    { marks: [{ shape: "outline", target: { selector: "body" } }] },
    { marks: Array.from({ length: 13 }, () => ({ shape: "note", text: "x" })) },
  ]) {
    const a = await mark(page, bad);
    expect(a.answer, JSON.stringify(bad).slice(0, 60)).toBe("forbidden");
  }
  await expect(marks(page)).toHaveCount(0);
});

test("reading the screen: controls with ids and places, content, and never a password", async ({ page }) => {
  const e = await firstSession(page);
  let a = await look(page, { controls: true });
  expect(a.answer, a.detail).toBe("ok");
  const c = a.body.controls as any[];
  expect(c.find((x) => x.kind === "heading" && x.label === "All sessions")).toBeTruthy();
  const r = c.find((x) => x.kind === "row" && x.id === `session:${e.machine}/${e.key}`);
  expect(r, "the session's row with its id").toBeTruthy();
  expect(r.box[2]).toBeGreaterThan(50);
  expect(c.find((x) => x.kind === "button" && x.label === "Refresh")?.in).toBe("toolbar");
  expect(c.some((x) => "value" in x)).toBe(false);
  // The id a look gives is the id a mark takes.
  expect((await mark(page, { marks: [{ shape: "outline", target: { id: r.id } }] })).answer).toBe("ok");

  await page.locator("#list-filter").fill("typed here");
  await page.locator("#list-filter").blur();
  await page.evaluate(() => { const i = document.createElement("input"); i.type = "password"; i.value = "hunter2"; i.setAttribute("aria-label", "Sudo password"); document.querySelector("#view")!.append(i); });
  a = await look(page, { controls: true, content: true });
  expect(a.answer, a.detail).toBe("ok");
  const all = JSON.stringify(a.body);
  expect(all).toContain("typed here");
  expect(all).not.toContain("hunter2");
  expect((a.body.controls as any[]).find((x) => x.label === "Sudo password").value).toContain("not read");
  expect(a.body.text).toContain("All sessions");
  expect(Array.isArray(a.body.terminal_tabs)).toBe(true);
  // Reading is not held back by a dialog, and says it is there.
  await menu(page, "palette");
  a = await look(page, { controls: true });
  expect(a.answer).toBe("ok");
  expect(a.body.dialog).toBeTruthy();
  expect(a.state.held).toBe(true);
});

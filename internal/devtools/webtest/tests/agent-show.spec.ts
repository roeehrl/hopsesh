import { test, expect, type Page } from "@playwright/test";
import { fresh, menu } from "./helpers";

// An agent shows its work in the window: hopsesh's MCP server sends an intent through the
// state folder (POST /intent does the same here) and the window does it through its own
// navigation, or says why not. Navigations are at most one a second.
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
const call = (page: Page, method: string, ...args: unknown[]) => page.evaluate(async ([m, a]) => (await import("/core.js" as string)).api(m, ...(a as unknown[])), [method, args] as const);

test.beforeEach(async ({ page }) => { await fresh(page); });

test("every declared screen opens, is read back as its route, and nothing takes the focus", async ({ page }) => {
  const { screens } = await call(page, "Screens");
  const known = await page.evaluate(async () => Object.keys((await import("/agent.js" as string)).SCREENS));
  expect(screens.map((s: any) => s.name).sort()).toEqual(known.sort());
  for (const s of [...screens].reverse()) {
    const a = await show(page, s.name);
    expect(a.answer, s.name + ": " + a.detail).toBe("ok");
    expect(a.state.screen).toBe(s.name);
    expect(a.state.link).toContain("hopsesh://show/" + s.name);
    await expect(page.locator("body")).toHaveAttribute("data-screen", s.name);
    expect(await page.evaluate(() => document.activeElement?.tagName)).toBe("BODY");
  }
  // The bar says who is connected; it has no close button and no Stop.
  const bar = page.locator("#agent-bar");
  await expect(bar).toBeVisible();
  await expect(bar).toContainText("Test Agent is showing its work in this window");
  await expect(bar.getByRole("button")).toHaveCount(1);
  // Everything asked is in the log the person can read.
  await bar.getByRole("button", { name: "What it did" }).click();
  await expect(page.locator("#dlg")).toContainText("show accounts");
  await expect(page.locator("#dlg").locator(".agent-log-line")).toHaveCount(screens.length);
});

test("a session is selected by machine and key; one that is not listed moves nothing", async ({ page }) => {
  const e = await page.evaluate(async () => { const x = (await import("/core.js" as string)).entries()[3]; return { machine: x.machine, key: x.key, title: x.title }; });
  await show(page, "settings", { tab: "updates" });
  const a = await show(page, "sessions", { machine: e.machine, session: e.key });
  expect(a.answer, a.detail).toBe("ok");
  expect(a.state.route).toContain("session=");
  await expect(page.locator('.row[aria-selected="true"]')).toContainText(e.title);
  await expect(page.locator("#inspector")).toContainText(e.title);

  await show(page, "accounts");
  const miss = await show(page, "sessions", { machine: e.machine, session: "claude/not-a-session" });
  expect(miss.answer).toBe("not_found");
  expect(miss.detail).toContain("not in the window's list");
  await expect(page.locator("body")).toHaveAttribute("data-screen", "accounts");
});

test("settings opens on a page and a machine", async ({ page }) => {
  const a = await show(page, "settings", { tab: "machines", machine: "here" });
  expect(a.answer, a.detail).toBe("ok");
  expect(a.state.route).toBe("settings?machine=here&tab=machines");
  await expect(page.getByRole("tab", { name: "Machines" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText("The hopsesh MCP server")).toBeVisible();
});

test("a window the person is busy in is not moved, and says why", async ({ page }) => {
  // A dialog.
  await menu(page, "palette");
  await expect(page.locator("#palette")).toBeVisible();
  let a = await show(page, "activity");
  expect(a.answer).toBe("held");
  expect(a.detail).toBe("a dialog is open");
  await expect(page.locator("#palette")).toBeVisible();
  await expect(page.locator("body")).toHaveAttribute("data-screen", "sessions");
  await page.keyboard.press("Escape");
  // Typing.
  await page.locator("#list-filter").fill("abc");
  a = await show(page, "activity");
  expect(a.answer).toBe("held");
  expect(a.detail).toBe("the person is typing");
  await expect(page.locator("#list-filter")).toBeFocused();
  await expect(page.locator("#list-filter")).toHaveValue("abc");
  expect((await intent(page, { intent: "show", screen: "activity" })).state.held).toBe(true);
  // A refusal is in the log too.
  await page.locator("#list-filter").fill("");
  await page.locator("#list-filter").blur();
  a = await show(page, "activity");
  expect(a.answer, a.detail).toBe("ok");
  const log = (await call(page, "AgentState")).log;
  expect(log.filter((l: any) => l.answer === "held").length).toBe(3);
});

test("only declared screens and parameters, and not too often", async ({ page }) => {
  expect((await show(page, "plan")).answer).toBe("not_found");
  expect((await show(page, "settings", { tab: "secrets" })).answer).toBe("not_found");
  expect((await show(page, "settings", { path: "/etc/passwd" })).answer).toBe("not_found");
  expect((await intent(page, { intent: "press", screen: "sessions" })).answer).toBe("unsupported");
  await expect(page.locator("body")).toHaveAttribute("data-screen", "sessions");
  await show(page, "activity");
  const r = await page.request.post("/intent", { data: { intent: "show", screen: "accounts", client: "Test Agent" } });
  const soon = await r.json();
  expect(soon.answer).toBe("forbidden");
  await expect(page.locator("body")).toHaveAttribute("data-screen", "activity");
  last = Date.now();
});

import { test, expect, type Page } from "@playwright/test";
import { fresh, row, agentRow, details, menu, filter } from "./helpers";

// Antigravity in the window, with the stand-in agy (internal/testkit/fakeagy) and the
// demo's conversations: agy's two (one with a subagent, counted and not listed; one the
// person titled), and the desktop app's, a kind hidden until it is shown. Its colour in
// both themes, the preview, continuing into and out of it, the app's conversations with
// their kind, its protection hook in Settings, and the desktop app when one is here.

// colour is the computed colour of a CSS colour expression in the page.
const colour = (page: Page, css: string) => page.evaluate((c) => {
  const p = document.createElement("span");
  p.style.color = c;
  document.body.append(p);
  const out = getComputedStyle(p).color;
  p.remove();
  return out;
}, css);

test("Antigravity conversations are listed with their sizes in messages and previewed", async ({ page }) => {
  await fresh(page);
  for (const [title, n] of [["Speed up the search index", 4], ["Parser notes", 2]] as const) {
    const r = agentRow(page, title, "Antigravity");
    await expect(r).toBeVisible();
    await expect(r).toContainText(`${n} messages`);
    await expect(r).not.toContainText(/\d\s?KB/);
  }
  // The subagent's conversation is counted on its parent, never a row of its own.
  await expect(row(page, "Time the search handler.")).toHaveCount(0);
  // The desktop app's conversation is shown by default.
  await expect(row(page, "Release plan")).toBeVisible();

  await row(page, "Speed up the search index").click();
  const d = details(page);
  await expect(d.getByRole("heading", { name: "Speed up the search index" })).toBeVisible();
  await expect(d.locator(".ins-status")).toContainText(/Ended · this (Mac|PC|computer) · /);
  const conv = d.locator(".conv");
  await expect(conv.locator(".msg.user .msg-x").first()).toHaveText("The search page is slow. Find out why.", { timeout: 30_000 });
  await expect(conv.locator(".msg.agent .msg-x").last()).toHaveText("Done: the index is built once and kept.");
  await expect(conv.locator(".msg.agent .msg-l").first()).toContainText("Antigravity");
  await expect(conv.locator(".msg.agent .msg-l").first()).toHaveClass(/agent-antigravity/);
  await expect(d.locator('dt:text-is("Size") + dd')).toHaveText(/^4 messages/);
  // In databases, like OpenCode's: no file to show.
  await expect(d.locator('dt:text-is("File")')).toHaveCount(0);

  // The person's title (an annotation) is the row's.
  await row(page, "Parser notes").click();
  await expect(conv.locator(".msg.user .msg-x")).toHaveText("Explain how the query parser works.", { timeout: 30_000 });
});

test("Antigravity has its own colour in the light and dark themes", async ({ page }) => {
  await fresh(page);
  await row(page, "Speed up the search index").click();
  const label = details(page).locator(".conv .msg.agent .msg-l").first();
  await expect(label).toHaveClass(/agent-antigravity/, { timeout: 30_000 });
  const seen: string[] = [];
  for (const theme of ["light", "dark"]) {
    await page.evaluate((t) => document.documentElement.setAttribute("data-theme", t), theme);
    const c = await label.evaluate((el) => getComputedStyle(el).color);
    expect(c).toBe(await colour(page, "var(--antigravity)"));
    // Not the default ink, nor another agent's colour.
    for (const other of ["--ink2", "--claude", "--codex", "--opencode", "--moved"]) expect(c).not.toBe(await colour(page, `var(${other})`));
    // The chip's ink on its own background.
    const chip = await page.evaluate(() => {
      const s = document.createElement("span");
      s.className = "chip agent-antigravity";
      s.textContent = "AG";
      document.body.append(s);
      const cs = getComputedStyle(s);
      const out = [cs.color, cs.backgroundColor];
      s.remove();
      return out;
    });
    expect(chip).toEqual([await colour(page, "var(--antigravity)"), await colour(page, "var(--antigravity-soft)")]);
    seen.push(c);
  }
  expect(seen[0]).not.toBe(seen[1]);
});

test("the Agent filter counts Antigravity's conversations and shows only them", async ({ page }) => {
  await fresh(page);
  await page.locator("#btn-filter").click();
  await page.getByRole("menuitem", { name: /^Agent/ }).click();
  await expect(page.getByRole("menu", { name: "Agent" }).getByRole("menuitemcheckbox", { name: /^Antigravity/ })).toContainText("3");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await filter(page, /^Antigravity/, "Agent");
  await expect(page.locator("#list-count")).toHaveText("3 of 11");
  await expect(agentRow(page, "Parser notes", "Antigravity")).toBeVisible();
  await expect(row(page, "Find the codeword")).toHaveCount(0);
});

test("continue a Claude Code session in Antigravity, an Antigravity conversation in Codex, and undo", async ({ page }) => {
  await fresh(page);
  // Antigravity's own conversation offers every other agent, never itself.
  await row(page, "Speed up the search index").click();
  const d = details(page);
  await d.getByRole("button", { name: "Move", exact: true }).click();
  for (const other of ["Claude Code", "Codex", "Grok Build", "OpenCode"]) await expect(page.getByRole("menuitem", { name: new RegExp(`^Continue with ${other}…`) })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: /^Continue with Antigravity…/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // Into Antigravity: experimental, said in visible text; a new conversation is written.
  await row(page, "Find the codeword").click();
  await d.getByRole("button", { name: "Move", exact: true }).click();
  const item = page.getByRole("menuitem", { name: /^Continue with Antigravity…/ });
  await expect(item).toContainText("experimental");
  await expect(item).toContainText("hopsesh's Antigravity support is new");
  await item.click();
  const sheet = page.locator("#sheet");
  await expect(sheet.getByRole("heading", { name: "Continue “Find the codeword” in Antigravity" })).toBeVisible({ timeout: 30_000 });
  await expect(sheet.getByLabel("What changes")).toContainText("1 new Antigravity session");
  await sheet.getByRole("button", { name: /Continue in Antigravity/ }).click();
  await expect(page.getByRole("heading", { name: "“Find the codeword” is prepared for Antigravity" })).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: /Back to sessions/ }).click();
  const copy = agentRow(page, "Find the codeword", "Antigravity");
  await expect(copy).toBeVisible({ timeout: 30_000 });
  await expect(copy).toContainText(/\d+ messages/);
  await copy.click();
  await expect(d).toContainText("Continued in Antigravity");

  // Out of Antigravity: one of agy's conversations, into Codex.
  await row(page, "Parser notes").click();
  await d.getByRole("button", { name: "Move", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Continue with Codex…/ }).click();
  await expect(sheet.getByRole("heading", { name: "Continue “Parser notes” in Codex" })).toBeVisible({ timeout: 30_000 });
  await sheet.getByRole("button", { name: /Continue in Codex/ }).click();
  await expect(page.getByRole("heading", { name: "“Parser notes” is prepared for Codex" })).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: /Back to sessions/ }).click();
  await expect(agentRow(page, "Parser notes", "Codex")).toBeVisible({ timeout: 30_000 });

  await menu(page, "activity");
  const line = page.locator(".line-item", { hasText: "Find the codeword → Antigravity" });
  await expect(line).toBeVisible();
  await line.getByRole("button", { name: "Undo" }).click();
  await expect(line.getByText("Undone")).toBeVisible({ timeout: 30_000 });
  await menu(page, "sessions");
  await expect(agentRow(page, "Find the codeword", "Antigravity")).toHaveCount(0, { timeout: 30_000 });
});

test("the desktop app's conversations: shown by default, hideable, with their kind, and opened only in the app", async ({ page }) => {
  await fresh(page);
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Agents" }).click();
  const app = page.getByRole("checkbox", { name: /Show Antigravity app conversations/ });
  await expect(app).toBeChecked();
  await expect(page.getByRole("checkbox", { name: /Show Antigravity IDE conversations/ })).not.toBeChecked();
  await app.uncheck();
  await expect(page.getByRole("checkbox", { name: /Show Antigravity app conversations/ })).not.toBeChecked();
  await menu(page, "refresh");
  await expect(agentRow(page, "Release plan", "Antigravity")).toHaveCount(0, { timeout: 30_000 });
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Agents" }).click();
  await page.getByRole("checkbox", { name: /Show Antigravity app conversations/ }).check();
  await expect(page.getByRole("checkbox", { name: /Show Antigravity app conversations/ })).toBeChecked();
  await menu(page, "refresh");
  const r = agentRow(page, "Release plan", "Antigravity");
  await expect(r).toBeVisible({ timeout: 30_000 });
  const chip = r.locator(".store-chip");
  await expect(chip).toHaveText("Antigravity app");
  await expect(chip).toHaveAttribute("title", "Stored in Antigravity app");
  // agy's own conversations carry no kind.
  await expect(row(page, "Speed up the search index").locator(".kind-chip")).toHaveCount(0);

  await r.click();
  const d = details(page);
  await expect(d.locator(".ins-facts")).toContainText("Antigravity app conversation");
  await expect(d.locator(".conv .msg.user .msg-x")).toHaveText("Plan the next release.", { timeout: 30_000 });
  // Stored in the desktop app (no CLI launch): primary action offers moving to agy CLI.
  await expect(d.locator("#act-primary")).toHaveText("Move to agy CLI…");
  await expect(d.locator("#act-caption")).toContainText("Stored in Antigravity app (no CLI launch)");
  await d.locator("#act-primary").click();
  await expect(page.locator("#sheet").getByRole("heading", { name: "Move “Release plan” to agy CLI" })).toBeVisible({ timeout: 30_000 });
  await page.keyboard.press("Escape");
});

test("Antigravity's protection hook: offered, installed, and running without an approval step", async ({ page }) => {
  await fresh(page);
  const card = page.getByRole("status", { name: "Movement protection" });
  await expect(card).toContainText("Antigravity hook · not set up", { timeout: 30_000 });
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Machines", exact: true }).click();
  const hook = page.locator(".set-row").filter({ has: page.getByText("Antigravity", { exact: true }) }).filter({ hasText: /Installed|Not installed/ });
  await expect(hook).toContainText("Not installed", { timeout: 30_000 });
  await expect(hook.getByRole("button", { name: "Install hook" })).toBeVisible();

  // hopsesh's hooks installed: Antigravity runs them as they are, with nothing to approve.
  await fresh(page, "?protection=blocked");
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Machines", exact: true }).click();
  await expect(hook).toContainText("Installed · Antigravity runs it without asking", { timeout: 30_000 });
  await expect(hook).not.toContainText("trusted by the agent");
  await expect(hook.getByRole("button", { name: "Remove hook" })).toBeVisible();
});

test("the Antigravity desktop app is named where it is installed", async ({ page }) => {
  // The module finds the app on a Mac only (by its Info.plist).
  test.skip(process.platform !== "darwin", "the Antigravity app is detected on a Mac only");
  await fresh(page, "?antigravity=app");
  const card = page.getByRole("status", { name: "Movement protection" });
  await expect(card).toContainText("Antigravity hook · not set up", { timeout: 30_000 });
  await expect(card).toContainText("for Terminal and Antigravity desktop");
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Agents" }).click();
  const agentCard = page.locator(".card").filter({ has: page.locator(".set-row", { hasText: "Antigravity" }) }).first();
  await expect(agentCard).toContainText("Desktop app installed on this Mac: Antigravity 2.40.0");
});

test("without the app, Settings names no Antigravity desktop app", async ({ page }) => {
  await fresh(page);
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Agents" }).click();
  const agentCard = page.locator(".card").filter({ has: page.locator(".set-row", { hasText: "Antigravity" }) }).first();
  await expect(agentCard).toContainText("1.5.30 on this");
  await expect(agentCard).not.toContainText("Desktop app installed");
});

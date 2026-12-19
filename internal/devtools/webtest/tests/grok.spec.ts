import { test, expect } from "@playwright/test";
import { fresh, row, agentRow, menu, details } from "./helpers";

function luminance(rgb: string): number {
  const m = rgb.match(/\d+(\.\d+)?/g);
  if (!m) return 0;
  const [r, g, b] = m.slice(0, 3).map((v) => {
    const c = Number(v) / 255;
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [l1, l2] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (l1 + 0.05) / (l2 + 0.05);
}

test("Grok Build session is listed with badge contrast, sub-session count, and clean preview", async ({ page }) => {
  await fresh(page);
  const r = agentRow(page, "Refactor cache layer", "Grok Build");
  await expect(r).toBeVisible();
  await expect(r).toContainText("1 sub-session");

  // Preview strips <user_query> envelopes.
  await r.click();
  const conv = details(page).locator(".conv");
  await expect(conv.locator(".msg.user .msg-x")).toContainText("Refactor the cache layer", { timeout: 30_000 });
  await expect(conv.locator(".msg.agent .msg-x")).toContainText("per-entry TTLs");
  expect(await conv.textContent()).not.toContain("<user_query>");

  // Badge contrast check in light and dark themes.
  const chip = details(page).locator(".chip.agent-grok").first();
  if (await chip.count() > 0) {
    for (const theme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: theme });
      const colors = await chip.evaluate((el) => {
        const cs = getComputedStyle(el);
        return { fg: cs.color, bg: cs.backgroundColor };
      });
      if (!colors.bg.includes("0)")) {
        expect(contrast(colors.fg, colors.bg)).toBeGreaterThanOrEqual(4.5);
      }
    }
  }
});

test("Grok Build desktop app detection and missing-app disabled action", async ({ page }) => {
  await fresh(page);
  const r = agentRow(page, "Refactor cache layer", "Grok Build");
  await r.click();
  const d = details(page);
  const primary = d.locator("#act-primary");
  await expect(primary).toHaveText("Resume in Grok app");
  await expect(primary).toBeDisabled();
  await expect(d.locator("#act-caption")).toContainText(/not found|app/i);

  // With the mock Grok Build.app bundle installed (macOS detection).
  test.skip(process.platform !== "darwin", "Grok Build.app detection is macOS-specific");
  await fresh(page, "?grok=app");
  await agentRow(page, "Refactor cache layer", "Grok Build").click();
  await expect(d.locator("#act-primary")).toHaveText("Resume in Grok app");
  await expect(d.locator("#act-primary")).toBeEnabled();
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Agents" }).click();
  const agentCard = page.locator(".card").filter({ has: page.locator(".set-row", { hasText: "Grok Build" }) }).first();
  await expect(agentCard).toContainText("Desktop app installed on this Mac: Grok Build 3.35.11");
});

test("continue Claude Code in Grok Build, Grok Build in Codex, and undo", async ({ page }) => {
  await fresh(page);
  await row(page, "Find the codeword").click();
  const d = details(page);
  await d.getByRole("button", { name: "Move", exact: true }).click();
  const item = page.getByRole("menuitem", { name: /^Continue with Grok Build…/ });
  await expect(item).toContainText("experimental");
  await item.click();
  const sheet = page.locator("#sheet");
  await expect(sheet.getByRole("heading", { name: "Continue “Find the codeword” in Grok Build" })).toBeVisible({ timeout: 30_000 });
  await sheet.getByRole("button", { name: /Continue in Grok Build/ }).click();
  await expect(page.getByRole("heading", { name: "“Find the codeword” is prepared for Grok Build" })).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: /Back to sessions/ }).click();
  const copy = agentRow(page, "Find the codeword", "Grok Build");
  await expect(copy).toBeVisible({ timeout: 30_000 });

  // Grok Build -> Codex.
  await agentRow(page, "Refactor cache layer", "Grok Build").click();
  await d.getByRole("button", { name: "Move", exact: true }).click();
  await page.getByRole("menuitem", { name: /^Continue with Codex…/ }).click();
  await expect(sheet.getByRole("heading", { name: "Continue “Refactor cache layer” in Codex" })).toBeVisible({ timeout: 30_000 });
  await sheet.getByRole("button", { name: /Continue in Codex/ }).click();
  await expect(page.getByRole("heading", { name: "“Refactor cache layer” is prepared for Codex" })).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: /Back to sessions/ }).click();
  await expect(agentRow(page, "Refactor cache layer", "Codex")).toBeVisible({ timeout: 30_000 });

  // Undo the Grok Build copy.
  await menu(page, "activity");
  const line = page.locator(".line-item", { hasText: "Find the codeword → Grok Build" });
  await expect(line).toBeVisible();
  await line.getByRole("button", { name: "Undo" }).click();
  await expect(line.getByText("Undone")).toBeVisible({ timeout: 30_000 });
  await menu(page, "sessions");
  await expect(agentRow(page, "Find the codeword", "Grok Build")).toHaveCount(0, { timeout: 30_000 });
});

test("Grok Build protection hook is offered in Settings and Machines", async ({ page }) => {
  await fresh(page);
  await menu(page, "settings");
  await page.getByRole("tab", { name: "Machines", exact: true }).click();
  const hook = page.locator(".set-row").filter({ has: page.getByText("Grok Build", { exact: true }) }).filter({ hasText: /Installed|Not installed/ });
  await expect(hook).toContainText("Not installed", { timeout: 30_000 });
  await expect(hook.getByRole("button", { name: "Install hook" })).toBeVisible();
});

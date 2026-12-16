import { test, expect } from "@playwright/test";
import { fresh, row, agentRow, details, action, menu } from "./helpers";

test("sessions with subagents stay collapsed by default, expand inline, and load in inspector", async ({ page }) => {
  await fresh(page);

  // Child subagent titles never appear as top-level .row items by default.
  await expect(row(page, "Time the search handler.")).toHaveCount(0);

  // All 4 agents' demo parent sessions report their child count chip.
  for (const title of ["Speed up the search index", "Find the codeword", "subagent", "What is the codeword in notes.txt?"]) {
    await expect(row(page, title).locator(".tree-chip")).toContainText("1 sub-session");
  }

  // Expanding inline via the chip reveals a nested .tree-children list without adding a .row.
  const agyRow = agentRow(page, "Speed up the search index", "Antigravity");
  await agyRow.locator(".tree-chip").click();
  const childrenBox = page.locator(".tree-children").filter({ hasText: "Time the search handler." });
  await expect(childrenBox).toBeVisible({ timeout: 30_000 });
  await expect(childrenBox).toContainText("subagent");
  await expect(row(page, "Time the search handler.")).toHaveCount(0);

  // Collapsing again removes the nested container.
  await agyRow.locator(".tree-chip").click();
  await expect(childrenBox).toHaveCount(0);

  // Inspector Sub-sessions collapsible section loads the tree lazily.
  await agyRow.click();
  const d = details(page);
  await d.getByRole("button", { name: /Sub-sessions/ }).click();
  await expect(d.locator(".ins-subsessions")).toContainText("Time the search handler.", { timeout: 30_000 });
  await expect(d.locator(".ins-subsessions")).toContainText("subagent");
});

test("continue an Antigravity session tree in Codex, toggle root-only, apply, and undo", async ({ page }) => {
  test.setTimeout(120_000);
  await fresh(page);

  await agentRow(page, "Speed up the search index", "Antigravity").click();
  await action(page, "move", /^Continue with Codex…/);

  const sheet = page.locator("#sheet");
  await expect(sheet.getByRole("heading", { name: "Continue “Speed up the search index” in Codex" })).toBeVisible({ timeout: 30_000 });
  await expect(sheet.getByLabel("What changes")).toContainText("1 new Codex session");
  await expect(sheet.getByLabel("What changes")).toContainText("+ 1 sub-session");

  const treeSec = sheet.locator('section[aria-label="Session tree"]');
  await expect(treeSec).toContainText("Speed up the search index");
  await expect(treeSec).toContainText("Time the search handler.");

  // Toggle Include sub-sessions off (--root-only) -> plan updates to root only.
  const includeSubs = treeSec.getByRole("checkbox", { name: /Include sub-sessions/ });
  await includeSubs.uncheck();
  await expect(treeSec).toContainText("Only the root session will be transferred");
  await expect(sheet.getByLabel("What changes")).not.toContainText("sub-session");

  // Re-enable Include sub-sessions -> child node returns in plan.
  await includeSubs.check();
  await expect(treeSec).toContainText("Time the search handler.", { timeout: 30_000 });
  await expect(sheet.getByLabel("What changes")).toContainText("+ 1 sub-session");

  await sheet.getByRole("button", { name: /Continue in Codex/ }).click();
  await expect(page.getByRole("heading", { name: "“Speed up the search index” is prepared for Codex" })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText("Session tree: 2 sessions written")).toBeVisible();

  await page.getByRole("button", { name: /Back to sessions/ }).click();
  const codexCopy = agentRow(page, "Speed up the search index", "Codex");
  await expect(codexCopy).toBeVisible({ timeout: 30_000 });
  await expect(codexCopy.locator(".tree-chip")).toContainText("1 sub-session");
  await codexCopy.locator(".tree-chip").click();
  await expect(page.locator(".tree-children").filter({ hasText: "subagent" })).toBeVisible({ timeout: 30_000 });

  await menu(page, "activity");
  const line = page.locator(".line-item", { hasText: "Speed up the search index → Codex" });
  await expect(line).toBeVisible();
  await line.getByRole("button", { name: "Undo" }).click();
  await expect(line.getByText("Undone")).toBeVisible({ timeout: 30_000 });
  await menu(page, "sessions");
  await expect(agentRow(page, "Speed up the search index", "Codex")).toHaveCount(0, { timeout: 30_000 });
});

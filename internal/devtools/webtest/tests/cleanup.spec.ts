import { test, expect, type Page } from "@playwright/test";
import { rm, stat } from "node:fs/promises";
import { row, agentRow, details, action } from "./helpers";

// moveToCodex continues "Find the codeword" (Claude Code) in Codex through the window and
// returns where the Claude Code original is.
async function moveToCodex(page: Page) {
  const reset = await page.request.post("/reset?movement=1"); expect(reset.ok()).toBeTruthy();
  await page.goto("/");
  await expect(page.locator("#fresh")).toContainText("updated", { timeout: 30000 });
  await row(page, "Find the codeword").click();
  const source = await page.evaluate(async () => {
    const { entries } = await import("/core.js"); const e = entries().find((e: any) => e.title === "Find the codeword"); return { machine: e.machine, key: e.key };
  });
  await action(page, "move", /^Continue with Codex/);
  await page.locator("#sheet").getByRole("button", { name: /Continue in Codex/ }).click();
  await expect(page.getByRole("heading", { name: /is prepared for Codex/ })).toBeVisible({ timeout: 30000 });
  await page.getByRole("button", { name: "Back to sessions", exact: true }).click();
  const original = (await (await page.request.post("/call", { data: { m: "ResolveEntry", args: [source.machine, source.key] } })).json()).result;
  return { source, original };
}

const exists = (p: string) => stat(p).then(() => true, () => false);

test("Clean up old copies archives the original a move left behind", async ({ page }) => {
  test.setTimeout(120000);
  const { original } = await moveToCodex(page);
  await agentRow(page, "Find the codeword", "Codex").click();
  await action(page, "more", "Clean up old copies…");
  const dlg = page.getByRole("dialog");
  await expect(dlg.getByRole("heading", { name: "Clean up old copies?" })).toBeVisible({ timeout: 60000 });
  await expect(dlg).toContainText("Find the codeword");
  await expect(dlg).toContainText("Claude Code");
  // The original has no work the Codex copy lacks; if hopsesh can't prove that here, the
  // box takes it.
  const box = dlg.getByRole("checkbox");
  if (await box.count()) await box.check();
  await dlg.getByRole("button", { name: /^Archive/ }).click();
  await expect(page.getByText(/Archived \d+ · Undo in Activity/)).toBeVisible({ timeout: 60000 });
  await expect.poll(() => exists(original.path)).toBe(false);
});

test("Clean up old copies offers the lineage files left of a deleted copy", async ({ page }) => {
  test.setTimeout(120000);
  const { original } = await moveToCodex(page);
  // Delete the Claude Code transcript the way Claude Desktop does: hopsesh's files stay.
  await rm(original.path);
  const side = original.path + ".hopsesh.json";
  expect(await exists(side)).toBe(true);
  await page.locator("#btn-refresh").click();
  await agentRow(page, "Find the codeword", "Codex").click();
  await action(page, "more", "Clean up old copies…");
  const dlg = page.getByRole("dialog");
  await expect(dlg.getByRole("heading", { name: "Clean up old copies?" })).toBeVisible({ timeout: 60000 });
  await expect(dlg).toContainText("Lineage files left of a deleted Claude Code copy");
  await dlg.getByRole("button", { name: "Archive", exact: true }).click();
  await expect(page.getByText(/Archived \d+ · Undo in Activity/)).toBeVisible({ timeout: 60000 });
  await expect.poll(() => exists(side)).toBe(false);
});

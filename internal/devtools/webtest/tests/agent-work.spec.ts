import { test, expect, type Page } from "@playwright/test";
import { fresh } from "./helpers";

// Work the window did not start (a tool call of hopsesh mcp) shows in it by itself: the
// running state first, then how it ended, with an address an agent can show and mark.
// And the person chooses how much is shown.
async function intent(page: Page, body: Record<string, unknown>) {
  const r = await page.request.post("/intent", { data: { client: "Test Agent", ...body } });
  expect(r.ok(), await r.text()).toBeTruthy();
  return r.json();
}
const start = async (page: Page, what: string) => (await page.request.get("/job?start=" + encodeURIComponent(what))).text();
const end = (page: Page, id: string, extra = "") => page.request.get(`/job?end=${id}${extra}`);

test.beforeEach(async ({ page }) => { await fresh(page); });

test("running work appears in Activity by itself, then its result", async ({ page }) => {
  await page.getByRole("button", { name: /^Activity/ }).click();
  await expect(page.getByRole("heading", { name: "Activity", exact: true })).toBeVisible();
  await expect(page.locator("#agent-jobs")).toHaveCount(0);

  const id = await start(page, "hopsesh pull mini claude/abc");
  const row = page.locator(`#job-${id}`);
  await expect(row).toBeVisible({ timeout: 5000 });
  await expect(row).toContainText("hopsesh pull mini claude/abc");
  await expect(row).toContainText("started by Test Agent");
  await expect(row).toHaveAttribute("data-state", "running");
  await expect(row.getByRole("progressbar")).toBeVisible();

  await end(page, id, "&result=" + encodeURIComponent("settings?tab=updates"));
  await expect(row).toHaveAttribute("data-state", "done", { timeout: 5000 });
  await expect(row.getByRole("progressbar")).toHaveCount(0);
  // The result has its own address.
  await row.getByRole("button", { name: "Show" }).click();
  await expect(page.getByRole("tab", { name: "Updates" })).toHaveAttribute("aria-selected", "true");
});

test("a job has an address an agent can show and point at; a failure says why", async ({ page }) => {
  const id = await start(page, "hopsesh handoff claude/abc --to claude-cloud");
  await expect.poll(async () => (await intent(page, { intent: "show", screen: "activity", params: { job: id } })).answer, { timeout: 8000, intervals: [1200] }).toBe("ok");
  await expect(page.locator(`#job-${id}`)).toBeVisible();
  const m = await intent(page, { intent: "mark", body: { marks: [{ id: "run", shape: "pointer", target: { id: "job-" + id }, text: "Handing off, about a minute" }] } });
  expect(m.answer, m.detail).toBe("ok");
  await expect(page.locator('.amark[data-mark="run"]')).toContainText("Handing off");

  await end(page, id, "&failed=" + encodeURIComponent("the cloud refused the branch"));
  const row = page.locator(`#job-${id}`);
  await expect(row).toHaveAttribute("data-state", "failed", { timeout: 5000 });
  await expect(row).toContainText("the cloud refused the branch");
  await expect(row).toContainText("Failed");
  // The mark is still on the row after it was drawn again.
  await expect(page.locator('.amark[data-mark="run"] .amark-note')).toBeVisible();
  // Work that is not there is not found, and nothing moves.
  await page.waitForTimeout(1100);
  const miss = await intent(page, { intent: "show", screen: "activity", params: { job: "0000000000000000" } });
  expect(miss.answer).toBe("not_found");
});

test("the person chooses how much is shown, in Settings and in the bar", async ({ page }) => {
  expect((await intent(page, { intent: "look" })).state.showing).toBe("checkpoints");
  await page.locator("#btn-settings").click();
  const group = page.getByRole("radiogroup", { name: "An agent shows its work here" });
  await expect(group.getByRole("radio", { name: "Checkpoints" })).toHaveAttribute("aria-checked", "true");
  await group.getByRole("radio", { name: "Results" }).click();
  await expect(group.getByRole("radio", { name: "Results" })).toHaveAttribute("aria-checked", "true");
  await expect.poll(async () => (await intent(page, { intent: "look" })).state.showing).toBe("result");
  // The bar (shown once an agent is connected) has the same choice.
  const level = page.locator("#agent-level");
  await expect(level).toHaveValue("result");
  await level.selectOption("off");
  await expect.poll(async () => (await intent(page, { intent: "look" })).state.showing).toBe("off");
  await page.reload();
  await expect(page.getByRole("heading", { name: "All sessions" })).toBeVisible({ timeout: 30_000 });
  expect((await intent(page, { intent: "look" })).state.showing).toBe("off");
});

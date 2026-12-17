import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { test, expect, type Page } from "@playwright/test";

// Release checklist step: create finite and permanent servers through the
// dashboard and save their profiles for external client checks. Billable.
// Requires LIVE_RELEASE=create, LIVE_UI_ORIGIN and LIVE_RELEASE_OUT.
// Servers are left running for later steps. Destroy them when done.
test.skip(process.env.LIVE_RELEASE !== "create", "billable release step");
const out = process.env.LIVE_RELEASE_OUT ?? "";
const wanted = [
  { name: "finite-a", region: "nrt", expiry: "1h" },
  { name: "permanent", region: process.env.LIVE_RELEASE_REGION2 ?? "sgp", expiry: "Permanent" },
  { name: "finite-b", region: "nrt", expiry: "1h" },
];

async function create(page: Page, region: string, expiry: string) {
  await page.getByRole("button", { name: "Create server", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("Region")).toBeEnabled({ timeout: 30000 });
  await dialog.getByLabel("Region").selectOption(region);
  await expect(dialog.getByLabel("Plan")).toBeEnabled({ timeout: 30000 });
  await dialog.getByLabel("Plan").selectOption("vc2-1c-1gb");
  await dialog.getByRole("button", { name: expiry, exact: true }).click();
  const submit = dialog.getByRole("button", { name: "Create server" });
  if (expiry === "Permanent") {
    await expect(submit).toBeDisabled();
    await dialog.getByRole("checkbox").click();
  }
  await submit.click();
  const queued = page.getByText(/Deployment queued · /);
  await expect(queued).toBeVisible({ timeout: 45000 });
  const id = (await queued.textContent())!.split("· ")[1]!.trim();
  await page.getByRole("button", { name: "Dismiss" }).click();
  return id;
}

test("create release servers through the UI", async ({ page }) => {
  await mkdir(out, { recursive: true, mode: 0o700 });
  await page.goto("/");
  await expect(page.getByText("Live updates")).toBeVisible();
  const servers: Record<string, unknown>[] = [];
  for (const w of wanted) {
    const id = await create(page, w.region, w.expiry);
    console.log("queued", w.name, id);
    servers.push({ ...w, id });
  }
  for (const s of servers) {
    const card = page.locator("article", { hasText: s.id as string });
    await expect(card.locator(".badge")).toHaveText("Ready", {
      timeout: 20 * 60 * 1000,
    });
    s.ip = (await card.locator(".ip strong").textContent())!.trim();
    const download = page.waitForEvent("download");
    await card.getByRole("button", { name: "Profile" }).click();
    const file = path.join(out, s.id + ".conf");
    await (await download).saveAs(file);
    console.log("ready", s.name, s.id, s.ip);
  }
  await page.screenshot({ path: path.join(out, "dashboard-ready.png") });
  await writeFile(path.join(out, "servers.json"), JSON.stringify(servers, null, 2));
});

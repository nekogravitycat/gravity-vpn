import { execFileSync } from "node:child_process";
import { readFile } from "node:fs/promises";
import { test, expect, type Page } from "@playwright/test";

// Creates one billable Vultr server through the UI, recreates the manager
// container, edits the expiry and destroys the server. Requires
// LIVE_UI=one-tokyo-instance, LIVE_UI_ORIGIN and, for the recreation step,
// the Compose environment of the running stack.
const origin = process.env.LIVE_UI_ORIGIN ?? "";
const region = process.env.LIVE_UI_REGION ?? "nrt";
const plan = process.env.LIVE_UI_PLAN ?? "vc2-1c-1gb";
test.skip(process.env.LIVE_UI !== "one-tokyo-instance", "billable test");

let id = "";

async function card(page: Page) {
  return page.locator("article", { hasText: id });
}

async function waitStatus(page: Page, label: string, minutes: number) {
  await expect(async () => {
    await page.getByRole("button", { name: "Refresh servers" }).click();
    await expect((await card(page)).locator(".badge")).toHaveText(label, {
      timeout: 5000,
    });
  }).toPass({ timeout: minutes * 60 * 1000, intervals: [10000] });
}

async function profile(page: Page) {
  const download = page.waitForEvent("download");
  await (await card(page)).getByRole("button", { name: "Profile" }).click();
  const file = await (await download).path();
  const text = await readFile(file, "utf8");
  expect(text).toContain("[Interface]");
  expect(text).toContain("[Peer]");
  expect(text).toContain("PrivateKey");
}

test.afterAll(async ({ request }) => {
  // Never leave a billable server behind when an assertion fails.
  if (!id) return;
  const res = await request.get(origin + "/api/servers/" + id);
  const { server } = await res.json();
  if (server.status !== "destroyed")
    await request.delete(origin + "/api/servers/" + id, {
      headers: { Origin: origin },
    });
});

test("create, recreate container, edit expiry and destroy through the UI", async ({
  page,
}) => {
  await page.goto("/");
  await expect(page.getByText("Live updates")).toBeVisible();

  await page.getByRole("button", { name: "Create server", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("Region")).toBeEnabled({ timeout: 30000 });
  await dialog.getByLabel("Region").selectOption(region);
  await expect(dialog.getByLabel("Plan")).toBeEnabled({ timeout: 30000 });
  await dialog.getByLabel("Plan").selectOption(plan);
  await dialog.getByRole("button", { name: "1h", exact: true }).click();
  await dialog.getByRole("button", { name: "Create server" }).click();
  const queued = page.getByText(/Deployment queued · /);
  await expect(queued).toBeVisible({ timeout: 45000 });
  id = (await queued.textContent())!.split("· ")[1]!.trim();
  console.log("queued", id);

  await waitStatus(page, "Ready", 15);
  await expect((await card(page)).getByText(/^\d+\.\d+\.\d+\.\d+$/)).toBeVisible();
  await profile(page);
  console.log("ready and profile downloaded");

  execFileSync(
    "docker",
    ["compose", "up", "-d", "--force-recreate", "--wait", "manager"],
    { cwd: "..", stdio: "inherit" },
  );
  await page.reload();
  await expect(page.getByText("Live updates")).toBeVisible({ timeout: 30000 });
  await waitStatus(page, "Ready", 1);
  await profile(page);
  console.log("record and profile survived container recreation");

  await (await card(page)).getByRole("button", { name: "Edit expiry" }).click();
  await dialog.getByRole("button", { name: "3h", exact: true }).click();
  await dialog.getByRole("button", { name: "Save expiry" }).click();
  await expect(page.getByText("Expiry updated · " + id)).toBeVisible();
  await expect((await card(page)).locator(".time")).toHaveText(/^0?2:5\d:\d\d$/);

  await (await card(page)).getByRole("button", { name: "Destroy server" }).click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Destroy server" })
    .click();
  await expect(page.getByText("Cleanup requested · " + id)).toBeVisible();
  await page.getByRole("button", { name: /History/ }).click();
  await waitStatus(page, "Destroyed", 15);
  console.log("destroyed", id);
});

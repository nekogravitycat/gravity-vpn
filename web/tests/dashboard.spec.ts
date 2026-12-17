import { test, expect, type Page } from "@playwright/test";
const base = {
  id: "MPTPUMXIE37U6JJHOTHAOQZM6I",
  region: "nrt",
  plan: "vc2-1c-1gb",
  status: "ready",
  public_ip: "192.0.2.4",
  progress: "Ready",
  created_at: 1800000000,
  expires_at: 1800006000,
};
const sample = [
  base,
  {
    ...base,
    region: "lax",
    id: "EWSXMNQPONPDC7NEMPELZOTDSI",
    status: "provisioning",
    progress: "Verifying SSH and cloud-init",
    public_ip: "",
    expires_at: null,
  },
  {
    ...base,
    id: "XE4TRG7TV35POK6B2JJKZ6KEME",
    region: "fra",
    status: "error",
    progress: "Cleanup failed. Retry scheduled",
    overdue: true,
    cleanup_failed: true,
    cleanup_risk: true,
    expires_at: 1800000020,
    retry_at: 1800000200,
  },
];
async function dashboard(page: Page, rows: unknown[]) {
  await page.route("**/api/servers", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: { servers: rows, server_time: 1800000100 } })
      : route.fallback(),
  );
  await page.goto("/");
  await expect(page.getByText("Live updates")).toBeVisible();
}
test("mobile and desktop cards, failed downloads, cleanup and confirmation", async ({
  page,
}, info) => {
  let deletes = 0;
  await page.route("**/api/servers/*/profile", (r) =>
    r.fulfill({ status: 409 }),
  );
  await page.route("**/api/servers/*", (r) => {
    deletes++;
    return r.fulfill({ status: 202, json: { id: "test" } });
  });
  await dashboard(page, sample);
  await expect(page.getByText(/Overdue. Charges/)).toBeVisible();
  await page.screenshot({ path: info.outputPath("desktop.png") });
  await page.setViewportSize({ width: 375, height: 812 });
  await page.screenshot({
    path: info.outputPath("mobile.png"),
    fullPage: true,
  });
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(375);
  await page.getByRole("button", { name: "Profile" }).click();
  await expect(page.getByText(/Profile unavailable/)).toBeVisible();
  await page.getByRole("button", { name: "Destroy server" }).click();
  await page.getByText("Keep server").click();
  expect(deletes).toBe(0);
  await page.getByRole("button", { name: "Cancel deployment" }).click();
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Cancel deployment" })
    .click();
  await expect.poll(() => deletes).toBe(1);
  await page.getByText("Retry cleanup").click();
  await expect.poll(() => deletes).toBe(2);
});
test("changing region clears plan and retries preserve the original deadline and key", async ({
  page,
}, info) => {
  const attempts: { key: string; body: any }[] = [];
  await page.route("**/api/regions", (r) =>
    r.fulfill({
      json: {
        regions: [
          { city: "Tokyo", country: "JP", id: "nrt" },
          { city: "Frankfurt", country: "DE", id: "fra" },
        ],
      },
    }),
  );
  await page.route("**/api/plans?*", (r) =>
    r.fulfill({
      json: {
        plans: r.request().url().includes("fra")
          ? []
          : [{ id: "small", vcpu_count: 1, disk: 25, ram: 1024 }],
      },
    }),
  );
  await page.route("**/api/servers", (r) => {
    const req = r.request();
    attempts.push({
      key: req.headers()["idempotency-key"]!,
      body: req.postDataJSON(),
    });
    return attempts.length === 1
      ? r.abort()
      : r.fulfill({ status: 202, json: { id: "new-server" } });
  });
  await dashboard(page, []);
  await page.screenshot({ path: info.outputPath("empty.png") });
  await page
    .getByRole("button", { name: "Create server", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Region").selectOption("nrt");
  await dialog.getByLabel("Plan").selectOption("small");
  await dialog.getByLabel("Region").selectOption("fra");
  await expect(dialog.getByText(/No plans available/)).toBeVisible();
  await expect(dialog.getByLabel("Plan")).toHaveValue("");
  await dialog.getByLabel("Region").selectOption("nrt");
  await dialog.getByLabel("Plan").selectOption("small");
  await dialog.getByText("3h", { exact: true }).click();
  await page.screenshot({ path: info.outputPath("dialog.png") });
  await dialog.getByRole("button", { name: "Create server" }).click();
  await dialog.getByText("Retry request").click();
  await expect(page.getByText(/queued · new-server/)).toBeVisible();
  expect(attempts[0].key).toBeTruthy();
  expect(attempts[0].body.expires_at).toBeGreaterThanOrEqual(1800010900);
  expect(attempts[0]).toEqual(attempts[1]);
});
test("permanent requires confirmation and an edit conflict refreshes immediately", async ({
  page,
}) => {
  let patched = false;
  await page.route("**/api/servers/*/ttl", (r) => {
    expect(r.request().postDataJSON()).toEqual({ expires_at: null });
    expect(r.request().headers()["idempotency-key"]).toBeTruthy();
    patched = true;
    return r.fulfill({ status: 409 });
  });
  await dashboard(page, [base]);
  await page.getByText("Edit expiry").click();
  const dialog = page.getByRole("dialog");
  await dialog.getByText("Permanent", { exact: true }).click();
  const save = dialog.getByText("Save expiry");
  await expect(save).toBeDisabled();
  await dialog.getByRole("checkbox").click();
  const response = page.waitForRequest(
    (req) => patched && req.url().endsWith("/api/servers"),
  );
  await save.click();
  await response;
  await expect(dialog.getByText(/request changed/)).toBeVisible();
});
test("expiry between polls disables download", async ({ page }) => {
  await page.clock.install();
  await dashboard(page, [{ ...base, expires_at: 1800000102 }]);
  const button = page.getByRole("button", { name: "Profile" });
  await expect(button).toBeEnabled();
  await page.clock.fastForward(2500);
  await expect(button).toBeDisabled();
});

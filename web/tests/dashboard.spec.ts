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
  await expect(page.locator('meta[name="darkreader-lock"]')).toHaveCount(1);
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
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Close" })
    .first()
    .click();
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
  let catalogs = 0;
  await page.route("**/api/regions", (r) => {
    catalogs++;
    return r.fulfill({
      json: {
        regions: [
          { city: "Tokyo", country: "JP", id: "nrt" },
          { city: "Frankfurt", country: "DE", id: "fra" },
        ],
      },
    });
  });
  await page.route("**/api/plans?*", (r) =>
    r.fulfill({
      json: {
        plans: r.request().url().includes("fra")
          ? []
          : [
              {
                id: "big",
                vcpu_count: 2,
                disk: 55,
                ram: 2048,
                monthly_cost: 12,
              },
              {
                id: "small",
                vcpu_count: 1,
                disk: 25,
                ram: 1024,
                monthly_cost: 5,
              },
            ],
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
  const pick = async (label: string, search: string, option: RegExp) => {
    await dialog.getByLabel(label).fill(search);
    await page.getByRole("option", { name: option }).click();
  };
  await pick("Region", "tok", /Tokyo/);
  // The cheapest plan is preselected.
  await expect(dialog.getByLabel("Plan")).toHaveValue(/^1 vCPU/);
  await pick("Plan", "12", /2 vCPU/);
  await expect(dialog.getByLabel("Plan")).toHaveValue(/^2 vCPU/);
  await pick("Region", "DE", /Frankfurt/);
  await expect(dialog.getByText(/No plans available/)).toBeVisible();
  await expect(dialog.getByLabel("Plan")).toHaveValue("");
  await pick("Region", "nrt", /Tokyo/);
  await expect(dialog.getByLabel("Plan")).toHaveValue(/^1 vCPU/);
  await dialog.getByText("3h", { exact: true }).click();
  await page.screenshot({ path: info.outputPath("dialog.png") });
  await dialog.getByRole("button", { name: "Create server" }).click();
  await dialog.getByText("Retry request").click();
  await expect(page.getByText(/queued · new-server/)).toBeVisible();
  expect(attempts[0].key).toBeTruthy();
  expect(attempts[0].body.expires_at).toBeGreaterThanOrEqual(1800010900);
  expect(attempts[0]).toEqual(attempts[1]);
  expect(attempts[0].body.plan).toBe("small");
  await page
    .getByRole("button", { name: "Create server", exact: true })
    .click();
  await expect(page.getByRole("dialog").getByLabel("Region")).toBeEnabled();
  expect(catalogs).toBe(1);
});
test("profile dialog shows a QR code and downloads the file", async ({
  page,
}) => {
  await page.route("**/api/servers/*/profile", (r) =>
    r.fulfill({
      headers: { "content-disposition": 'attachment; filename="x.conf"' },
      body: "[Interface]\nPrivateKey = test\n",
    }),
  );
  await dashboard(page, [base]);
  await page.getByRole("button", { name: "Profile" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByAltText(/QR code/)).toBeVisible();
  const file = page.waitForEvent("download");
  await dialog.getByRole("button", { name: /Download/ }).click();
  expect((await file).suggestedFilename()).toBe("gravity-" + base.id + ".conf");
});
test("list view is remembered and compact on mobile", async ({
  page,
}, info) => {
  await dashboard(page, sample);
  await page.getByRole("button", { name: "List view" }).click();
  await expect(page.getByRole("table")).toBeVisible();
  await expect(page.getByRole("row")).toHaveCount(1 + 3 + 2);
  await page.screenshot({ path: info.outputPath("list.png") });
  await page.reload();
  await expect(page.getByRole("table")).toBeVisible();
  await page.setViewportSize({ width: 375, height: 812 });
  await expect(page.getByRole("table")).toBeHidden();
  await expect(page.locator(".compact li")).toHaveCount(3);
  await expect(
    page.locator(".compact-top").getByRole("button", { name: "Details" }),
  ).toHaveCount(3);
  await expect(
    page.locator(".compact .actions").getByRole("button", { name: "Details" }),
  ).toHaveCount(0);
  await page.screenshot({ path: info.outputPath("mobile-list.png") });
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(375);
  await page.getByRole("button", { name: "Card view" }).click();
  await expect(page.locator(".cards article")).toHaveCount(3);
  await expect(
    page.locator(".cardtop").getByRole("button", { name: "Details" }),
  ).toHaveCount(3);
  await expect(
    page.locator(".cards .actions").getByRole("button", { name: "Details" }),
  ).toHaveCount(0);
});
test("failed history merges the error into status and details hold the rest", async ({
  page,
}, info) => {
  await dashboard(page, [
    {
      ...base,
      status: "destroyed",
      error: "Deployment failed",
      progress: "Cleanup confirmed",
    },
  ]);
  await page.getByRole("button", { name: /History/ }).click();
  const card = page.locator("article");
  await expect(card.getByText("Failed", { exact: true })).toBeVisible();
  await expect(card.getByText("Deployment failed")).toHaveCount(0);
  await expect(card.getByText(base.id)).toHaveCount(0);
  await expect(card.locator(".actions")).toHaveCount(0);
  await card.getByRole("button", { name: "Details" }).click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByText("Deployment failed · Cleanup confirmed"),
  ).toBeVisible();
  await expect(dialog.getByText(base.id)).toBeVisible();
  await page.waitForTimeout(300);
  await page.screenshot({ path: info.outputPath("details.png") });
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

import { defineConfig } from "@playwright/test";

// Billable end-to-end run against a running manager, for example the
// Compose stack. See docs/development.md "Billable tests".
export default defineConfig({
  testDir: "./tests",
  testMatch: "**/*.live.ts",
  timeout: 40 * 60 * 1000,
  retries: 0,
  workers: 1,
  use: {
    baseURL: process.env.LIVE_UI_ORIGIN,
    viewport: { width: 1280, height: 820 },
    acceptDownloads: true,
  },
});

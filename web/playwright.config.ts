import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "./tests",
  testMatch: "**/*.spec.ts",
  use: {
    baseURL: "http://127.0.0.1:15174",
    viewport: { width: 1280, height: 820 },
    timezoneId: "Asia/Taipei",
  },
  webServer: {
    command:
      "pnpm exec vite preview --host 127.0.0.1 --port 15174 --strictPort",
    url: "http://127.0.0.1:15174",
  },
});

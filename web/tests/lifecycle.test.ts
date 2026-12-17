import assert from "node:assert/strict";
import test from "node:test";
import {
  deadline,
  serverClock,
  remaining,
  downloadable,
  localTime,
  type Server,
} from "../src/lib/lifecycle.ts";

test("server time ignores client clock skew and advances monotonically", () => {
  const clock = serverClock(1000, 300);
  assert.equal(clock(3350), 1003);
  for (const duration of [1, 3, 6, 24] as const)
    assert.equal(deadline(duration, "", clock(3350)), 1003 + duration * 3600);
  assert.equal(deadline("Permanent", "", 1000), null);
});
test("custom deadlines are local future times", () => {
  const date = new Date(2035, 1, 2, 15, 30).getTime() / 1000;
  assert.equal(deadline("Custom", "2035-02-02T15:30", 1000), date);
  assert.equal(localTime(date), "2035-02-02T15:30");
  for (const invalid of ["", "bad", "2035-02-30T15:30", "2035-02-02T15:30"])
    assert.throws(() => deadline("Custom", invalid, date));
});
test("download is blocked exactly at expiry and while cleanup is pending", () => {
  const server = { status: "ready", expires_at: 30 } as Server;
  assert.equal(downloadable(server, 29), true);
  assert.equal(downloadable(server, 30), false);
  assert.equal(downloadable({ ...server, cleanup_risk: true }, 29), false);
  assert.equal(remaining(30, 30), "Expired");
  assert.equal(remaining(null, 30), "Permanent");
});

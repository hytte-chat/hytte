import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const S = require("../static/js/scheduled.js");

const local = (y, mo, d, h = 0, mi = 0) => new Date(y, mo - 1, d, h, mi).getTime();

test("presets: in an hour, tomorrow 9:00, next Monday 9:00", () => {
  // Wednesday 2026-12-23 14:30
  const now = local(2026, 12, 23, 14, 30);
  const p = Object.fromEntries(S.presets(now).map((x) => [x.id, x.at]));
  assert.equal(p["1h"], now + 3600e3);
  assert.equal(p.tomorrow, local(2026, 12, 24, 9));
  assert.equal(p.monday, local(2026, 12, 28, 9));
  // On a Monday, "Monday" is next week's.
  const mon = local(2026, 12, 28, 8);
  assert.equal(S.presets(mon).find((x) => x.id === "monday").at, local(2027, 1, 4, 9));
  // On a Sunday, it is tomorrow.
  const sun = local(2026, 12, 27, 20);
  assert.equal(S.presets(sun).find((x) => x.id === "monday").at, local(2026, 12, 28, 9));
});

test("check: future, at most a year ahead", () => {
  const now = local(2026, 12, 23, 12);
  assert.equal(S.check(now + 3600e3, now), "");
  assert.match(S.check(now - 1000, now), /future/);
  assert.match(S.check(now + 10e3, now), /future/);
  assert.match(S.check(now + 400 * 86400e3, now), /year/);
  assert.match(S.check(NaN, now), /Pick/);
  assert.match(S.check("tomorrow", now), /Pick/);
});

test("datetime-local round trip and invalid dates", () => {
  const t = local(2027, 2, 3, 7, 5);
  assert.equal(S.toLocalInput(t), "2027-02-03T07:05");
  assert.equal(S.fromLocalInput("2027-02-03T07:05"), t);
  assert.ok(Number.isNaN(S.fromLocalInput("2027-02-31T07:05")));
  assert.ok(Number.isNaN(S.fromLocalInput("")));
  assert.ok(Number.isNaN(S.fromLocalInput("2027-02-03 07:05<script>")));
});

test("dayWord", () => {
  const now = local(2026, 12, 31, 23, 50);
  assert.equal(S.dayWord(local(2026, 12, 31, 23, 59), now), "Today");
  assert.equal(S.dayWord(local(2027, 1, 1, 9), now), "Tomorrow");
  assert.equal(S.dayWord(local(2027, 1, 2, 9), now), "");
});

test("normalize rejects what isn't a scheduled message", () => {
  const ok = { id: 3, channel: 1, content: "E2:x", sendAt: 5, status: "reencrypt", error: "" };
  assert.deepEqual(S.normalize(ok), { id: 3, channel: 1, parent: 0, content: "E2:x", sendAt: 5, status: "reencrypt", error: "" });
  for (const bad of [null, "x", { ...ok, id: "3" }, { ...ok, id: 0 }, { ...ok, channel: -1 }, { ...ok, content: "" }, { ...ok, sendAt: "soon" }]) {
    assert.equal(S.normalize(bad), null, JSON.stringify(bad));
  }
  assert.equal(S.normalize({ ...ok, status: "<b>" }).status, "pending");
  assert.equal(S.normalize({ ...ok, parent: -4 }).parent, 0);
  assert.equal(S.normalize({ ...ok, error: "x".repeat(500) }).error.length, 200);
});

test("sorted and countFor", () => {
  const items = [
    { id: 1, channel: 1, parent: 0, sendAt: 30, status: "pending" },
    { id: 2, channel: 1, parent: 0, sendAt: 10, status: "failed" },
    { id: 3, channel: 1, parent: 7, sendAt: 20, status: "pending" },
    { id: 4, channel: 2, parent: 0, sendAt: 5, status: "reencrypt" },
  ];
  assert.deepEqual(S.sorted(items).map((x) => x.id), [4, 3, 1, 2]);
  assert.equal(S.countFor(items, 1, 0), 1);
  assert.equal(S.countFor(items, 1, 7), 1);
  assert.equal(S.countFor(items, 2, 0), 1);
});

test("needsReencrypt", () => {
  const ch = { epoch: 3, rotate: false };
  assert.equal(S.needsReencrypt({ status: "reencrypt" }, 3, ch), true);
  assert.equal(S.needsReencrypt({ status: "pending" }, 2, ch), true);
  assert.equal(S.needsReencrypt({ status: "pending" }, 3, ch), false);
  assert.equal(S.needsReencrypt({ status: "failed" }, 2, ch), false);
  // A rotation is pending: wait for the new key instead of re-encrypting twice.
  assert.equal(S.needsReencrypt({ status: "pending" }, 2, { epoch: 3, rotate: true }), false);
});

test("attachmentRisk with disappearing messages", () => {
  const now = 0;
  assert.equal(S.attachmentRisk(0, 400 * 86400e3, now), false);
  assert.equal(S.attachmentRisk(86400, 2 * 3600e3, now), false);
  assert.equal(S.attachmentRisk(86400, 2 * 86400e3, now), true);
});

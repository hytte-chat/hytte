import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const E2E = require("../static/js/e2e.js");
const Polls = require("../static/js/polls.js");
const NotifyRules = require("../static/js/notify-rules.js");

test("pollTag is deterministic, 16-byte base64, and domain-separated from reactionTag", async () => {
  const raw = await E2E.newChannelKey();
  const key = await E2E.channelKey(raw);
  const t1 = await E2E.pollTag(key, 42, "o1");
  const t2 = await E2E.pollTag(key, 42, "o1");
  const tOther = await E2E.pollTag(key, 42, "o2");
  const react = await E2E.reactionTag(key, 42, "o1");
  assert.equal(t1, t2);
  assert.equal(E2E.unb64(t1).length, 16);
  assert.notEqual(t1, tOther);
  assert.notEqual(t1, react);
});

test("parsePollCommand handles bare, question-only, and quoted-options forms", () => {
  assert.equal(Polls.parsePollCommand("hello world"), null);
  assert.deepEqual(Polls.parsePollCommand("/poll"), { question: "", options: [] });
  assert.deepEqual(Polls.parsePollCommand("/poll Lunch spot?"), { question: "Lunch spot?", options: [] });
  assert.deepEqual(Polls.parsePollCommand('/poll "Lunch spot?" "Ramen" "Tacos"'), {
    question: "Lunch spot?",
    options: ["Ramen", "Tacos"],
  });
});

test("validatePoll and computeTallies compute counts, percentages, and viewer votes", () => {
  assert.equal(Polls.validatePoll({ question: "", options: ["A", "B"] }).ok, false);
  assert.equal(Polls.validatePoll({ question: "Q?", options: ["Only one"] }).ok, false);

  const v = Polls.validatePoll({ question: "Lunch?", options: ["Ramen", "Tacos", "ramen"], multi: false, anonymous: true });
  assert.equal(v.ok, true);
  assert.equal(v.poll.options.length, 2);
  assert.equal(Polls.summarizePoll(v.poll), "📊 Poll: Lunch?");

  const res = Polls.computeTallies(
    v.poll,
    { totalVoters: 4, votes: { tagA: { count: 3 }, tagB: { count: 1 } }, myTags: ["tagA"] },
    ["tagA", "tagB"],
    "alice",
  );
  assert.equal(res.totalVoters, 4);
  assert.equal(res.rows[0].pct, 75);
  assert.equal(res.rows[0].voted, true);
  assert.equal(res.rows[1].pct, 25);
  assert.equal(res.rows[1].voted, false);
});

test("NotifyRules.isMutedNow respects DND snooze and overnight quiet hours", () => {
  const now = Date.UTC(2026, 11, 16, 21, 30, 0); // 22:30 Europe/Berlin
  assert.equal(NotifyRules.isMutedNow({ dndUntil: now + 60000 }, now), true);
  assert.equal(NotifyRules.isMutedNow({ dndUntil: now - 1000 }, now), false);

  const qh = { quietHours: { enabled: true, start: "22:00", end: "08:00", tz: "Europe/Berlin" } };
  assert.equal(NotifyRules.isMutedNow(qh, now), true);
  assert.equal(NotifyRules.isMutedNow(qh, Date.UTC(2026, 11, 16, 6, 30, 0)), true);  // 07:30 Berlin
  assert.equal(NotifyRules.isMutedNow(qh, Date.UTC(2026, 11, 16, 8, 30, 0)), false); // 09:30 Berlin
});

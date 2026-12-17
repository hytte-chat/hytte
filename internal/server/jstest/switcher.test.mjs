import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const Switcher = require("../static/js/switcher.js");

test("fuzzyScore ranks exact > prefix > word-boundary > substring > subsequence", () => {
  const exact = Switcher.fuzzyScore("general", "general");
  const prefix = Switcher.fuzzyScore("general-ops", "general");
  const boundary = Switcher.fuzzyScore("ops-general", "general");
  const sub = Switcher.fuzzyScore("xgeneralx", "general");
  const seq = Switcher.fuzzyScore("g_e_n_e_r_a_l", "general");
  const miss = Switcher.fuzzyScore("random", "general");
  assert.ok(exact > prefix && prefix > boundary && boundary > sub && sub > seq && seq > 0);
  assert.equal(miss, 0);
  assert.ok(Switcher.fuzzyScore("Café", "cafe") > 900);
});

test("rank prioritizes mentions and unreads on empty query and filters on typed query", () => {
  const items = [
    { id: "c1", kind: "channel", label: "#general", active: true, unread: 0, mentions: 0 },
    { id: "c2", kind: "channel", label: "#deploys", unread: 3, mentions: 0 },
    { id: "dm1", kind: "dm", label: "Ada Lovelace", sub: "@ada", unread: 1, mentions: 2 },
    { id: "v1", kind: "view", label: "Activity", sub: "Unreads" },
  ];

  const empty = Switcher.rank(items, "");
  assert.equal(empty[0].id, "dm1");
  assert.equal(empty[1].id, "c2");

  const typed = Switcher.rank(items, "#dep");
  assert.deepEqual(typed.map((x) => x.id), ["c2"]);

  const byHandle = Switcher.rank(items, "@ada");
  assert.deepEqual(byHandle.map((x) => x.id), ["dm1"]);
});

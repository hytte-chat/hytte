import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const G = require("../static/js/groups.js");
const R = require("../static/js/notify-rules.js");

const backend = G.normalize({ id: 1, handle: "backend", name: "Backend", members: ["alice", "bob", "carol"] });
const ops = G.normalize({ id: 2, handle: "Ops", name: "Operations", members: ["bob", "dave"] });
const groups = [backend, ops];

test("normalize drops what isn't a group", () => {
  assert.equal(G.normalize(null), null);
  assert.equal(G.normalize({ id: "1", handle: "x" }), null);
  assert.equal(G.normalize({ id: 1, handle: "bad handle" }), null);
  assert.deepEqual(G.normalize({ id: 3, handle: "qa", members: ["ok", "<b>", 7] }).members, ["ok"]);
  assert.equal(G.normalize({ id: 3, handle: "qa", name: 5 }).name, "qa");
});

test("checkHandle", () => {
  assert.equal(G.checkHandle("backend", () => false), "");
  assert.match(G.checkHandle("bad handle"), /1-32/);
  assert.match(G.checkHandle("Here"), /reserved/);
  assert.match(G.checkHandle("everyone"), /reserved/);
  assert.match(G.checkHandle("alice", (n) => n === "alice"), /taken/);
});

test("mentioned: case-insensitive, once each, not in emails", () => {
  const by = G.index(groups);
  assert.deepEqual(G.mentioned("@BACKEND and @ops, again @backend", by).map((g) => g.id), [1, 2]);
  assert.deepEqual(G.mentioned("mail me at x@backend.com", by), []);
  assert.deepEqual(G.mentioned("@nobody", by), []);
  // A handle that is an Object property name doesn't confuse the index.
  assert.deepEqual(G.mentioned("@constructor @__proto__", by), []);
});

test("mine and NotifyRules.mentions with groups", () => {
  const mineBob = G.mine(groups, "Bob");
  assert.deepEqual(mineBob, ["backend", "Ops"]);
  assert.ok(R.mentions("deploy please @ops", "bob", false, true, mineBob));
  // A group mention counts even when @channel would not (broadcast: admins).
  assert.ok(R.mentions("@Backend standup", "bob", false, false, mineBob));
  // Not a member: not mentioned.
  assert.ok(!R.mentions("@ops", "alice", false, true, G.mine(groups, "alice")));
  // Old callers without groups still work.
  assert.ok(!R.mentions("@ops", "bob", false, true));
  assert.ok(R.mentions("@bob", "bob", false, true, undefined));
  assert.ok(R.mentions("@__proto__ hi", "x", false, true, ["__proto__"]));
  assert.ok(!R.mentions("@constructor hi", "x", false, true, []));
});

test("reach counts members in the conversation once, not me", () => {
  const inConv = (n) => n !== "dave";
  assert.equal(G.reach([backend, ops], inConv, "alice"), 2); // bob, carol
  assert.equal(G.reach([backend, ops], () => true, "zed"), 4);
  assert.equal(G.reach([], () => true, "alice"), 0);
});

test("suggest and memberDiff", () => {
  assert.deepEqual(G.suggest(groups, "op").map((g) => g.handle), ["Ops"]);
  assert.deepEqual(G.suggest(groups, "e").map((g) => g.handle), ["backend", "Ops"]);
  assert.deepEqual(G.memberDiff(["a", "b"], ["b", "c"]), { add: ["c"], remove: ["a"] });
});

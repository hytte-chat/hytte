import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const B = require("../static/js/botcmd.js");

const byBot = {
  deploybot: [{ name: "deploy", description: "Ship   a build", usage: "<env>" }, { name: "poll", description: "Bot poll" }],
  dice: [{ name: "roll", usage: "[NdM]" }, { name: "deploy" }, { name: "Bad Name" }],
  away: [{ name: "zzz" }],
  __proto__: [{ name: "x" }],
};
const here = ["deploybot", "dice", "__proto__", "nobody"];
const cmds = B.index(byBot, here, ["poll", "giphy"]);

test("index: only bots here, clashes get @bot, built-ins win", () => {
  assert.deepEqual(cmds.map((c) => c.label), ["/deploy@deploybot", "/deploy@dice", "/poll@deploybot", "/roll"]);
  assert.equal(cmds[0].description, "Ship a build");
  assert.equal(B.index(byBot, ["dice"], []).find((c) => c.name === "deploy").label, "/deploy");
  assert.deepEqual(B.index(null, here, []), []);
});

test("parse resolves bot commands and leaves the rest alone", () => {
  assert.deepEqual(B.parse("/roll 2d6", cmds, ["poll"]), { command: cmds[3], args: "2d6" });
  assert.equal(B.parse("/ROLL", cmds, []).command.name, "roll");
  assert.deepEqual(B.parse("/deploy@DICE  prod  now", cmds, []), { command: cmds[1], args: "prod  now" });
  assert.match(B.parse("/deploy prod", cmds, []).error, /\/deploy@deploybot or \/deploy@dice/);
  assert.match(B.parse("/roll@deploybot", cmds, []).error, /has no \/roll/);
  assert.equal(B.parse("/poll Lunch?", cmds, ["poll"]), null); // built-in
  assert.equal(B.parse("/poll@deploybot", cmds, ["poll"]).command.bot, "deploybot");
  assert.equal(B.parse("/shrug", cmds, []), null); // plain text
  assert.equal(B.parse("hello /roll", cmds, []), null);
  assert.equal(B.parse("", cmds, []), null);
});

test("suggest prefers prefixes", () => {
  assert.deepEqual(B.suggest("", cmds).map((c) => c.label).length, 4);
  assert.deepEqual(B.suggest("ro", cmds).map((c) => c.label), ["/roll"]);
  assert.deepEqual(B.suggest("dice", cmds).map((c) => c.label), ["/deploy@dice"]);
  assert.deepEqual(B.suggest("zzz", cmds), []);
});

test("layout keeps buttons and selects within the limits", () => {
  const ui = B.layout({
    buttons: Array.from({ length: 7 }, (_, i) => ({ id: "b" + i, label: "B" + i, style: i ? "danger" : "evil" })),
    select: { id: "env", options: [{ value: "prod" }, { value: "dev", label: "Development" }] },
  });
  assert.deepEqual(ui.rows.map((r) => r.length), [5, 2]);
  assert.equal(ui.rows[0][0].style, "default");
  assert.equal(ui.select.options[0].label, "prod");
  assert.equal(ui.select.placeholder, "Choose…");
  for (const bad of [
    null, [], "x", {}, { buttons: [] },
    { buttons: [{ id: "", label: "x" }] },
    { buttons: [{ id: "x" }] },
    { buttons: Array.from({ length: 16 }, (_, i) => ({ id: "b" + i, label: "x" })) },
    { select: { id: "s", options: [] } },
    { select: { id: "s", options: Array.from({ length: 26 }, (_, i) => ({ value: "v" + i })) } },
    { select: { id: "", options: [{ value: "a" }] } },
    { select: { id: "s", options: [{ label: "no value" }] } },
  ]) {
    assert.equal(B.layout(bad), null, JSON.stringify(bad));
  }
});

test("bodies carry a fresh nonce; ephemeral replies are checked", () => {
  const a = JSON.parse(B.commandBody("deploy", "prod", 5, 0, 1000));
  const b = JSON.parse(B.commandBody("deploy", "prod", 5, 0, 1000));
  assert.equal(a.cmd, "deploy");
  assert.equal(a.channel, 5);
  assert.match(a.nonce, /^[0-9a-f]{32}$/);
  assert.notEqual(a.nonce, b.nonce);
  const i = JSON.parse(B.interactionBody(42, "approve", "", 5, 1000));
  assert.deepEqual([i.msg, i.action, i.value], [42, "approve", undefined]);

  const now = Date.now();
  const body = JSON.stringify({ t: "Deploying…", channel: 5, parent: 0, ts: now });
  assert.equal(B.ephemeral(body, { channel: 5, parent: 0 }, now), "Deploying…");
  assert.equal(B.ephemeral(body, { channel: 6, parent: 0 }, now), null);
  assert.equal(B.ephemeral(body, { channel: 5, parent: 9 }, now), null);
  assert.equal(B.ephemeral(body, { channel: 5 }, now + 3 * 60 * 1000), null);
  assert.equal(B.ephemeral("{", { channel: 5 }, now), null);
});

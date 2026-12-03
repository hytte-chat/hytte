// Unit tests for notify-rules.js (shared by app and service worker) and the
// self-sealed keywords in e2e.js. Run: node --test internal/server/jstest/*.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));
const R = require(path.join(js, "notify-rules.js"));

test("a channel override beats the account level", () => {
  assert.equal(R.effectiveLevel("mentions", undefined), "mentions");
  assert.equal(R.effectiveLevel("mentions", "nothing"), "nothing");
  assert.equal(R.effectiveLevel("nothing", "all"), "all");
  assert.equal(R.effectiveLevel("bogus", "default"), "mentions");
});

test("decide: loud, quiet summary, or nothing", () => {
  const base = { level: "mentions", direct: false, follows: false, mentioned: false, keyword: false };
  assert.equal(R.decide(base), "quiet");
  assert.equal(R.decide({ ...base, level: "all" }), "loud");
  assert.equal(R.decide({ ...base, level: "nothing", mentioned: true, direct: true }), "none");
  for (const k of ["direct", "follows", "mentioned", "keyword"]) assert.equal(R.decide({ ...base, [k]: true }), "loud", k);
});

test("mentions: me, @channel/@all, @here only when active", () => {
  assert.ok(R.mentions("hey @Bob look", "bob", false));
  assert.ok(R.mentions("@all standup", "bob", false));
  assert.ok(R.mentions("@channel", "bob", false));
  assert.ok(!R.mentions("@here anyone?", "bob", false));
  assert.ok(R.mentions("@here anyone?", "bob", true));
  assert.ok(!R.mentions("mail bob@example.com", "bob", false));
  assert.ok(!R.mentions("@bobby", "bob", false));
  assert.ok(!R.mentions("", "bob", false));
});

test("mentions: @channel/@all/@here don't count when the author may not broadcast", () => {
  assert.ok(!R.mentions("@channel", "bob", true, false));
  assert.ok(!R.mentions("@all hi", "bob", true, false));
  assert.ok(!R.mentions("@here", "bob", true, false));
  assert.ok(R.mentions("@here and @bob", "bob", false, false));
  assert.ok(R.mentions("@channel", "bob", false, true));
});

test("keywords: whole words, any case, unicode", () => {
  const kw = R.parseKeywords(" Deploy \n release notes, deploy,,\nÜberweisung\n" + "x".repeat(70));
  assert.deepEqual(kw, ["Deploy", "release notes", "Überweisung"]);
  assert.equal(R.keywordHit("we DEPLOY at 5", kw), "Deploy");
  assert.equal(R.keywordHit("redeployed it", kw), "");
  assert.equal(R.keywordHit("see the Release  Notes", kw), "");
  assert.equal(R.keywordHit("see the release notes.", kw), "release notes");
  assert.equal(R.keywordHit("die überweisung ist da", kw), "Überweisung");
  assert.equal(R.keywordHit("Überweisungen", kw), "");
  assert.equal(R.keywordHit("a (b+c) d", ["(b+c)"]), "(b+c)");
  assert.equal(R.keywordHit("anything", []), "");
  assert.equal(R.parseKeywords(Array.from({ length: 80 }, (_, i) => "w" + i).join("\n")).length, 50);
});

test("preview strips markdown", () => {
  assert.equal(R.preview("**hi** [there](https://x.y) ![img](a.png)\n```js\ncode\n```"), "hi there [image] [code]");
  assert.equal(R.preview("a".repeat(300)).length, 140);
});

test("keywords sealed to oneself open only for the same identity", async () => {
  const me = await E2E.generateIdentity();
  const pub = await E2E.publicOf(me.priv);
  const keys = await E2E.importIdentity(me.priv);
  const sealed = await E2E.sealForSelf(keys.dh, pub.pubDH, 7, "notify-keywords", "deploy\nrelease");
  assert.match(sealed, /^S1:7:/);
  assert.doesNotMatch(sealed, /deploy/);
  assert.equal(await E2E.openForSelf(keys.dh, pub.pubDH, 7, "notify-keywords", sealed), "deploy\nrelease");

  await assert.rejects(E2E.openForSelf(keys.dh, pub.pubDH, 8, "notify-keywords", sealed), /another key/);
  await assert.rejects(E2E.openForSelf(keys.dh, pub.pubDH, 7, "other-purpose", sealed));
  const other = await E2E.generateIdentity();
  const okeys = await E2E.importIdentity(other.priv);
  await assert.rejects(E2E.openForSelf(okeys.dh, pub.pubDH, 7, "notify-keywords", sealed));
});

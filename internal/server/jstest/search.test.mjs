// Unit tests for search.js (on-device search, Phase 11) and the self-sealed
// bytes the encrypted index uses. Run: node --test internal/server/jstest/*.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));
const S = require(path.join(js, "search.js"));

const ctx = {
  author: (d, n) => d.a.toLowerCase() === n.toLowerCase(),
  channel: (d, spec) => ({ 1: "general", 2: "dev" })[d.c] === spec.replace(/^#/, ""),
  mentionsMe: (d) => /@bob\b/i.test(d.t),
};
const day = (s) => new Date(s).getTime();
const docs = [
  { id: 1, c: 1, p: 0, a: "alice", ts: day("2026-10-15T10:00"), t: "Deploy the release tonight", f: false, i: false, l: false },
  { id: 2, c: 2, p: 0, a: "bob", ts: day("2026-11-02T09:00"), t: "Über-cool fix: https://example.com", f: false, i: false, l: true },
  { id: 3, c: 2, p: 2, a: "carol", ts: day("2026-11-03T12:00"), t: "@bob the deploy failed", f: true, i: true, l: false },
  { id: 4, c: 1, p: 0, a: "alice", ts: day("2026-12-01T08:00"), t: "release notes are up", f: false, i: false, l: false },
];
const ids = (q) => S.run(docs, S.parse(q), ctx).hits.map((d) => d.id);

test("parse: terms, phrases, filters, errors", () => {
  const p = S.parse('Deploy "release notes" from:@alice in:#general has:file is:thread mentions:me foo:bar');
  assert.deepEqual(p.terms, ["deploy", "release notes", "foo:bar"]);
  assert.deepEqual(p.from, ["alice"]);
  assert.deepEqual(p.in, ["#general"]);
  assert.deepEqual(p.has, ["file"]);
  assert.ok(p.thread && p.mentions);
  assert.equal(S.parse("has:video before:soon").errors.length, 2);
  assert.ok(S.empty(S.parse("   ")));
  assert.ok(!S.empty(S.parse("is:thread")));
});

test("dates: before/after/during with year, month, day", () => {
  const [a, b] = S.dateRange("2026-11");
  assert.equal(a, day("2026-11-01T00:00"));
  assert.equal(b, day("2026-12-01T00:00"));
  assert.equal(S.dateRange("2026-13"), null);
  assert.deepEqual(ids("during:2026-11"), [3, 2]);
  assert.deepEqual(ids("after:2026-11-02"), [4, 3]);
  assert.deepEqual(ids("before:2026-11"), [1]);
  assert.deepEqual(ids("during:2026"), [4, 3, 2, 1]);
});

test("run: all terms, accents and case folded, newest first", () => {
  assert.deepEqual(ids("deploy"), [3, 1]);
  assert.deepEqual(ids("RELEASE"), [4, 1]);
  assert.deepEqual(ids("uber"), [2]);
  assert.deepEqual(ids("über cool"), [2]);
  assert.deepEqual(ids('"tonight release"'), []);
  assert.deepEqual(ids('"the release"'), [1]);
});

test("run: filters", () => {
  assert.deepEqual(ids("from:alice"), [4, 1]);
  assert.deepEqual(ids("from:alice from:carol deploy"), [3, 1]);
  assert.deepEqual(ids("in:#dev"), [3, 2]);
  assert.deepEqual(ids("has:link"), [2]);
  assert.deepEqual(ids("has:image has:file"), [3]);
  assert.deepEqual(ids("is:thread"), [3]);
  assert.deepEqual(ids("mentions:me"), [3]);
  const r = S.run(docs, S.parse("e"), ctx, 2);
  assert.equal(r.hits.length, 2);
  assert.equal(r.total, 4);
});

test("snippet: marks hits, trims long text", () => {
  const segs = S.snippet("The Deploy failed, deploy again", ["deploy"]);
  assert.deepEqual(segs.filter((s) => s.hit).map((s) => s.text), ["Deploy", "deploy"]);
  assert.equal(segs.map((s) => s.text).join(""), "The Deploy failed, deploy again");
  const long = "x ".repeat(200) + "needle " + "y ".repeat(200);
  const cut = S.snippet(long, ["needle"], 80);
  assert.equal(cut[0].text, "…");
  assert.ok(cut.some((s) => s.hit && s.text === "needle"));
  assert.ok(cut.map((s) => s.text).join("").length < 100);
  assert.ok(S.snippet("Über alles", ["uber"]).some((s) => s.hit && s.text === "Über"));
});

test("flags and autocomplete key", () => {
  assert.deepEqual(S.flags("see https://x.y", [], {}, []), { f: false, i: false, l: true });
  assert.deepEqual(S.flags("", [{ type: "image/png" }], {}, []), { f: true, i: true, l: false });
  assert.deepEqual(S.flags("![a](data:x)", [], {}, []), { f: false, i: true, l: false });
  assert.deepEqual(S.suggestKey("deploy from:al"), { key: "from", partial: "al", start: 12 });
  assert.deepEqual(S.suggestKey("in:"), { key: "in", partial: "", start: 3 });
  assert.equal(S.suggestKey("from:alice "), null);
});

test("index buckets seal to the own identity only", async () => {
  const me = await E2E.generateIdentity();
  const them = await E2E.generateIdentity();
  const id = await E2E.importIdentity(me.priv);
  const other = await E2E.importIdentity(them.priv);
  const pub = me.pubDH;
  const k = await E2E.selfKey(id.dh, pub, 7, "search-index");
  const data = await E2E.sealBytes(k, new TextEncoder().encode('[{"id":1}]'), "hytte/search/v1|bob|1:0");
  const back = await E2E.openBytes(await E2E.selfKey(id.dh, pub, 7, "search-index"), data, "hytte/search/v1|bob|1:0");
  assert.equal(new TextDecoder().decode(back), '[{"id":1}]');
  await assert.rejects(E2E.openBytes(k, data, "hytte/search/v1|bob|2:0")); // moved to another bucket
  const wrong = await E2E.selfKey(other.dh, them.pubDH, 7, "search-index");
  await assert.rejects(E2E.openBytes(wrong, data, "hytte/search/v1|bob|1:0"));
});

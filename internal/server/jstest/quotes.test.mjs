import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const Q = require("../static/js/quotes.js");
const NotifyRules = require("../static/js/notify-rules.js");

test("excerpt collapses whitespace and cuts long text", () => {
  assert.equal(Q.excerpt("  hello \n\n  world  "), "hello world");
  const long = "word ".repeat(200);
  const x = Q.excerpt(long);
  assert.ok(Array.from(x).length <= Q.MAX_EXCERPT);
  assert.ok(x.endsWith("…"));
  // Never splits a surrogate pair.
  const emoji = "😀".repeat(400);
  assert.ok(!/[\uD800-\uDBFF]…$/.test(Q.excerpt(emoji)));
});

test("buildQuote embeds an excerpt, or none for disappearing messages", () => {
  const msg = { id: 42, author: "alice", ts: 1766300000000 };
  assert.deepEqual(Q.buildQuote(msg, { text: "hi there", att: [] }, true), { id: 42, a: "alice", x: "hi there", ts: 1766300000000 });
  assert.equal(Q.buildQuote(msg, { text: "secret", att: [] }, false).x, "");
  assert.equal(Q.buildQuote(msg, { text: "", att: [{ n: "plan.pdf" }] }, true).x, "📎 plan.pdf");
  assert.equal(Q.buildQuote({ id: 0, author: "alice" }, { text: "x" }), null);
  assert.equal(Q.buildQuote({ id: 1, author: "bad name!" }, { text: "x" }), null);
});

test("parseQuote rejects malformed quotes", () => {
  assert.equal(Q.parseQuote(null), null);
  assert.equal(Q.parseQuote([]), null);
  assert.equal(Q.parseQuote({ id: "1", a: "alice" }), null);
  assert.equal(Q.parseQuote({ id: 1.5, a: "alice" }), null);
  assert.equal(Q.parseQuote({ id: -1, a: "alice" }), null);
  assert.equal(Q.parseQuote({ id: 1, a: "<img src=x>" }), null);
  const q = Q.parseQuote({ id: 7, a: "bob", ts: "yesterday", x: { evil: true } });
  assert.deepEqual(q, { id: 7, a: "bob", ts: 0, x: "" });
  const long = Q.parseQuote({ id: 7, a: "bob", x: "a".repeat(10000) });
  assert.ok(Array.from(long.x).length <= Q.MAX_EXCERPT);
});

test("quoteVerdict prefers the real message and refuses foreign ids", () => {
  const q = { id: 5, a: "alice", x: "claimed" };
  assert.equal(Q.quoteVerdict(q, { channel: 3, author: "alice" }, 3), "real");
  // Even if the quoter lied about the author, the real message is shown.
  assert.equal(Q.quoteVerdict(q, { channel: 3, author: "mallory" }, 3), "real");
  assert.equal(Q.quoteVerdict(q, { channel: 9, author: "alice" }, 3), "foreign");
  assert.equal(Q.quoteVerdict(q, null, 3), "gone");
});

test("forward fallback never notifies anyone again", () => {
  const p = Q.buildForward(
    { author: "alice", ts: 1766300000000, text: "@bob please look\n@channel heads up, cc @here" },
    [],
    { comment: "FYI @carol", from: "#ops" },
  );
  assert.equal(p.f.a, "alice");
  assert.equal(p.f.c, "FYI @carol");
  assert.equal(p.f.from, "#ops");
  for (const who of ["bob", "carol"]) {
    assert.equal(NotifyRules.mentions(p.t, who, true, true), false, who);
  }
  assert.equal(NotifyRules.mentions(p.t, "dave", true, true), false, "broadcast");
  assert.match(Q.restoreMentions(p.t), /@channel heads up/);
  assert.match(Q.restoreMentions(p.t), /Forwarded message from @alice \(#ops\)/);
  assert.equal(NotifyRules.mentions(p.t, "alice", true, true), false, "original author");
  // Email addresses are left alone.
  assert.match(Q.neutralizeMentions("mail me at a@b.org"), /a@b\.org/);
});

test("forwarding a forward keeps the original author and text", () => {
  const first = Q.buildForward({ author: "alice", ts: 1, text: "original" }, [], { from: "#a" });
  const inner = Q.parseForward(first.f);
  const second = Q.buildForward({ author: "bob", ts: 2, text: first.t, fwd: inner }, [], { comment: "again", from: "#b" });
  assert.equal(second.f.a, "alice");
  assert.equal(second.f.t, "original");
  assert.equal(second.f.from, "#a");
  assert.equal(second.f.c, "again");
});

test("buildForward copies images and previews, and refuses unknown authors", () => {
  const p = Q.buildForward({ author: "alice", text: "x", imgs: { "https://e/x.png": "data:image/png;base64,AA" }, prev: [{ u: "https://e" }] }, [{ u: "/uploads/" + "0".repeat(32), k: "k" }], {});
  assert.equal(p.a.length, 1);
  assert.ok(p.i);
  assert.equal(p.p.length, 1);
  assert.equal(p.f.from, undefined);
  assert.throws(() => Q.buildForward({ author: "", text: "x" }, [], {}));
});

test("parseForward validates", () => {
  assert.equal(Q.parseForward(null), null);
  assert.equal(Q.parseForward({ a: "alice" }), null);
  assert.equal(Q.parseForward({ a: "al ice", t: "x" }), null);
  assert.deepEqual(Q.parseForward({ a: "alice", t: "x", ts: -1, from: 5, c: null }), { a: "alice", t: "x", ts: 0, from: "", c: "" });
});

test("editForward replaces only the comment", () => {
  const f = Q.parseForward(Q.buildForward({ author: "alice", ts: 9, text: "body" }, [], { comment: "old", from: "#x" }).f);
  const e = Q.editForward(f, "new @bob");
  assert.equal(e.f.c, "new @bob");
  assert.equal(e.f.t, "body");
  assert.equal(NotifyRules.mentions(e.t, "bob", true, true), false);
  assert.equal(Q.editForward(f, "  ").f.c, undefined);
});

test("forwardBlock", () => {
  const ok = { verified: true };
  assert.equal(Q.forwardBlock({ retentionSeconds: 0 }, ok), "");
  assert.match(Q.forwardBlock({ retentionSeconds: 3600 }, ok), /disappearing/);
  assert.match(Q.forwardBlock({}, { verified: true, poll: {} }), /Polls/);
  assert.match(Q.forwardBlock({}, { verified: false }), /verified/);
  assert.match(Q.forwardBlock({}, { error: "nokey" }), /can't be read/);
  assert.match(Q.forwardBlock({}, null), /can't be read/);
});

// Unit tests for static/js/e2e.js. Run: node --test internal/server/jstest/
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));

// Cheap parameters (still above the client's minimum) keep the tests fast.
const KDF = { alg: "argon2id", m: 19456, t: 2, p: 1 };

async function user(name, password = "correct horse battery") {
  const id = await E2E.generateIdentity();
  const acc = await E2E.accountFor(name, password, id, KDF);
  const keys = await E2E.importIdentity(id.priv);
  return { name, id, acc, keys, keyId: 0 };
}

test("auth key and wrap key come from the password and differ from each other", async () => {
  const salt = E2E.newSalt();
  const a = await E2E.deriveAccount("pw-one-1234", salt, KDF);
  const b = await E2E.deriveAccount("pw-one-1234", salt, KDF);
  const c = await E2E.deriveAccount("pw-two-1234", salt, KDF);
  assert.equal(a.auth, b.auth);
  assert.notEqual(a.auth, c.auth);
  assert.equal(E2E.unb64(a.auth).length, 32);
});

test("weak KDF parameters from a server are refused", async () => {
  await assert.rejects(E2E.deriveAccount("pw", E2E.newSalt(), { alg: "argon2id", m: 1024, t: 1, p: 1 }), /unsafe/);
  await assert.rejects(E2E.deriveAccount("pw", E2E.newSalt(), { alg: "pbkdf2", m: 65536, t: 3, p: 1 }), /unsafe/);
});

test("the key bundle opens with the right password only, and matches the public keys", async () => {
  const u = await user("Alice");
  const good = await E2E.deriveAccount("correct horse battery", u.acc.salt, KDF);
  const priv = await E2E.unwrapBundle(good.wrapKey, u.acc.bundle, "alice");
  assert.deepEqual(await E2E.publicOf(priv), { pubDH: u.id.pubDH, pubSign: u.id.pubSign });
  const bad = await E2E.deriveAccount("wrong password!", u.acc.salt, KDF);
  await assert.rejects(E2E.unwrapBundle(bad.wrapKey, u.acc.bundle, "alice"));
  // Bound to the username: another account can't present this bundle as its own.
  await assert.rejects(E2E.unwrapBundle(good.wrapKey, u.acc.bundle, "mallory"));
});

test("a recovery key round-trips and rewraps the same identity", async () => {
  const u = await user("bob");
  const rk = E2E.newRecoveryKey();
  assert.match(rk, /^([A-Z2-7]{4}-){12}[A-Z2-7]{4}$/);
  const wk = await E2E.recoveryWrapKey(rk.toLowerCase().replace(/-/g, " "));
  const bundle = await E2E.wrapBundle(wk, u.id.priv, "bob");
  const priv = await E2E.unwrapBundle(await E2E.recoveryWrapKey(rk), bundle, "bob");
  assert.deepEqual(await E2E.publicOf(priv), { pubDH: u.id.pubDH, pubSign: u.id.pubSign });
  assert.throws(() => E2E.parseRecoveryKey("ABCD"), /52/);
});

test("channel keys wrap between two identities, bound to their context", async () => {
  const a = await user("alice"), b = await user("bob");
  const raw = E2E.newChannelKey();
  const ctx = { channel: 7, epoch: 2, sender: 11, recipient: 12 };
  const wrapped = await E2E.wrapChannelKey(a.keys.dh, b.id.pubDH, raw, ctx);
  assert.equal(E2E.unb64(wrapped).length, 60); // the server checks this size
  assert.deepEqual(await E2E.unwrapChannelKey(b.keys.dh, a.id.pubDH, wrapped, ctx), raw);
  // Self-wrap works the same way.
  const self = await E2E.wrapChannelKey(a.keys.dh, a.id.pubDH, raw, { ...ctx, recipient: 11 });
  assert.deepEqual(await E2E.unwrapChannelKey(a.keys.dh, a.id.pubDH, self, { ...ctx, recipient: 11 }), raw);
  // Replayed for another channel or epoch: rejected.
  await assert.rejects(E2E.unwrapChannelKey(b.keys.dh, a.id.pubDH, wrapped, { ...ctx, channel: 8 }));
  await assert.rejects(E2E.unwrapChannelKey(b.keys.dh, a.id.pubDH, wrapped, { ...ctx, epoch: 3 }));
  // A third party can't open it.
  const c = await user("carol");
  await assert.rejects(E2E.unwrapChannelKey(c.keys.dh, a.id.pubDH, wrapped, ctx));
});

test("messages are encrypted, signed and bound to channel, thread and sender", async () => {
  const a = await user("alice");
  const key = await E2E.channelKey(E2E.newChannelKey());
  const content = await E2E.encryptMessage({
    key, signKey: a.keys.sign, channel: 3, epoch: 1, parent: 0, senderKey: 5, payload: { t: "hello @bob" },
  });
  assert.ok(content.startsWith("E2:"));
  assert.ok(!content.includes("hello"));
  const env = E2E.parseEnvelope(content);
  assert.equal(env.e, 1);
  assert.equal(env.k, 5);

  const ok = await E2E.decryptMessage({ content, key, channel: 3, parent: 0, signPub: a.id.pubSign });
  assert.deepEqual(ok.payload, { t: "hello @bob" });
  assert.equal(ok.verified, true);
  assert.ok(typeof ok.uuid === "string" && ok.uuid.length > 0);
  assert.equal(ok.seq, 0);

  // Moved to another channel or into a thread: won't open.
  await assert.rejects(E2E.decryptMessage({ content, key, channel: 4, parent: 0, signPub: a.id.pubSign }));
  await assert.rejects(E2E.decryptMessage({ content, key, channel: 3, parent: 9, signPub: a.id.pubSign }));
  // Wrong key: won't open.
  const other = await E2E.channelKey(E2E.newChannelKey());
  await assert.rejects(E2E.decryptMessage({ content, key: other, channel: 3, parent: 0, signPub: a.id.pubSign }));
  // Opens, but a member forging it under someone else's identity fails the signature.
  const m = await user("mallory");
  const r = await E2E.decryptMessage({ content, key, channel: 3, parent: 0, signPub: m.id.pubSign });
  assert.equal(r.verified, false);
  // Claiming another sender key ID changes the AAD: won't open.
  const forged = "E2:" + E2E.b64(new TextEncoder().encode(JSON.stringify({ ...env, k: 6 })));
  await assert.rejects(E2E.decryptMessage({ content: forged, key, channel: 3, parent: 0, signPub: a.id.pubSign }));
  assert.equal(E2E.parseEnvelope("ENC:abc"), null);
  assert.equal(E2E.parseEnvelope("hello"), null);
});

test("reaction tags group equal emoji per message; the emoji is encrypted", async () => {
  const key = await E2E.channelKey(E2E.newChannelKey());
  const t1 = await E2E.reactionTag(key, 10, "👍");
  assert.equal(t1, await E2E.reactionTag(key, 10, "👍"));
  assert.notEqual(t1, await E2E.reactionTag(key, 10, "🎉"));
  assert.notEqual(t1, await E2E.reactionTag(key, 11, "👍"));
  assert.equal(E2E.unb64(t1).length, 16);
  const enc = await E2E.encryptReaction(key, 10, "👍");
  assert.equal(await E2E.decryptReaction(key, 10, enc), "👍");
  await assert.rejects(E2E.decryptReaction(key, 11, enc));
});

test("files round-trip with their own key", async () => {
  const data = new TextEncoder().encode("file contents ".repeat(1000));
  const f = await E2E.encryptFile(data);
  assert.equal(f.data.length, data.length + 28);
  assert.deepEqual(await E2E.decryptFile(f.key, f.data), data);
  const g = await E2E.encryptFile(data);
  await assert.rejects(E2E.decryptFile(g.key, f.data));
});

test("safety numbers are 60 digits and the same for both sides", async () => {
  const a = await user("alice"), b = await user("bob");
  const A = { name: "alice", dh: a.id.pubDH, sign: a.id.pubSign };
  const B = { name: "bob", dh: b.id.pubDH, sign: b.id.pubSign };
  const ab = await E2E.safetyNumber(A, B);
  assert.equal(ab, await E2E.safetyNumber(B, A));
  assert.match(ab, /^(\d{5} ){11}\d{5}$/);
  const c = await user("bob");
  assert.notEqual(ab, await E2E.safetyNumber(A, { name: "bob", dh: c.id.pubDH, sign: c.id.pubSign }));
});

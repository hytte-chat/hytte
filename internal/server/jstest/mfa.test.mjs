// Unit tests for the passkey (PRF) key wrapping in e2e.js and the WebAuthn
// glue in webauthn.js. Run: node --test internal/server/jstest/
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));
require(path.join(js, "webauthn.js"));
const WA = globalThis.WA;

test("a PRF output wraps the key bundle; another passkey or user can't open it", async () => {
  const id = await E2E.generateIdentity();
  const prf = crypto.getRandomValues(new Uint8Array(32));
  const bundle = await E2E.wrapBundle(await E2E.prfWrapKey(prf), id.priv, "alice");

  const priv = await E2E.unwrapBundle(await E2E.prfWrapKey(prf.slice()), bundle, "alice");
  assert.deepEqual(priv, id.priv);

  const other = crypto.getRandomValues(new Uint8Array(32));
  await assert.rejects(E2E.unwrapBundle(await E2E.prfWrapKey(other), bundle, "alice"));
  await assert.rejects(E2E.unwrapBundle(await E2E.prfWrapKey(prf), bundle, "mallory"));
  await assert.rejects(E2E.prfWrapKey(new Uint8Array(16)));

  // Not the same key a recovery key with these bytes would give.
  const rk = await E2E.recoveryWrapKey(E2E.newRecoveryKey());
  await assert.rejects(E2E.unwrapBundle(rk, bundle, "alice"));
});

test("base64url round trip", () => {
  for (const n of [0, 1, 2, 3, 31, 32, 33, 255]) {
    const b = crypto.getRandomValues(new Uint8Array(n));
    const s = WA.b64u(b);
    assert.doesNotMatch(s, /[+/=]/);
    assert.deepEqual(WA.unb64u(s), b);
  }
});

// fakeCredential mimics a PublicKeyCredential with a PRF result.
function fakeCredential(prfFirst) {
  const buf = (n, v) => new Uint8Array(n).fill(v).buffer;
  return {
    id: "AQID", rawId: new Uint8Array([1, 2, 3]).buffer, type: "public-key", authenticatorAttachment: "platform",
    response: {
      clientDataJSON: buf(4, 1), attestationObject: buf(4, 2), authenticatorData: buf(4, 3),
      signature: buf(4, 4), userHandle: buf(32, 5), getTransports: () => ["internal"],
    },
    getClientExtensionResults: () => ({ credProps: { rk: true }, prf: { enabled: true, results: { first: prfFirst } } }),
  };
}

test("options are decoded, and the PRF secret stays in the browser", async () => {
  const salt = new Uint8Array(32).fill(9);
  const challenge = new Uint8Array(32).fill(7);
  const prf = new Uint8Array(32).fill(42).buffer;
  let seen;
  globalThis.PublicKeyCredential = function () {};
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { credentials: {
    create: async (o) => { seen = o; return fakeCredential(prf); },
    get: async (o) => { seen = o; return fakeCredential(prf); },
  } } });
  assert.ok(WA.supported());

  const reg = await WA.create({ publicKey: {
    challenge: WA.b64u(challenge), rp: { id: "localhost", name: "hytte" },
    user: { id: WA.b64u(new Uint8Array([1, 2])), name: "alice", displayName: "Alice" },
    excludeCredentials: [{ type: "public-key", id: WA.b64u(new Uint8Array([8])) }],
    extensions: { credProps: true, prf: { eval: { first: WA.b64u(salt) } } },
  } });
  assert.deepEqual(seen.publicKey.challenge, challenge);
  assert.deepEqual(seen.publicKey.user.id, new Uint8Array([1, 2]));
  assert.deepEqual(seen.publicKey.excludeCredentials[0].id, new Uint8Array([8]));
  assert.deepEqual(seen.publicKey.extensions.prf.eval.first, salt);
  assert.equal(seen.publicKey.extensions.credProps, true);
  assert.ok(reg.prfEnabled);
  assert.deepEqual(reg.prf, new Uint8Array(prf));
  assert.equal(reg.json.rawId, "AQID");
  assert.deepEqual(reg.json.response.transports, ["internal"]);
  assert.deepEqual(reg.json.clientExtensionResults, { credProps: { rk: true } });
  assert.doesNotMatch(JSON.stringify(reg.json), /prf/i);

  const as = await WA.get({ publicKey: { challenge: WA.b64u(challenge), rpId: "localhost", allowCredentials: [] } });
  assert.equal(seen.publicKey.allowCredentials, undefined, "empty allow list means a discoverable login");
  assert.equal(as.json.response.userHandle, WA.b64u(new Uint8Array(32).fill(5)));
  assert.deepEqual(as.prf, new Uint8Array(prf));
  assert.doesNotMatch(JSON.stringify(as.json), /prf/i);

  const late = await WA.prfFor("AQID", WA.b64u(salt));
  assert.deepEqual(seen.publicKey.allowCredentials[0].id, new Uint8Array([1, 2, 3]));
  assert.deepEqual(late, new Uint8Array(prf));
});

test("WebAuthn errors read like advice", () => {
  assert.match(WA.friendly(Object.assign(new Error("x"), { name: "NotAllowedError" })).message, /Cancelled/);
  assert.match(WA.friendly(Object.assign(new Error("x"), { name: "InvalidStateError" })).message, /already registered/);
  assert.equal(WA.friendly(new Error("other")).message, "other");
});

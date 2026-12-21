// H-2/H-3 regression tests for pins.js (identity-key pinning by key bytes),
// and the M-5 key-commitment vector shared with pkg/e2e.
// Run: node --test internal/server/jstest/*.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));
const Pins = require(path.join(js, "pins.js"));

const bob = { id: 2, dh: "BOBDH", sign: "BOBSIGN" };
const evil = { dh: "EVILDH", sign: "EVILSIGN" };

test("first sight pins every key's bytes", () => {
  const r = Pins.observe(undefined, [bob]);
  assert.equal(r.changed, false);
  assert.ok(Pins.trusted(r.pin, 2, bob));
});

test("H-2: swapping bytes under a pinned key ID is a change and untrusted; verified is cleared", () => {
  let p = Pins.observe(undefined, [bob]).pin;
  p = Pins.setVerified(p, [bob], true);
  assert.ok(Pins.isVerified(p, [bob]));
  const swapped = { id: 2, ...evil };
  const r = Pins.observe(p, [swapped]);
  assert.equal(r.changed, true);
  assert.equal(r.newlyChanged, true);
  assert.equal(Pins.trusted(r.pin, 2, swapped), false);
  assert.equal(Pins.isVerified(r.pin, [swapped]), false);
  assert.equal(r.pin.verified, "");
});

test("H-3: an injected historic key is a change and never trusted, even after approval", () => {
  const p = Pins.observe(undefined, [bob]).pin;
  const injected = [{ id: 1, ...evil }, bob];
  const r = Pins.observe(p, injected);
  assert.equal(r.changed, true);
  assert.equal(Pins.trusted(r.pin, 1, injected[0]), false);
  assert.ok(Pins.trusted(r.pin, 2, bob));
  const approved = Pins.approve(r.pin, injected);
  assert.equal(Pins.observe(approved, injected).changed, false);
  assert.equal(Pins.trusted(approved, 1, injected[0]), false);
});

test("an identity reset warns until approved, then the new key is trusted", () => {
  const p = Pins.observe(undefined, [bob]).pin;
  const bob2 = { id: 3, dh: "BOB2DH", sign: "BOB2SIGN" };
  const r = Pins.observe(p, [bob, bob2]);
  assert.equal(r.changed, true);
  assert.equal(Pins.trusted(r.pin, 3, bob2), false);
  const a = Pins.approve(r.pin, [bob, bob2]);
  assert.ok(Pins.trusted(a, 3, bob2));
  assert.ok(Pins.trusted(a, 2, bob));
  assert.equal(Pins.observe(a, [bob, bob2]).changed, false);
});

test("legacy key-ID pins migrate with verified cleared; unknown IDs are a change", () => {
  const legacy = { keys: [2], verified: 2 };
  const r = Pins.observe(legacy, [bob]);
  assert.equal(r.changed, false);
  assert.equal(r.pin.v, 2);
  assert.equal(Pins.isVerified(r.pin, [bob]), false, "legacy verified badge must be cleared");
  assert.ok(Pins.trusted(r.pin, 2, bob));
  const r2 = Pins.observe({ keys: [2], verified: 0 }, [{ id: 1, ...evil }, bob]);
  assert.equal(r2.changed, true);
  assert.equal(Pins.trusted(r2.pin, 1, { id: 1, ...evil }), false);
});

test("M-5: channel key commitment matches the Go vector", async () => {
  const c = await E2E.channelKeyCommit(new Uint8Array(32).fill(7), 42, 3);
  assert.equal(c, "FPg0DhFE7FheKhXcNyKuqKRTfSEWxPaPk5++iSWLqKs=");
});

test("replay guard: same UUID under another message or a lower seq is unverified, and survives a reload", () => {
  const seen = new Map();
  assert.equal(Pins.checkSeen(seen, "u1", 10, 0), true);
  assert.equal(Pins.checkSeen(seen, "u1", 10, 1), true); // edit
  assert.equal(Pins.checkSeen(seen, "u1", 10, 0), false); // rolled-back edit
  assert.equal(Pins.checkSeen(seen, "u1", 11, 1), false); // replayed as a new message
  // "Reload": a fresh session merges the stored map back in.
  const reloaded = Pins.mergeSeen(new Map(), JSON.parse(JSON.stringify(Array.from(seen.entries()))));
  assert.equal(Pins.checkSeen(reloaded, "u1", 11, 1), false);
  assert.equal(Pins.checkSeen(reloaded, "u1", 10, 0), false);
  // Bounded.
  const big = new Map();
  for (let i = 0; i < Pins.SEEN_MAX + 10; i++) Pins.checkSeen(big, "x" + i, i, 0);
  assert.equal(big.size, Pins.SEEN_MAX);
  assert.equal(big.has("x0"), false);
  // Junk in storage is ignored.
  assert.equal(Pins.mergeSeen(new Map(), [["a", { id: "1", seq: 0 }], "junk", null]).size, 0);
});

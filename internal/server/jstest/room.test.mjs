// Unit tests for static/js/room.js. Run: node --test internal/server/jstest/room.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const Room = require(path.join(js, "room.js"));

test("generateSecret produces 192-bit URL-safe random tokens", () => {
  const s1 = Room.generateSecret();
  const s2 = Room.generateSecret();
  assert.match(s1, /^[A-Za-z0-9_-]{32}$/);
  assert.notEqual(s1, s2);
});

test("deriveRoomKeys is deterministic, domain-separated, and encrypt/decrypt round-trips", async () => {
  const o = "https://chat.example.com";
  const k1 = await Room.deriveRoomKeys("shared-cabin-secret-42", o);
  const k2 = await Room.deriveRoomKeys("shared-cabin-secret-42", o);
  const kOther = await Room.deriveRoomKeys("different-secret", o);

  assert.match(k1.roomId, /^[0-9a-f]{32}$/);
  assert.match(k1.fingerprint, /^[0-9A-F]{4}-[0-9A-F]{4}$/);
  assert.equal(k1.roomId, k2.roomId);
  assert.equal(k1.fingerprint, k2.fingerprint);
  assert.notEqual(k1.roomId, kOther.roomId);
  assert.notEqual(k1.fingerprint, kOther.fingerprint);

  const enc = await Room.encryptPayload(k1.encKey, k1.roomId, { k: "msg", name: "Alice", text: "Hello cabin!" });
  const dec = await Room.decryptPayload(k2.encKey, k2.roomId, enc.iv, enc.ct);
  assert.deepEqual(dec, { k: "msg", name: "Alice", text: "Hello cabin!" });

  // Wrong room key must fail decryption.
  await assert.rejects(Room.decryptPayload(kOther.encKey, k1.roomId, enc.iv, enc.ct));
  // Wrong AAD (roomId) must fail decryption.
  await assert.rejects(Room.decryptPayload(k1.encKey, kOther.roomId, enc.iv, enc.ct));
});

test("sanitizeAlias strips bidi/control chars and validateImageAttachment enforces limits", () => {
  assert.equal(Room.sanitizeAlias("  \u202eAlice\x00  "), "Alice");
  assert.equal(Room.sanitizeAlias("   "), "Guest");
  assert.equal(Room.validateImageAttachment("image/png", 1024), "");
  assert.match(Room.validateImageAttachment("image/svg+xml", 1024), /PNG, JPEG, GIF, or WebP/);
  assert.match(Room.validateImageAttachment("image/png", Room.MAX_IMAGE_BYTES + 1), /5 MiB/);
});

// L-10: the salt is bound to the server origin, so the same password gives
// unrelated rooms (and keys) on different servers.
test("deriveRoomKeys is bound to the server origin", async () => {
  const a = await Room.deriveRoomKeys("shared-cabin-secret-42", "https://a.example");
  const b = await Room.deriveRoomKeys("shared-cabin-secret-42", "https://b.example");
  assert.notEqual(a.roomId, b.roomId);
  assert.notEqual(a.fingerprint, b.fingerprint);
  await assert.rejects(Room.deriveRoomKeys("x", ""), /address/);
});

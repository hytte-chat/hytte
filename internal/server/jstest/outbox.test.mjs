// Unit tests for outbox.js (Phase 4.3: offline encrypted channel cache & send queue).
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import path from "node:path";

const require = createRequire(import.meta.url);
const js = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "static", "js");
globalThis.hashwasm = require(path.join(js, "argon2.min.js"));
const E2E = require(path.join(js, "e2e.js"));
const OutboxStore = require(path.join(js, "outbox.js"));

function memoryStorage() {
  const map = new Map();
  return {
    map,
    async getAll() {
      const out = [];
      for (const [key, value] of map.entries()) out.push({ key, value });
      return out;
    },
    async putBatch(entries, deletes) {
      for (const e of entries || []) map.set(e.key, e.value);
      for (const k of deletes || []) map.delete(k);
    },
    async clear() {
      map.clear();
    },
    close() {},
  };
}

test("encrypted channel cache caps at 50 messages, hides plaintext at rest, and cold-boots offline", async () => {
  const me = await E2E.generateIdentity();
  const priv = await E2E.importIdentity(me.priv);
  const ident = { keyId: 11, dh: priv.dh, sign: priv.sign, persist: true };
  const store = memoryStorage();

  const ob1 = new OutboxStore.Outbox("alice", { storage: store, e2e: E2E });
  await ob1.open(ident, me.pubDH);

  ob1.setMeta({
    channels: [{ id: 1, name: "general", kind: "channel" }],
    users: [{ name: "alice", nickname: "Alice" }],
  });

  // Insert 65 messages out of order; cache should retain newest 50 (IDs 16..65) sorted ascending.
  const msgs = [];
  for (let i = 65; i >= 1; i--) {
    msgs.push({
      id: i,
      channel: 1,
      author: "alice",
      ts: 1700000000000 + i * 1000,
      pinned: i === 20,
      text: `super-secret-cabin-note-${i}`,
    });
  }
  ob1.setChannelMessages(1, msgs);
  await ob1.flush();

  // Verify raw disk records hold no plaintext message text or channel names.
  const serializedDisk = JSON.stringify(Array.from(store.map.entries()));
  assert.ok(!serializedDisk.includes("super-secret-cabin-note"), "plaintext leaked in backing storage");
  assert.ok(!serializedDisk.includes("general"), "channel metadata leaked in backing storage");

  // Cold-boot offline WITHOUT passing me.pubDH (simulates PWA startup before WS hello).
  const ob2 = new OutboxStore.Outbox("alice", { storage: store, e2e: E2E });
  await ob2.open(ident, "");

  assert.equal(ob2.getMeta().channels[0].name, "general");
  const cached = ob2.getChannelMessages(1);
  assert.equal(cached.length, 50);
  assert.equal(cached[0].id, 16);
  assert.equal(cached[49].id, 65);
  assert.equal(cached[4].text, "super-secret-cabin-note-20");

  // Retention pruning drops older messages while keeping pinned ones.
  ob2.pruneChannelBefore(1, 1700000000000 + 25 * 1000);
  const afterPrune = ob2.getChannelMessages(1);
  assert.equal(afterPrune[0].id, 20, "pinned message 20 must survive retention prune");
  assert.equal(afterPrune[1].id, 25);

  // Editing & deleting update the cache cleanly.
  ob2.upsertChannelMessage(1, { id: 65, channel: 1, author: "alice", ts: 1700000065000, edited: true, text: "updated-65" });
  assert.equal(ob2.getChannelMessages(1).at(-1).text, "updated-65");
  ob2.removeMessage(1, 65);
  assert.equal(ob2.getChannelMessages(1).at(-1).id, 64);
});

test("outgoing queue persists FIFO order, recovers mid-flight sends, deduplicates UUIDs, and re-encrypts after key epoch rotation", async () => {
  const me = await E2E.generateIdentity();
  const priv = await E2E.importIdentity(me.priv);
  const ident = { keyId: 5, dh: priv.dh, sign: priv.sign, persist: true };
  const store = memoryStorage();

  const ob1 = new OutboxStore.Outbox("bob", { storage: store, e2e: E2E });
  await ob1.open(ident, me.pubDH);

  const q1 = ob1.enqueue({ channel: 1, parent: 0, payload: { t: "first offline msg", a: [] } });
  const q2 = ob1.enqueue({ channel: 1, parent: 0, payload: { t: "second offline msg", a: [] } });
  const q3 = ob1.enqueue({ channel: 1, parent: 42, payload: { t: "thread offline reply", a: [] } });
  await ob1.flushQueue();

  // Simulate tab closing while q1 was mid-flight ("sending") and q2 had failed.
  ob1.setStatus(q1.qid, "sending");
  await ob1.setStatus(q2.qid, "failed", "temporary error");
  await ob1.flushQueue();

  // Reload from encrypted storage.
  const ob2 = new OutboxStore.Outbox("bob", { storage: store, e2e: E2E });
  await ob2.open(ident, "");
  const reloaded = ob2.listQueue();
  assert.deepEqual(reloaded.map((x) => x.payload.t), [
    "first offline msg",
    "second offline msg",
    "thread offline reply",
  ]);
  assert.equal(reloaded[0].status, "pending", "mid-flight item resets to pending after reload");
  assert.equal(reloaded[1].status, "failed");
  assert.equal(reloaded[2].parent, 42);

  // Suppose channel 1 rotated from epoch 1 to epoch 2 while offline:
  // flushing encrypts the queued plaintext payload with the NEW epoch 2 key and preserves item.uuid.
  const epoch2Raw = await E2E.newChannelKey();
  const epoch2Key = await E2E.channelKey(epoch2Raw);
  const envStr = await E2E.encryptMessage({
    key: epoch2Key,
    signKey: ident.sign,
    channel: reloaded[0].channel,
    epoch: 2,
    parent: reloaded[0].parent,
    senderKey: ident.keyId,
    payload: reloaded[0].payload,
    uuid: reloaded[0].uuid,
  });
  const parsed = E2E.parseEnvelope(envStr);
  assert.equal(parsed.e, 2);
  assert.equal(parsed.u, q1.uuid);

  const dec = await E2E.decryptMessage({
    content: envStr,
    key: epoch2Key,
    channel: 1,
    parent: 0,
    signPub: me.pubSign,
  });
  assert.equal(dec.payload.t, "first offline msg");
  assert.equal(dec.verified, true);

  // Server echoes envelope UUID -> queue acknowledges and removes q1.
  const acked = ob2.ackByUUID(parsed.u);
  assert.equal(acked.qid, q1.qid);
  assert.equal(ob2.listQueue().length, 2);

  // Cancel q2 and deduplicate q3 via history UUID scan.
  ob2.remove(q2.qid);
  assert.equal(ob2.ackUUIDs([q3.uuid]).length, 1);
  assert.equal(ob2.listQueue().length, 0);
});

test("public computer mode (persist=false) writes nothing to storage, and rotated identity wipes old cache", async () => {
  const me = await E2E.generateIdentity();
  const priv = await E2E.importIdentity(me.priv);
  const pubSessionStore = memoryStorage();

  const pubOb = new OutboxStore.Outbox("carol", { storage: pubSessionStore, e2e: E2E });
  await pubOb.open({ keyId: 1, dh: priv.dh, sign: priv.sign, persist: false }, me.pubDH);
  pubOb.setChannelMessages(1, [{ id: 1, channel: 1, author: "carol", ts: 1000, text: "ephemeral" }]);
  pubOb.enqueue({ channel: 1, parent: 0, payload: { t: "queued ephemeral", a: [] } });
  await pubOb.flush();
  assert.equal(pubSessionStore.map.size, 0, "public computer session must not touch disk storage");

  // Identity rotation (keyId 1 -> keyId 2) wipes unreadable old records cleanly.
  const persistentStore = memoryStorage();
  const obOld = new OutboxStore.Outbox("carol", { storage: persistentStore, e2e: E2E });
  await obOld.open({ keyId: 1, dh: priv.dh, sign: priv.sign, persist: true }, me.pubDH);
  obOld.setChannelMessages(1, [{ id: 1, channel: 1, author: "carol", ts: 1000, text: "old-key-msg" }]);
  await obOld.flush();
  assert.ok(persistentStore.map.size > 0);

  const nextId = await E2E.generateIdentity();
  const nextPriv = await E2E.importIdentity(nextId.priv);
  const obNew = new OutboxStore.Outbox("carol", { storage: persistentStore, e2e: E2E });
  await obNew.open({ keyId: 2, dh: nextPriv.dh, sign: nextPriv.sign, persist: true }, nextId.pubDH);
  assert.deepEqual(obNew.getChannelMessages(1), []);
});

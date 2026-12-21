// Where a browser keeps the user's unlocked identity keys (non-extractable
// CryptoKeys: scripts can use them but never read them out).
//
//   device: IndexedDB, until logout. Needed for push decryption and the
//           on-device search index later.
//   public computer: memory only. The login page hands the keys to the app
//           through IndexedDB once; the app deletes them right after loading,
//           so a reload asks for the password again.
//
// Also kept here: the identity keys this browser has seen per user (trust on
// first use) and which ones the user verified with a safety number.
(function (root) {
"use strict";

var DB_NAME = "hytte";
var STORE = "kv";
var HANDOFF_TTL = 60 * 1000;
var memory = null; // { user, keyId, dh, sign, persist }

function idb() {
  return new Promise(function (resolve, reject) {
    if (!root.indexedDB) return reject(new Error("IndexedDB unavailable"));
    var req = indexedDB.open(DB_NAME, 1);
    req.onupgradeneeded = function () { req.result.createObjectStore(STORE); };
    req.onsuccess = function () { resolve(req.result); };
    req.onerror = function () { reject(req.error); };
  });
}

function run(mode, fn) {
  return idb().then(function (db) {
    return new Promise(function (resolve, reject) {
      var tx = db.transaction(STORE, mode);
      var req = fn(tx.objectStore(STORE));
      tx.oncomplete = function () { db.close(); resolve(req && req.result); };
      tx.onerror = function () { db.close(); reject(tx.error); };
      tx.onabort = function () { db.close(); reject(tx.error); };
    });
  });
}

function get(k) { return run("readonly", function (s) { return s.get(k); }); }
function put(k, v) { return run("readwrite", function (s) { return s.put(v, k); }); }
function del(k) { return run("readwrite", function (s) { return s.delete(k); }).catch(function () {}); }

function idKey(user) { return "identity:" + String(user).toLowerCase(); }
function pinKey(user) { return "pins:" + String(user).toLowerCase(); }

// save keeps an unlocked identity. persist=false: memory only (see above).
function save(user, keyId, keys, persist) {
  memory = { user: user, keyId: keyId, dh: keys.dh, sign: keys.sign, persist: persist };
  var rec = { keyId: keyId, dh: keys.dh, sign: keys.sign, handoff: persist ? 0 : Date.now() };
  return put(idKey(user), rec);
}

// load returns { keyId, dh, sign, persist } or null.
function load(user) {
  if (memory && memory.user.toLowerCase() === String(user).toLowerCase()) return Promise.resolve(memory);
  return get(idKey(user)).then(function (rec) {
    if (!rec || !rec.dh || !rec.sign) return null;
    if (!rec.handoff) {
      memory = { user: user, keyId: rec.keyId, dh: rec.dh, sign: rec.sign, persist: true };
      return memory;
    }
    // A public-computer handoff: take it once, fresh only.
    return del(idKey(user)).then(function () {
      if (Date.now() - rec.handoff > HANDOFF_TTL) return null;
      memory = { user: user, keyId: rec.keyId, dh: rec.dh, sign: rec.sign, persist: false };
      return memory;
    });
  }).catch(function () { return null; });
}

// forget wipes the identity from memory and this device (logout).
function forget(user) {
  memory = null;
  return Promise.all([del(idKey(user)), del("seen:" + String(user).toLowerCase())]).then(function () {});
}

// Pins: { [username]: { keys: [keyId, ...], verified: keyId|0 } }
function pins(user) {
  return get(pinKey(user)).then(function (p) { return p || {}; }).catch(function () { return {}; });
}

function savePins(user, p) {
  return put(pinKey(user), p).catch(function () {});
}

// peek reads a device-kept identity without touching memory or a
// public-computer handoff (the service worker uses it for push).
function peek(user) {
  return get(idKey(user)).then(function (rec) {
    return rec && rec.dh && rec.sign && !rec.handoff ? { keyId: rec.keyId, dh: rec.dh, sign: rec.sign } : null;
  }).catch(function () { return null; });
}

// Seen envelope UUIDs (replay guard), as [[uuid, {id, seq}], ...].
function seenKey(user) { return "seen:" + String(user).toLowerCase(); }
function seen(user) {
  return get(seenKey(user)).then(function (s) { return Array.isArray(s) ? s : []; }).catch(function () { return []; });
}
function saveSeen(user, entries) {
  return put(seenKey(user), entries).catch(function () {});
}

root.Keystore = { save: save, load: load, forget: forget, pins: pins, savePins: savePins, peek: peek, seen: seen, saveSeen: saveSeen };
})(typeof self !== "undefined" ? self : this);

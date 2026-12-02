// End-to-end encryption for hytte: one key per encrypted conversation.
//
// Everyone who knows a channel's passphrase derives the same AES-256-GCM key
// with PBKDF2-SHA256 and the channel's random salt (stored on the server; a
// salt isn't secret). Message bodies are encrypted in the browser; the server
// only stores and relays "ENC:<base64(iv|ciphertext)>".
//
// Each channel also stores a "check": a known string encrypted with its key.
// It lets the browser reject a wrong passphrase even in an empty channel.
//
// Where a key is kept is the user's choice when unlocking:
//   "memory"  this page only; gone on reload
//   "session" this tab (sessionStorage, raw key bytes); gone when it closes
//   "device"  this browser profile (IndexedDB, a non-extractable CryptoKey),
//             so the service worker can decrypt notifications and the device
//             can keep a search index. Removed with "forget" and on logout.
//
// Channels migrated from hytte's single-room E2E have no salt; they use the
// old fixed salt so existing history stays readable.
(function () {
"use strict";

var PREFIX = "ENC:";
var ITERATIONS = 600000;
var LEGACY_SALT = new TextEncoder().encode("hytte/e2e/v1");
var LEGACY_STORAGE_KEY = "hytte-e2e-key";
var CHECK_TEXT = "hytte-check-v1";
var IDB_NAME = "hytte-e2e";
var IDB_STORE = "keys";

var keys = new Map(); // channel id -> { key: CryptoKey, mode: string }

function storageKey(id) { return "hytte-e2e-key:" + id; }

function bytesToB64(bytes) {
  var s = "";
  var CHUNK = 0x8000; // avoid call-stack limits on large (image) messages
  for (var i = 0; i < bytes.length; i += CHUNK) {
    s += String.fromCharCode.apply(null, bytes.subarray(i, i + CHUNK));
  }
  return btoa(s);
}

function b64ToBytes(b64) {
  var s = atob(b64);
  var out = new Uint8Array(s.length);
  for (var i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
  return out;
}

function importRaw(raw) {
  return crypto.subtle.importKey("raw", raw, { name: "AES-GCM" }, false, ["encrypt", "decrypt"]);
}

function saltBytes(saltB64) {
  return saltB64 ? b64ToBytes(saltB64) : LEGACY_SALT;
}

// derive(passphrase, saltB64) -> Promise<{ key, raw }>
function derive(passphrase, saltB64) {
  return crypto.subtle
    .importKey("raw", new TextEncoder().encode(passphrase), "PBKDF2", false, ["deriveBits"])
    .then(function (base) {
      return crypto.subtle.deriveBits(
        { name: "PBKDF2", salt: saltBytes(saltB64), iterations: ITERATIONS, hash: "SHA-256" },
        base,
        256
      );
    })
    .then(function (bits) {
      var raw = new Uint8Array(bits);
      return importRaw(raw).then(function (key) { return { key: key, raw: raw }; });
    });
}

function isEncrypted(s) {
  return typeof s === "string" && s.indexOf(PREFIX) === 0;
}

// encrypt(key, plaintext) -> Promise<"ENC:...">
function encrypt(key, plaintext) {
  var iv = crypto.getRandomValues(new Uint8Array(12));
  return crypto.subtle
    .encrypt({ name: "AES-GCM", iv: iv }, key, new TextEncoder().encode(plaintext))
    .then(function (ct) {
      var ctBytes = new Uint8Array(ct);
      var out = new Uint8Array(iv.length + ctBytes.length);
      out.set(iv, 0);
      out.set(ctBytes, iv.length);
      return PREFIX + bytesToB64(out);
    });
}

// decrypt(key, encoded) -> Promise<string|null>; null on a wrong key or
// malformed input (GCM authentication fails).
function decrypt(key, encoded) {
  if (!key || !isEncrypted(encoded)) return Promise.resolve(null);
  var data;
  try {
    data = b64ToBytes(encoded.slice(PREFIX.length));
  } catch (_) {
    return Promise.resolve(null);
  }
  if (data.length < 12 + 16) return Promise.resolve(null);
  return crypto.subtle
    .decrypt({ name: "AES-GCM", iv: data.subarray(0, 12) }, key, data.subarray(12))
    .then(function (pt) { return new TextDecoder().decode(pt); })
    .catch(function () { return null; });
}

function makeCheck(key) { return encrypt(key, CHECK_TEXT); }

function verify(key, check) {
  return decrypt(key, check).then(function (p) { return p === CHECK_TEXT; });
}

// newSecret(passphrase) -> Promise<{ key, raw, salt, check }> for a new channel.
function newSecret(passphrase) {
  var salt = bytesToB64(crypto.getRandomValues(new Uint8Array(16)));
  return derive(passphrase, salt).then(function (res) {
    return makeCheck(res.key).then(function (check) {
      return { key: res.key, raw: res.raw, salt: salt, check: check };
    });
  });
}

// ── IndexedDB (mode "device") ─────────────────────────────────────────────

function idb() {
  return new Promise(function (resolve, reject) {
    if (!window.indexedDB) return reject(new Error("IndexedDB unavailable"));
    var req = indexedDB.open(IDB_NAME, 1);
    req.onupgradeneeded = function () { req.result.createObjectStore(IDB_STORE); };
    req.onsuccess = function () { resolve(req.result); };
    req.onerror = function () { reject(req.error); };
  });
}

function idbRun(mode, fn) {
  return idb().then(function (db) {
    return new Promise(function (resolve, reject) {
      var tx = db.transaction(IDB_STORE, mode);
      var res = fn(tx.objectStore(IDB_STORE));
      tx.oncomplete = function () { db.close(); resolve(res && res.result); };
      tx.onerror = function () { db.close(); reject(tx.error); };
    });
  });
}

function idbGet(id) { return idbRun("readonly", function (s) { return s.get(id); }).catch(function () { return null; }); }
function idbPut(id, key) { return idbRun("readwrite", function (s) { s.put({ key: key }, id); }); }
function idbDel(id) { return idbRun("readwrite", function (s) { s.delete(id); }).catch(function () {}); }
function idbClear() { return idbRun("readwrite", function (s) { s.clear(); }).catch(function () {}); }

// ── Key state per channel ─────────────────────────────────────────────────

function hasKey(id) { return keys.has(id); }
function getKey(id) { var k = keys.get(id); return k ? k.key : null; }
function modeOf(id) { var k = keys.get(id); return k ? k.mode : null; }

function sessionSet(id, raw) {
  try { sessionStorage.setItem(storageKey(id), bytesToB64(raw)); } catch (_) { /* unavailable */ }
}
function sessionDel(id) {
  try { sessionStorage.removeItem(storageKey(id)); } catch (_) { /* unavailable */ }
}

// adopt(id, key, raw, mode) keeps a key in the chosen place.
function adopt(id, key, raw, mode) {
  keys.set(id, { key: key, mode: mode });
  sessionDel(id);
  var p = idbDel(id);
  if (mode === "session") sessionSet(id, raw);
  if (mode === "device") p = p.then(function () { return idbPut(id, key); });
  return p.then(function () { return key; });
}

// unlock(ch, passphrase, mode, candidates) -> Promise<{ key, check }>.
// With a check value the passphrase must match it. A channel without one
// (legacy) is checked against existing ciphertexts instead; then the result
// carries a fresh check for the caller to store on the server.
function unlock(ch, passphrase, mode, candidates) {
  return derive(passphrase, ch.salt).then(function (res) {
    var ok;
    if (ch.check) {
      ok = verify(res.key, ch.check);
    } else {
      var sample = (candidates || []).filter(isEncrypted).slice(-5);
      ok = sample.length
        ? Promise.all(sample.map(function (c) { return decrypt(res.key, c); }))
            .then(function (out) { return out.some(function (p) { return p !== null; }); })
        : Promise.resolve(true);
    }
    return ok.then(function (good) {
      if (!good) throw new Error("Wrong passphrase");
      return adopt(ch.id, res.key, res.raw, mode).then(function () {
        if (ch.check) return { key: res.key, check: null };
        return makeCheck(res.key).then(function (check) { return { key: res.key, check: check }; });
      });
    });
  });
}

// restore(ch) -> Promise<boolean>: finds a key kept for this channel in this
// tab or on this device. The old single-room key is taken over for the
// legacy #general.
function restore(ch) {
  if (keys.has(ch.id)) return Promise.resolve(true);
  var b64 = null;
  try { b64 = sessionStorage.getItem(storageKey(ch.id)); } catch (_) { /* ignore */ }
  var legacy = false;
  if (!b64 && !ch.salt) {
    try { b64 = sessionStorage.getItem(LEGACY_STORAGE_KEY); legacy = !!b64; } catch (_) { /* ignore */ }
  }
  var accept = function (key, mode) {
    var ok = ch.check ? verify(key, ch.check) : Promise.resolve(true);
    return ok.then(function (good) {
      if (!good) return false;
      keys.set(ch.id, { key: key, mode: mode });
      return true;
    });
  };
  if (b64) {
    var raw = b64ToBytes(b64);
    return importRaw(raw).then(function (key) {
      return accept(key, "session").then(function (ok) {
        if (ok && legacy) {
          sessionSet(ch.id, raw);
          try { sessionStorage.removeItem(LEGACY_STORAGE_KEY); } catch (_) { /* ignore */ }
        }
        return ok;
      });
    }).catch(function () { return false; });
  }
  return idbGet(ch.id).then(function (rec) {
    return rec && rec.key ? accept(rec.key, "device") : false;
  });
}

function forget(id) {
  keys.delete(id);
  sessionDel(id);
  return idbDel(id);
}

// forgetAll wipes every key this browser holds (logout).
function forgetAll() {
  keys.clear();
  try {
    for (var i = sessionStorage.length - 1; i >= 0; i--) {
      var k = sessionStorage.key(i);
      if (k && k.indexOf("hytte-e2e-key") === 0) sessionStorage.removeItem(k);
    }
  } catch (_) { /* ignore */ }
  return idbClear();
}

window.E2E = {
  supported: !!(window.crypto && crypto.subtle),
  isEncrypted: isEncrypted,
  encrypt: encrypt,
  decrypt: decrypt,
  newSecret: newSecret,
  verify: verify,
  unlock: unlock,
  adopt: adopt,
  restore: restore,
  hasKey: hasKey,
  getKey: getKey,
  modeOf: modeOf,
  forget: forget,
  forgetAll: forgetAll,
};
})();

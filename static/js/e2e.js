// End-to-end encryption for hytte (shared room passphrase).
//
// Everyone who knows the passphrase derives the same AES-256-GCM key with
// PBKDF2-SHA256. Message bodies are encrypted in the browser before they are
// sent; the server only ever stores and relays "ENC:<base64(iv|ciphertext)>".
//
// The CryptoKey lives in this module only and is non-extractable. The
// passphrase itself is never stored. If the user ticks "remember for this
// tab", the derived key bytes are kept in sessionStorage (scoped to the tab,
// cleared when it closes) so a reload doesn't re-run 600k PBKDF2 iterations.
(function () {
"use strict";

var PREFIX = "ENC:";
var ITERATIONS = 600000;
// A fixed salt is deliberate: every member must derive the same key from the
// same passphrase without any server-side coordination.
var SALT = new TextEncoder().encode("hytte/e2e/v1");
var STORAGE_KEY = "hytte-e2e-key";

var currentKey = null;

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

// deriveKey(passphrase) -> Promise<{ key: CryptoKey, raw: Uint8Array }>
function deriveKey(passphrase) {
  var enc = new TextEncoder();
  return crypto.subtle
    .importKey("raw", enc.encode(passphrase), "PBKDF2", false, ["deriveBits"])
    .then(function (base) {
      return crypto.subtle.deriveBits(
        { name: "PBKDF2", salt: SALT, iterations: ITERATIONS, hash: "SHA-256" },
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

// encryptMessage(key, plaintext) -> Promise<"ENC:...">
function encryptMessage(key, plaintext) {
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

// decryptMessage(key, encoded) -> Promise<string|null>; null on wrong key or
// malformed input (GCM authentication fails).
function decryptMessage(key, encoded) {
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

// ── Module key state ──────────────────────────────────────────────────────

function hasKey() { return currentKey !== null; }
function getKey() { return currentKey; }

// unlock(passphrase, remember) -> Promise<CryptoKey>; sets the module key.
// candidates are existing ciphertexts used to check the passphrase: if any are
// given and none decrypt, the promise rejects instead of accepting a wrong key.
function unlock(passphrase, remember, candidates) {
  return deriveKey(passphrase).then(function (res) {
    var sample = (candidates || []).filter(isEncrypted).slice(-5);
    var check = sample.length
      ? Promise.all(sample.map(function (c) { return decryptMessage(res.key, c); }))
          .then(function (out) { return out.some(function (p) { return p !== null; }); })
      : Promise.resolve(true);
    return check.then(function (ok) {
      if (!ok) throw new Error("Wrong passphrase — it doesn't decrypt existing messages");
      currentKey = res.key;
      try {
        if (remember) sessionStorage.setItem(STORAGE_KEY, bytesToB64(res.raw));
        else sessionStorage.removeItem(STORAGE_KEY);
      } catch (_) { /* storage unavailable */ }
      return res.key;
    });
  });
}

// restore() -> Promise<boolean>; re-imports a key remembered for this tab.
function restore() {
  var b64 = null;
  try { b64 = sessionStorage.getItem(STORAGE_KEY); } catch (_) { /* ignore */ }
  if (!b64) return Promise.resolve(false);
  return importRaw(b64ToBytes(b64))
    .then(function (key) { currentKey = key; return true; })
    .catch(function () { return false; });
}

function lock() {
  currentKey = null;
  try { sessionStorage.removeItem(STORAGE_KEY); } catch (_) { /* ignore */ }
}

window.E2E = {
  supported: !!(window.crypto && crypto.subtle),
  deriveKey: deriveKey,
  encryptMessage: encryptMessage,
  decryptMessage: decryptMessage,
  isEncrypted: isEncrypted,
  hasKey: hasKey,
  getKey: getKey,
  unlock: unlock,
  restore: restore,
  lock: lock,
};
})();

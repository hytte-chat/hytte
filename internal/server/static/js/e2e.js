// hytte end-to-end encryption: the crypto core. Pure functions over WebCrypto,
// no DOM, no storage, so the same file runs in the browser and under
// `node --test` (see e2e.test.mjs).
//
// Accounts
//   The password never leaves the browser. Argon2id(password, salt) gives a
//   master key; HKDF splits it into an auth key (sent as the login secret,
//   the server stores only a bcrypt of it) and a wrap key (AES-GCM, never
//   sent). The user's private keys (X25519 for key agreement, Ed25519 for
//   signatures) travel to the server only wrapped by the wrap key, or by an
//   optional recovery key.
//
// Channel keys
//   Every conversation has random 256-bit keys, one per epoch (a new epoch
//   starts when someone leaves). A member wraps a key for another member with
//   X25519(own private, their public) -> HKDF -> AES-GCM, bound to the
//   channel, epoch and both identity key IDs.
//
// Messages
//   "E2:" + base64(JSON {v:2, e, k, iv, ct, sig}). ct is AES-GCM over a JSON
//   payload with AAD "hytte/msg/v1|channel|epoch|parent|senderKey", so a
//   ciphertext can't be moved to another channel, thread or author. sig is
//   the sender's Ed25519 signature over AAD, IV and ciphertext.
//
// Reactions: tag = HMAC(channel key, message id, emoji), so equal emoji group
// on the server without it learning which; the emoji itself is encrypted.
// Files: encrypted with a fresh random key that travels in the message.
(function (root) {
"use strict";

var subtle = root.crypto && root.crypto.subtle;
var te = new TextEncoder();
var td = new TextDecoder();

var PREFIX = "E2:";
var MIN_KDF = { m: 19456, t: 2 }; // refuse weaker parameters from a server
var DEFAULT_KDF = { alg: "argon2id", m: 65536, t: 3, p: 1 };

// ── Encoding ──────────────────────────────────────────────────────────────

function b64(bytes) {
  bytes = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  var s = "";
  for (var i = 0; i < bytes.length; i += 0x8000) {
    s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
  }
  return btoa(s);
}

function unb64(s) {
  var bin = atob(s);
  var out = new Uint8Array(bin.length);
  for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function concat() {
  var n = 0, i;
  for (i = 0; i < arguments.length; i++) n += arguments[i].length;
  var out = new Uint8Array(n), off = 0;
  for (i = 0; i < arguments.length; i++) { out.set(arguments[i], off); off += arguments[i].length; }
  return out;
}

function random(n) { return root.crypto.getRandomValues(new Uint8Array(n)); }

// ── Symmetric helpers ─────────────────────────────────────────────────────

function hkdfBits(ikm, info, bits) {
  return subtle.importKey("raw", ikm, "HKDF", false, ["deriveBits"]).then(function (k) {
    return subtle.deriveBits({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: te.encode(info) }, k, bits || 256);
  }).then(function (b) { return new Uint8Array(b); });
}

function aesKey(raw, usages) {
  return subtle.importKey("raw", raw, { name: "AES-GCM" }, false, usages || ["encrypt", "decrypt"]);
}

// seal -> iv(12) || ciphertext+tag
function seal(key, plain, aad) {
  var iv = random(12);
  var p = { name: "AES-GCM", iv: iv };
  if (aad) p.additionalData = te.encode(aad);
  return subtle.encrypt(p, key, plain).then(function (ct) { return concat(iv, new Uint8Array(ct)); });
}

// open rejects on a wrong key or tampered data.
function open(key, data, aad) {
  if (data.length < 12 + 16) return Promise.reject(new Error("ciphertext too short"));
  var p = { name: "AES-GCM", iv: data.subarray(0, 12) };
  if (aad) p.additionalData = te.encode(aad);
  return subtle.decrypt(p, key, data.subarray(12)).then(function (b) { return new Uint8Array(b); });
}

// ── Accounts ──────────────────────────────────────────────────────────────

function checkKDF(kdf) {
  if (!kdf || kdf.alg !== "argon2id" || !(kdf.m >= MIN_KDF.m) || !(kdf.t >= MIN_KDF.t) ||
      !(kdf.p >= 1 && kdf.p <= 8) || kdf.m > 1048576 || kdf.t > 20) {
    throw new Error("The server asked for unsafe password settings; refusing to log in.");
  }
}

function argon2(password, salt, kdf) {
  var hw = root.hashwasm;
  if (!hw || !hw.argon2id) return Promise.reject(new Error("Argon2 is not loaded"));
  return hw.argon2id({
    password: password, salt: salt, parallelism: kdf.p, iterations: kdf.t,
    memorySize: kdf.m, hashLength: 32, outputType: "binary",
  });
}

// deriveAccount(password, saltB64, kdf) -> { auth (base64), wrapKey }
function deriveAccount(password, saltB64, kdf) {
  return Promise.resolve().then(function () {
    checkKDF(kdf);
    return argon2(password, unb64(saltB64), kdf);
  }).then(function (master) {
    return Promise.all([hkdfBits(master, "hytte/auth/v1"), hkdfBits(master, "hytte/wrap/v1")]);
  }).then(function (r) {
    return aesKey(r[1]).then(function (wrapKey) { return { auth: b64(r[0]), wrapKey: wrapKey }; });
  });
}

function newSalt() { return b64(random(16)); }

// generateIdentity -> { priv: { dh, sign } (PKCS#8 bytes), pubDH, pubSign (base64 raw) }
function generateIdentity() {
  return Promise.all([
    subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]),
    subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"]),
  ]).then(function (pairs) {
    return Promise.all([
      subtle.exportKey("pkcs8", pairs[0].privateKey),
      subtle.exportKey("pkcs8", pairs[1].privateKey),
      subtle.exportKey("raw", pairs[0].publicKey),
      subtle.exportKey("raw", pairs[1].publicKey),
    ]);
  }).then(function (k) {
    return {
      priv: { dh: new Uint8Array(k[0]), sign: new Uint8Array(k[1]) },
      pubDH: b64(k[2]),
      pubSign: b64(k[3]),
    };
  });
}

function bundleAAD(username) { return "hytte/bundle/v1|" + String(username).toLowerCase(); }

// wrapBundle(wrapKey, priv, username) -> opaque string for the server
function wrapBundle(wrapKey, priv, username) {
  var plain = te.encode(JSON.stringify({ v: 1, dh: b64(priv.dh), sign: b64(priv.sign) }));
  return seal(wrapKey, plain, bundleAAD(username)).then(function (data) {
    return JSON.stringify({ v: 1, data: b64(data) });
  });
}

// unwrapBundle(wrapKey, bundle, username) -> priv { dh, sign } (PKCS#8 bytes);
// rejects on a wrong password.
function unwrapBundle(wrapKey, bundle, username) {
  return Promise.resolve().then(function () {
    var b = JSON.parse(bundle);
    if (b.v !== 1) throw new Error("unknown key bundle version");
    return open(wrapKey, unb64(b.data), bundleAAD(username));
  }).then(function (plain) {
    var p = JSON.parse(td.decode(plain));
    return { dh: unb64(p.dh), sign: unb64(p.sign) };
  });
}

// importIdentity(priv) -> { dh, sign } non-extractable CryptoKeys for use and storage
function importIdentity(priv) {
  return Promise.all([
    subtle.importKey("pkcs8", priv.dh, { name: "X25519" }, false, ["deriveBits"]),
    subtle.importKey("pkcs8", priv.sign, { name: "Ed25519" }, false, ["sign"]),
  ]).then(function (k) { return { dh: k[0], sign: k[1] }; });
}

// publicOf(priv) -> { pubDH, pubSign }: the public halves, to check that a
// recovered bundle matches the identity on record.
function publicOf(priv) {
  return Promise.all([
    subtle.importKey("pkcs8", priv.dh, { name: "X25519" }, true, ["deriveBits"]),
    subtle.importKey("pkcs8", priv.sign, { name: "Ed25519" }, true, ["sign"]),
  ]).then(function (k) {
    return Promise.all([subtle.exportKey("jwk", k[0]), subtle.exportKey("jwk", k[1])]);
  }).then(function (j) {
    var fromJwk = function (x) { return b64(unb64(x.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((x.length + 3) % 4))); };
    return { pubDH: fromJwk(j[0].x), pubSign: fromJwk(j[1].x) };
  });
}

// accountFor builds what /auth/register, /auth/setup and a password change
// send: salt, KDF, auth key, wrapped bundle and public keys.
function accountFor(username, password, identity, kdf) {
  kdf = kdf || DEFAULT_KDF;
  var salt = newSalt();
  return deriveAccount(password, salt, kdf).then(function (acc) {
    return wrapBundle(acc.wrapKey, identity.priv, username).then(function (bundle) {
      return { salt: salt, kdf: kdf, auth: acc.auth, bundle: bundle, pubDH: identity.pubDH, pubSign: identity.pubSign };
    });
  });
}

// ── Recovery key ──────────────────────────────────────────────────────────

var B32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

function newRecoveryKey() {
  var bytes = random(32), bits = 0, val = 0, out = "";
  for (var i = 0; i < bytes.length; i++) {
    val = (val << 8) | bytes[i];
    bits += 8;
    while (bits >= 5) { out += B32[(val >>> (bits - 5)) & 31]; bits -= 5; }
  }
  if (bits > 0) out += B32[(val << (5 - bits)) & 31];
  return out.match(/.{1,4}/g).join("-");
}

function parseRecoveryKey(s) {
  var clean = String(s).toUpperCase().replace(/[^A-Z2-7]/g, "");
  if (clean.length !== 52) throw new Error("A recovery key has 52 letters and digits");
  var bits = 0, val = 0, out = [];
  for (var i = 0; i < clean.length; i++) {
    val = (val << 5) | B32.indexOf(clean[i]);
    bits += 5;
    if (bits >= 8) { out.push((val >>> (bits - 8)) & 255); bits -= 8; }
  }
  return new Uint8Array(out.slice(0, 32));
}

function recoveryWrapKey(recoveryKey) {
  return Promise.resolve().then(function () {
    return hkdfBits(parseRecoveryKey(recoveryKey), "hytte/recovery/v1");
  }).then(aesKey);
}

// prfWrapKey turns a passkey's WebAuthn PRF output (32 secret bytes only
// that authenticator can produce) into the key that wraps a copy of the
// private-key bundle, so a passkey sign-in can unlock it without the password.
function prfWrapKey(prfOutput) {
  return Promise.resolve().then(function () {
    var b = new Uint8Array(prfOutput);
    if (b.length < 32) throw new Error("PRF output too short");
    return hkdfBits(b, "hytte/prf/v1");
  }).then(aesKey);
}

// ── Channel keys ──────────────────────────────────────────────────────────

function newChannelKey() { return random(32); }

// channelKeyCommit(raw, channel, epoch) -> base64: a public commitment to one
// epoch's key (M-5), matching e2e.ChannelKeyCommit in Go.
function channelKeyCommit(raw, channel, epoch) {
  return hkdfBits(raw, "hytte/chkey-commit/v1|" + channel + "|" + epoch, 256).then(b64);
}

// channelKey(raw) -> { raw, aes, react } ready to use
function channelKey(raw) {
  return Promise.all([
    aesKey(raw),
    hkdfBits(raw, "hytte/react/v1").then(function (k) {
      return subtle.importKey("raw", k, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    }),
  ]).then(function (k) { return { raw: raw, aes: k[0], react: k[1] }; });
}

function wrapInfo(ctx) {
  return "hytte/chkey/v1|" + ctx.channel + "|" + ctx.epoch + "|" + ctx.sender + "|" + ctx.recipient;
}

function sharedKey(myDH, theirPubB64, info) {
  return subtle.importKey("raw", unb64(theirPubB64), { name: "X25519" }, false, []).then(function (pub) {
    return subtle.deriveBits({ name: "X25519", public: pub }, myDH, 256);
  }).then(function (shared) {
    return hkdfBits(new Uint8Array(shared), info);
  }).then(aesKey);
}

// wrapChannelKey(myDH, recipientPubDH, raw, ctx {channel, epoch, sender, recipient}) -> base64
function wrapChannelKey(myDH, recipientPub, raw, ctx) {
  var info = wrapInfo(ctx);
  return sharedKey(myDH, recipientPub, info).then(function (k) { return seal(k, raw, info); }).then(b64);
}

// unwrapChannelKey(myDH, senderPubDH, wrapped, ctx) -> raw 32 bytes
function unwrapChannelKey(myDH, senderPub, wrapped, ctx) {
  var info = wrapInfo(ctx);
  return sharedKey(myDH, senderPub, info).then(function (k) { return open(k, unb64(wrapped), info); });
}

// ── Sealed to oneself ─────────────────────────────────────────────────────
//
// Private settings (notification keywords) are stored on the server sealed
// to the user's own identity: X25519 with one's own public key gives a
// secret only the holder of the private key can compute.
//   "S1:" keyId ":" base64(iv || ciphertext)

function selfKey(myDH, myPub, keyId, purpose) {
  return sharedKey(myDH, myPub, "hytte/self/v1|" + purpose + "|" + keyId);
}

function sealForSelf(myDH, myPub, keyId, purpose, text) {
  return selfKey(myDH, myPub, keyId, purpose).then(function (k) {
    return seal(k, te.encode(text), purpose);
  }).then(function (ct) { return "S1:" + keyId + ":" + b64(ct); });
}

// openForSelf rejects for another identity (e.g. after a password reset
// made new keys) or tampered data.
function openForSelf(myDH, myPub, keyId, purpose, sealed) {
  var m = /^S1:(\d+):(.+)$/.exec(sealed || "");
  if (!m || Number(m[1]) !== Number(keyId)) return Promise.reject(new Error("sealed for another key"));
  return selfKey(myDH, myPub, keyId, purpose).then(function (k) {
    return open(k, unb64(m[2]), purpose);
  }).then(function (b) { return td.decode(b); });
}

// ── Sealed notes (1.3) ────────────────────────────────────────────────────
//
// A short message for one identity, signed by its sender, that the server
// relays but can't read or forge (bot commands, button clicks, ephemeral
// bot replies). Same format as pkg/e2e/sealto.go:
//   "T1:" recipientKeyId ":" base64(ephemeralPub(32) || iv(12) || ct)
// key = HKDF(X25519(eph, recipient), "hytte/sealto/v1|ctx|recipient|ephPub"),
// plaintext {"k": senderKeyId, "b": body, "s": Ed25519 signature over
// "hytte/sealto-sig/v1|ctx|recipient|sender|body"}.

function sealInfo(context, recipientKeyId, ephPub) {
  return "hytte/sealto/v1|" + context + "|" + recipientKeyId + "|" + ephPub;
}

function sealSigInput(context, recipientKeyId, senderKeyId, body) {
  return te.encode("hytte/sealto-sig/v1|" + context + "|" + recipientKeyId + "|" + senderKeyId + "|" + body);
}

// sealTo(sender {sign, keyId}, recipientPubDH, recipientKeyId, context, body) -> "T1:…"
function sealTo(sender, recipientPub, recipientKeyId, context, body) {
  if (!sender || !(sender.keyId > 0) || !(recipientKeyId > 0)) return Promise.reject(new Error("bad sealed note"));
  return subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]).then(function (eph) {
    return subtle.exportKey("raw", eph.publicKey).then(function (pubBuf) {
      var ephPub = new Uint8Array(pubBuf);
      var info = sealInfo(context, recipientKeyId, b64(ephPub));
      return Promise.all([
        sharedKey(eph.privateKey, recipientPub, info),
        subtle.sign({ name: "Ed25519" }, sender.sign, sealSigInput(context, recipientKeyId, sender.keyId, body)),
      ]).then(function (r) {
        var plain = te.encode(JSON.stringify({ k: sender.keyId, b: body, s: b64(new Uint8Array(r[1])) }));
        return seal(r[0], plain, info);
      }).then(function (ct) { return "T1:" + recipientKeyId + ":" + b64(concat(ephPub, ct)); });
    });
  });
}

// openSealed(myDH, myKeyId, context, sealed) -> { senderKey, body, verify(signPub) -> Promise<bool> }.
// Trust body only once verify resolves true for the sender's pinned key.
function openSealed(myDH, myKeyId, context, sealed) {
  var m = /^T1:(\d+):([A-Za-z0-9+/]+={0,2})$/.exec(typeof sealed === "string" && sealed.length <= 65536 ? sealed : "");
  if (!m) return Promise.reject(new Error("not a sealed note"));
  if (Number(m[1]) !== Number(myKeyId)) return Promise.reject(new Error("sealed for another key"));
  var raw = unb64(m[2]);
  if (raw.length < 32 + 12 + 16) return Promise.reject(new Error("not a sealed note"));
  var ephPub = b64(raw.subarray(0, 32));
  var info = sealInfo(context, myKeyId, ephPub);
  return sharedKey(myDH, ephPub, info).then(function (k) {
    return open(k, raw.subarray(32), info);
  }).then(function (plain) {
    var p = JSON.parse(td.decode(plain));
    if (!p || !(p.k > 0) || typeof p.b !== "string" || typeof p.s !== "string") throw new Error("not a sealed note");
    return {
      senderKey: p.k,
      body: p.b,
      verify: function (signPub) {
        if (!signPub) return Promise.resolve(false);
        return subtle.importKey("raw", unb64(signPub), { name: "Ed25519" }, false, ["verify"]).then(function (pub) {
          return subtle.verify({ name: "Ed25519" }, pub, unb64(p.s), sealSigInput(context, myKeyId, p.k, p.b));
        }).catch(function () { return false; });
      },
    };
  });
}

// ── Messages ──────────────────────────────────────────────────────────────

function msgAAD(channel, epoch, parent, senderKey) {
  return "hytte/msg/v1|" + channel + "|" + epoch + "|" + (parent || 0) + "|" + senderKey;
}

// msgAADv2 binds a client-generated message UUID and monotonic edit counter
// so a malicious server cannot replay, duplicate, or roll back edits (HYT-19).
function msgAADv2(channel, epoch, parent, senderKey, uuid, seq) {
  return "hytte/msg/v2|" + channel + "|" + epoch + "|" + (parent || 0) + "|" + senderKey + "|" + uuid + "|" + (seq || 0);
}

function newUUID() {
  if (root.crypto && typeof root.crypto.randomUUID === "function") return root.crypto.randomUUID();
  var b = random(16);
  var hex = "";
  for (var i = 0; i < b.length; i++) hex += (b[i] < 16 ? "0" : "") + b[i].toString(16);
  return hex;
}

function signed(aad, iv, ct) { return concat(te.encode(aad), new Uint8Array([0]), iv, ct); }

// encryptMessage(o) -> "E2:..." with o = { key (channelKey), signKey, channel,
// epoch, parent, senderKey, payload (object), uuid? (edit), seq? (edit) }
function encryptMessage(o) {
  var uuid = o.uuid || newUUID();
  var seq = o.seq || 0;
  var aad = msgAADv2(o.channel, o.epoch, o.parent, o.senderKey, uuid, seq);
  var iv = random(12);
  return subtle.encrypt({ name: "AES-GCM", iv: iv, additionalData: te.encode(aad) }, o.key.aes,
    te.encode(JSON.stringify(o.payload))).then(function (ctBuf) {
    var ct = new Uint8Array(ctBuf);
    return subtle.sign({ name: "Ed25519" }, o.signKey, signed(aad, iv, ct)).then(function (sig) {
      var env = { v: 3, e: o.epoch, k: o.senderKey, u: uuid, q: seq, iv: b64(iv), ct: b64(ct), sig: b64(sig) };
      return PREFIX + b64(te.encode(JSON.stringify(env)));
    });
  });
}

// parseEnvelope(content) -> { v, e, k, u?, q?, iv, ct, sig } or null
function parseEnvelope(content) {
  if (typeof content !== "string" || content.indexOf(PREFIX) !== 0) return null;
  try {
    var env = JSON.parse(td.decode(unb64(content.slice(PREFIX.length))));
    if ((env.v !== 2 && env.v !== 3) || !(env.e >= 1) || !(env.k >= 1) || !env.iv || !env.ct || !env.sig) return null;
    if (env.v === 3 && (typeof env.u !== "string" || !env.u || env.u.length > 64 || !Number.isInteger(env.q) || env.q < 0)) return null;
    return env;
  } catch (_) {
    return null;
  }
}

// decryptMessage(o) -> { payload, verified, uuid, seq } with o = { content, key
// (channelKey of the envelope's epoch), channel, parent, signPub (base64
// Ed25519 public key of the envelope's sender key, or null if unknown) }.
// Supports both v2 (historical) and v3 (UUID + editSeq bound, HYT-19).
function decryptMessage(o) {
  var env = parseEnvelope(o.content);
  if (!env) return Promise.reject(new Error("not an encrypted message"));
  var aad = env.v === 3
    ? msgAADv2(o.channel, env.e, o.parent, env.k, env.u, env.q)
    : msgAAD(o.channel, env.e, o.parent, env.k);
  var iv = unb64(env.iv), ct = unb64(env.ct);
  return subtle.decrypt({ name: "AES-GCM", iv: iv, additionalData: te.encode(aad) }, o.key.aes, ct).then(function (pt) {
    var payload = JSON.parse(td.decode(pt));
    var meta = { uuid: env.u || "", seq: env.q || 0 };
    if (!o.signPub) return { payload: payload, verified: false, uuid: meta.uuid, seq: meta.seq };
    return subtle.importKey("raw", unb64(o.signPub), { name: "Ed25519" }, false, ["verify"]).then(function (pub) {
      return subtle.verify({ name: "Ed25519" }, pub, unb64(env.sig), signed(aad, iv, ct));
    }).then(function (ok) { return { payload: payload, verified: ok, uuid: meta.uuid, seq: meta.seq }; }, function () {
      return { payload: payload, verified: false, uuid: meta.uuid, seq: meta.seq };
    });
  });
}

// ── Reactions ─────────────────────────────────────────────────────────────

function reactionTag(key, msgId, emoji) {
  return subtle.sign("HMAC", key.react, te.encode("hytte/react/v1|" + msgId + "|" + emoji)).then(function (mac) {
    return b64(new Uint8Array(mac).subarray(0, 16));
  });
}

function pollTag(key, msgId, optionId) {
  return subtle.sign("HMAC", key.react, te.encode("hytte/poll/v1|" + msgId + "|" + optionId)).then(function (mac) {
    return b64(new Uint8Array(mac).subarray(0, 16));
  });
}

function encryptReaction(key, msgId, emoji) {
  return seal(key.aes, te.encode(emoji), "hytte/react/v1|" + msgId).then(b64);
}

function decryptReaction(key, msgId, enc) {
  return open(key.aes, unb64(enc), "hytte/react/v1|" + msgId).then(function (b) { return td.decode(b); });
}

// ── Files ─────────────────────────────────────────────────────────────────

// encryptFile(bytes) -> { key (base64), data (Uint8Array iv||ct) }
function encryptFile(bytes) {
  var raw = random(32);
  return aesKey(raw).then(function (k) { return seal(k, new Uint8Array(bytes), "hytte/file/v1"); })
    .then(function (data) { return { key: b64(raw), data: data }; });
}

function decryptFile(keyB64, data) {
  return aesKey(unb64(keyB64)).then(function (k) { return open(k, new Uint8Array(data), "hytte/file/v1"); });
}

// ── Safety numbers ────────────────────────────────────────────────────────

// fingerprint: 30 digits for one user's identity (Signal-style: an iterated
// SHA-512 over the name and both public keys, 5 digits per 5 bytes).
function fingerprint(username, pubDH, pubSign) {
  var keys = concat(te.encode("hytte/safety/v1|" + String(username).toLowerCase() + "|"), unb64(pubDH), unb64(pubSign));
  var i = 0;
  var step = function (h) {
    if (i++ >= 5200) return Promise.resolve(h);
    return subtle.digest("SHA-512", concat(h, keys)).then(function (d) { return step(new Uint8Array(d)); });
  };
  return step(new Uint8Array(0)).then(function (h) {
    var out = "";
    for (var c = 0; c < 6; c++) {
      var n = 0;
      for (var j = 0; j < 5; j++) n = n * 256 + h[c * 5 + j];
      out += String(n % 100000).padStart(5, "0");
    }
    return out;
  });
}

// safetyNumber(a, b) with a/b = { name, dh, sign } -> 60 digits in 12 groups,
// the same on both sides.
function safetyNumber(a, b) {
  var pair = [a, b].sort(function (x, y) { return x.name.toLowerCase() < y.name.toLowerCase() ? -1 : 1; });
  return Promise.all(pair.map(function (u) { return fingerprint(u.name, u.dh, u.sign); })).then(function (f) {
    return (f[0] + f[1]).match(/.{5}/g).join(" ");
  });
}

// signSetupPoP proves possession of the existing Ed25519 identity key during
// recovery-key account setup (HYT-07).
function signSetupPoP(signPriv, token) {
  return subtle.sign("Ed25519", signPriv, te.encode("hytte/setup-pop/v1|" + token))
    .then(function (sig) { return b64(new Uint8Array(sig)); });
}

var api = {
  supported: !!(subtle && root.crypto.getRandomValues),
  DEFAULT_KDF: DEFAULT_KDF,
  b64: b64,
  unb64: unb64,
  deriveAccount: deriveAccount,
  newSalt: newSalt,
  generateIdentity: generateIdentity,
  wrapBundle: wrapBundle,
  unwrapBundle: unwrapBundle,
  importIdentity: importIdentity,
  publicOf: publicOf,
  accountFor: accountFor,
  signSetupPoP: signSetupPoP,
  newRecoveryKey: newRecoveryKey,
  parseRecoveryKey: parseRecoveryKey,
  recoveryWrapKey: recoveryWrapKey,
  prfWrapKey: prfWrapKey,
  sealForSelf: sealForSelf,
  openForSelf: openForSelf,
  sealTo: sealTo,
  openSealed: openSealed,
  // selfKey + sealBytes/openBytes: data only this identity can open (the
  // on-device search index, Phase 11).
  selfKey: selfKey,
  sealBytes: seal,
  openBytes: open,
  newChannelKey: newChannelKey,
  channelKey: channelKey,
  channelKeyCommit: channelKeyCommit,
  wrapChannelKey: wrapChannelKey,
  unwrapChannelKey: unwrapChannelKey,
  encryptMessage: encryptMessage,
  parseEnvelope: parseEnvelope,
  decryptMessage: decryptMessage,
  reactionTag: reactionTag,
  pollTag: pollTag,
  encryptReaction: encryptReaction,
  decryptReaction: decryptReaction,
  encryptFile: encryptFile,
  decryptFile: decryptFile,
  fingerprint: fingerprint,
  safetyNumber: safetyNumber,
};

root.E2E = api;
if (typeof module === "object" && module.exports) module.exports = api;
})(typeof globalThis !== "undefined" ? globalThis : this);

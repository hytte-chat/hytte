// Identity-key pins (trust on first use), shared by the app and the service
// worker. No DOM, no network, no storage: callers load/save pins through
// Keystore.pins/savePins.
//
// A pin (v2) records the bytes of every identity key ever trusted for a user
// (H-2/H-3), so a server or database attacker can neither swap the bytes
// behind a pinned key ID nor slip in an extra "historic" key:
//
//   { v: 2,
//     keys: { "<id>": { dh, sign, untrusted? } },  // untrusted: remembered, never trusted
//     cur: "<dh>|<sign>",                          // the approved current key
//     verified: "<dh>|<sign>" | "",                // safety number checked for these bytes
//     changed: bool }                              // unapproved change pending
//
// Legacy pins ({ keys: [id...], verified: id, changed?: id }) only knew key
// IDs; they are migrated on first sight, and their "verified" state is
// cleared because it was never bound to key bytes.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.Pins = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  function tag(k) { return k ? String(k.dh) + "|" + String(k.sign) : ""; }
  function same(a, b) { return !!(a && b && a.dh === b.dh && a.sign === b.sign); }
  function current(keys) { return keys && keys.length ? keys[keys.length - 1] : null; }

  function fresh(keys) {
    var p = { v: 2, keys: {}, cur: tag(current(keys)), verified: "", changed: false };
    keys.forEach(function (k) { p.keys[k.id] = { dh: k.dh, sign: k.sign }; });
    return p;
  }

  function migrate(old, keys) {
    var ids = Array.isArray(old.keys) ? old.keys : [];
    var p = { v: 2, keys: {}, cur: "", verified: "", changed: !!old.changed };
    keys.forEach(function (k) {
      if (ids.indexOf(k.id) < 0) return; // never pinned: injected or unseen
      p.keys[k.id] = { dh: k.dh, sign: k.sign };
      if (old.changed && old.changed === k.id) p.keys[k.id].untrusted = true; // unapproved
    });
    var cur = current(keys);
    if (cur && p.keys[cur.id] && !p.keys[cur.id].untrusted) p.cur = tag(cur);
    return p;
  }

  // observe checks a user's reported keys (oldest first, last = current)
  // against their pin. Returns { pin, changed, newlyChanged }; pin is the
  // updated pin to store (unseen keys are never pinned automatically).
  function observe(pin, keys) {
    keys = keys || [];
    if (!keys.length) return { pin: pin || null, changed: !!(pin && pin.changed), newlyChanged: false };
    if (!pin) return { pin: fresh(keys), changed: false, newlyChanged: false };
    var wasChanged = !!pin.changed;
    var p = pin.v === 2 ? JSON.parse(JSON.stringify(pin)) : migrate(pin, keys);
    var changed = !!p.changed;
    keys.forEach(function (k) {
      var pk = p.keys[k.id];
      if (!pk || !same(pk, k)) changed = true; // new key at any position, or swapped bytes
    });
    if (tag(current(keys)) !== p.cur) changed = true;
    if (changed && !p.changed) p.verified = "";
    p.changed = changed;
    return { pin: p, changed: changed, newlyChanged: changed && !wasChanged };
  }

  // trusted: the key with this id and bytes is pinned and approved.
  function trusted(pin, id, k) {
    if (!pin || pin.v !== 2 || !pin.keys) return false;
    var pk = pin.keys[id];
    return !!(pk && !pk.untrusted && same(pk, k));
  }

  // approve accepts the user's current key (after a change), keeping earlier
  // pins. Other unseen keys are remembered as untrusted, so approving a
  // changed current key never also trusts an injected historic key.
  function approve(pin, keys) {
    var cur = current(keys);
    if (!cur) return pin;
    var p = pin && pin.v === 2 ? JSON.parse(JSON.stringify(pin)) : migrate(pin || {}, keys);
    keys.forEach(function (k) {
      var pk = p.keys[k.id];
      if (k.id === cur.id) p.keys[k.id] = { dh: k.dh, sign: k.sign };
      else if (!pk || !same(pk, k)) p.keys[k.id] = { dh: k.dh, sign: k.sign, untrusted: true };
    });
    p.cur = tag(cur);
    p.changed = false;
    if (p.verified && p.verified !== p.cur) p.verified = "";
    return p;
  }

  function isVerified(pin, keys) {
    var cur = current(keys);
    return !!(pin && pin.v === 2 && cur && !pin.changed && pin.verified === tag(cur) && trusted(pin, cur.id, cur));
  }

  function setVerified(pin, keys, on) {
    var p = approve(pin, keys);
    p.verified = on ? tag(current(keys)) : "";
    return p;
  }

  // Replay guard (HYT-19 / Info): seen maps an envelope UUID to the message
  // id it first appeared as and the highest seq. The same UUID under another
  // message id, or a lower seq (an edit rolled back), is not verified. The
  // map is bounded, oldest first out, and persisted by the caller.
  var SEEN_MAX = 5000;

  function checkSeen(seen, uuid, id, seq) {
    if (!uuid) return true;
    var prev = seen.get(uuid);
    if (prev && (prev.id !== id || seq < prev.seq)) return false;
    if (!prev || seq >= prev.seq) {
      seen.delete(uuid);
      seen.set(uuid, { id: id, seq: seq });
      while (seen.size > SEEN_MAX) seen.delete(seen.keys().next().value);
    }
    return true;
  }

  // mergeSeen adds stored entries ([[uuid, {id, seq}], ...]) under the ones
  // already seen in this session.
  function mergeSeen(seen, stored) {
    if (!Array.isArray(stored)) return seen;
    var fresh = new Map();
    stored.forEach(function (e) {
      if (Array.isArray(e) && typeof e[0] === "string" && e[1] && typeof e[1].id === "number" && typeof e[1].seq === "number") {
        fresh.set(e[0], { id: e[1].id, seq: e[1].seq });
      }
    });
    seen.forEach(function (v, k) {
      var old = fresh.get(k);
      fresh.delete(k);
      fresh.set(k, old && (old.id !== v.id || old.seq > v.seq) ? old : v);
    });
    while (fresh.size > SEEN_MAX) fresh.delete(fresh.keys().next().value);
    seen.clear();
    fresh.forEach(function (v, k) { seen.set(k, v); });
    return seen;
  }

  return {
    observe: observe, trusted: trusted, approve: approve, isVerified: isVerified, setVerified: setVerified, tag: tag,
    checkSeen: checkSeen, mergeSeen: mergeSeen, SEEN_MAX: SEEN_MAX,
  };
});

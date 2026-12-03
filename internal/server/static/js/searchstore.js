// The on-device search index (Phase 11), encrypted at rest (D11.1).
//
// Decrypted messages are kept as small documents in memory and saved to
// IndexedDB in buckets (one per channel and 500 message IDs), each sealed
// with AES-GCM under a key only this identity can derive: X25519 of its own
// key pair, HKDF "hytte/self/v1|search-index|<keyId>" (E2E.selfKey). A copy
// of the browser profile holds only ciphertext. Another identity (after a
// password reset without recovery key) can't open it: the index is wiped
// and rebuilt.
//
// "Public computer" sessions keep nothing: the index lives in memory only.
(function (root) {
"use strict";

var STORE = "buckets";
var BUCKET = 500;
var FLUSH_MS = 1500;
var MAX_PENDING = 2000;

function dbName(user) { return "hytte-search-" + String(user).toLowerCase(); }

function openDB(user) {
  return new Promise(function (resolve, reject) {
    if (!root.indexedDB) return reject(new Error("IndexedDB unavailable"));
    var req = indexedDB.open(dbName(user), 1);
    req.onupgradeneeded = function () { req.result.createObjectStore(STORE); };
    req.onsuccess = function () { resolve(req.result); };
    req.onerror = function () { reject(req.error); };
  });
}

function tx(db, mode, fn) {
  return new Promise(function (resolve, reject) {
    var t = db.transaction(STORE, mode);
    var out = fn(t.objectStore(STORE));
    t.oncomplete = function () { resolve(out && out.result); };
    t.onerror = function () { reject(t.error); };
    t.onabort = function () { reject(t.error); };
  });
}

function aad(user, key) { return "hytte/search/v1|" + String(user).toLowerCase() + "|" + key; }

var te = new TextEncoder();
var td = new TextDecoder();

// Index is one user's index on this device.
function Index(user) {
  this.user = user;
  this.docs = new Map();     // message id -> doc
  this.buckets = new Map();  // bucket key -> Set(message ids)
  this.dirty = new Set();    // bucket keys to save
  this.state = { channels: {}, pending: [] }; // backfill progress, messages waiting for a key
  this.stateDirty = false;
  this.db = null;
  this.key = null;
  this.keyId = 0;
  this.timer = null;
  this.persist = false;
}

function bucketOf(doc) { return doc.c + ":" + Math.floor(doc.id / BUCKET); }

// open loads the saved index. ident = { keyId, dh, persist }, myPub: own
// public DH key (base64).
Index.prototype.open = function (ident, myPub) {
  var self = this;
  this.persist = !!ident.persist && !!root.indexedDB;
  this.keyId = ident.keyId;
  if (!this.persist) return Promise.resolve(this);
  return E2E.selfKey(ident.dh, myPub, ident.keyId, "search-index").then(function (k) {
    self.key = k;
    return openDB(self.user);
  }).then(function (db) {
    self.db = db;
    var rows = [];
    return tx(db, "readonly", function (s) {
      var req = s.openCursor();
      req.onsuccess = function () {
        var c = req.result;
        if (!c) return;
        rows.push({ key: c.key, value: c.value });
        c.continue();
      };
      return null;
    }).then(function () { return rows; });
  }).then(function (rows) {
    var stale = rows.some(function (r) { return !r.value || r.value.keyId !== self.keyId; });
    if (stale) return self.wipeStore();
    return Promise.all(rows.map(function (r) {
      return E2E.openBytes(self.key, r.value.data, aad(self.user, r.key)).then(function (b) {
        var v = JSON.parse(td.decode(b));
        if (r.key === "state") {
          self.state = { channels: v.channels || {}, pending: v.pending || [] };
          return;
        }
        var ids = new Set();
        (v || []).forEach(function (d) { self.docs.set(d.id, d); ids.add(d.id); });
        self.buckets.set(r.key, ids);
      });
    })).catch(function () { return self.wipeStore(); });
  }).then(function () {
    root.addEventListener("pagehide", function () { self.flush(); });
    return self;
  }).catch(function (err) {
    // No storage (private mode, quota): carry on in memory.
    console.warn("search index:", err);
    self.persist = false;
    return self;
  });
};

Index.prototype.wipeStore = function () {
  var self = this;
  this.docs = new Map();
  this.buckets = new Map();
  this.state = { channels: {}, pending: [] };
  return tx(this.db, "readwrite", function (s) { return s.clear(); }).then(function () { return self; });
};

Index.prototype.put = function (doc) {
  var old = this.docs.get(doc.id);
  this.docs.set(doc.id, doc);
  var k = bucketOf(doc);
  if (!this.buckets.has(k)) this.buckets.set(k, new Set());
  this.buckets.get(k).add(doc.id);
  if (old && bucketOf(old) !== k) this.dropFromBucket(old);
  this.touch(k);
};

Index.prototype.dropFromBucket = function (doc) {
  var k = bucketOf(doc);
  var b = this.buckets.get(k);
  if (b) b.delete(doc.id);
  this.touch(k);
};

// remove drops a message and, for a thread root, its replies.
Index.prototype.remove = function (id) {
  var self = this;
  var doc = this.docs.get(id);
  if (!doc) return;
  this.docs.delete(id);
  this.dropFromBucket(doc);
  if (!doc.p) {
    this.docs.forEach(function (d) { if (d.p === id) { self.docs.delete(d.id); self.dropFromBucket(d); } });
  }
};

// removeChannel drops everything of a channel (left, archived, deleted).
Index.prototype.removeChannel = function (ch) {
  var self = this;
  this.docs.forEach(function (d) { if (d.c === ch) { self.docs.delete(d.id); self.dropFromBucket(d); } });
  delete this.state.channels[ch];
  this.state.pending = this.state.pending.filter(function (m) { return m.channel !== ch; });
  this.touchState();
};

Index.prototype.channelState = function (ch) {
  var st = this.state.channels[ch];
  if (!st) st = this.state.channels[ch] = { hi: 0, lo: 0, done: false };
  return st;
};

// addPending remembers a message that couldn't be decrypted yet (its key
// hasn't arrived): it's indexed when the key comes.
Index.prototype.addPending = function (msg) {
  if (this.state.pending.some(function (m) { return m.id === msg.id; })) return;
  this.state.pending.push(msg);
  if (this.state.pending.length > MAX_PENDING) this.state.pending.shift();
  this.touchState();
};

Index.prototype.takePending = function () {
  var p = this.state.pending;
  this.state.pending = [];
  if (p.length) this.touchState();
  return p;
};

Index.prototype.touch = function (k) { this.dirty.add(k); this.schedule(); };
Index.prototype.touchState = function () { this.stateDirty = true; this.schedule(); };

Index.prototype.schedule = function () {
  if (!this.persist || this.timer) return;
  var self = this;
  this.timer = setTimeout(function () { self.timer = null; self.flush(); }, FLUSH_MS);
};

// flush saves the changed buckets and the progress.
Index.prototype.flush = function () {
  if (!this.persist || !this.db) return Promise.resolve();
  var self = this;
  var keys = Array.from(this.dirty);
  this.dirty.clear();
  var writes = keys.map(function (k) {
    var ids = self.buckets.get(k);
    if (!ids || !ids.size) { self.buckets.delete(k); return Promise.resolve([k, null]); }
    var docs = [];
    ids.forEach(function (id) {
      var d = self.docs.get(id);
      if (d) docs.push({ id: d.id, c: d.c, p: d.p, a: d.a, ts: d.ts, t: d.t, f: d.f, i: d.i, l: d.l, rc: d.rc });
    });
    return E2E.sealBytes(self.key, te.encode(JSON.stringify(docs)), aad(self.user, k)).then(function (data) { return [k, data]; });
  });
  if (this.stateDirty) {
    this.stateDirty = false;
    writes.push(E2E.sealBytes(this.key, te.encode(JSON.stringify(this.state)), aad(this.user, "state"))
      .then(function (data) { return ["state", data]; }));
  }
  return Promise.all(writes).then(function (rows) {
    if (!rows.length) return;
    return tx(self.db, "readwrite", function (s) {
      rows.forEach(function (r) {
        if (r[1]) s.put({ keyId: self.keyId, data: r[1] }, r[0]);
        else s.delete(r[0]);
      });
      return null;
    });
  }).catch(function (err) { console.warn("search index: saving failed", err); });
};

// close stops saving (logout: the index is about to be deleted).
Index.prototype.close = function () {
  this.persist = false;
  clearTimeout(this.timer);
  if (this.db) this.db.close();
  this.db = null;
};

function wipe(user) {
  return new Promise(function (resolve) {
    if (!root.indexedDB) return resolve();
    var req = indexedDB.deleteDatabase(dbName(user));
    req.onsuccess = req.onerror = req.onblocked = function () { resolve(); };
  });
}

root.SearchStore = {
  Index: Index,
  // wipe deletes a user's index from this device (logout).
  wipe: wipe,
};
})(typeof globalThis !== "undefined" ? globalThis : this);

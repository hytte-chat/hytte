// Offline-first encrypted channel cache & outgoing message queue (Phase 4.3).
//
// 1. Encrypted Channel Cache:
//    Stores workspace metadata (channels & profiles) plus the last ~50
//    decrypted root messages per visited conversation in IndexedDB, sealed
//    with AES-256-GCM under a device-local selfKey derived from this user's
//    own X25519 identity keypair ("hytte/self/v1|outbox|<keyId>"). Opening the
//    PWA offline (e.g. on a train) renders recent history immediately while
//    keeping disk storage strictly ciphertext-only.
//
// 2. Outgoing Message Queue:
//    Messages composed while offline or disconnected are sealed to IndexedDB
//    in FIFO order with a stable E2: v3 envelope UUID. On WebSocket reconnect,
//    each queued payload is encrypted fresh with the conversation's current
//    key epoch (transparently handling key rotations while offline) and
//    acknowledged once echoed by the server.
//
// "Public computer" sessions (ident.persist === false) never write to disk.
(function (root) {
  "use strict";

  var STORE = "kv";
  var MAX_CHANNEL_MESSAGES = 50;
  var MAX_CACHED_CHANNELS = 60;
  var MAX_QUEUE = 100;
  var FLUSH_MS = 450;

  var te = new TextEncoder();
  var td = new TextDecoder();

  function dbName(user) { return "hytte-outbox-" + String(user).toLowerCase(); }
  function aad(user, key) { return "hytte/outbox/v1|" + String(user).toLowerCase() + "|" + key; }
  function chKey(chId) { return "ch:" + Number(chId); }

  function newUUID() {
    if (root.crypto && typeof root.crypto.randomUUID === "function") return root.crypto.randomUUID();
    var b = new Uint8Array(16);
    if (root.crypto && root.crypto.getRandomValues) root.crypto.getRandomValues(b);
    else for (var j = 0; j < 16; j++) b[j] = Math.floor(Math.random() * 256);
    var hex = "";
    for (var i = 0; i < b.length; i++) hex += (b[i] < 16 ? "0" : "") + b[i].toString(16);
    return hex;
  }

  var qSeq = 0;
  function newQID() {
    qSeq += 1;
    return "q-" + Date.now() + "-" + qSeq + "-" + newUUID().slice(0, 8);
  }

  function makeIDBStorage(user) {
    var dbP = null;
    function getDB() {
      if (dbP) return dbP;
      dbP = new Promise(function (resolve, reject) {
        if (!root.indexedDB) return reject(new Error("IndexedDB unavailable"));
        var req = root.indexedDB.open(dbName(user), 1);
        req.onupgradeneeded = function () { req.result.createObjectStore(STORE); };
        req.onsuccess = function () { resolve(req.result); };
        req.onerror = function () { reject(req.error); };
      });
      return dbP;
    }
    function tx(mode, fn) {
      return getDB().then(function (db) {
        return new Promise(function (resolve, reject) {
          var t = db.transaction(STORE, mode);
          var out = fn(t.objectStore(STORE));
          t.oncomplete = function () { resolve(out && out.result); };
          t.onerror = function () { reject(t.error); };
          t.onabort = function () { reject(t.error); };
        });
      });
    }
    return {
      getAll: function () {
        return getDB().then(function (db) {
          var rows = [];
          return new Promise(function (resolve, reject) {
            var t = db.transaction(STORE, "readonly");
            var req = t.objectStore(STORE).openCursor();
            req.onsuccess = function () {
              var c = req.result;
              if (!c) return;
              rows.push({ key: String(c.key), value: c.value });
              c.continue();
            };
            t.oncomplete = function () { resolve(rows); };
            t.onerror = function () { reject(t.error); };
            t.onabort = function () { reject(t.error); };
          });
        });
      },
      putBatch: function (entries, deletes) {
        return tx("readwrite", function (s) {
          (entries || []).forEach(function (e) { s.put(e.value, e.key); });
          (deletes || []).forEach(function (k) { s.delete(k); });
          return null;
        });
      },
      clear: function () {
        return tx("readwrite", function (s) { return s.clear(); });
      },
      close: function () {
        if (!dbP) return;
        dbP.then(function (db) { db.close(); }, function () {});
        dbP = null;
      },
    };
  }

  function sanitizeCachedMsg(m, chId) {
    if (!m || !m.id) return null;
    return {
      id: Number(m.id),
      channel: Number(chId || m.channel),
      parent: 0,
      author: String(m.author || ""),
      ts: Number(m.ts) || 0,
      edited: !!m.edited,
      pinned: !!m.pinned,
      replies: Number(m.replies) || 0,
      lastReply: Number(m.lastReply) || 0,
      followers: Array.isArray(m.followers) ? m.followers.slice(0, 50) : [],
      text: typeof m.text === "string" ? m.text : "",
      att: Array.isArray(m.att) ? m.att : [],
      prev: Array.isArray(m.prev) ? m.prev : [],
      poll: m.poll && typeof m.poll === "object" && !Array.isArray(m.poll) ? m.poll : null,
      verified: m.verified !== false,
    };
  }

  function Outbox(user, opts) {
    opts = opts || {};
    this.user = String(user || "");
    this.e2e = opts.e2e || root.E2E;
    this.storage = opts.storage || null;
    this.customStorage = !!opts.storage;
    this.persist = false;
    this.key = null;
    this.keyId = 0;
    this.pubDH = "";

    this.meta = null;           // { channels: [...], users: [...], customEmoji: [...] }
    this.channels = new Map();  // chId (Number) -> Array<cachedMsg> (sorted by id asc, <= 50)
    this.queue = [];            // Array<queueItem> in FIFO order

    this.dirty = new Set();     // record keys ("meta", "ch:<id>") pending flush
    this.deleted = new Set();   // record keys ("ch:<id>") pending deletion
    this.timer = null;
    this.onQueueChange = null;
    this._boundHide = null;
  }

  // open initializes encryption and loads persisted cache + outgoing queue.
  // If myPub is omitted (e.g. cold offline boot before WebSocket hello), the
  // previously stored public DH key for ident.keyId is used so decryption
  // works offline while staying bound to Keystore's non-extractable private key.
  Outbox.prototype.open = function (ident, myPub) {
    var self = this;
    var hasStorage = this.customStorage || !!root.indexedDB;
    this.persist = !!(ident && ident.persist && hasStorage && this.e2e);
    this.keyId = ident ? Number(ident.keyId) || 0 : 0;
    if (myPub) this.pubDH = String(myPub);
    if (!this.persist) return Promise.resolve(this);
    if (!this.storage) this.storage = makeIDBStorage(this.user);

    return this.storage.getAll().then(function (rows) {
      var pubRow = null;
      var dataRows = [];
      (rows || []).forEach(function (r) {
        if (r.key === "pub") pubRow = r.value;
        else dataRows.push(r);
      });

      // Check for identity rotation (e.g. password reset without recovery key).
      var rotated = (pubRow && pubRow.keyId !== self.keyId) ||
        dataRows.some(function (r) { return !r.value || r.value.keyId !== self.keyId; });
      if (rotated) {
        return self.wipeStore().then(function () { return []; });
      }

      if (!self.pubDH && pubRow && pubRow.keyId === self.keyId && pubRow.pubDH) {
        self.pubDH = String(pubRow.pubDH);
      }
      if (!self.pubDH) {
        // First online boot before hello has delivered public keys: stay ready
        // in memory until open() is called again with myPublicDH() on hello.
        return null;
      }

      var savePubP = (!pubRow || pubRow.pubDH !== self.pubDH || pubRow.keyId !== self.keyId)
        ? self.storage.putBatch([{ key: "pub", value: { keyId: self.keyId, pubDH: self.pubDH } }], [])
        : Promise.resolve();

      return savePubP.then(function () {
        return self.e2e.selfKey(ident.dh, self.pubDH, self.keyId, "outbox");
      }).then(function (k) {
        self.key = k;
        return Promise.all(dataRows.map(function (r) {
          return self.e2e.openBytes(self.key, r.value.data, aad(self.user, r.key)).then(function (b) {
            var val = JSON.parse(td.decode(b));
            self._loadRecord(r.key, val);
          });
        }));
      }).catch(function () {
        return self.wipeStore();
      });
    }).then(function () {
      if (!self._boundHide && root.addEventListener) {
        self._boundHide = function () { self.flush(); };
        root.addEventListener("pagehide", self._boundHide);
      }
      // If items were queued or cached in memory before self.key became ready,
      // persist them now.
      if (self.key) {
        if (self.meta) self.dirty.add("meta");
        self.channels.forEach(function (_, cid) { self.dirty.add(chKey(cid)); });
        if (self.dirty.size) self.scheduleFlush();
        if (self.queue.length) return self.flushQueue().then(function () { return self; });
      }
      return self;
    }).catch(function () {
      self.persist = false;
      return self;
    });
  };

  Outbox.prototype._loadRecord = function (key, val) {
    var self = this;
    if (key === "meta" && val && typeof val === "object") {
      if (!this.meta) this.meta = val;
      return;
    }
    if (key === "queue" && Array.isArray(val)) {
      var existing = new Set(this.queue.map(function (q) { return q.uuid; }));
      var loaded = [];
      val.forEach(function (q) {
        if (!q || !q.channel || !q.payload || !q.uuid || existing.has(q.uuid)) return;
        loaded.push({
          qid: String(q.qid || newQID()),
          uuid: String(q.uuid),
          channel: Number(q.channel),
          parent: Number(q.parent) || 0,
          payload: q.payload,
          createdAt: Number(q.createdAt) || Date.now(),
          // Reset any mid-flight "sending" item back to "pending" after reload.
          status: q.status === "failed" ? "failed" : "pending",
          error: q.status === "failed" ? String(q.error || "") : "",
        });
      });
      this.queue = loaded.concat(this.queue).slice(-MAX_QUEUE);
      return;
    }
    if (key.indexOf("ch:") === 0 && Array.isArray(val)) {
      var cid = Number(key.slice(3));
      if (!cid || self.channels.has(cid)) return;
      var clean = [];
      val.forEach(function (m) {
        var sm = sanitizeCachedMsg(m, cid);
        if (sm) clean.push(sm);
      });
      clean.sort(function (a, b) { return a.id - b.id; });
      if (clean.length > MAX_CHANNEL_MESSAGES) clean = clean.slice(-MAX_CHANNEL_MESSAGES);
      if (clean.length) self.channels.set(cid, clean);
    }
  };

  Outbox.prototype.wipeStore = function () {
    var self = this;
    this.meta = null;
    this.channels = new Map();
    this.queue = [];
    this.dirty.clear();
    this.deleted.clear();
    if (!this.storage) return Promise.resolve(this);
    return this.storage.clear().then(function () { return self; }, function () { return self; });
  };

  // ── Encrypted Workspace & Channel History Cache ───────────────────────────

  Outbox.prototype.setMeta = function (meta) {
    if (!meta || typeof meta !== "object") return;
    this.meta = {
      channels: Array.isArray(meta.channels) ? meta.channels : [],
      users: Array.isArray(meta.users) ? meta.users : [],
      customEmoji: Array.isArray(meta.customEmoji) ? meta.customEmoji : [],
      savedAt: Date.now(),
    };
    this.dirty.add("meta");
    this.scheduleFlush();
  };

  Outbox.prototype.getMeta = function () {
    return this.meta;
  };

  Outbox.prototype.hasChannel = function (chId) {
    var list = this.channels.get(Number(chId));
    return !!(list && list.length > 0);
  };

  Outbox.prototype.getChannelMessages = function (chId) {
    var list = this.channels.get(Number(chId));
    return list ? list.slice() : [];
  };

  Outbox.prototype.setChannelMessages = function (chId, msgs) {
    var cid = Number(chId);
    if (!cid || !Array.isArray(msgs)) return;
    var byId = new Map();
    msgs.forEach(function (m) {
      var sm = sanitizeCachedMsg(m, cid);
      if (sm && !sm.parent) byId.set(sm.id, sm);
    });
    var list = Array.from(byId.values()).sort(function (a, b) { return a.id - b.id; });
    if (list.length > MAX_CHANNEL_MESSAGES) list = list.slice(-MAX_CHANNEL_MESSAGES);

    // Refresh insertion order for simple LRU eviction across cached channels.
    this.channels.delete(cid);
    this.channels.set(cid, list);
    while (this.channels.size > MAX_CACHED_CHANNELS) {
      var oldest = this.channels.keys().next().value;
      this.channels.delete(oldest);
      this.dirty.delete(chKey(oldest));
      this.deleted.add(chKey(oldest));
    }
    this.deleted.delete(chKey(cid));
    this.dirty.add(chKey(cid));
    this.scheduleFlush();
  };

  Outbox.prototype.upsertChannelMessage = function (chId, msg) {
    var cid = Number(chId);
    if (!cid || !this.channels.has(cid)) return;
    var sm = sanitizeCachedMsg(msg, cid);
    if (!sm || sm.parent) return;
    var list = this.channels.get(cid).slice();
    var idx = -1;
    for (var i = 0; i < list.length; i++) {
      if (list[i].id === sm.id) { idx = i; break; }
    }
    if (idx >= 0) list[idx] = sm;
    else {
      list.push(sm);
      list.sort(function (a, b) { return a.id - b.id; });
      if (list.length > MAX_CHANNEL_MESSAGES) list = list.slice(-MAX_CHANNEL_MESSAGES);
    }
    this.channels.set(cid, list);
    this.dirty.add(chKey(cid));
    this.scheduleFlush();
  };

  Outbox.prototype.updateThreadSummary = function (chId, rootId, summary) {
    var cid = Number(chId);
    var rid = Number(rootId);
    var list = this.channels.get(cid);
    if (!list || !summary) return;
    var changed = false;
    for (var i = 0; i < list.length; i++) {
      if (list[i].id === rid) {
        list[i] = Object.assign({}, list[i], {
          replies: Number(summary.replies) || 0,
          lastReply: Number(summary.lastReply) || 0,
          followers: Array.isArray(summary.followers) ? summary.followers.slice(0, 50) : list[i].followers,
        });
        changed = true;
        break;
      }
    }
    if (changed) {
      this.dirty.add(chKey(cid));
      this.scheduleFlush();
    }
  };

  Outbox.prototype.removeMessage = function (chId, msgId) {
    var cid = Number(chId);
    var mid = Number(msgId);
    var list = this.channels.get(cid);
    if (!list) return;
    var next = list.filter(function (m) { return m.id !== mid; });
    if (next.length === list.length) return;
    this.channels.set(cid, next);
    this.dirty.add(chKey(cid));
    this.scheduleFlush();
  };

  Outbox.prototype.pruneChannelBefore = function (chId, cutoffMs) {
    var cid = Number(chId);
    var cutoff = Number(cutoffMs) || 0;
    var list = this.channels.get(cid);
    if (!list || !cutoff) return;
    var next = list.filter(function (m) { return m.pinned || !m.ts || m.ts >= cutoff; });
    if (next.length === list.length) return;
    this.channels.set(cid, next);
    this.dirty.add(chKey(cid));
    this.scheduleFlush();
  };

  Outbox.prototype.removeChannel = function (chId) {
    var cid = Number(chId);
    if (!this.channels.has(cid)) return;
    this.channels.delete(cid);
    this.dirty.delete(chKey(cid));
    this.deleted.add(chKey(cid));
    this.scheduleFlush();
  };

  // ── Outgoing Message Queue ────────────────────────────────────────────────

  Outbox.prototype.enqueue = function (entry) {
    if (!entry || !entry.channel || !entry.payload) return null;
    var item = {
      qid: newQID(),
      uuid: entry.uuid ? String(entry.uuid) : newUUID(),
      channel: Number(entry.channel),
      parent: Number(entry.parent) || 0,
      payload: entry.payload,
      createdAt: Number(entry.createdAt) || Date.now(),
      status: "pending",
      error: "",
    };
    this.queue.push(item);
    while (this.queue.length > MAX_QUEUE) this.queue.shift();
    this.flushQueue();
    if (this.onQueueChange) this.onQueueChange();
    return item;
  };

  Outbox.prototype.listQueue = function (chId, parentId) {
    return this.queue.filter(function (item) {
      if (chId != null && item.channel !== Number(chId)) return false;
      if (parentId != null && item.parent !== (Number(parentId) || 0)) return false;
      return true;
    });
  };

  Outbox.prototype.getItem = function (qid) {
    for (var i = 0; i < this.queue.length; i++) {
      if (this.queue[i].qid === qid) return this.queue[i];
    }
    return null;
  };

  Outbox.prototype.findByUUID = function (uuid) {
    if (!uuid) return null;
    for (var i = 0; i < this.queue.length; i++) {
      if (this.queue[i].uuid === uuid) return this.queue[i];
    }
    return null;
  };

  Outbox.prototype.setStatus = function (qid, status, errorText) {
    var it = this.getItem(qid);
    if (!it) return null;
    it.status = status;
    it.error = errorText ? String(errorText) : "";
    if (status === "failed" || status === "pending") this.flushQueue();
    if (this.onQueueChange) this.onQueueChange();
    return it;
  };

  Outbox.prototype.remove = function (qid) {
    for (var i = 0; i < this.queue.length; i++) {
      if (this.queue[i].qid === qid) {
        var removed = this.queue.splice(i, 1)[0];
        this.flushQueue();
        if (this.onQueueChange) this.onQueueChange();
        return removed;
      }
    }
    return null;
  };

  Outbox.prototype.ackByUUID = function (uuid) {
    if (!uuid) return null;
    for (var i = 0; i < this.queue.length; i++) {
      if (this.queue[i].uuid === uuid) {
        var removed = this.queue.splice(i, 1)[0];
        this.flushQueue();
        if (this.onQueueChange) this.onQueueChange();
        return removed;
      }
    }
    return null;
  };

  // ackUUIDs removes any queued items whose envelope UUIDs already appear in
  // server history (preventing duplicates across reconnect boundaries).
  Outbox.prototype.ackUUIDs = function (uuids) {
    if (!uuids || !this.queue.length) return [];
    var set = uuids instanceof Set ? uuids : new Set(uuids);
    if (!set.size) return [];
    var acked = [];
    this.queue = this.queue.filter(function (item) {
      if (set.has(item.uuid)) {
        acked.push(item);
        return false;
      }
      return true;
    });
    if (acked.length) {
      this.flushQueue();
      if (this.onQueueChange) this.onQueueChange();
    }
    return acked;
  };

  // ── Persistence ───────────────────────────────────────────────────────────

  Outbox.prototype.flushQueue = function () {
    if (!this.persist || !this.storage || !this.key) return Promise.resolve();
    var self = this;
    var snapshot = this.queue.map(function (q) {
      return {
        qid: q.qid,
        uuid: q.uuid,
        channel: q.channel,
        parent: q.parent,
        payload: q.payload,
        createdAt: q.createdAt,
        status: q.status === "failed" ? "failed" : "pending",
        error: q.status === "failed" ? q.error : "",
      };
    });
    if (!snapshot.length) {
      return this.storage.putBatch([], ["queue"]).catch(function () {});
    }
    return this.e2e.sealBytes(this.key, te.encode(JSON.stringify(snapshot)), aad(this.user, "queue"))
      .then(function (data) {
        return self.storage.putBatch([{ key: "queue", value: { keyId: self.keyId, data: data } }], []);
      })
      .catch(function () {});
  };

  Outbox.prototype.scheduleFlush = function () {
    if (!this.persist || !this.storage || !this.key || this.timer) return;
    var self = this;
    this.timer = setTimeout(function () {
      self.timer = null;
      self.flush();
    }, FLUSH_MS);
  };

  Outbox.prototype.flush = function () {
    clearTimeout(this.timer);
    this.timer = null;
    if (!this.persist || !this.storage || !this.key) return Promise.resolve();
    var self = this;
    var keys = Array.from(this.dirty);
    var dels = Array.from(this.deleted);
    this.dirty.clear();
    this.deleted.clear();

    var seals = [];
    keys.forEach(function (k) {
      var val = null;
      if (k === "meta") {
        val = self.meta;
      } else if (k.indexOf("ch:") === 0) {
        var cid = Number(k.slice(3));
        var msgs = self.channels.get(cid);
        if (msgs && msgs.length) val = msgs;
        else dels.push(k);
      }
      if (!val) return;
      seals.push(
        self.e2e.sealBytes(self.key, te.encode(JSON.stringify(val)), aad(self.user, k))
          .then(function (data) { return { key: k, value: { keyId: self.keyId, data: data } }; })
      );
    });

    if (!seals.length && !dels.length) return Promise.resolve();
    return Promise.all(seals)
      .then(function (entries) { return self.storage.putBatch(entries, dels); })
      .catch(function () {});
  };

  Outbox.prototype.close = function () {
    this.persist = false;
    clearTimeout(this.timer);
    this.timer = null;
    if (this._boundHide && root.removeEventListener) {
      root.removeEventListener("pagehide", this._boundHide);
      this._boundHide = null;
    }
    if (this.storage && this.storage.close) this.storage.close();
  };

  function wipe(user) {
    if (!root.indexedDB || !user) return Promise.resolve();
    return new Promise(function (resolve) {
      var req = root.indexedDB.deleteDatabase(dbName(user));
      req.onsuccess = req.onerror = req.onblocked = function () { resolve(); };
    });
  }

  var api = {
    Outbox: Outbox,
    wipe: wipe,
    MAX_CHANNEL_MESSAGES: MAX_CHANNEL_MESSAGES,
    newUUID: newUUID,
  };

  root.OutboxStore = api;
  if (typeof module === "object" && module.exports) module.exports = api;
})(typeof globalThis !== "undefined" ? globalThis : (typeof self !== "undefined" ? self : this));

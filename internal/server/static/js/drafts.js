// Local encrypted drafts store (Phase 1.4).
//
// Unsent composer text is kept in memory for instant channel switching and
// sealed to IndexedDB under an identity-bound AES-GCM key (E2E.selfKey with
// purpose "drafts"), matching searchstore.js. On a "public computer" session
// (ident.persist === false), drafts stay in memory only and are never written
// to disk. Logging out wipes the store.
(function (root) {
  "use strict";

  var STORE = "kv";
  var RECORD_KEY = "drafts";
  var FLUSH_MS = 400;
  var MAX_DRAFTS = 100;
  var MAX_LEN = 32768;

  var te = new TextEncoder();
  var td = new TextDecoder();

  function dbName(user) { return "hytte-drafts-" + String(user).toLowerCase(); }
  function aad(user) { return "hytte/drafts/v1|" + String(user).toLowerCase(); }

  function openDB(user) {
    return new Promise(function (resolve, reject) {
      if (!root.indexedDB) return reject(new Error("IndexedDB unavailable"));
      var req = indexedDB.open(dbName(user), 1);
      req.onupgradeneeded = function () { req.result.createObjectStore(STORE); };
      req.onsuccess = function () { resolve(req.result); };
      req.onerror = function () { reject(req.error); };
    });
  }

  function runTx(db, mode, fn) {
    return new Promise(function (resolve, reject) {
      var t = db.transaction(STORE, mode);
      var req = fn(t.objectStore(STORE));
      t.oncomplete = function () { resolve(req && req.result); };
      t.onerror = function () { reject(t.error); };
      t.onabort = function () { reject(t.error); };
    });
  }

  function Drafts(user) {
    this.user = user;
    this.map = new Map(); // key ("c:<ch>" | "t:<ch>:<root>") -> text
    this.db = null;
    this.key = null;
    this.keyId = 0;
    this.persist = false;
    this.timer = null;
    this.onChange = null;
  }

  Drafts.prototype.open = function (ident, myPub) {
    var self = this;
    this.persist = !!(ident && ident.persist && root.indexedDB);
    this.keyId = ident ? ident.keyId : 0;
    if (!this.persist) return Promise.resolve(this);
    return E2E.selfKey(ident.dh, myPub, ident.keyId, "drafts").then(function (k) {
      self.key = k;
      return openDB(self.user);
    }).then(function (db) {
      self.db = db;
      return runTx(db, "readonly", function (s) { return s.get(RECORD_KEY); });
    }).then(function (rec) {
      if (!rec) return;
      if (rec.keyId !== self.keyId) {
        return runTx(self.db, "readwrite", function (s) { return s.clear(); });
      }
      return E2E.openBytes(self.key, rec.data, aad(self.user)).then(function (b) {
        var obj = JSON.parse(td.decode(b));
        if (obj && typeof obj === "object") {
          Object.keys(obj).forEach(function (k) {
            if (typeof obj[k] === "string" && obj[k]) self.map.set(k, obj[k]);
          });
        }
      }, function () {
        return runTx(self.db, "readwrite", function (s) { return s.clear(); });
      });
    }).then(function () {
      root.addEventListener("pagehide", function () { self.flush(); });
      if (self.onChange) self.onChange();
      return self;
    }).catch(function () {
      self.persist = false;
      return self;
    });
  };

  Drafts.prototype.get = function (key) {
    return this.map.get(key) || "";
  };

  Drafts.prototype.set = function (key, text) {
    var val = typeof text === "string" ? text.slice(0, MAX_LEN) : "";
    var had = this.map.has(key);
    var prev = this.map.get(key) || "";
    if (!val.trim()) {
      if (!had) return false;
      this.map.delete(key);
    } else {
      if (prev === val) return false;
      this.map.set(key, val);
      while (this.map.size > MAX_DRAFTS) {
        var oldest = this.map.keys().next().value;
        this.map.delete(oldest);
      }
    }
    this.scheduleFlush();
    return had !== this.map.has(key);
  };

  Drafts.prototype.del = function (key) {
    if (!this.map.delete(key)) return false;
    this.scheduleFlush();
    return true;
  };

  Drafts.prototype.hasChannel = function (chId) {
    var prefixC = "c:" + chId;
    var prefixT = "t:" + chId + ":";
    if (this.map.has(prefixC)) return true;
    var found = false;
    this.map.forEach(function (_, k) {
      if (k.indexOf(prefixT) === 0) found = true;
    });
    return found;
  };

  Drafts.prototype.scheduleFlush = function () {
    if (!this.persist || !this.db || !this.key) return;
    var self = this;
    clearTimeout(this.timer);
    this.timer = setTimeout(function () { self.flush(); }, FLUSH_MS);
  };

  Drafts.prototype.flush = function () {
    clearTimeout(this.timer);
    this.timer = null;
    if (!this.persist || !this.db || !this.key) return Promise.resolve();
    var self = this;
    var obj = {};
    this.map.forEach(function (v, k) { obj[k] = v; });
    return E2E.sealBytes(this.key, te.encode(JSON.stringify(obj)), aad(this.user)).then(function (data) {
      return runTx(self.db, "readwrite", function (s) {
        return s.put({ keyId: self.keyId, data: data }, RECORD_KEY);
      });
    }).catch(function () {});
  };

  Drafts.prototype.close = function () {
    clearTimeout(this.timer);
    this.timer = null;
    if (this.db) { this.db.close(); this.db = null; }
  };

  function wipe(user) {
    if (!root.indexedDB || !user) return Promise.resolve();
    return new Promise(function (resolve) {
      var req = indexedDB.deleteDatabase(dbName(user));
      req.onsuccess = req.onerror = req.onblocked = function () { resolve(); };
    });
  }

  function channelKey(chId) { return "c:" + Number(chId); }
  function threadKey(chId, rootId) { return "t:" + Number(chId) + ":" + Number(rootId); }

  root.DraftStore = {
    Drafts: Drafts,
    wipe: wipe,
    channelKey: channelKey,
    threadKey: threadKey,
  };
})(typeof self !== "undefined" ? self : this);

// hytte service worker: Web Push for end-to-end encrypted chat (Phase 8)
// and the installable app's shell and offline page (Phase 9).
//
// A push carries only {c: channel, m: message}. The worker fetches the
// encrypted message, opens it with this device's identity keys (kept in
// IndexedDB, D4.2), applies the user's notification rules and shows:
//   loud  — sender, conversation and text, with sound;
//   quiet — one silent summary per conversation ("5 new messages"),
//           replaced in place (browsers require a notification per push, D8.2).
// App shell (D9.1, upgraded in Phase 4.3): static files and the authenticated
// "/" app shell are cached so opening the PWA offline renders recent locally
// encrypted conversation history and lets the user queue outgoing messages;
// unauthenticated visits fall back to offline.html.
//
// Served at /sw.js; __V__ is the static version and __SHELL__ the list of
// static files, so every front-end change updates the worker and its cache.
"use strict";

importScripts(
  "/static/js/e2e.js?v=__V__",
  "/static/js/keystore.js?v=__V__",
  "/static/js/pins.js?v=__V__",
  "/static/js/notify-rules.js?v=__V__"
);

var ICON = "/static/images/icon-192.png";
var SHELL_CACHE = "hytte-shell-__V__";
var SHELL = __SHELL__;
var OFFLINE = "/static/offline.html?v=__V__";
var APP_SHELL = "/__app_shell__";
// Static files are gzipped with "Vary: Accept-Encoding"; the URLs are
// versioned, so the cached copy is right whatever the request headers.
var MATCH = { ignoreVary: true };

// down reports a proxy's error page (a tunnel answering while hytte is
// stopped: Cloudflare's 502/530, …) rather than an answer from hytte.
function down(r) {
  return r.status === 502 || r.status === 503 || r.status === 504 || (r.status >= 520 && r.status <= 530);
}

function offlinePage() {
  return caches.match(OFFLINE, MATCH).then(function (r) { return r || Response.error(); });
}

function cachedAppOrOffline() {
  return caches.open(SHELL_CACHE).then(function (c) {
    return c.match(APP_SHELL);
  }).then(function (hit) {
    return hit || offlinePage();
  }, offlinePage);
}

self.addEventListener("install", function (e) {
  e.waitUntil(caches.open(SHELL_CACHE).then(function (c) {
    // One failed file shouldn't block the worker (and push) from installing.
    return Promise.all(SHELL.map(function (u) { return c.add(u).catch(function () {}); }));
  }).then(function () { return self.skipWaiting(); }));
});

self.addEventListener("activate", function (e) {
  e.waitUntil(caches.keys().then(function (keys) {
    return Promise.all(keys.filter(function (k) { return k.indexOf("hytte-shell-") === 0 && k !== SHELL_CACHE; })
      .map(function (k) { return caches.delete(k); }));
  }).then(function () { return self.clients.claim(); }));
});

self.addEventListener("fetch", function (e) {
  var req = e.request;
  if (req.method !== "GET") return;
  var url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.mode === "navigate") {
    if (url.pathname === "/") {
      // Online: always fetch a fresh page (with current session/CSRF token)
      // and refresh the cached shell if authenticated. Offline: boot the
      // cached shell so local encrypted history & outbox work on flaky links.
      e.respondWith(fetch(req).then(function (r) {
        if (down(r)) return cachedAppOrOffline();
        var finalPath = new URL(r.url || req.url, self.location.origin).pathname;
        if (r.status === 200 && finalPath === "/") {
          var copy = r.clone();
          caches.open(SHELL_CACHE).then(function (c) { c.put(APP_SHELL, copy); }).catch(function () {});
        } else if (finalPath.indexOf("/auth/") === 0 || r.status === 401 || r.status === 403) {
          caches.open(SHELL_CACHE).then(function (c) { c.delete(APP_SHELL); }).catch(function () {});
        }
        return r;
      }, cachedAppOrOffline));
      return;
    }
    e.respondWith(fetch(req).then(function (r) {
      return down(r) ? offlinePage() : r;
    }, offlinePage));
    return;
  }
  if (url.pathname.indexOf("/static/") === 0) {
    e.respondWith(caches.open(SHELL_CACHE).then(function (c) {
      return c.match(req, MATCH).then(function (hit) {
        if (hit) return hit;
        return fetch(req).then(function (r) {
          if (r.ok && url.searchParams.get("v") === "__V__") c.put(req, r.clone());
          return r;
        });
      });
    }));
  }
  // Everything else (API, websocket, media, avatars) goes straight through.
});

function where(ch, me) {
  if (ch.kind === "channel" || ch.kind === "private") return "#" + ch.name;
  var others = (ch.members || []).filter(function (n) { return n.toLowerCase() !== String(me).toLowerCase(); });
  return others.join(", ") || "Direct message";
}

function hashFor(ch, thread) {
  var h = ch.kind === "dm" || ch.kind === "group" ? "#/d/" + ch.id : "#/c/" + encodeURIComponent(ch.name);
  return thread ? h + "/t/" + thread : h;
}

// pinnedOwner returns d.owners[id] only if its bytes are pinned and
// approved on this device (H-2/H-3, L-12); the server supplies d.owners.
function pinnedOwner(d, pins, id) {
  var o = d.owners && d.owners[id];
  if (!o || !o.user) return null;
  var pin = pins[o.user] || pins[String(o.user).toLowerCase()];
  return Pins.trusted(pin, id, o) && !(pin && pin.changed && o.user !== d.me) ? o : null;
}

// open decrypts the message; null if this device can't.
function open(d) {
  return Promise.all([Keystore.peek(d.me), Keystore.pins(d.me)]).then(function (r) {
    var id = r[0], pins = r[1] || {};
    if (!id) return null;
    var env = E2E.parseEnvelope(d.message.content);
    if (!env) return null;
    var row = (d.keys || []).filter(function (k) { return k.epoch === env.e && k.recipient === id.keyId; })[0];
    var sender = row && pinnedOwner(d, pins, row.sender);
    if (!row || !sender) return null;
    return E2E.unwrapChannelKey(id.dh, sender.dh, row.wrapped,
      { channel: d.channel.id, epoch: env.e, sender: row.sender, recipient: row.recipient })
      .then(function (raw) {
        if (!row.commit) return raw;
        return E2E.channelKeyCommit(raw, d.channel.id, env.e).then(function (c) {
          if (c !== row.commit) throw new Error("commitment mismatch");
          return raw;
        });
      })
      .then(E2E.channelKey)
      .then(function (key) {
        // L-12: the signature counts only for a pinned key of the named author.
        var signer = pinnedOwner(d, pins, env.k);
        var signPub = signer && signer.user === d.message.author ? signer.sign : null;
        return E2E.decryptMessage({
          content: d.message.content, key: key, channel: d.channel.id,
          parent: d.message.parent || 0, signPub: signPub,
        });
      })
      .then(function (r) {
        return id.keyId && d.settings.keywords
          ? E2E.openForSelf(id.dh, myPub(d, id.keyId), id.keyId, "notify-keywords", d.settings.keywords)
            .then(function (kw) { r.keywords = NotifyRules.parseKeywords(kw); return r; }, function () { return r; })
          : r;
      });
  }).catch(function () { return null; });
}

function myPub(d, keyId) {
  var o = d.owners[keyId];
  return o ? o.dh : "";
}

function quiet(ch, me, url) {
  var tag = "hytte-c-" + ch.id;
  return self.registration.getNotifications({ tag: tag }).then(function (list) {
    var n = 1;
    list.forEach(function (x) { n = Math.max(n, ((x.data && x.data.count) || 0) + 1); });
    return self.registration.showNotification(where(ch, me), {
      body: n === 1 ? "1 new message" : n + " new messages",
      tag: tag, silent: true, icon: ICON, data: { url: url, count: n, channel: ch.id },
    });
  });
}

function generic() {
  return self.registration.showNotification("hytte", {
    body: "New activity", tag: "hytte-generic", silent: true, icon: ICON, data: { url: "/" },
  });
}

function handle(wake) {
  return fetch("/push/message?c=" + encodeURIComponent(wake.c) + "&m=" + encodeURIComponent(wake.m), {
    credentials: "same-origin", cache: "no-store",
  }).then(function (r) {
    if (r.status === 401) {
      // The session ended (logout elsewhere, expiry): stop listening.
      return self.registration.pushManager.getSubscription()
        .then(function (s) { return s && s.unsubscribe(); })
        .then(function () { return null; });
    }
    return r.ok ? r.json() : null;
  }).then(function (d) {
    if (!d) return generic();
    var ch = d.channel, msg = d.message;
    var url = "/" + hashFor(ch, msg.parent || 0);
    return open(d).then(function (r) {
      if (NotifyRules.isMutedNow && NotifyRules.isMutedNow(d.settings)) return quiet(ch, d.me, url);
      var level = NotifyRules.effectiveLevel(d.settings.push, d.level);
      var text = r && r.payload && typeof r.payload.t === "string" ? r.payload.t : null;
      var kw = text !== null ? NotifyRules.keywordHit(text, r.keywords || []) : "";
      var verdict = NotifyRules.decide({
        level: level,
        direct: ch.kind === "dm" || ch.kind === "group",
        follows: !!msg.parent && (msg.followers || []).some(function (n) { return n.toLowerCase() === d.me.toLowerCase(); }),
        mentioned: text !== null && NotifyRules.mentions(text, d.me, false, d.broadcastOK !== false, d.groups),
        keyword: !!kw,
      });
      if (verdict === "none") return quiet(ch, d.me, url); // muted meanwhile: still must show something
      if (verdict === "quiet" || text === null) return quiet(ch, d.me, url);
      var atts = Array.isArray(r.payload.a) ? r.payload.a : [];
      var body = NotifyRules.preview(text) ||
        (atts.length && atts[0] && atts[0].voice ? "🎤 Voice message" : atts.length ? "[attachment]" : "(no text)");
      if (r.verified === false) body = "⚠ " + body;
      return self.registration.showNotification(d.authorName + " · " + where(ch, d.me) + (msg.parent ? " (thread)" : ""), {
        body: body, tag: "hytte-" + msg.id, icon: ICON, timestamp: msg.ts,
        silent: !d.settings.sound,
        data: { url: url, channel: ch.id },
      });
    });
  }).catch(generic);
}

self.addEventListener("push", function (e) {
  var wake = null;
  try { wake = e.data && e.data.json(); } catch (_) { /* ignore */ }
  if (wake && wake.type === "security") {
    e.waitUntil(self.registration.showNotification("hytte · Security alert", {
      body: String(wake.text || "Security event on your account"),
      tag: "hytte-security", icon: ICON, data: { url: "/" },
    }));
    return;
  }
  e.waitUntil(wake && wake.c && wake.m ? handle(wake) : generic());
});

self.addEventListener("message", function (e) {
  if (e.data && e.data.type === "logout") {
    e.waitUntil(caches.open(SHELL_CACHE).then(function (c) { return c.delete(APP_SHELL); }).catch(function () {}));
  }
});

self.addEventListener("notificationclick", function (e) {
  e.notification.close();
  var url = (e.notification.data && e.notification.data.url) || "/";
  e.waitUntil(self.clients.matchAll({ type: "window", includeUncontrolled: true }).then(function (list) {
    for (var i = 0; i < list.length; i++) {
      var c = list[i];
      if (new URL(c.url).origin === self.location.origin) {
        c.postMessage({ type: "open", url: url });
        return c.focus();
      }
    }
    return self.clients.openWindow(url);
  }));
});

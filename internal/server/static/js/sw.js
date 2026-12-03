// hytte service worker (Phase 8): Web Push for end-to-end encrypted chat.
//
// A push carries only {c: channel, m: message}. The worker fetches the
// encrypted message, opens it with this device's identity keys (kept in
// IndexedDB, D4.2), applies the user's notification rules and shows:
//   loud  — sender, conversation and text, with sound;
//   quiet — one silent summary per conversation ("5 new messages"),
//           replaced in place (browsers require a notification per push, D8.2).
// Served at /sw.js; __V__ is the static version, so every front-end change
// updates the worker.
"use strict";

importScripts(
  "/static/js/e2e.js?v=__V__",
  "/static/js/keystore.js?v=__V__",
  "/static/js/notify-rules.js?v=__V__"
);

var ICON = "/static/images/icon-192.png";

self.addEventListener("install", function () { self.skipWaiting(); });
self.addEventListener("activate", function (e) { e.waitUntil(self.clients.claim()); });

function where(ch, me) {
  if (ch.kind === "channel" || ch.kind === "private") return "#" + ch.name;
  var others = (ch.members || []).filter(function (n) { return n.toLowerCase() !== String(me).toLowerCase(); });
  return others.join(", ") || "Direct message";
}

function hashFor(ch, thread) {
  var h = ch.kind === "dm" || ch.kind === "group" ? "#/d/" + ch.id : "#/c/" + encodeURIComponent(ch.name);
  return thread ? h + "/t/" + thread : h;
}

// open decrypts the message; null if this device can't.
function open(d) {
  return Keystore.peek(d.me).then(function (id) {
    if (!id) return null;
    var env = E2E.parseEnvelope(d.message.content);
    if (!env) return null;
    var row = (d.keys || []).filter(function (k) { return k.epoch === env.e && k.recipient === id.keyId; })[0];
    var sender = row && d.owners[row.sender];
    if (!row || !sender) return null;
    return E2E.unwrapChannelKey(id.dh, sender.dh, row.wrapped,
      { channel: d.channel.id, epoch: env.e, sender: row.sender, recipient: row.recipient })
      .then(E2E.channelKey)
      .then(function (key) {
        var signer = d.owners[env.k];
        return E2E.decryptMessage({
          content: d.message.content, key: key, channel: d.channel.id,
          parent: d.message.parent || 0, signPub: signer ? signer.sign : null,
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
      var level = NotifyRules.effectiveLevel(d.settings.push, d.level);
      var text = r && r.payload && typeof r.payload.t === "string" ? r.payload.t : null;
      var kw = text !== null ? NotifyRules.keywordHit(text, r.keywords || []) : "";
      var verdict = NotifyRules.decide({
        level: level,
        direct: ch.kind === "dm" || ch.kind === "group",
        follows: !!msg.parent && (msg.followers || []).some(function (n) { return n.toLowerCase() === d.me.toLowerCase(); }),
        mentioned: text !== null && NotifyRules.mentions(text, d.me, false),
        keyword: !!kw,
      });
      if (verdict === "none") return quiet(ch, d.me, url); // muted meanwhile: still must show something
      if (verdict === "quiet" || text === null) return quiet(ch, d.me, url);
      var body = NotifyRules.preview(text) || ((r.payload.a || []).length ? "[attachment]" : "(no text)");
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
  e.waitUntil(wake && wake.c && wake.m ? handle(wake) : generic());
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

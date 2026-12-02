(function () {
"use strict";

// ══════════════════════════════════════════════════════════════════════════════
// UTILITIES
// ══════════════════════════════════════════════════════════════════════════════

// "?v=<hash>" from our own script URL, reused for assets we fetch at runtime.
var ASSET_QUERY = (function () {
  var src = document.currentScript && document.currentScript.src;
  var i = src ? src.indexOf("?") : -1;
  return i >= 0 ? src.slice(i) : "";
})();

function $(id) { return document.getElementById(id); }

function esc(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function metaContent(name) {
  var el = document.querySelector('meta[name="' + name + '"]');
  return el ? el.content : "";
}

function metaFlag(name) { return metaContent(name) === "true"; }

function csrf() { return metaContent("csrf-token"); }

function copyText(text) {
  if (navigator.clipboard && window.isSecureContext) {
    return navigator.clipboard.writeText(text);
  }
  return new Promise(function (resolve, reject) {
    try {
      var ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.top = "0";
      ta.style.left = "0";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.focus();
      ta.select();
      var ok = document.execCommand("copy");
      document.body.removeChild(ta);
      ok ? resolve() : reject(new Error("execCommand copy failed"));
    } catch (e) {
      reject(e);
    }
  });
}

function toast(msg, type) {
  type = type || "success";
  var icons = {
    success:
      '<svg class="toast-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5"><polyline points="20 6 9 17 4 12"/></svg>',
    error:
      '<svg class="toast-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5"><circle cx="12" cy="12" r="10"/><line x1="15" y1="9" x2="9" y2="15"/><line x1="9" y1="9" x2="15" y2="15"/></svg>',
    warn:
      '<svg class="toast-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5"><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>',
  };
  var el = document.createElement("div");
  el.className = "toast " + type;
  el.innerHTML = (icons[type] || "") + esc(msg);
  $("toast-container").appendChild(el);
  setTimeout(function () {
    el.style.opacity = "0";
    el.style.transition = "opacity .3s";
    setTimeout(function () { el.remove(); }, 300);
  }, 3500);
}

// ── Time ────────────────────────────────────────────────────────────────────

function fmtTime(ts) {
  return new Date(ts).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function fmtFull(ts) {
  return new Date(ts).toLocaleString([], {
    weekday: "short", year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
  });
}

function dayKey(ts) {
  var d = new Date(ts);
  return d.getFullYear() + "-" + d.getMonth() + "-" + d.getDate();
}

function fmtDay(ts) {
  var d = new Date(ts);
  var today = new Date();
  var yesterday = new Date(Date.now() - 864e5);
  if (dayKey(ts) === dayKey(today.getTime())) return "Today";
  if (dayKey(ts) === dayKey(yesterday.getTime())) return "Yesterday";
  return d.toLocaleDateString([], {
    weekday: "long", month: "long", day: "numeric",
    year: d.getFullYear() === today.getFullYear() ? undefined : "numeric",
  });
}

function relTime(ts) {
  var s = (Date.now() - ts) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + "m ago";
  if (s < 86400) return Math.floor(s / 3600) + "h ago";
  return fmtDay(ts);
}

// ── Avatars (initials until profile pictures exist) ─────────────────────────

var AVATAR_COLORS = ["#5e81ac", "#88c0d0", "#81a1c1", "#a3be8c", "#b48ead", "#d08770", "#ebcb8b", "#8fbcbb"];

function hashCode(s) {
  var h = 0;
  for (var i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0;
  return Math.abs(h);
}

function initials(name) {
  var parts = String(name).split(/[-_.\s]+/).filter(Boolean);
  var s = parts.length > 1 ? parts[0][0] + parts[1][0] : String(name).slice(0, 2);
  return s.toUpperCase();
}

function paintAvatar(el, name) {
  el.textContent = initials(name);
  el.style.background = AVATAR_COLORS[hashCode(name) % AVATAR_COLORS.length];
  el.title = name;
}

function avatarHTML(name, cls) {
  return '<span class="avatar ' + (cls || "") + '" data-avatar="' + esc(name) + '"></span>';
}

function paintAvatars(root) {
  (root || document).querySelectorAll("[data-avatar]").forEach(function (el) {
    if (!el.textContent) paintAvatar(el, el.dataset.avatar);
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// PREFERENCES: theme, density, notification level
// ══════════════════════════════════════════════════════════════════════════════

var NOTIFY_KEY = "hytte-notify";
var NOTIFY_LABELS = { off: "Off", mentions: "Mentions & DMs", all: "All messages" };

function notifyLevel() {
  var v = localStorage.getItem(NOTIFY_KEY);
  if (v === "1") v = "all"; // before channels: on/off
  if (v === "0" || !v) v = "off";
  if (v !== "off" && (!("Notification" in window) || Notification.permission !== "granted")) v = "off";
  return v;
}

function updateMenuLabels() {
  $("notify-level").textContent = NOTIFY_LABELS[notifyLevel()];
  $("density-label").textContent = document.body.classList.contains("density-cards") ? "Cards" : "Compact";
  $("theme-label").textContent = document.documentElement.dataset.theme === "light" ? "Light" : "Dark";
}

function initPrefs() {
  document.documentElement.dataset.theme = localStorage.getItem("hytte-theme") || "dark";
  var cards = localStorage.getItem("hytte-density") === "cards";
  document.body.classList.toggle("density-cards", cards);
  document.body.classList.toggle("density-compact", !cards);
  updateMenuLabels();
}

function toggleTheme() {
  var next = document.documentElement.dataset.theme === "light" ? "dark" : "light";
  document.documentElement.dataset.theme = next;
  localStorage.setItem("hytte-theme", next);
  updateMenuLabels();
}

function toggleDensity() {
  var cards = !document.body.classList.contains("density-cards");
  document.body.classList.toggle("density-cards", cards);
  document.body.classList.toggle("density-compact", !cards);
  localStorage.setItem("hytte-density", cards ? "cards" : "compact");
  updateMenuLabels();
}

function cycleNotify() {
  if (!("Notification" in window)) {
    toast("Notifications aren't supported in this browser", "error");
    return;
  }
  var order = ["off", "mentions", "all"];
  var next = order[(order.indexOf(notifyLevel()) + 1) % order.length];
  var apply = function () {
    if (next !== "off" && Notification.permission !== "granted") {
      toast("Notification permission denied", "error");
      next = "off";
    }
    localStorage.setItem(NOTIFY_KEY, next);
    updateMenuLabels();
    toast("Notifications: " + NOTIFY_LABELS[next], "success");
  };
  if (next !== "off" && Notification.permission === "default") Notification.requestPermission().then(apply);
  else apply();
}

// ══════════════════════════════════════════════════════════════════════════════
// LIGHTBOX
// ══════════════════════════════════════════════════════════════════════════════

function closeLightbox() {
  var lb = $("hytte-lightbox");
  if (lb) lb.classList.remove("open");
}

function openLightbox(src) {
  var lb = $("hytte-lightbox");
  if (!lb) {
    lb = document.createElement("div");
    lb.id = "hytte-lightbox";
    lb.className = "lightbox";
    lb.innerHTML = '<img id="hytte-lb-img" alt="preview">';
    document.body.appendChild(lb);

    var img = lb.querySelector("#hytte-lb-img");
    var scale = 1, tx = 0, ty = 0, dragging = false, sx = 0, sy = 0;
    var apply = function () {
      img.style.transform = "translate(" + tx + "px, " + ty + "px) scale(" + scale + ")";
      img.style.cursor = scale > 1 ? (dragging ? "grabbing" : "grab") : "zoom-in";
    };
    var reset = function () { scale = 1; tx = 0; ty = 0; dragging = false; apply(); };
    lb._reset = reset;

    lb.addEventListener("mousedown", function (e) { if (e.target === lb) closeLightbox(); });
    lb.addEventListener("wheel", function (e) {
      e.preventDefault();
      scale = Math.min(8, Math.max(1, scale * (e.deltaY < 0 ? 1.15 : 1 / 1.15)));
      if (scale === 1) { tx = 0; ty = 0; }
      apply();
    }, { passive: false });
    img.addEventListener("mousedown", function (e) {
      if (scale <= 1) return;
      e.preventDefault();
      dragging = true; sx = e.clientX - tx; sy = e.clientY - ty; apply();
    });
    window.addEventListener("mousemove", function (e) {
      if (!dragging) return;
      tx = e.clientX - sx; ty = e.clientY - sy; apply();
    });
    window.addEventListener("mouseup", function () { if (dragging) { dragging = false; apply(); } });
    img.addEventListener("dblclick", function (e) {
      e.preventDefault();
      if (scale > 1) reset();
      else { scale = 2.5; apply(); }
    });
  }
  $("hytte-lb-img").src = src;
  if (lb._reset) lb._reset();
  lb.classList.add("open");
}

// ══════════════════════════════════════════════════════════════════════════════
// STATE
// ══════════════════════════════════════════════════════════════════════════════

var S = {
  me: metaContent("chat-username"),
  e2eDefault: false,
  pageSize: 50,
  maxGroup: 9,
  channels: new Map(), // id -> channel (server fields + pane, loaded, more, loading, mentions)
  users: new Map(),    // username -> "active" | "away" | "offline"
  current: null,       // open channel id
  thread: null,        // { channel, root, more, loading, followers }
  prompted: new Set(), // channels whose unlock dialog was shown this page
  pendingKey: null,    // key for a conversation being created
  typing: new Map(),   // "channel:parent" -> Map(user -> expiry)
  helloSeen: false,
};

var BROADCAST = ["channel", "all", "here"];

function isDM(ch) { return ch.kind === "dm" || ch.kind === "group"; }

function isOwn(author) { return !!S.me && author === S.me; }

function channelName(ch) {
  if (!isDM(ch)) return ch.name;
  var others = (ch.members || []).filter(function (m) { return m !== S.me; });
  return others.length ? others.join(", ") : S.me;
}

function channelLabel(ch) { return isDM(ch) ? channelName(ch) : "#" + ch.name; }

function memberCount(ch) {
  return ch.kind === "channel" ? S.users.size : (ch.members || []).length;
}

function hashFor(ch, threadId) {
  var h = isDM(ch) ? "#/d/" + ch.id : "#/c/" + encodeURIComponent(ch.name);
  return threadId ? h + "/t/" + threadId : h;
}

function go(ch, threadId) {
  var h = hashFor(ch, threadId);
  if (location.hash === h) route();
  else location.hash = h;
}

// ══════════════════════════════════════════════════════════════════════════════
// WEBSOCKET
// ══════════════════════════════════════════════════════════════════════════════

var ws = null;

function setStatus(ok, text) {
  var el = $("ws-status");
  el.style.color = ok ? "var(--green)" : "var(--danger)";
  el.title = text;
}

function connectWS() {
  var proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(proto + "://" + window.location.host + "/ws");
  ws.onopen = function () { setStatus(true, "Connected"); };
  ws.onclose = function () {
    setStatus(false, "Disconnected — reconnecting…");
    setTimeout(connectWS, 2500);
  };
  ws.onmessage = function (e) {
    var msg;
    try { msg = JSON.parse(e.data); } catch (_) { return; }
    var h = HANDLERS[msg.type];
    if (h) h(msg);
  };
}

function wsSend(type, content) {
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    toast("Not connected — try again in a moment", "error");
    return false;
  }
  ws.send(JSON.stringify({ type: type, content: content }));
  return true;
}

var HANDLERS = {
  hello: onHello,
  history: onHistory,
  chatMessage: onChatMessage,
  chatEdit: onChatUpdate,
  chatReaction: onChatUpdate,
  chatThread: onChatThread,
  chatDelete: onChatDelete,
  channel: onChannel,
  channelRemoved: onChannelRemoved,
  openChannel: onOpenChannel,
  presence: onPresence,
  typing: onTyping,
  chatError: onChatError,
  giphyResult: onGiphyResult,
};

function onHello(h) {
  S.me = h.me;
  S.e2eDefault = !!h.e2eDefault;
  S.pageSize = h.pageSize || 50;
  S.maxGroup = h.maxGroup || 9;
  // A (re)connect starts from a clean slate: anything may have happened
  // while we were away.
  $("panes").innerHTML = "";
  S.channels = new Map();
  (h.channels || []).forEach(function (c) { S.channels.set(c.id, fresh(c)); });
  S.users = new Map();
  (h.users || []).forEach(function (u) { S.users.set(u.name, u.status); });
  S.helloSeen = true;
  sendPresence(true);
  renderSidebar();
  var cur = S.current;
  S.current = null; // force a reload of the open view
  if (S.thread) S.thread.loaded = false;
  route(cur);
  updateTitle();
}

function fresh(c) {
  c.pane = null;
  c.loaded = false;
  c.more = false;
  c.loading = false;
  c.mentions = 0;
  c.threadUnread = c.threadUnread || 0;
  c.unreadThread = c.unreadThread || 0;
  c.threads = new Map();
  return c;
}

// ══════════════════════════════════════════════════════════════════════════════
// ROUTING
// ══════════════════════════════════════════════════════════════════════════════

window.addEventListener("hashchange", function () { route(); });

function parseHash() {
  var m = /^#\/(c|d)\/([^/]+)(?:\/t\/(\d+))?$/.exec(location.hash);
  if (!m) return null;
  var ch = null;
  if (m[1] === "c") {
    var name = decodeURIComponent(m[2]);
    S.channels.forEach(function (c) { if (!isDM(c) && c.name === name) ch = c; });
  } else {
    ch = S.channels.get(Number(m[2])) || null;
  }
  return ch ? { ch: ch, thread: m[3] ? Number(m[3]) : 0 } : null;
}

function route(fallbackId) {
  if (!S.helloSeen) return;
  var r = parseHash();
  if (!r) {
    var ch = S.channels.get(fallbackId) || S.channels.get(1) || S.channels.values().next().value;
    if (!ch) return;
    history.replaceState(null, "", hashFor(ch));
    r = { ch: ch, thread: 0 };
  }
  openChannel(r.ch);
  if (r.thread) openThread(r.ch, r.thread);
  else closeThreadPanel();
  document.body.classList.remove("nav-open");
}

// ══════════════════════════════════════════════════════════════════════════════
// SIDEBAR
// ══════════════════════════════════════════════════════════════════════════════

var LOCK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0110 0v4"/></svg>';
var UNLOCK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 019.9-1"/></svg>';
var OPEN_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M12 9v4"/><path d="M12 17h.01"/><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/></svg>';

function sortedChannels(filter) {
  var out = [];
  S.channels.forEach(function (c) { if (filter(c)) out.push(c); });
  return out.sort(function (a, b) { return channelName(a).localeCompare(channelName(b)); });
}

function sideItem(ch) {
  var a = document.createElement("a");
  a.href = hashFor(ch);
  a.className = "side-item";
  a.classList.toggle("active", ch.id === S.current);
  a.classList.toggle("unread", (ch.unread || 0) > 0 || (ch.threadUnread || 0) > 0);
  a.classList.toggle("insecure", !ch.e2e && S.e2eDefault);
  var icon;
  if (ch.kind === "dm") {
    var other = (ch.members || []).filter(function (m) { return m !== S.me; })[0] || S.me;
    icon = '<span class="side-avatar">' + avatarHTML(other, "avatar-xs") + presenceDot(other) + "</span>";
  } else if (ch.kind === "group") {
    icon = '<span class="side-icon side-count">' + (ch.members || []).length + "</span>";
  } else {
    icon = '<span class="side-icon">' + (ch.kind === "private" ? LOCK_SVG : "#") + "</span>";
  }
  var badge = "";
  var dmUnread = (ch.unread || 0) + (ch.threadUnread || 0);
  if (ch.mentions > 0 || (isDM(ch) && dmUnread > 0)) {
    badge += '<span class="badge">' + Math.min(ch.mentions || dmUnread, 99) + "</span>";
  }
  if (!isDM(ch) && (ch.threadUnread || 0) > 0) {
    badge += '<span class="badge badge-thread" title="Unread replies in followed threads">' + Math.min(ch.threadUnread, 99) + "</span>";
  }
  var sec = ch.e2e
    ? '<span class="side-e2e" title="End-to-end encrypted">' + LOCK_SVG + "</span>"
    : S.e2eDefault ? '<span class="side-insecure" title="Not end-to-end encrypted">' + OPEN_SVG + "</span>" : "";
  a.innerHTML = icon + '<span class="side-name">' + esc(channelName(ch)) + "</span>" + sec + badge;
  return a;
}

function presenceDot(name) {
  var st = S.users.get(name) || "offline";
  return '<span class="dot dot-' + st + '" title="' + st + '"></span>';
}

function renderSidebar() {
  var chs = $("side-channels"), dms = $("side-dms"), people = $("side-people");
  chs.innerHTML = "";
  dms.innerHTML = "";
  people.innerHTML = "";
  sortedChannels(function (c) { return !isDM(c); }).forEach(function (c) { chs.appendChild(sideItem(c)); });
  sortedChannels(isDM).forEach(function (c) { dms.appendChild(sideItem(c)); });
  if (!dms.children.length) dms.innerHTML = '<p class="side-empty">Click someone below to start a conversation.</p>';
  var names = Array.from(S.users.keys()).filter(function (n) { return n !== S.me; });
  var rank = { active: 0, away: 1, offline: 2 };
  names.sort(function (a, b) {
    return (rank[S.users.get(a)] - rank[S.users.get(b)]) || a.localeCompare(b);
  });
  names.forEach(function (n) {
    var b = document.createElement("button");
    b.type = "button";
    b.className = "side-item side-person " + (S.users.get(n) || "offline");
    b.dataset.act = "dm-user";
    b.dataset.user = n;
    b.innerHTML = '<span class="side-avatar">' + avatarHTML(n, "avatar-xs") + presenceDot(n) + "</span>" +
      '<span class="side-name">' + esc(n) + "</span>";
    people.appendChild(b);
  });
  paintAvatars($("sidebar"));
  updateTitle();
}

function updateTitle() {
  var mentions = 0, unread = false;
  S.channels.forEach(function (c) {
    mentions += c.mentions || 0;
    if (isDM(c)) mentions += (c.unread || 0) + (c.threadUnread || 0);
    if ((c.unread || 0) > 0 || (c.threadUnread || 0) > 0) unread = true;
  });
  document.title = (mentions ? "(" + mentions + ") " : unread ? "• " : "") + "hytte";
}

// ══════════════════════════════════════════════════════════════════════════════
// CHANNEL VIEW
// ══════════════════════════════════════════════════════════════════════════════

function currentChannel() { return S.channels.get(S.current) || null; }

function paneFor(ch) {
  if (ch.pane) return ch.pane;
  var p = document.createElement("div");
  p.className = "pane";
  p.dataset.channel = ch.id;
  p.hidden = true;
  p.innerHTML = '<div class="pane-start" hidden></div><div class="msgs"></div>';
  p.addEventListener("scroll", function () {
    if (p.scrollTop < 150 && ch.more && !ch.loading) loadHistory(ch, true);
    if (atBottom(p)) $("new-below").hidden = true;
  });
  $("panes").appendChild(p);
  ch.pane = p;
  return p;
}

function atBottom(el) { return el.scrollHeight - el.clientHeight - el.scrollTop < 60; }

function openChannel(ch) {
  var changed = S.current !== ch.id;
  S.current = ch.id;
  var pane = paneFor(ch);
  document.querySelectorAll("#panes .pane").forEach(function (p) { p.hidden = p !== pane; });
  if (changed) {
    $("new-below").hidden = true;
    var main = COMPOSERS.main;
    if (main.editingId !== null) exitEdit(main);
    main.input.placeholder = "Message " + channelLabel(ch);
  }
  renderHeader();
  if (!ch.loaded && !ch.loading) loadHistory(ch, false);
  ensureKey(ch);
  markSeen(ch);
  renderSidebar();
  renderTyping();
  renderThreadJump();
}

function renderHeader() {
  var ch = currentChannel();
  if (!ch) return;
  $("conv-title").textContent = channelLabel(ch);
  $("conv-topic").textContent = ch.topic || "";
  var badge = $("conv-badge");
  var conv = $("conv");
  conv.classList.toggle("insecure", !ch.e2e && S.e2eDefault);
  if (ch.e2e) {
    var open = E2E.hasKey(ch.id);
    badge.hidden = false;
    badge.className = "conv-badge " + (open ? "secure" : "locked");
    badge.innerHTML = (open ? UNLOCK_SVG : LOCK_SVG) + (open ? " encrypted" : " locked");
    badge.title = open
      ? "End-to-end encrypted. The key is kept " + keepLabel(E2E.modeOf(ch.id)) + "."
      : "End-to-end encrypted. Unlock with the passphrase to read.";
  } else if (S.e2eDefault) {
    badge.hidden = false;
    badge.className = "conv-badge insecure";
    badge.innerHTML = OPEN_SVG + " unencrypted";
    badge.title = "Not end-to-end encrypted: the server, its admins and a tunnel provider can read it.";
  } else {
    badge.hidden = true;
  }
  var lock = $("conv-lock");
  lock.hidden = !ch.e2e;
  if (ch.e2e) {
    var has = E2E.hasKey(ch.id);
    lock.innerHTML = has ? UNLOCK_SVG : LOCK_SVG;
    lock.classList.toggle("unlocked", has);
    lock.title = has ? "Forget the key" : "Unlock with the passphrase";
  }
  var mem = $("conv-members");
  mem.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M23 21v-2a4 4 0 00-3-3.87"/><path d="M16 3.13a4 4 0 010 7.75"/></svg> ' + memberCount(ch);
}

function keepLabel(mode) {
  return mode === "device" ? "on this device" : mode === "session" ? "until this tab closes" : "while this page is open";
}

// ── History ─────────────────────────────────────────────────────────────────

function loadHistory(ch, older) {
  var before = 0;
  if (older) {
    var first = ch.pane && ch.pane.querySelector(".msgs .msg");
    if (!first) return;
    before = Number(first.dataset.id);
  }
  ch.loading = true;
  if (!wsSend("history", { channel: ch.id, before: before, limit: S.pageSize })) ch.loading = false;
}

function onHistory(h) {
  var ch = S.channels.get(h.channel);
  if (!ch) return;
  if (h.parent) return onThreadHistory(ch, h);
  ch.loading = false;
  ch.more = h.more;
  var pane = paneFor(ch);
  var list = pane.querySelector(".msgs");
  var cards = h.messages.map(function (m) { return buildMessage(m, ch, "channel"); });
  var start = pane.querySelector(".pane-start");
  start.hidden = h.more;
  start.innerHTML = startText(ch);

  if (!h.before) {
    h.messages.forEach(function (m) {
      if (m.unreadReplies > 0 && !(S.thread && S.thread.channel === ch.id && S.thread.root === m.id)) {
        ch.threads.set(m.id, m.unreadReplies);
        if (!ch.unreadThread) ch.unreadThread = m.id;
      }
    });
    list.innerHTML = "";
    cards.forEach(function (c) { list.appendChild(c); });
    ch.loaded = true;
    regroup(list);
    renderThreadJump();
    var settle = function () { pane.scrollTop = pane.scrollHeight; };
    settle();
    Promise.all(cards.map(function (c) { return c._rendered; })).then(settle);
    // Ask for the passphrase now that the history is here: a channel
    // without a check value is verified against these messages.
    if (ch.e2e && !E2E.hasKey(ch.id) && S.current === ch.id) ensureKey(ch);
    return;
  }
  h.messages.forEach(function (m) {
    if (m.unreadReplies > 0 && !(S.thread && S.thread.channel === ch.id && S.thread.root === m.id)) {
      ch.threads.set(m.id, m.unreadReplies);
    }
  });
  renderThreadJump();
  // Older page: keep what the user was looking at in place.
  var anchor = list.firstElementChild;
  var anchorTop = anchor ? anchor.getBoundingClientRect().top : 0;
  var frag = document.createDocumentFragment();
  cards.forEach(function (c) { frag.appendChild(c); });
  list.insertBefore(frag, list.firstChild);
  regroup(list);
  var keep = function () {
    if (anchor) pane.scrollTop += anchor.getBoundingClientRect().top - anchorTop;
    anchorTop = anchor ? anchor.getBoundingClientRect().top : 0;
  };
  keep();
  Promise.all(cards.map(function (c) { return c._rendered; })).then(keep);
}

function startText(ch) {
  if (ch.kind === "dm") return "This is the beginning of your conversation with <b>" + esc(channelName(ch)) + "</b>.";
  if (ch.kind === "group") return "This is the beginning of your group conversation.";
  return "This is the very beginning of <b>#" + esc(ch.name) + "</b>." + (ch.topic ? " " + esc(ch.topic) : "");
}

// regroup marks consecutive messages by the same author (within 5 minutes,
// same day) as continuations and puts a divider between days.
function regroup(list) {
  list.querySelectorAll(":scope > .day-sep").forEach(function (d) { d.remove(); });
  var prev = null;
  list.querySelectorAll(":scope > .msg").forEach(function (card) {
    var ts = Number(card.dataset.ts);
    var newDay = ts && (!prev || dayKey(ts) !== dayKey(Number(prev.dataset.ts)));
    if (newDay) {
      var sep = document.createElement("div");
      sep.className = "day-sep";
      sep.innerHTML = "<span>" + esc(fmtDay(ts)) + "</span>";
      list.insertBefore(sep, card);
    }
    var cont = !!prev && !newDay && prev.dataset.author === card.dataset.author &&
      ts - Number(prev.dataset.ts) < 5 * 60 * 1000 && !prev.classList.contains("has-thread");
    card.classList.toggle("cont", cont);
    prev = card;
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// MESSAGES
// ══════════════════════════════════════════════════════════════════════════════

var REACT_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><circle cx="12" cy="12" r="9"/><path d="M8 14s1.5 2 4 2 4-2 4-2"/><line x1="9" y1="9" x2="9.01" y2="9"/><line x1="15" y1="9" x2="15.01" y2="9"/></svg>';
var REPLY_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M21 11.5a8.38 8.38 0 01-.9 3.8 8.5 8.5 0 01-7.6 4.7 8.38 8.38 0 01-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 01-.9-3.8 8.5 8.5 0 014.7-7.6 8.38 8.38 0 013.8-.9h.5a8.48 8.48 0 018 8v.5z"/></svg>';
var COPY_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
var EDIT_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 013 3L7 19l-4 1 1-4 12.5-12.5z"/></svg>';
var DEL_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/></svg>';

// buildMessage renders msg for a context: "channel" (a root in the channel
// stream), "root" (the root on top of a thread) or "reply".
function buildMessage(msg, ch, ctx) {
  var card = document.createElement("div");
  card.className = "msg";
  card.dataset.id = msg.id;
  card.dataset.channel = ch.id;
  card.dataset.ctx = ctx;
  card.dataset.author = msg.author;
  card.dataset.ts = msg.ts || 0;
  card.classList.toggle("own", isOwn(msg.author));
  var time = msg.ts ? fmtTime(msg.ts) : esc(msg.time || "");
  var full = msg.ts ? fmtFull(msg.ts) : msg.time || "";
  card.innerHTML =
    '<div class="msg-gutter">' + avatarHTML(msg.author) +
    '<span class="msg-hover-time" title="' + esc(full) + '">' + time + "</span></div>" +
    '<div class="msg-main">' +
    '<div class="msg-head"><span class="msg-author">' + esc(msg.author) + "</span>" +
    '<span class="msg-ts" title="' + esc(full) + '">' + time + "</span>" +
    '<span class="msg-edited"' + (msg.edited ? "" : " hidden") + ">(edited)</span></div>" +
    '<div class="msg-body"></div>' +
    '<div class="msg-reactions"></div>' +
    '<button type="button" class="msg-thread" data-act="open-thread" hidden></button>' +
    "</div>" +
    '<div class="msg-actions">' +
    '<button class="btn btn-sm btn-ghost" data-act="react" title="Add reaction">' + REACT_SVG + "</button>" +
    (ctx === "channel" ? '<button class="btn btn-sm btn-ghost" data-act="reply" title="Reply in thread">' + REPLY_SVG + "</button>" : "") +
    '<button class="btn btn-sm btn-ghost" data-act="copy" title="Copy">' + COPY_SVG + "</button>" +
    (isOwn(msg.author)
      ? '<button class="btn btn-sm btn-ghost" data-act="edit" title="Edit">' + EDIT_SVG + "</button>" +
        '<button class="btn btn-sm btn-ghost btn-danger-ghost" data-act="delete" title="Delete">' + DEL_SVG + "</button>"
      : "") +
    "</div>";
  card._msg = msg;
  paintAvatars(card);
  var body = card.querySelector(".msg-body");
  body.dataset.raw = msg.content;
  card._rendered = renderBody(body, ch).then(function (plain) {
    card.classList.toggle("mentioned", plain !== null && !isOwn(msg.author) && mentionsMe(plain));
    return plain;
  });
  renderReactions(card, msg.reactions || {});
  renderThreadLink(card, msg);
  return card;
}

function cardsFor(id) {
  return document.querySelectorAll('.msg[data-id="' + Number(id) + '"]');
}

function renderThreadLink(card, msg) {
  var link = card.querySelector(".msg-thread");
  var show = card.dataset.ctx === "channel" && msg.replies > 0;
  card.classList.toggle("has-thread", show);
  link.hidden = !show;
  if (!show) return;
  var ch = S.channels.get(Number(card.dataset.channel));
  var unread = (ch && ch.threads && ch.threads.get(msg.id)) || msg.unreadReplies || 0;
  card.classList.toggle("thread-unread", unread > 0);
  link.classList.toggle("unread", unread > 0);
  var followers = msg.followers || [];
  link.innerHTML =
    (unread > 0 ? '<span class="msg-thread-new">' + unread + " new</span>" : "") +
    '<span class="msg-thread-count">' + msg.replies + (msg.replies === 1 ? " reply" : " replies") + "</span>" +
    '<span class="msg-thread-last">last reply ' + esc(relTime(msg.lastReply)) + "</span>" +
    (followers.indexOf(S.me) >= 0 ? '<span class="msg-thread-following">following</span>' : "");
}

// plaintextOf resolves a stored body to readable text: E2E bodies are
// decrypted with the channel key; null when there's no (right) key.
function plaintextOf(raw, ch) {
  raw = raw || "";
  if (!E2E.isEncrypted(raw)) return Promise.resolve(raw);
  var key = E2E.getKey(ch.id);
  if (!key) return Promise.resolve(null);
  return E2E.decrypt(key, raw);
}

function renderLocked(bodyEl, text) {
  bodyEl.innerHTML = "";
  var span = document.createElement("span");
  span.className = "chat-locked";
  span.textContent = text;
  bodyEl.appendChild(span);
}

function renderBody(bodyEl, ch) {
  var raw = bodyEl.dataset.raw || "";
  var seq = (bodyEl._renderSeq || 0) + 1;
  bodyEl._renderSeq = seq;
  return plaintextOf(raw, ch).then(function (plain) {
    if (bodyEl._renderSeq !== seq) return plain; // superseded by a newer render
    if (plain === null) {
      delete bodyEl.dataset.plain;
      renderLocked(bodyEl, E2E.hasKey(ch.id)
        ? "🔒 [encrypted — wrong key?]"
        : "🔒 encrypted — unlock to read");
      return null;
    }
    bodyEl.dataset.plain = plain;
    renderMarkdown(bodyEl, plain);
    return plain;
  });
}

function renderMarkdown(bodyEl, raw) {
  bodyEl.innerHTML = DOMPurify.sanitize(marked.parse(applyEmoji(raw)));
  bodyEl.querySelectorAll("pre code").forEach(function (code) { hljs.highlightElement(code); });
  collapseLongCode(bodyEl);
  decorateMentions(bodyEl);
  bodyEl.querySelectorAll("img").forEach(function (img) {
    img.classList.add("chat-img");
    img.addEventListener("click", function () { openLightbox(img.src); });
  });
}

function rerenderChannel(ch) {
  var all = [];
  document.querySelectorAll('.msg[data-channel="' + ch.id + '"] .msg-body').forEach(function (b) {
    var card = b.closest(".msg");
    var p = renderBody(b, ch).then(function (plain) {
      card.classList.toggle("mentioned", plain !== null && !isOwn(card.dataset.author) && mentionsMe(plain));
    });
    all.push(p);
  });
  return Promise.all(all);
}

var CODE_MAX_LINES = 10;

function collapseLongCode(bodyEl) {
  bodyEl.querySelectorAll("pre").forEach(function (pre) {
    if (pre.parentElement && pre.parentElement.classList.contains("chat-code")) return;
    var code = pre.querySelector("code");
    var text = (code ? code.textContent : pre.textContent) || "";
    var lines = text.replace(/\n$/, "").split("\n");
    if (lines.length <= CODE_MAX_LINES) return;

    var wrap = document.createElement("div");
    wrap.className = "chat-code collapsed";
    pre.parentNode.insertBefore(wrap, pre);
    wrap.appendChild(pre);

    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "chat-code-toggle";
    var more = "Show more (" + lines.length + " lines) …";
    btn.textContent = more;
    btn.addEventListener("click", function () {
      var collapsed = wrap.classList.toggle("collapsed");
      btn.textContent = collapsed ? more : "Show less";
    });
    wrap.appendChild(btn);
  });
}

// ── Mentions ────────────────────────────────────────────────────────────────

var MENTION_RE = /(^|[^\w@])@([A-Za-z0-9_-]{1,32})\b/g;

function knownMention(name) {
  var n = name.toLowerCase();
  if (BROADCAST.indexOf(n) >= 0) return n;
  var hit = null;
  S.users.forEach(function (_, u) { if (u.toLowerCase() === n) hit = u; });
  return hit;
}

// mentionsMe reports whether plaintext addresses the current user: @me,
// @channel, @all or @here (activeOnly checks sentActive for @here).
function mentionsMe(plain, activeOnly) {
  if (!plain || !S.me) return false;
  var me = S.me.toLowerCase();
  var re = new RegExp(MENTION_RE.source, "g");
  var m;
  while ((m = re.exec(plain))) {
    var n = m[2].toLowerCase();
    if (n === me || n === "channel" || n === "all") return true;
    if (n === "here" && (!activeOnly || sentActive)) return true;
  }
  return false;
}

function hasBroadcastMention(text) {
  var re = new RegExp(MENTION_RE.source, "g");
  var m;
  while ((m = re.exec(text))) if (BROADCAST.indexOf(m[2].toLowerCase()) >= 0) return m[2].toLowerCase();
  return null;
}

// decorateMentions turns @name into a chip, outside code and links.
function decorateMentions(root) {
  var walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode: function (n) {
      return n.parentElement.closest("code, pre, a, .mention") ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT;
    },
  });
  var nodes = [];
  while (walker.nextNode()) if (walker.currentNode.nodeValue.indexOf("@") >= 0) nodes.push(walker.currentNode);
  nodes.forEach(function (node) {
    var text = node.nodeValue;
    var re = new RegExp(MENTION_RE.source, "g");
    var frag = document.createDocumentFragment();
    var last = 0, m, any = false;
    while ((m = re.exec(text))) {
      var who = knownMention(m[2]);
      if (!who) continue;
      any = true;
      var at = m.index + m[1].length;
      frag.appendChild(document.createTextNode(text.slice(last, at)));
      var span = document.createElement("span");
      span.className = "mention";
      var me = BROADCAST.indexOf(who) >= 0 || (S.me && who.toLowerCase() === S.me.toLowerCase());
      if (me) span.classList.add("me");
      span.textContent = "@" + (BROADCAST.indexOf(who) >= 0 ? who : who);
      frag.appendChild(span);
      last = at + 1 + m[2].length;
    }
    if (!any) return;
    frag.appendChild(document.createTextNode(text.slice(last)));
    node.parentNode.replaceChild(frag, node);
  });
}

// ── Reactions ───────────────────────────────────────────────────────────────

var REACTION_PALETTE = ["👍", "🎉", "😄", "🚀", "🔥", "👀", "✅", "❤️", "😢", "🙏"];

function reactionTip() {
  var tip = $("chat-reaction-tip");
  if (!tip) {
    tip = document.createElement("div");
    tip.id = "chat-reaction-tip";
    tip.className = "chat-reaction-tip";
    tip.hidden = true;
    document.body.appendChild(tip);
  }
  return tip;
}

function showReactionTip(chip, emoji, authors) {
  var tip = reactionTip();
  var names = (authors || []).map(function (a) { return esc(a); }).join(", ");
  tip.innerHTML =
    '<span class="chat-reaction-tip-emoji">' + esc(emoji) + "</span>" +
    '<span class="chat-reaction-tip-who">' + names + "</span>";
  tip.hidden = false;
  var r = chip.getBoundingClientRect();
  var tr = tip.getBoundingClientRect();
  var left = r.left + r.width / 2 - tr.width / 2;
  left = Math.max(6, Math.min(left, window.innerWidth - tr.width - 6));
  tip.style.left = left + "px";
  tip.style.top = (r.top - tr.height - 8) + "px";
}

function hideReactionTip() {
  var tip = $("chat-reaction-tip");
  if (tip) tip.hidden = true;
}

function renderReactions(card, reactions) {
  var bar = card.querySelector(".msg-reactions");
  if (!bar) return;
  var id = Number(card.dataset.id);
  bar.innerHTML = "";
  var hasChips = false;
  Object.keys(reactions || {}).forEach(function (emoji) {
    var authors = reactions[emoji] || [];
    if (!authors.length) return;
    hasChips = true;
    var chip = document.createElement("button");
    chip.type = "button";
    chip.className = "chat-reaction" + (S.me && authors.includes(S.me) ? " active" : "");
    chip.onclick = function () { reactMessage(id, emoji); };
    chip.addEventListener("mouseenter", function () { showReactionTip(chip, emoji, authors); });
    chip.addEventListener("mouseleave", hideReactionTip);
    chip.addEventListener("blur", hideReactionTip);
    var em = document.createElement("span");
    em.className = "chat-reaction-emoji";
    em.textContent = emoji;
    var ct = document.createElement("span");
    ct.className = "chat-reaction-count";
    ct.textContent = authors.length;
    chip.appendChild(em);
    chip.appendChild(ct);
    bar.appendChild(chip);
  });
  bar.classList.toggle("has-reactions", hasChips);
}

function reactMessage(id, emoji) {
  wsSend("react", { id: Number(id), emoji: emoji });
}

// ── Emoji data, shortcodes, picker ──────────────────────────────────────────

var EMOJI = {
  smile: "😄", smiley: "😃", grin: "😁", joy: "😂", wink: "😉",
  thumbsup: "👍", "+1": "👍", thumbsdown: "👎", "-1": "👎", eyes: "👀",
  tada: "🎉", fire: "🔥", rocket: "🚀", heart: "❤️", clap: "👏",
  check: "✅", white_check_mark: "✅", x: "❌", eggplant: "🍆",
  pray: "🙏", sob: "😭", "100": "💯", warning: "⚠️", sunglasses: "😎",
};
var EMOJI_NAMES = Object.keys(EMOJI);
var EMOJI_ORDER = Object.keys(EMOJI);
var _emojiCatalog = null;

function applyEmoji(text) {
  return text.replace(/:([a-z0-9+_-]+):/g, function (m, name) { return EMOJI[name] || m; });
}

function loadEmojiData() {
  return fetch("/static/js/emoji.json" + ASSET_QUERY)
    .then(function (r) { return r.ok ? r.json() : Promise.reject(new Error("HTTP " + r.status)); })
    .then(function (data) {
      if (data && data.map) {
        EMOJI = data.map;
        EMOJI_NAMES = Object.keys(EMOJI);
        EMOJI_ORDER = Array.isArray(data.order) && data.order.length ? data.order : EMOJI_NAMES;
        _emojiCatalog = null;
      }
    })
    .catch(function () { /* keep the built-in fallback */ });
}

var reactionTargetId = null;
var MAX_PICKER_RESULTS = 180;

function emojiCatalog() {
  if (_emojiCatalog) return _emojiCatalog;
  var seen = new Set();
  var out = [];
  var push = function (code, emoji) {
    if (!emoji || seen.has(emoji)) return;
    seen.add(emoji);
    out.push({ emoji: emoji, code: code });
  };
  REACTION_PALETTE.forEach(function (emoji) {
    var code = EMOJI_NAMES.find(function (n) { return EMOJI[n] === emoji; }) || "";
    push(code, emoji);
  });
  EMOJI_ORDER.forEach(function (code) { push(code, EMOJI[code]); });
  _emojiCatalog = out;
  return out;
}

function ensureReactionPicker() {
  var pick = $("chat-emoji-picker");
  if (pick) return pick;
  pick = document.createElement("div");
  pick.id = "chat-emoji-picker";
  pick.className = "chat-emoji-picker";
  pick.hidden = true;
  pick.innerHTML =
    '<input type="text" class="chat-emoji-search" placeholder="Search emoji…" />' +
    '<div class="chat-emoji-grid"></div>';
  document.body.appendChild(pick);
  var search = pick.querySelector(".chat-emoji-search");
  search.addEventListener("input", function () { renderEmojiGrid(search.value); });
  search.addEventListener("keydown", function (e) {
    if (e.key === "Escape") { e.preventDefault(); closeReactionPicker(); }
  });
  document.addEventListener("mousedown", function (e) {
    if (!pick.hidden && !pick.contains(e.target)) closeReactionPicker();
  });
  return pick;
}

function emojiSearch(q) {
  var seen = new Set();
  var out = [];
  for (var idx = 0; idx < EMOJI_NAMES.length; idx++) {
    var name = EMOJI_NAMES[idx];
    if (!name.includes(q)) continue;
    var emoji = EMOJI[name];
    if (seen.has(emoji)) continue;
    seen.add(emoji);
    out.push({ emoji: emoji, code: name });
    if (out.length >= MAX_PICKER_RESULTS) break;
  }
  return out;
}

function renderEmojiGrid(query) {
  var picker = $("chat-emoji-picker");
  var grid = picker ? picker.querySelector(".chat-emoji-grid") : null;
  if (!grid) return;
  var q = (query || "").trim().toLowerCase().replace(/:/g, "");
  var list = q ? emojiSearch(q) : emojiCatalog().slice(0, MAX_PICKER_RESULTS);
  grid.innerHTML = "";
  if (!list.length) {
    var none = document.createElement("div");
    none.className = "chat-emoji-none";
    none.textContent = "No emoji found";
    grid.appendChild(none);
    return;
  }
  list.forEach(function (e) {
    var b = document.createElement("button");
    b.type = "button";
    b.className = "chat-emoji-pick";
    b.textContent = e.emoji;
    b.title = ":" + e.code + ":";
    b.onmousedown = function (ev) {
      ev.preventDefault();
      if (reactionTargetId !== null) reactMessage(reactionTargetId, e.emoji);
      closeReactionPicker();
    };
    grid.appendChild(b);
  });
}

function closeReactionPicker() {
  var pick = $("chat-emoji-picker");
  if (pick) pick.hidden = true;
  reactionTargetId = null;
}

function toggleReactionPicker(id, anchor) {
  var pick = ensureReactionPicker();
  if (!pick.hidden && reactionTargetId === id) {
    closeReactionPicker();
    return;
  }
  reactionTargetId = id;
  var search = pick.querySelector(".chat-emoji-search");
  search.value = "";
  renderEmojiGrid("");
  pick.hidden = false;
  var r = anchor.getBoundingClientRect();
  var pr = pick.getBoundingClientRect();
  var left = Math.max(8, Math.min(r.left, window.innerWidth - pr.width - 8));
  var top = r.bottom + 6;
  if (top + pr.height > window.innerHeight - 8) top = r.top - pr.height - 6;
  pick.style.left = left + "px";
  pick.style.top = Math.max(8, top) + "px";
  search.focus();
}

// ══════════════════════════════════════════════════════════════════════════════
// INBOUND EVENTS
// ══════════════════════════════════════════════════════════════════════════════

function onChatMessage(msg) {
  var ch = S.channels.get(msg.channel);
  if (!ch) return;
  clearTyper(ch.id, msg.parent || 0, msg.author);
  if (msg.parent) return onReply(ch, msg);

  ch.lastId = Math.max(ch.lastId || 0, msg.id);
  var viewing = S.current === ch.id && pageVisible();
  var plainP;
  if (ch.loaded) {
    var pane = paneFor(ch);
    var list = pane.querySelector(".msgs");
    var stick = atBottom(pane) || isOwn(msg.author);
    var card = buildMessage(msg, ch, "channel");
    list.appendChild(card);
    regroup(list);
    if (stick) pane.scrollTop = pane.scrollHeight;
    else if (S.current === ch.id) $("new-below").hidden = false;
    plainP = card._rendered.then(function (plain) {
      if (stick) pane.scrollTop = pane.scrollHeight;
      return plain;
    });
  } else {
    plainP = plaintextOf(msg.content, ch);
  }
  if (!isOwn(msg.author) && !viewing) {
    ch.unread = (ch.unread || 0) + 1;
    renderSidebar();
  }
  if (viewing) scheduleMarkRead(ch);
  plainP.then(function (plain) {
    if (isOwn(msg.author)) return;
    if (!viewing && plain !== null && mentionsMe(plain, true)) {
      ch.mentions = (ch.mentions || 0) + 1;
      renderSidebar();
    }
    // Follow/re-follow when mentioned directly in E2E, or via @here/@channel/@all.
    if (plain !== null && mentionsMe(plain, true) && (ch.e2e || hasBroadcastMention(plain) === "here")) {
      wsSend("follow", { id: msg.id, follow: true });
    }
    maybeNotify(ch, msg, plain);
  });
}

function addThreadUnread(ch, rootId, delta) {
  var prev = ch.threads.get(rootId) || 0;
  ch.threads.set(rootId, prev + delta);
  ch.threadUnread = (ch.threadUnread || 0) + delta;
  ch.unreadThread = rootId;
  cardsFor(rootId).forEach(function (card) {
    if (card._msg) {
      card._msg.unreadReplies = prev + delta;
      renderThreadLink(card, card._msg);
    }
  });
}

function clearThreadUnread(ch, rootId) {
  var had = ch.threads.get(rootId) || 0;
  ch.threads.delete(rootId);
  if (had > 0) ch.threadUnread = Math.max(0, (ch.threadUnread || 0) - had);
  else if (ch.unreadThread === rootId && ch.threads.size === 0) ch.threadUnread = 0;
  if (ch.unreadThread === rootId) {
    var next = ch.threads.keys().next();
    ch.unreadThread = next.done ? 0 : next.value;
  }
  cardsFor(rootId).forEach(function (card) {
    if (card._msg) {
      card._msg.unreadReplies = 0;
      renderThreadLink(card, card._msg);
    }
  });
}

function renderThreadJump() {
  var btn = $("thread-jump");
  var ch = currentChannel();
  if (!ch || !(ch.threadUnread > 0 || (ch.threads && ch.threads.size > 0))) {
    btn.hidden = true;
    return;
  }
  var n = ch.threadUnread || 0;
  if (!n) ch.threads.forEach(function (v) { n += v; });
  btn.textContent = n + (n === 1 ? " new thread reply" : " new thread replies") + " →";
  btn.hidden = false;
}

function onReply(ch, msg) {
  var t = S.thread;
  var threadOpen = t && t.root === msg.parent && t.channel === ch.id;
  var viewingThread = pageVisible() && S.current === ch.id && threadOpen;
  var plainP;
  if (threadOpen && t.loaded) {
    var body = $("thread-body");
    var list = body.querySelector(".thread-replies");
    var stick = atBottom(body) || isOwn(msg.author);
    var card = buildMessage(msg, ch, "reply");
    list.appendChild(card);
    regroup(list);
    if (stick) body.scrollTop = body.scrollHeight;
    plainP = card._rendered.then(function (plain) {
      if (stick) body.scrollTop = body.scrollHeight;
      return plain;
    });
  } else {
    plainP = plaintextOf(msg.content, ch);
  }
  if (viewingThread && !isOwn(msg.author)) {
    wsSend("markThreadRead", { channel: ch.id, id: msg.parent, replyId: msg.id });
  }
  plainP.then(function (plain) {
    if (isOwn(msg.author)) return;
    var follows = (msg.followers || []).indexOf(S.me) >= 0;
    var mentioned = plain !== null && mentionsMe(plain, true);
    if (mentioned && !follows) {
      follows = true;
      msg.followers = (msg.followers || []).concat([S.me]);
      wsSend("follow", { id: msg.parent, follow: true });
    }
    if (!viewingThread && (follows || mentioned || isDM(ch))) {
      addThreadUnread(ch, msg.parent, 1);
      if (mentioned && !(S.current === ch.id && pageVisible())) {
        ch.mentions = (ch.mentions || 0) + 1;
      }
      renderSidebar();
      renderThreadJump();
    }
    maybeNotify(ch, msg, plain);
  });
}

function onChatUpdate(msg) {
  var ch = S.channels.get(msg.channel);
  if (!ch) return;
  cardsFor(msg.id).forEach(function (card) {
    card._msg = Object.assign(card._msg || {}, msg);
    var body = card.querySelector(".msg-body");
    if (body.dataset.raw !== msg.content) {
      body.dataset.raw = msg.content;
      renderBody(body, ch);
    }
    card.querySelector(".msg-edited").hidden = !msg.edited;
    renderReactions(card, msg.reactions || {});
    renderThreadLink(card, card._msg);
  });
}

function onChatThread(root) {
  var ch = S.channels.get(root.channel);
  if (ch && ch.threads && ch.threads.has(root.id)) {
    var cur = ch.threads.get(root.id);
    if (cur > (root.replies || 0)) {
      var diff = cur - (root.replies || 0);
      ch.threadUnread = Math.max(0, (ch.threadUnread || 0) - diff);
      if (root.replies > 0) ch.threads.set(root.id, root.replies);
      else ch.threads.delete(root.id);
      renderSidebar();
      renderThreadJump();
    }
  }
  cardsFor(root.id).forEach(function (card) {
    card._msg = Object.assign(card._msg || {}, {
      replies: root.replies, lastReply: root.lastReply, followers: root.followers,
    });
    renderThreadLink(card, card._msg);
  });
  if (ch && ch.pane) regroup(ch.pane.querySelector(".msgs"));
  if (S.thread && S.thread.root === root.id) {
    S.thread.followers = root.followers || [];
    var sep = $("thread-body").querySelector(".thread-sep");
    if (sep) {
      var n = root.replies || 0;
      sep.innerHTML = "<span>" + n + (n === 1 ? " reply" : " replies") + "</span>";
    }
    renderFollow();
  }
}

function onChatDelete(msg) {
  [COMPOSERS.main, COMPOSERS.thread].forEach(function (c) {
    if (c.editingId === msg.id) exitEdit(c);
  });
  cardsFor(msg.id).forEach(function (n) {
    var list = n.parentElement;
    n.remove();
    if (list) regroup(list);
  });
  if (!msg.parent) {
    var ch = S.channels.get(msg.channel);
    if (ch && ch.threads && ch.threads.has(msg.id)) {
      clearThreadUnread(ch, msg.id);
      renderSidebar();
      renderThreadJump();
    }
  }
  if (S.thread && S.thread.root === msg.id) {
    toast("The thread was deleted", "warn");
    var ch = S.channels.get(msg.channel);
    if (ch) go(ch);
  }
}

function onChannel(ev) {
  var c = ev.channel;
  var old = S.channels.get(c.id);
  if (old) {
    var keep = {
      pane: old.pane, loaded: old.loaded, more: old.more, loading: old.loading,
      mentions: old.mentions, unread: old.unread, threadUnread: old.threadUnread,
      unreadThread: old.unreadThread, threads: old.threads, lastId: old.lastId,
    };
    S.channels.set(c.id, Object.assign(c, keep));
  } else {
    S.channels.set(c.id, fresh(c));
  }
  renderSidebar();
  if (S.current === c.id) {
    renderHeader();
    var start = c.pane && c.pane.querySelector(".pane-start");
    if (start) start.innerHTML = startText(c);
  }
}

function onChannelRemoved(ev) {
  var ch = S.channels.get(ev.id);
  if (!ch) return;
  if (ch.pane) ch.pane.remove();
  S.channels.delete(ev.id);
  E2E.forget(ev.id);
  renderSidebar();
  if (S.current === ev.id) {
    S.current = null;
    go(S.channels.get(1) || S.channels.values().next().value);
  }
}

function onOpenChannel(ev) {
  var ch = S.channels.get(ev.id);
  if (!ch) return;
  var pk = S.pendingKey;
  S.pendingKey = null;
  var ready = Promise.resolve();
  if (pk && ch.e2e && !E2E.hasKey(ch.id) && ch.check) {
    ready = E2E.verify(pk.key, ch.check).then(function (ok) {
      if (ok) return E2E.adopt(ch.id, pk.key, pk.raw, pk.keep);
      // An existing conversation with a different passphrase: ask for it.
      toast("This conversation already exists with another passphrase", "warn");
    });
  }
  ready.then(function () { go(ch); });
}

function onPresence(ev) {
  var known = S.users.has(ev.user);
  S.users.set(ev.user, ev.status);
  renderSidebar();
  if (!known) renderHeader();
}

function onChatError(msg) {
  if (pendingGiphy && /^Giphy/.test(msg.message || "")) {
    var p = pendingGiphy;
    pendingGiphy = null;
    clearTimeout(p.timer);
    p.reject(new Error("")); // the toast below already reports it
  }
  var ch = currentChannel();
  if (ch) ch.loading = false;
  toast(msg.message || "Error", "error");
}

// ── Typing ──────────────────────────────────────────────────────────────────

function onTyping(ev) {
  if (isOwn(ev.user)) return;
  var k = ev.channel + ":" + (ev.parent || 0);
  if (!S.typing.has(k)) S.typing.set(k, new Map());
  S.typing.get(k).set(ev.user, Date.now() + 4500);
  renderTyping();
}

function clearTyper(channel, parent, user) {
  var m = S.typing.get(channel + ":" + parent);
  if (m && m.delete(user)) renderTyping();
}

function typersText(channel, parent) {
  var m = S.typing.get(channel + ":" + parent);
  if (!m) return "";
  var now = Date.now();
  var names = [];
  m.forEach(function (exp, u) { if (exp > now) names.push(u); else m.delete(u); });
  if (!names.length) return "";
  if (names.length === 1) return names[0] + " is typing…";
  if (names.length === 2) return names[0] + " and " + names[1] + " are typing…";
  return "Several people are typing…";
}

function renderTyping() {
  $("typing-main").textContent = S.current ? typersText(S.current, 0) : "";
  $("typing-thread").textContent = S.thread ? typersText(S.thread.channel, S.thread.root) : "";
}

setInterval(renderTyping, 1500);

var lastTypingSent = 0;
function sendTyping(comp) {
  var now = Date.now();
  if (now - lastTypingSent < 2500 || !comp.input.value.trim()) return;
  var target = composerTarget(comp);
  if (!target) return;
  lastTypingSent = now;
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify({ type: "typing", content: { channel: target.ch.id, parent: target.parent } }));
  }
}

// ── Presence (active / away) ────────────────────────────────────────────────

var IDLE_AFTER = 10 * 60 * 1000;
var lastInput = Date.now();
var sentActive = true;

function sendPresence(active) {
  sentActive = active;
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify({ type: "presence", content: { active: active } }));
  }
}

function noteInput() {
  lastInput = Date.now();
  if (!sentActive) sendPresence(true);
}

["mousemove", "keydown", "pointerdown", "touchstart", "wheel"].forEach(function (t) {
  window.addEventListener(t, noteInput, { passive: true });
});

setInterval(function () {
  var active = Date.now() - lastInput < IDLE_AFTER;
  if (active !== sentActive) sendPresence(active);
}, 30000);

// ── Read state ──────────────────────────────────────────────────────────────

function pageVisible() { return !document.hidden && document.hasFocus(); }

var markTimer = null;
function scheduleMarkRead(ch) {
  clearTimeout(markTimer);
  markTimer = setTimeout(function () {
    if (ch.lastId && ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: "markRead", content: { channel: ch.id, id: ch.lastId } }));
    }
  }, 800);
}

// markSeen clears a channel's counters once the user is looking at it.
function markSeen(ch) {
  if (!ch || !pageVisible()) return;
  if (S.thread && S.thread.channel === ch.id) {
    clearThreadUnread(ch, S.thread.root);
    var lastReply = $("thread-body").querySelector(".thread-replies .msg:last-child");
    if (lastReply) wsSend("markThreadRead", { channel: ch.id, id: S.thread.root, replyId: Number(lastReply.dataset.id) });
    renderThreadJump();
  }
  if (ch.unread || ch.mentions) {
    ch.unread = 0;
    ch.mentions = 0;
    renderSidebar();
  }
  scheduleMarkRead(ch);
}

document.addEventListener("visibilitychange", function () {
  if (!document.hidden) { noteInput(); markSeen(currentChannel()); }
});
window.addEventListener("focus", function () { markSeen(currentChannel()); });

// ── Desktop notifications (in-tab; Phase 6 moves the rules server-side) ─────

var liveNotifications = [];

function plainPreview(raw) {
  return applyEmoji(raw || "")
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "[image]")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[`*_>#~]/g, "")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, 140);
}

function maybeNotify(ch, msg, plain) {
  var level = notifyLevel();
  if (level === "off" || isOwn(msg.author)) return;
  var threadOpen = S.thread && S.thread.root === msg.parent;
  var viewing = pageVisible() && S.current === ch.id && (!msg.parent || threadOpen);
  if (viewing) return;
  var follows = msg.parent && (msg.followers || []).indexOf(S.me) >= 0;
  var mentioned = plain !== null && mentionsMe(plain, true);
  if (msg.parent && !follows && !mentioned && level !== "all") return;
  var relevant = level === "all" || isDM(ch) || follows || mentioned;
  if (!relevant) return;
  try {
    var where = channelLabel(ch) + (msg.parent ? " (thread)" : "");
    var n = new Notification(msg.author + " · " + where, {
      body: plain === null ? "🔒 encrypted message" : plainPreview(plain) || "(no text)",
      icon: "/static/images/icon-192.png",
      tag: "hytte-" + msg.id,
    });
    liveNotifications.push(n);
    var drop = function () {
      var i = liveNotifications.indexOf(n);
      if (i >= 0) liveNotifications.splice(i, 1);
    };
    n.onclose = drop;
    n.onclick = function () {
      window.focus();
      go(ch, msg.parent || 0);
      n.close();
      drop();
    };
    setTimeout(drop, 30000);
  } catch (_) { /* ignore */ }
}

// ══════════════════════════════════════════════════════════════════════════════
// THREADS
// ══════════════════════════════════════════════════════════════════════════════

function openThread(ch, rootId) {
  var t = S.thread;
  var panel = $("thread");
  panel.hidden = false;
  document.body.classList.add("thread-open");
  clearThreadUnread(ch, rootId);
  renderSidebar();
  renderThreadJump();
  if (t && t.root === rootId && t.channel === ch.id && t.loaded) return;
  S.thread = { channel: ch.id, root: rootId, more: false, loading: true, loaded: false, followers: [] };
  $("thread-where").textContent = channelLabel(ch);
  var body = $("thread-body");
  body.innerHTML = '<div class="thread-root"></div><div class="thread-sep"></div><div class="thread-replies msgs"></div>';
  body.onscroll = function () {
    var th = S.thread;
    if (th && body.scrollTop < 120 && th.more && !th.loading) {
      var first = body.querySelector(".thread-replies .msg");
      if (!first) return;
      th.loading = true;
      wsSend("history", { channel: th.channel, parent: th.root, before: Number(first.dataset.id), limit: S.pageSize });
    }
  };
  var comp = COMPOSERS.thread;
  if (comp.editingId !== null) exitEdit(comp);
  comp.input.placeholder = "Reply in thread…";
  renderFollow();
  renderTyping();
  wsSend("history", { channel: ch.id, parent: rootId, limit: S.pageSize });
}

function onThreadHistory(ch, h) {
  var t = S.thread;
  if (!t || t.root !== h.parent || t.channel !== ch.id) return;
  t.loading = false;
  t.more = h.more;
  var body = $("thread-body");
  var list = body.querySelector(".thread-replies");
  var cards = h.messages.map(function (m) { return buildMessage(m, ch, "reply"); });
  if (h.root) {
    var rootWrap = body.querySelector(".thread-root");
    rootWrap.innerHTML = "";
    rootWrap.appendChild(buildMessage(h.root, ch, "root"));
    t.followers = h.root.followers || [];
    var n = h.root.replies || 0;
    body.querySelector(".thread-sep").innerHTML = "<span>" + n + (n === 1 ? " reply" : " replies") + "</span>";
    renderFollow();
  }
  if (!h.before) {
    list.innerHTML = "";
    cards.forEach(function (c) { list.appendChild(c); });
    t.loaded = true;
    regroup(list);
    var settle = function () { body.scrollTop = body.scrollHeight; };
    settle();
    Promise.all(cards.map(function (c) { return c._rendered; })).then(settle);
    COMPOSERS.thread.input.focus();
    return;
  }
  var anchor = list.firstElementChild;
  var anchorTop = anchor ? anchor.getBoundingClientRect().top : 0;
  var frag = document.createDocumentFragment();
  cards.forEach(function (c) { frag.appendChild(c); });
  list.insertBefore(frag, list.firstChild);
  regroup(list);
  if (anchor) body.scrollTop += anchor.getBoundingClientRect().top - anchorTop;
}

function renderFollow() {
  var btn = $("thread-follow");
  var on = !!S.thread && (S.thread.followers || []).indexOf(S.me) >= 0;
  btn.textContent = on ? "Following" : "Follow";
  btn.classList.toggle("active", on);
  btn.title = on ? "You get notified about new replies — click to stop" : "Get notified about new replies";
}

function closeThreadPanel() {
  S.thread = null;
  $("thread").hidden = true;
  document.body.classList.remove("thread-open");
  var comp = COMPOSERS.thread;
  if (comp && comp.editingId !== null) exitEdit(comp);
  renderTyping();
}

// ══════════════════════════════════════════════════════════════════════════════
// COMPOSER (one for the channel, one for the open thread)
// ══════════════════════════════════════════════════════════════════════════════

var COMPOSERS = {};
var INLINE_IMAGE_MAX = 10 * 1024 * 1024;

function makeComposer(slot, kind) {
  slot.innerHTML =
    '<div class="composer">' +
    '<div class="chat-editing" hidden><span>Editing your message &middot; <b>Esc</b> to cancel</span>' +
    '<button type="button" class="btn btn-sm btn-ghost" data-act="cancel-edit">cancel</button></div>' +
    '<div class="chat-attachments"></div>' +
    '<div class="chat-input-wrap">' +
    '<div class="chat-suggest" hidden></div>' +
    '<textarea class="chat-textarea" rows="1"></textarea>' +
    '<div class="composer-tools">' +
    (metaFlag("chat-upload")
      ? '<button type="button" class="btn btn-sm btn-ghost" data-act="attach" title="Attach a file">' +
        '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M21.44 11.05l-9.19 9.19a6 6 0 01-8.49-8.49l9.19-9.19a4 4 0 015.66 5.66l-9.2 9.19a2 2 0 01-2.83-2.83l8.49-8.48"/></svg></button>'
      : "") +
    '<button type="button" class="btn btn-sm btn-accent" data-act="send" title="Send (Enter)">' +
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg></button>' +
    "</div></div>" +
    (kind === "main"
      ? '<div class="composer-hint"><b>Enter</b> send · <b>Shift+Enter</b> newline · <b>↑</b> edit last · <b>@</b> mention · <b>:</b> emoji' +
        (metaFlag("giphy-enabled") ? " · <code>/giphy &lt;search&gt;</code>" : "") + "</div>"
      : "") +
    "</div>";
  var root = slot.firstElementChild;
  var comp = {
    kind: kind,
    root: root,
    input: root.querySelector(".chat-textarea"),
    suggestBox: root.querySelector(".chat-suggest"),
    attachBar: root.querySelector(".chat-attachments"),
    editBar: root.querySelector(".chat-editing"),
    editingId: null,
    pending: [],
    sending: false,
    sug: { matches: [], index: 0, start: -1 },
  };
  root._composer = comp;
  var input = comp.input;
  input.addEventListener("keydown", function (e) { handleComposerKey(comp, e); });
  input.addEventListener("paste", function (e) { handleComposerPaste(comp, e); });
  input.addEventListener("input", function () { autosize(input); updateSuggest(comp); sendTyping(comp); });
  input.addEventListener("keyup", function (e) {
    if (e.key.startsWith("Arrow") || e.key === "Home" || e.key === "End") {
      if (!suggestOpen(comp)) updateSuggest(comp);
    }
  });
  input.addEventListener("blur", function () { setTimeout(function () { closeSuggest(comp); }, 150); });
  return comp;
}

function autosize(ta) {
  ta.style.height = "auto";
  ta.style.height = Math.min(ta.scrollHeight, 200) + "px";
}

function composerOf(el) {
  var r = el.closest(".composer");
  return r ? r._composer : null;
}

// composerTarget is where a composer posts: the open channel, or the thread.
function composerTarget(comp) {
  if (comp.kind === "thread") {
    if (!S.thread) return null;
    var tch = S.channels.get(S.thread.channel);
    return tch ? { ch: tch, parent: S.thread.root } : null;
  }
  var ch = currentChannel();
  return ch ? { ch: ch, parent: 0 } : null;
}

// ── Suggestions: :emoji: and @mentions ──────────────────────────────────────

function suggestOpen(comp) { return !comp.suggestBox.hidden; }

function closeSuggest(comp) {
  comp.suggestBox.hidden = true;
  comp.suggestBox.innerHTML = "";
  comp.sug = { matches: [], index: 0, start: -1 };
}

function currentToken(input) {
  var pos = input.selectionStart;
  if (pos !== input.selectionEnd) return null;
  var upto = input.value.slice(0, pos);
  var m = /(^|\s)([:@])([a-z0-9+_-]*)$/i.exec(upto);
  if (!m) return null;
  return { kind: m[2], query: m[3].toLowerCase(), start: pos - m[3].length - 1 };
}

function mentionCandidates(q) {
  var t = composerTargetForSuggest();
  var pool = [];
  if (t && t.ch.kind !== "channel") pool = (t.ch.members || []).slice();
  else pool = Array.from(S.users.keys());
  var out = pool
    .filter(function (n) { return n !== S.me && n.toLowerCase().indexOf(q) >= 0; })
    .sort(function (a, b) {
      return (a.toLowerCase().indexOf(q) === 0 ? 0 : 1) - (b.toLowerCase().indexOf(q) === 0 ? 0 : 1) || a.localeCompare(b);
    })
    .map(function (n) { return { insert: "@" + n + " ", label: n, icon: avatarHTML(n, "avatar-xs") + presenceDot(n) }; });
  var hints = { channel: "notify everyone in this conversation", all: "notify everyone in this conversation", here: "notify everyone who is active now" };
  BROADCAST.forEach(function (b) {
    if (b.indexOf(q) === 0) out.push({ insert: "@" + b + " ", label: b, note: hints[b], icon: '<span class="sug-at">@</span>' });
  });
  return out.slice(0, 8);
}

var suggestFor = null;
function composerTargetForSuggest() { return suggestFor ? composerTarget(suggestFor) : null; }

function updateSuggest(comp) {
  var tok = currentToken(comp.input);
  if (!tok || (tok.kind === ":" && tok.query.length < 1)) {
    closeSuggest(comp);
    return;
  }
  var matches;
  if (tok.kind === "@") {
    suggestFor = comp;
    matches = mentionCandidates(tok.query);
  } else {
    var q = tok.query;
    matches = EMOJI_NAMES
      .filter(function (name) { return name.includes(q); })
      .sort(function (a, b) {
        return (a.startsWith(q) ? 0 : 1) - (b.startsWith(q) ? 0 : 1) || a.localeCompare(b);
      })
      .slice(0, 8)
      .map(function (name) {
        return { insert: EMOJI[name] + " ", label: ":" + name + ":", icon: '<span class="chat-suggest-emoji">' + EMOJI[name] + "</span>" };
      });
  }
  if (!matches.length) {
    closeSuggest(comp);
    return;
  }
  comp.sug = { matches: matches, index: 0, start: tok.start };
  renderSuggest(comp);
}

function renderSuggest(comp) {
  var box = comp.suggestBox;
  box.innerHTML = "";
  comp.sug.matches.forEach(function (m, i) {
    var row = document.createElement("button");
    row.type = "button";
    row.className = "chat-suggest-item" + (i === comp.sug.index ? " active" : "");
    row.innerHTML = m.icon + '<span class="chat-suggest-code">' + esc(m.label) + "</span>" +
      (m.note ? '<span class="chat-suggest-note">' + esc(m.note) + "</span>" : "");
    row.addEventListener("mousedown", function (e) {
      e.preventDefault();
      acceptSuggest(comp, i);
    });
    box.appendChild(row);
  });
  paintAvatars(box);
  box.hidden = false;
}

function moveSuggest(comp, delta) {
  var n = comp.sug.matches.length;
  if (!n) return;
  comp.sug.index = (comp.sug.index + delta + n) % n;
  renderSuggest(comp);
}

function acceptSuggest(comp, i) {
  var input = comp.input;
  var choice = comp.sug.matches[i == null ? comp.sug.index : i];
  if (!choice) return;
  var pos = input.selectionStart;
  var before = input.value.slice(0, comp.sug.start);
  var after = input.value.slice(pos);
  input.value = before + choice.insert + after;
  var caret = before.length + choice.insert.length;
  input.setSelectionRange(caret, caret);
  closeSuggest(comp);
  input.focus();
}

// ── Attachments ─────────────────────────────────────────────────────────────

function handleComposerPaste(comp, e) {
  var items = (e.clipboardData && e.clipboardData.items) || [];
  var handled = false;
  for (var idx = 0; idx < items.length; idx++) {
    var item = items[idx];
    if (item.kind === "file" && item.type.startsWith("image/")) {
      var file = item.getAsFile();
      if (!file) continue;
      handled = true;
      addPastedImage(comp, file);
    }
  }
  if (handled) e.preventDefault();
}

function addPastedImage(comp, file) {
  if (metaFlag("persist-chat-images") && metaFlag("chat-upload")) {
    uploadChatFile(file)
      .then(function (res) {
        comp.pending.push({ preview: res.url, markdown: "![" + res.name + "](" + res.url + ")" });
        renderAttachments(comp);
      })
      .catch(function (err) { toast("Upload failed: " + err.message, "error"); });
    return;
  }
  var reader = new FileReader();
  reader.onload = function () {
    var url = reader.result;
    if (url.length > INLINE_IMAGE_MAX) {
      toast("Image too large to inline — attach it instead", "error");
      return;
    }
    comp.pending.push({ preview: url, markdown: "![pasted image](" + url + ")" });
    renderAttachments(comp);
  };
  reader.readAsDataURL(file);
}

function uploadChatFile(file) {
  var fd = new FormData();
  fd.append("file", file);
  return fetch("/chat/upload", {
    method: "POST",
    headers: { "X-CSRF-Token": csrf() },
    body: fd,
  }).then(function (r) {
    if (!r.ok) return r.text().then(function (t) { throw new Error(t.trim() || "HTTP " + r.status); });
    return r.json();
  });
}

var attachFor = null;
function openAttach(comp) {
  attachFor = comp;
  $("file-input").click();
}

function handleChatFile(e) {
  var comp = attachFor || COMPOSERS.main;
  var files = Array.from(e.target.files || []);
  e.target.value = "";
  var t = composerTarget(comp);
  if (t && t.ch.e2e) {
    toast("Note: attached files are stored unencrypted on the server; only the link is encrypted", "warn");
  }
  files.forEach(function (file) {
    uploadChatFile(file)
      .then(function (res) {
        var md = (res.isImage ? "!" : "") + "[" + res.name + "](" + res.url + ")";
        insertAtCaret(comp.input, md);
        toast("Uploaded " + res.name, "success");
      })
      .catch(function (err) { toast("Upload failed: " + err.message, "error"); });
  });
}

function insertAtCaret(input, text) {
  var start = input.selectionStart != null ? input.selectionStart : input.value.length;
  var end = input.selectionEnd != null ? input.selectionEnd : input.value.length;
  var before = input.value.slice(0, start);
  var after = input.value.slice(end);
  var sep = before && !before.endsWith("\n") ? "\n" : "";
  input.value = before + sep + text + after;
  var caret = (before + sep + text).length;
  input.setSelectionRange(caret, caret);
  autosize(input);
  input.focus();
}

function renderAttachments(comp) {
  var bar = comp.attachBar;
  bar.innerHTML = "";
  comp.pending.forEach(function (att, i) {
    var chip = document.createElement("div");
    chip.className = "chat-attachment";
    var img = document.createElement("img");
    img.src = att.preview;
    img.alt = "pasted image";
    var rm = document.createElement("button");
    rm.type = "button";
    rm.className = "chat-attachment-remove";
    rm.title = "Remove";
    rm.textContent = "×";
    rm.onclick = function () { comp.pending.splice(i, 1); renderAttachments(comp); };
    chip.appendChild(img);
    chip.appendChild(rm);
    bar.appendChild(chip);
  });
  bar.classList.toggle("has-attachments", comp.pending.length > 0);
}

function composeBody(comp, text) {
  if (!comp.pending.length) return text;
  var imgs = comp.pending.map(function (a) { return a.markdown; }).join("\n\n");
  return text ? text + "\n\n" + imgs : imgs;
}

// ── Editing ─────────────────────────────────────────────────────────────────

function ownCards(comp) {
  var scope = comp.kind === "thread" ? $("thread-body").querySelector(".thread-replies") : currentChannel() && currentChannel().pane;
  if (!scope) return [];
  var out = [];
  scope.querySelectorAll(".msg").forEach(function (card) {
    var body = card.querySelector(".msg-body");
    if (isOwn(card.dataset.author) && body.dataset.plain != null) out.push(Number(card.dataset.id));
  });
  return out;
}

function plainOf(id) {
  var body = document.querySelector('.msg[data-id="' + id + '"] .msg-body');
  return body && body.dataset.plain != null ? body.dataset.plain : null;
}

function loadEdit(comp, id) {
  var raw = plainOf(id);
  if (raw == null) return;
  comp.pending = [];
  renderAttachments(comp);
  closeSuggest(comp);
  document.querySelectorAll(".msg.editing").forEach(function (c) { c.classList.remove("editing"); });
  comp.editingId = id;
  comp.input.value = raw;
  autosize(comp.input);
  comp.input.focus();
  comp.input.setSelectionRange(raw.length, raw.length);
  comp.editBar.hidden = false;
  cardsFor(id).forEach(function (c) { c.classList.add("editing"); });
}

function exitEdit(comp) {
  if (comp.editingId !== null) cardsFor(comp.editingId).forEach(function (c) { c.classList.remove("editing"); });
  comp.editingId = null;
  comp.input.value = "";
  autosize(comp.input);
  comp.pending = [];
  renderAttachments(comp);
  closeSuggest(comp);
  comp.editBar.hidden = true;
}

function handleComposerKey(comp, e) {
  var input = comp.input;
  if (suggestOpen(comp)) {
    if (e.key === "ArrowDown") { e.preventDefault(); moveSuggest(comp, 1); return; }
    if (e.key === "ArrowUp") { e.preventDefault(); moveSuggest(comp, -1); return; }
    if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); acceptSuggest(comp); return; }
    if (e.key === "Escape") { e.preventDefault(); closeSuggest(comp); return; }
  }
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    send(comp);
    return;
  }
  if (e.key === "Escape" && comp.editingId !== null) {
    e.preventDefault();
    exitEdit(comp);
    input.focus();
    return;
  }
  if (e.key === "ArrowUp") {
    var own = ownCards(comp);
    if (!own.length) return;
    if (comp.editingId === null) {
      if (input.value.trim() !== "") return;
      loadEdit(comp, own[own.length - 1]);
      e.preventDefault();
    } else if (input.selectionStart === 0 && input.selectionEnd === 0) {
      var pos = own.indexOf(comp.editingId);
      if (pos > 0) loadEdit(comp, own[pos - 1]);
      e.preventDefault();
    }
    return;
  }
  if (e.key === "ArrowDown" && comp.editingId !== null) {
    var atEnd = input.selectionStart === input.value.length && input.selectionEnd === input.value.length;
    if (!atEnd) return;
    var ids = ownCards(comp);
    var idx = ids.indexOf(comp.editingId);
    if (idx >= 0 && idx < ids.length - 1) loadEdit(comp, ids[idx + 1]);
    else exitEdit(comp);
    e.preventDefault();
  }
}

// ── Sending ─────────────────────────────────────────────────────────────────

// seal encrypts a body for an E2E conversation; plaintext elsewhere.
function seal(ch, body) {
  if (!ch.e2e) return Promise.resolve(body);
  if (!E2E.hasKey(ch.id)) {
    openUnlock(ch);
    return Promise.reject(new Error("Unlock this conversation before sending"));
  }
  return E2E.encrypt(E2E.getKey(ch.id), body);
}

function giphyCommand(text) {
  var m = /^\/giphy\s+([\s\S]*)$/.exec(text);
  return m ? m[1].trim() : null;
}

var pendingGiphy = null;

function resolveGiphy(query) {
  return new Promise(function (resolve, reject) {
    var timer = setTimeout(function () {
      if (pendingGiphy && pendingGiphy.timer === timer) {
        pendingGiphy = null;
        reject(new Error("Giphy: request timed out"));
      }
    }, 15000);
    pendingGiphy = { query: query, resolve: resolve, reject: reject, timer: timer };
    wsSend("giphySearch", { query: query });
  });
}

function onGiphyResult(msg) {
  if (!pendingGiphy || pendingGiphy.query !== msg.query) return;
  var p = pendingGiphy;
  pendingGiphy = null;
  clearTimeout(p.timer);
  p.resolve(msg.markdown);
}

function send(comp) {
  if (comp.sending) return;
  var t = composerTarget(comp);
  if (!t) return;
  var input = comp.input;
  var txt = input.value.trim();
  var body = composeBody(comp, txt);
  if (!body) return;
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    toast("Not connected — try again in a moment", "error");
    return;
  }
  closeSuggest(comp);

  if (comp.editingId !== null) {
    var id = comp.editingId;
    comp.sending = true;
    seal(t.ch, body)
      .then(function (content) {
        wsSend("editMessage", { id: id, content: content });
        exitEdit(comp);
        input.focus();
      })
      .catch(function (err) { toast(err.message, "error"); })
      .then(function () { comp.sending = false; });
    return;
  }

  var broadcast = hasBroadcastMention(txt);
  var n = memberCount(t.ch);
  var confirmed = broadcast && n > 10
    ? confirmDialog("Notify " + n + " people?", "@" + broadcast + " notifies " +
        (broadcast === "here" ? "everyone active in " : "all " + n + " members of ") + channelLabel(t.ch) + ".", "Send")
    : Promise.resolve(true);

  confirmed.then(function (ok) {
    if (!ok) return;
    // In E2E conversations the server can't see "/giphy …": resolve the
    // GIF first and encrypt the resulting markdown like any other message.
    var giphyQuery = t.ch.e2e && !comp.pending.length ? giphyCommand(txt) : null;
    if (t.ch.e2e && !E2E.hasKey(t.ch.id)) {
      openUnlock(t.ch);
      toast("Unlock this conversation before sending", "error");
      return;
    }
    comp.sending = true;
    var ready = giphyQuery !== null ? resolveGiphy(giphyQuery) : Promise.resolve(body);
    ready
      .then(function (b) { return seal(t.ch, b); })
      .then(function (content) {
        wsSend("newMessage", { channel: t.ch.id, parent: t.parent, content: content });
        input.value = "";
        autosize(input);
        comp.pending = [];
        renderAttachments(comp);
        input.focus();
      })
      .catch(function (err) { if (err && err.message) toast(err.message, "error"); })
      .then(function () { comp.sending = false; });
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// ENCRYPTION: unlock, forget
// ══════════════════════════════════════════════════════════════════════════════

var unlockTarget = null;

// ensureKey makes an E2E conversation readable: a key kept in this tab or
// on this device is used silently, otherwise we ask (once per page).
function ensureKey(ch) {
  if (!ch.e2e || E2E.hasKey(ch.id)) return;
  if (!E2E.supported) {
    if (!S.prompted.has(ch.id)) {
      S.prompted.add(ch.id);
      toast("End-to-end encryption needs HTTPS or localhost — this conversation can't be read here", "error");
    }
    return;
  }
  E2E.restore(ch).then(function (ok) {
    if (ok) {
      rerenderChannel(ch);
      if (S.current === ch.id) renderHeader();
      return;
    }
    if (S.current === ch.id && !S.prompted.has(ch.id) && ch.loaded) {
      S.prompted.add(ch.id);
      openUnlock(ch);
    }
  });
}

function openUnlock(ch) {
  if (!E2E.supported) {
    toast("End-to-end encryption needs HTTPS or localhost", "error");
    return;
  }
  unlockTarget = ch.id;
  var f = $("unlock-form");
  f.reset();
  $("unlock-title").textContent = "Unlock " + channelLabel(ch);
  f.querySelector(".lock-icon").innerHTML = LOCK_SVG;
  showModal("unlock-modal");
}

function candidates(ch) {
  var out = [];
  document.querySelectorAll('.msg[data-channel="' + ch.id + '"] .msg-body').forEach(function (b) {
    if (E2E.isEncrypted(b.dataset.raw)) out.push(b.dataset.raw);
  });
  return out;
}

function submitUnlock(e) {
  e.preventDefault();
  var ch = S.channels.get(unlockTarget);
  if (!ch) return;
  var f = e.target;
  var pass = f.passphrase.value;
  var keep = f.querySelector('input[name="keep"]:checked').value;
  var btn = f.querySelector('button[type="submit"]');
  btn.disabled = true;
  btn.textContent = "Deriving key…";
  E2E.unlock(ch, pass, keep, candidates(ch))
    .then(function (res) {
      if (res.check) wsSend("setChannelCheck", { channel: ch.id, check: res.check });
      closeModals();
      toast("Unlocked " + channelLabel(ch), "success");
      if (S.current === ch.id) renderHeader();
      return rerenderChannel(ch);
    })
    .catch(function (err) { toast(err.message, "error"); })
    .then(function () {
      btn.disabled = false;
      btn.textContent = "Unlock";
    });
}

function forgetKey(ch) {
  E2E.forget(ch.id).then(function () {
    [COMPOSERS.main, COMPOSERS.thread].forEach(function (c) { if (c.editingId !== null) exitEdit(c); });
    renderHeader();
    rerenderChannel(ch);
    toast("Key forgotten for " + channelLabel(ch), "success");
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// MODALS & DIALOGS
// ══════════════════════════════════════════════════════════════════════════════

function showModal(id) {
  closeMenus();
  var m = $(id);
  m.hidden = false;
  var first = m.querySelector("input:not([type=checkbox]):not([type=radio]):not([hidden]), textarea");
  if (first) setTimeout(function () { first.focus(); }, 0);
}

function closeModals() {
  var resolvers = dialogResolve;
  dialogResolve = null;
  document.querySelectorAll(".modal-backdrop").forEach(function (m) { m.hidden = true; });
  if (resolvers) resolvers(null);
}

var dialogResolve = null;

// dialog opens the generic modal. body is HTML; ok: button label or null
// (information only). Resolves with the form on submit, null on cancel.
function dialog(title, body, ok, cancel) {
  closeModals();
  $("dialog-title").textContent = title;
  $("dialog-body").innerHTML = body;
  $("dialog-ok").hidden = !ok;
  $("dialog-ok").textContent = ok || "OK";
  $("dialog-cancel").textContent = cancel || (ok ? "Cancel" : "Close");
  paintAvatars($("dialog-body"));
  showModal("dialog-modal");
  return new Promise(function (resolve) { dialogResolve = resolve; });
}

$("dialog-form").addEventListener("submit", function (e) {
  e.preventDefault();
  var r = dialogResolve;
  dialogResolve = null;
  $("dialog-modal").hidden = true;
  if (r) r(e.target);
});

function confirmDialog(title, text, ok) {
  return dialog(title, '<p class="modal-text">' + esc(text) + "</p>", ok || "OK").then(function (f) { return !!f; });
}

function peopleChecklist(names, checked, name) {
  if (!names.length) return '<p class="modal-note">Nobody to add.</p>';
  return '<div class="people-pick">' + names.map(function (n) {
    return '<label class="people-row" data-name="' + esc(n.toLowerCase()) + '">' +
      '<input type="checkbox" name="' + (name || "user") + '" value="' + esc(n) + '"' + (checked.indexOf(n) >= 0 ? " checked" : "") + ">" +
      avatarHTML(n, "avatar-xs") + presenceDot(n) + "<span>" + esc(n) + "</span></label>";
  }).join("") + "</div>";
}

function checkedValues(form, name) {
  return Array.from(form.querySelectorAll('input[name="' + name + '"]:checked')).map(function (i) { return i.value; });
}

// ── New channel / new DM ────────────────────────────────────────────────────

var createMode = "channel";

function openCreate(mode, preselect) {
  createMode = mode;
  var f = $("create-form");
  f.reset();
  f.classList.toggle("mode-dm", mode === "dm");
  $("create-title").textContent = mode === "dm" ? "New direct message" : "New channel";
  $("create-submit").textContent = mode === "dm" ? "Start conversation" : "Create channel";
  $("create-people-label").textContent = mode === "dm" ? "With (up to " + (S.maxGroup - 1) + " people)" : "Members";
  var others = Array.from(S.users.keys()).filter(function (n) { return n !== S.me; }).sort();
  $("create-people").innerHTML = peopleChecklist(others, preselect || []);
  paintAvatars($("create-people"));
  var enc = f.e2e;
  enc.checked = S.e2eDefault && E2E.supported;
  enc.disabled = !E2E.supported;
  updateCreateForm();
  showModal("create-modal");
  if (mode === "dm" && preselect && preselect.length) setTimeout(function () { (enc.checked ? f.pass : $("create-submit")).focus(); }, 0);
}

function updateCreateForm() {
  var f = $("create-form");
  var e2e = f.e2e.checked;
  f.classList.toggle("encrypted", e2e);
  f.classList.toggle("show-people", createMode === "dm" || f.private.checked);
  $("create-insecure").hidden = e2e || !S.e2eDefault;
  f.pass.required = e2e;
  f.pass2.required = e2e;
  f.name.required = createMode === "channel";
}

$("create-form").addEventListener("change", updateCreateForm);
$("create-form").addEventListener("input", function (e) {
  if (e.target.name === "name") e.target.value = e.target.value.toLowerCase().replace(/\s+/g, "-");
  if (e.target.name === "filter") {
    var q = e.target.value.trim().toLowerCase();
    document.querySelectorAll("#create-people .people-row").forEach(function (r) {
      r.hidden = q && r.dataset.name.indexOf(q) < 0;
    });
  }
});

function submitCreate(e) {
  e.preventDefault();
  var f = e.target;
  var e2e = f.e2e.checked;
  var users = checkedValues(f, "user");
  if (createMode === "dm") {
    if (!users.length) return toast("Pick at least one person", "error");
    if (users.length > S.maxGroup - 1) return toast("A group conversation has at most " + S.maxGroup + " people — use a private channel", "error");
    var existing = findDM(users);
    if (existing) {
      closeModals();
      go(existing);
      return;
    }
  }
  if (e2e) {
    if (f.pass.value.length < 8) return toast("Use a passphrase of at least 8 characters", "error");
    if (f.pass.value !== f.pass2.value) return toast("The passphrases don't match", "error");
  }
  var btn = $("create-submit");
  btn.disabled = true;
  var label = btn.textContent;
  btn.textContent = e2e ? "Deriving key…" : "Creating…";
  var secret = e2e ? E2E.newSecret(f.pass.value) : Promise.resolve(null);
  secret
    .then(function (s) {
      S.pendingKey = s ? { key: s.key, raw: s.raw, keep: f.keep.value } : null;
      var enc = s ? { e2e: true, salt: s.salt, check: s.check } : { e2e: false };
      var ok = createMode === "dm"
        ? wsSend("openDM", Object.assign({ users: users }, enc))
        : wsSend("createChannel", Object.assign({
            name: f.name.value.trim(), topic: f.topic.value.trim(), private: f.private.checked, members: users,
          }, enc));
      if (ok) closeModals();
    })
    .catch(function (err) { toast(err.message, "error"); })
    .then(function () { btn.disabled = false; btn.textContent = label; });
}

// findDM returns the existing DM/group with exactly these people (plus me).
function findDM(users) {
  var want = users.concat([S.me]).sort().join("\n");
  var hit = null;
  S.channels.forEach(function (c) {
    if (isDM(c) && (c.members || []).slice().sort().join("\n") === want) hit = c;
  });
  return hit;
}

function dmUser(name) {
  var existing = findDM([name]);
  if (existing) return go(existing);
  if (S.e2eDefault) return openCreate("dm", [name]);
  wsSend("openDM", { users: [name], e2e: false });
}

// ── Conversation menu ───────────────────────────────────────────────────────

function convMenuItems(ch) {
  var items = [];
  if (!isDM(ch)) items.push(["set-topic", "Set topic"]);
  if (ch.kind === "private") items.push(["invite", "Invite people"]);
  items.push(["members", "Members"]);
  items.push(["export", ch.e2e ? "Export (encrypted JSON)" : "Export (JSON)"]);
  if (ch.e2e && E2E.hasKey(ch.id)) {
    items.push(["export-plain", "Export decrypted (JSON)"]);
    items.push(["forget-key", "Forget key " + keepLabel(E2E.modeOf(ch.id))]);
  }
  if (ch.kind === "private" || ch.kind === "group") items.push(["leave", "Leave", "danger"]);
  return items;
}

function openConvMenu() {
  var ch = currentChannel();
  if (!ch) return;
  var m = $("conv-menu");
  m.innerHTML = convMenuItems(ch).map(function (it) {
    return '<button role="menuitem" data-act="' + it[0] + '"' + (it[2] ? ' class="' + it[2] + '"' : "") + "><span>" + esc(it[1]) + "</span></button>";
  }).join("");
  toggleMenu("conv-menu");
}

function showMembers(ch) {
  var names = ch.kind === "channel" ? Array.from(S.users.keys()) : (ch.members || []).slice();
  names.sort();
  var html = '<div class="people-list">' + names.map(function (n) {
    return '<div class="people-row">' + avatarHTML(n, "avatar-xs") + presenceDot(n) + "<span>" + esc(n) + (n === S.me ? " (you)" : "") +
      '</span><span class="people-status">' + esc(S.users.get(n) || "offline") + "</span></div>";
  }).join("") + "</div>";
  dialog(channelLabel(ch) + " · " + names.length + (names.length === 1 ? " member" : " members"), html, null);
}

function inviteTo(ch) {
  var others = Array.from(S.users.keys()).filter(function (n) { return (ch.members || []).indexOf(n) < 0; }).sort();
  var note = ch.e2e ? '<p class="modal-note">This channel is encrypted: share its passphrase with the people you invite.</p>' : "";
  dialog("Invite to " + channelLabel(ch), peopleChecklist(others, []) + note, others.length ? "Invite" : null).then(function (f) {
    if (!f) return;
    var users = checkedValues(f, "user");
    if (users.length) wsSend("invite", { channel: ch.id, users: users });
  });
}

function setTopic(ch) {
  dialog("Topic of " + channelLabel(ch),
    '<label class="auth-field"><span>Topic</span><input class="auth-input" name="topic" maxlength="250" value="' + esc(ch.topic || "") + '"></label>',
    "Save").then(function (f) {
    if (f) wsSend("setTopic", { channel: ch.id, topic: f.topic.value });
  });
}

function leave(ch) {
  confirmDialog("Leave " + channelLabel(ch) + "?", ch.kind === "private"
    ? "You can only come back if a member invites you again."
    : "You won't get messages from this group any more.", "Leave").then(function (ok) {
    if (ok) wsSend("leave", ch.id);
  });
}

function exportChannel(ch, decrypted) {
  var url = "/chat/download?channel=" + ch.id;
  if (!decrypted) {
    window.open(url, "_blank");
    return;
  }
  fetch(url).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    return r.json();
  }).then(function (msgs) {
    var key = E2E.getKey(ch.id);
    return Promise.all(msgs.map(function (m) {
      return (E2E.isEncrypted(m.content) ? E2E.decrypt(key, m.content) : Promise.resolve(m.content)).then(function (p) {
        m.content = p === null ? "[could not decrypt]" : p;
        return m;
      });
    }));
  }).then(function (msgs) {
    var blob = new Blob([JSON.stringify(msgs, null, 4)], { type: "application/json" });
    var a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = Math.floor(Date.now() / 1000) + "-" + (ch.name || "dm") + "-decrypted.json";
    a.click();
    setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
  }).catch(function (err) { toast("Export failed: " + err.message, "error"); });
}

// ── Change password ─────────────────────────────────────────────────────────

function submitChangePassword(e) {
  e.preventDefault();
  var fd = new FormData(e.target);
  if (fd.get("new") !== fd.get("new2")) {
    toast("New passwords do not match", "error");
    return;
  }
  fetch("/auth/change-password", {
    method: "POST",
    headers: { "X-CSRF-Token": csrf() },
    body: new URLSearchParams(fd),
  })
    .then(function (r) {
      if (r.ok) {
        closeModals();
        toast("Password changed", "success");
        return;
      }
      return r.text().then(function (t) { throw new Error(t.trim() || "HTTP " + r.status); });
    })
    .catch(function (err) { toast(err.message, "error"); });
}

// ── Menus ───────────────────────────────────────────────────────────────────

function closeMenus() {
  document.querySelectorAll(".menu").forEach(function (m) { m.hidden = true; });
}

function toggleMenu(id) {
  var m = $(id);
  var open = m.hidden;
  closeMenus();
  m.hidden = !open;
}

// ══════════════════════════════════════════════════════════════════════════════
// ACTIONS (one delegated click handler for every data-act)
// ══════════════════════════════════════════════════════════════════════════════

var ACTIONS = {
  "toggle-nav": function () { document.body.classList.toggle("nav-open"); },
  "close-drawers": function () {
    document.body.classList.remove("nav-open");
    if (S.thread && window.innerWidth < 1100) { var ch = currentChannel(); if (ch) go(ch); }
  },
  "user-menu": function () { toggleMenu("user-menu"); },
  "conv-menu": openConvMenu,
  "notify-level": cycleNotify,
  density: toggleDensity,
  theme: toggleTheme,
  "change-password": function () { $("pw-form").reset(); showModal("pw-modal"); },
  "close-modal": closeModals,
  "new-channel": function () { openCreate("channel"); },
  "new-dm": function () { openCreate("dm"); },
  "dm-user": function (el) { dmUser(el.dataset.user); },
  lock: function () {
    var ch = currentChannel();
    if (!ch) return;
    if (E2E.hasKey(ch.id)) {
      confirmDialog("Forget the key?", "You'll need the passphrase again to read " + channelLabel(ch) + " in this browser.", "Forget")
        .then(function (ok) { if (ok) forgetKey(ch); });
    } else openUnlock(ch);
  },
  members: function () { var ch = currentChannel(); if (ch) showMembers(ch); },
  "set-topic": function () { var ch = currentChannel(); if (ch) setTopic(ch); },
  invite: function () { var ch = currentChannel(); if (ch) inviteTo(ch); },
  leave: function () { var ch = currentChannel(); if (ch) leave(ch); },
  export: function () { var ch = currentChannel(); if (ch) exportChannel(ch, false); },
  "export-plain": function () { var ch = currentChannel(); if (ch) exportChannel(ch, true); },
  "forget-key": function () { var ch = currentChannel(); if (ch) forgetKey(ch); },
  "jump-bottom": function () {
    var ch = currentChannel();
    if (ch && ch.pane) ch.pane.scrollTop = ch.pane.scrollHeight;
    $("new-below").hidden = true;
  },
  "jump-thread": function () {
    var ch = currentChannel();
    if (!ch) return;
    var id = ch.unreadThread;
    if (!id && ch.threads && ch.threads.size) id = ch.threads.keys().next().value;
    if (!id) return;
    var card = ch.pane && ch.pane.querySelector('.msg[data-id="' + id + '"]');
    if (card) card.scrollIntoView({ block: "nearest" });
    go(ch, id);
  },
  "close-thread": function () { var ch = currentChannel(); if (ch) go(ch); },
  follow: function () {
    if (!S.thread) return;
    var on = (S.thread.followers || []).indexOf(S.me) >= 0;
    wsSend("follow", { id: S.thread.root, follow: !on });
  },
  send: function (el) { var c = composerOf(el); if (c) send(c); },
  attach: function (el) { var c = composerOf(el); if (c) openAttach(c); },
  "cancel-edit": function (el) { var c = composerOf(el); if (c) { exitEdit(c); c.input.focus(); } },
  // Message actions
  react: function (el, card) { toggleReactionPicker(Number(card.dataset.id), el); },
  reply: function (el, card) { var ch = S.channels.get(Number(card.dataset.channel)); if (ch) go(ch, Number(card.dataset.id)); },
  "open-thread": function (el, card) { var ch = S.channels.get(Number(card.dataset.channel)); if (ch) go(ch, Number(card.dataset.id)); },
  copy: function (el, card) {
    var text = plainOf(Number(card.dataset.id));
    if (text === null) return toast("Message is encrypted — unlock first", "error");
    copyText(text).then(function () { toast("Copied!", "success"); }, function () { toast("Copy failed", "error"); });
  },
  edit: function (el, card) {
    var comp = card.dataset.ctx === "reply" ? COMPOSERS.thread : COMPOSERS.main;
    if (card.dataset.ctx === "root") comp = COMPOSERS.main;
    loadEdit(comp, Number(card.dataset.id));
  },
  delete: function (el, card) {
    var id = Number(card.dataset.id);
    var replies = (card._msg && card._msg.replies) || 0;
    var ask = replies
      ? confirmDialog("Delete the whole thread?", "This deletes the message and its " + replies + (replies === 1 ? " reply" : " replies") + " for everyone.", "Delete")
      : Promise.resolve(true);
    ask.then(function (ok) { if (ok) wsSend("delMessage", id); });
  },
};

document.addEventListener("click", function (e) {
  var el = e.target.closest("[data-act]");
  if (!el) {
    if (!e.target.closest(".menu-wrap")) closeMenus();
    return;
  }
  var fn = ACTIONS[el.dataset.act];
  if (!fn) return;
  if (el.closest(".menu")) closeMenus();
  e.preventDefault();
  fn(el, el.closest(".msg"));
});

document.addEventListener("keydown", function (e) {
  if (e.key !== "Escape") return;
  var lb = $("hytte-lightbox");
  if (lb && lb.classList.contains("open")) return closeLightbox();
  if (document.querySelector(".modal-backdrop:not([hidden])")) return closeModals();
  closeMenus();
});

document.querySelectorAll(".modal-backdrop").forEach(function (m) {
  m.addEventListener("mousedown", function (e) { if (e.target === m) closeModals(); });
});

// ══════════════════════════════════════════════════════════════════════════════
// BOOTSTRAP
// ══════════════════════════════════════════════════════════════════════════════

document.addEventListener("DOMContentLoaded", function () {
  initPrefs();
  paintAvatars(document);
  COMPOSERS.main = makeComposer($("composer-main"), "main");
  COMPOSERS.thread = makeComposer($("composer-thread"), "thread");
  $("pw-form").addEventListener("submit", submitChangePassword);
  $("unlock-form").addEventListener("submit", submitUnlock);
  $("create-form").addEventListener("submit", submitCreate);
  $("file-input").addEventListener("change", handleChatFile);
  // Logging out also forgets every conversation key kept in this browser.
  $("logout-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var form = e.target;
    E2E.forgetAll().then(function () { form.submit(); }, function () { form.submit(); });
  });
  loadEmojiData().then(function () {
    S.channels.forEach(function (ch) { if (ch.loaded) rerenderChannel(ch); });
  });
  connectWS();
});

})();

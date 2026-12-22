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

// ── Avatars & display names (Phase 6) ───────────────────────────────────────

var AVATAR_COLORS = ["#5e81ac", "#88c0d0", "#81a1c1", "#a3be8c", "#b48ead", "#d08770", "#ebcb8b", "#8fbcbb"];

function hashCode(s) {
  var h = 0;
  for (var i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0;
  return Math.abs(h);
}

function profileOf(name) { return (name && S && S.profiles && S.profiles.get(name)) || {}; }

// D6.1: nickname -> full name -> username.
function displayName(name) {
  if (S && S.deleted && S.deleted.has(name)) return "deleted user";
  var p = profileOf(name);
  return p.nickname || p.fullName || name || "";
}

function initials(name) {
  var parts = String(name || "").trim().split(/[-_.\s]+/).filter(Boolean);
  var first = function (w) { return Array.from(w)[0] || ""; };
  var s = parts.length > 1 ? first(parts[0]) + first(parts[1]) : Array.from(parts[0] || String(name)).slice(0, 2).join("");
  return s.toUpperCase();
}

function paintInitials(el, name, shown) {
  el.innerHTML = "";
  el.textContent = initials(shown || name);
  el.style.background = AVATAR_COLORS[hashCode(name) % AVATAR_COLORS.length];
}

function paintAvatar(el, name) {
  if (!el || !name) return;
  var p = profileOf(name);
  var shown = displayName(name);
  el.title = shown === name ? name : shown + " (@" + name + ")";
  if (p.avatar) {
    if (el.dataset.avatarUrl === p.avatar && el.querySelector("img")) return;
    el.dataset.avatarUrl = p.avatar;
    el.textContent = "";
    el.style.background = "transparent";
    var img = document.createElement("img");
    img.className = "avatar-img";
    img.src = p.avatar;
    img.alt = "";
    img.onerror = function () {
      delete el.dataset.avatarUrl;
      paintInitials(el, name, shown);
    };
    el.appendChild(img);
    return;
  }
  delete el.dataset.avatarUrl;
  paintInitials(el, name, shown);
}

function avatarHTML(name, cls) {
  return '<span class="avatar ' + (cls || "") + '" data-avatar="' + esc(name) + '"></span>';
}

function paintAvatars(root) {
  (root || document).querySelectorAll("[data-avatar]").forEach(function (el) {
    paintAvatar(el, el.dataset.avatar);
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// PREFERENCES: theme, density, notification level, account link previews
// ══════════════════════════════════════════════════════════════════════════════

var NOTIFY_LABELS = { all: "All messages", mentions: "Mentions & DMs", nothing: "Nothing" };

// Notification settings live on the server (Phase 8); keywords are sealed
// to the user's own key and opened here into S.keywords.
function notifySettings() {
  return (S.notify && S.notify.settings) || { desktop: "mentions", push: "mentions", sound: true, soundName: "chime", volume: 60 };
}

function channelLevel(ch, kind) {
  return NotifyRules.effectiveLevel(notifySettings()[kind || "desktop"], S.notify && S.notify.channels[ch.id]);
}

function desktopAllowed() {
  return "Notification" in window && Notification.permission === "granted";
}

// previewsOn: account-level link preview setting (D5.4, D6.5). Off: only
// YouTube, built from the link itself without asking the server.
function previewsOn() { return S.linkPreviews !== false; }

function applyLinkPreviews(on) {
  var prev = S.linkPreviews;
  S.linkPreviews = on !== false;
  if (prev === S.linkPreviews) return;
  [COMPOSERS.main, COMPOSERS.thread].forEach(function (c) {
    if (!c || c.editingId !== null) return;
    c.previews = {};
    if (c.input.value.trim()) updatePreviews(c);
    else renderPreviewBar(c);
  });
}

function updateMenuLabels() {
  var st = notifySettings();
  var muted = window.NotifyRules && NotifyRules.isMutedNow(st);
  $("notify-level").textContent = muted ? "Paused 🌙" : (NOTIFY_LABELS[st.desktop] || "");
  var dndEl = $("user-chip-dnd");
  if (dndEl) dndEl.hidden = !muted;
  $("density-label").textContent = document.body.classList.contains("density-cards") ? "Cards" : "Compact";
  $("theme-label").textContent = document.documentElement.dataset.theme === "light" ? "Light" : "Dark";
  updateMyStatusUI();
}

function initPrefs() {
  localStorage.removeItem("hytte-previews"); // moved to account profile in Phase 6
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
  pageSize: 50,
  maxGroup: 9,
  channels: new Map(), // id -> channel (server fields + pane, loaded, more, loading, mentions)
  users: new Map(),    // username -> "active" | "away" | "offline"
  profiles: new Map(), // username -> { fullName, nickname, avatar }
  linkPreviews: true,  // account-level link preview preference (D6.5)
  current: null,       // open channel id
  thread: null,        // { channel, root, more, loading, followers }
  typing: new Map(),   // "channel:parent" -> Map(user -> expiry)
  helloSeen: false,
  // Encryption (see e2e.js): this device's unlocked identity, everyone's
  // public identity keys, the channel keys wrapped for us, open key requests.
  ident: null,         // { keyId, dh, sign } non-extractable CryptoKeys
  userKeys: new Map(), // username -> [{ id, dh, sign }], oldest first
  keyOwner: new Map(), // identity key id -> { name, dh, sign }
  wrapped: new Map(),  // channel id -> Map(epoch -> wrapped key row)
  keyCache: new Map(), // "channel:epoch" -> Promise<channel key | null>
  seenUUIDs: new Map(), // msgUUID -> { id, seq } replay/rollback guard (HYT-19)
  requests: [],        // [{ channel, key }] we could fulfil
  pins: {},            // username -> { keys: [ids], verified: id, changed: id }
  pinsReady: false,    // true once IndexedDB pins are loaded (HYT-01b)
  hasRecovery: true,
  setupNoticeAt: Number(metaContent("setup-notice-at") || 0),
  setupNoticeBy: metaContent("setup-notice-by") || "",
  // Admin & moderation (Phase 10)
  admin: false,
  policy: { channelCreation: "everyone", broadcast: "everyone", pinning: "everyone", customEmoji: "admins" },
  admins: new Set(),   // usernames of admins
  bots: new Set(),     // usernames of bot accounts (Phase 5.2)
  deleted: new Set(),  // usernames of deleted accounts ("~deleted-<id>")
  reports: 0,          // open reports (admins only)
  mfaRequired: metaContent("mfa-required") === "true",
  // Phase 1: permalinks/refs, pins, bookmarks, activity, drafts
  bookmarks: new Set(),
  refCache: new Map(), // msgId -> Promise<{ message } | { unavailable: true }>
  refPending: new Map(), // msgId -> [resolve, ...]
  drafts: null,
  activeDrawer: null,  // "pins" | "saved" | "activity" | "scheduled" | null
  scheduled: new Map(), // id -> scheduled message (1.3)
  activityThreads: [],
  // Phase 2: custom server emoji & poll local vote tags
  customEmoji: new Map(), // name -> { name, url, createdBy, createdAt }
  pollMyTags: new Map(),  // msgId -> [tag, ...]
  // Phase 4.3: offline encrypted channel cache & outgoing send queue
  outbox: null,
  outboxInFlight: null,
  outboxTimer: null,
  hydratedCache: false,
  // Phase 6: WebRTC audio/video huddles (channelId -> HuddlePeer[])
  huddles: new Map(),
};

var BROADCAST = ["channel", "all", "here"];

function isDM(ch) { return ch.kind === "dm" || ch.kind === "group"; }

function isOwn(author) { return !!S.me && author === S.me; }

function channelName(ch) {
  if (!isDM(ch)) return ch.name;
  var others = (ch.members || []).filter(function (m) { return m !== S.me; });
  return others.length ? others.map(displayName).join(", ") : displayName(S.me);
}

function channelLabel(ch) { return isDM(ch) ? channelName(ch) : "#" + ch.name; }

function isBotUser(name) {
  return !!(name && S && S.bots && S.bots.has(name));
}

function botBadgeHTML(name) {
  return isBotUser(name) ? ' <span class="bot-badge" title="Automated bot account">BOT</span>' : "";
}

function channelMemberNames(ch) {
  if (!ch) return [];
  if (ch.kind !== "channel") return (ch.members || []).slice();
  var allowedBots = new Set(ch.bots || []);
  var out = [];
  S.users.forEach(function (_, n) {
    if (!isBotUser(n) || allowedBots.has(n)) out.push(n);
  });
  return out;
}

function memberCount(ch) {
  return channelMemberNames(ch).length;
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

var wsRetry = null;
var offlineTimer = null;

function wsOnline() {
  return !!(ws && ws.readyState === WebSocket.OPEN);
}

function offlineBannerText() {
  var qCount = S.outbox ? S.outbox.listQueue().length : 0;
  var suffix = qCount > 0 ? " · " + qCount + (qCount === 1 ? " message queued" : " messages queued") : "";
  return (navigator.onLine === false
    ? "No internet connection — hytte reconnects when you're back online"
    : "Connection lost — reconnecting…") + suffix;
}

function updateOfflineBanner(immediate) {
  var el = $("offline-banner");
  if (!el) return;
  if (wsOnline()) {
    clearTimeout(offlineTimer);
    el.hidden = true;
    return;
  }
  if (immediate || !el.hidden) {
    clearTimeout(offlineTimer);
    el.textContent = offlineBannerText();
    el.hidden = false;
  }
}

// setOffline shows the "reconnecting" banner after a few seconds without a
// connection (short blips don't flash it).
function setOffline(on) {
  clearTimeout(offlineTimer);
  var el = $("offline-banner");
  if (!on) { el.hidden = true; return; }
  var hasQueued = S.outbox && S.outbox.listQueue().length > 0;
  if (hasQueued) {
    el.textContent = offlineBannerText();
    el.hidden = false;
    return;
  }
  offlineTimer = setTimeout(function () {
    el.textContent = offlineBannerText();
    el.hidden = false;
  }, 3000);
}

function connectWS() {
  clearTimeout(wsRetry);
  wsRetry = null;
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return;
  var proto = location.protocol === "https:" ? "wss" : "ws";
  var sock = new WebSocket(proto + "://" + window.location.host + "/ws");
  ws = sock;
  ws.onopen = function () { setStatus(true, "Connected"); setOffline(false); };
  ws.onclose = function () {
    if (sock !== ws) return; // an old socket
    onHuddleSocketClosed();
    resetInFlightOutbox();
    setStatus(false, "Disconnected — reconnecting…");
    setOffline(true);
    wsRetry = setTimeout(connectWS, navigator.onLine === false ? 5000 : 2500);
    // An admin may have made MFA required: the socket is refused until it's
    // set up, and the page shows how.
    if (navigator.onLine !== false) {
      mfaGet().then(function (st) { if (st.required) location.reload(); }, function () {});
    }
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
  prefs: onPrefs,
  prefsConflict: onPrefsConflict,
  scheduledList: onScheduledList,
  scheduledItem: onScheduledItem,
  scheduledRemoved: onScheduledRemoved,
  group: onGroup,
  groupRemoved: onGroupRemoved,
  botCommands: onBotCommands,
  botEphemeral: onBotEphemeral,
  history: onHistory,
  historyAfter: onHistoryAfter,
  messageContext: onMessageContext,
  message: onRefMessage,
  channelPin: onChannelPin,
  pins: onPinsList,
  bookmark: onBookmarkEvent,
  bookmarks: onBookmarksList,
  activity: onActivityList,
  pollUpdate: onPollUpdate,
  pollMyVotes: onPollMyVotes,
  userStatus: onUserStatus,
  customEmoji: onCustomEmojiEvent,
  channelPruned: onChannelPruned,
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
  channelKeys: onChannelKeys,
  keyRequests: onKeyRequests,
  user: onUser,
  notifySettings: applyNotify,
  role: onRole,
  setupNotice: onSetupNotice,
  settings: onPolicy,
  reports: onReports,
  reported: function () { toast("Reported. Thank you: the admins will take a look.", "success"); },
  userDeleted: function () { if (ws) ws.close(); }, // reconnect: a fresh hello without them
  huddleJoined: onHuddleEvent,
  huddleParticipants: onHuddleParticipants,
  huddleOffer: onHuddleEvent,
  huddleAnswer: onHuddleEvent,
  huddleICE: onHuddleEvent,
  huddleKicked: onHuddleEvent,
};

function storeProfile(u) {
  S.profiles.set(u.name, {
    fullName: u.fullName || "",
    nickname: u.nickname || "",
    avatar: u.avatar || "",
    statusEmoji: u.statusEmoji || "",
    statusText: u.statusText || "",
    statusExpiresAt: u.statusExpiresAt || 0,
  });
}

function updateTopbarMe() {
  var chipName = document.querySelector(".user-chip-name");
  if (chipName && S.me) chipName.textContent = displayName(S.me);
  var chip = document.querySelector(".user-chip");
  if (chip && S.me) chip.title = "Logged in as @" + S.me;
  paintAvatars(document.querySelector(".topbar"));
}

function refreshUserInMessages(name) {
  var shown = displayName(name);
  document.querySelectorAll('.msg[data-author="' + CSS.escape(name) + '"]').forEach(function (card) {
    var btn = card.querySelector(".msg-author");
    if (btn) {
      btn.textContent = shown;
      btn.title = "@" + name;
    }
    paintAvatars(card);
  });
  var cur = currentChannel();
  if (cur && COMPOSERS.main) COMPOSERS.main.input.placeholder = "Message " + channelLabel(cur);
}

function onPrefs(ev) {
  applyLinkPreviews(ev.linkPreviews);
}

function onHello(h) {
  S.me = h.me;
  if (!S.ident || h.meKey !== S.ident.keyId) {
    // This account got new keys elsewhere (a reset): the ones on this
    // device are outdated. Unlock again, then reconnect.
    S.ident = null;
    Keystore.forget(S.me).then(unlockIdentity).then(function () { if (ws) ws.close(); });
    return;
  }
  S.hasRecovery = !!h.hasRecovery;
  applyLinkPreviews(h.linkPreviews);
  S.pageSize = h.pageSize || 50;
  S.maxGroup = h.maxGroup || 9;
  // A (re)connect starts from a clean slate: anything may have happened
  // while we were away.
  $("panes").innerHTML = "";
  S.channels = new Map();
  (h.channels || []).forEach(function (c) { S.channels.set(c.id, fresh(c)); });
  S.users = new Map();
  S.profiles = new Map();
  S.admins = new Set();
  S.bots = new Set();
  S.deleted = new Set();
  (h.users || []).forEach(function (u) {
    noteFlags(u);
    // Deleted accounts keep their keys (old signatures still verify) but
    // aren't people you can pick, mention or message.
    if (!u.deleted) S.users.set(u.name, u.status);
    storeProfile(u);
  });
  S.admin = !!h.admin;
  S.policy = Object.assign({ channelCreation: "everyone", broadcast: "everyone", pinning: "everyone", customEmoji: "admins", groups: "admins" }, h.settings || {});
  setGroups(h.groups || []);
  setBotCommands(h.botCommands);
  S.reports = h.reports || 0;
  S.bookmarks = new Set(h.bookmarks || []);
  setCustomEmojiList(h.customEmoji || []);
  S.pollMyTags = new Map();
  S.refCache = new Map();
  S.refPending = new Map();
  S.huddles = new Map();
  if (h.huddles && typeof h.huddles === "object") {
    Object.keys(h.huddles).forEach(function (k) {
      var id = Number(k);
      var arr = h.huddles[k];
      if (id > 0 && Array.isArray(arr) && arr.length) S.huddles.set(id, arr);
    });
  }
  updateAdminUI();
  updateMenuLabels();
  rebuildKeyIndex(h.users || []);
  S.wrapped = new Map();
  S.keyCache = new Map();
  addWrapped(h.keys || []);
  S.requests = h.requests || [];
  S.helloSeen = true;
  S.hydratedCache = false;
  resetInFlightOutbox();
  if (!S.notify) loadNotify();
  startPrefs();
  wsSend("listScheduled", {});
  sendPresence(true);
  updateTopbarMe();
  renderSidebar();
  var cur = S.current;
  S.current = null; // force a reload of the open view
  if (S.thread) S.thread.loaded = false;
  route(cur);
  updateTitle();
  updateRecoveryHint();
  checkPins();
  scheduleFulfil();
  S.channels.forEach(autoKeys);
  startIndex();
  startDrafts();
  startOutbox(h);
}

function fresh(c) {
  c.pane = null;
  c.loaded = false;
  c.more = false;
  c.moreAfter = false;
  c.loading = false;
  c.loadingAfter = false;
  c.mentions = 0;
  c.pinCount = c.pinCount || 0;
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
  if (window.HytteRefs) {
    var ref = HytteRefs.parseHashRef(location.hash);
    if (ref) {
      var targetCh = S.channels.get(ref.channel) || null;
      return { ch: targetCh, thread: ref.parent || 0, targetMsg: ref.id, refChannel: ref.channel };
    }
  }
  var m = /^#\/(c|d)\/([^/]+)(?:\/t\/(\d+))?$/.exec(location.hash);
  if (!m) return null;
  var ch = null;
  if (m[1] === "c") {
    var name = decodeURIComponent(m[2]);
    S.channels.forEach(function (c) { if (!isDM(c) && c.name === name) ch = c; });
  } else {
    ch = S.channels.get(Number(m[2])) || null;
  }
  return ch ? { ch: ch, thread: m[3] ? Number(m[3]) : 0, targetMsg: 0 } : null;
}

function route(fallbackId) {
  if (!S.helloSeen && !S.hydratedCache) return;
  var r = parseHash();
  if (r && r.targetMsg && S.helloSeen) {
    if (!r.ch) {
      // Fall back to server lookup (in case channel wasn't known or ID mismatch).
      var fb = S.channels.get(fallbackId) || S.channels.get(1) || S.channels.values().next().value;
      if (fb && !S.current) openChannel(fb);
      jumpToMessage(r.targetMsg, r.refChannel, r.thread);
      document.body.classList.remove("nav-open");
      return;
    }
    jumpToMessage(r.targetMsg, r.ch.id, r.thread);
    document.body.classList.remove("nav-open");
    return;
  }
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
var WARN_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M12 9v4"/><path d="M12 17h.01"/><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/></svg>';
var CHECK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" width="14" height="14"><polyline points="20 6 9 17 4 12"/></svg>';

function sortedChannels(filter) {
  var out = [];
  S.channels.forEach(function (c) { if (filter(c)) out.push(c); });
  return out.sort(function (a, b) { return channelName(a).localeCompare(channelName(b)); });
}

function sideItem(ch) {
  var a = document.createElement("a");
  a.href = hashFor(ch);
  a.className = "side-item side-conv";
  a.dataset.ch = String(ch.id);
  a.draggable = true;
  a.classList.toggle("active", ch.id === S.current);
  a.classList.toggle("unread", (ch.unread || 0) > 0 || (ch.threadUnread || 0) > 0);
  a.classList.toggle("muted", !!(S.notify && S.notify.channels[ch.id] === "nothing"));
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
  var sec = ch.kind === "dm" && keyChanged(dmPeer(ch))
    ? '<span class="side-warn" title="Security key changed">' + WARN_SVG + "</span>" : "";
  var peerStatus = ch.kind === "dm" ? userStatusBadgeHTML(dmPeer(ch)) : "";
  var draft = S.drafts && S.drafts.hasChannel(ch.id)
    ? '<span class="side-draft" title="Unsent draft">' + EDIT_SVG + "</span>" : "";
  var hp = S.huddles.get(ch.id);
  var huddleTag = "";
  if (hp && hp.length) {
    var names = hp.map(function (p) { return displayName(p.user); });
    var inMine = HUDDLE && HUDDLE.getSnapshot().active && HUDDLE.getSnapshot().channelId === ch.id;
    huddleTag = '<span class="side-huddle' + (inMine ? " side-huddle-mine" : "") + '" title="Active huddle: ' + esc(names.join(", ")) + '">🔊 ' + hp.length + "</span>";
  }
  a.innerHTML = icon + '<span class="side-name">' + esc(channelName(ch)) + "</span>" + peerStatus + huddleTag + draft + sec + badge;
  return a;
}

function presenceDot(name) {
  var st = S.users.get(name) || "offline";
  return '<span class="dot dot-' + st + '" title="' + st + '"></span>';
}

function canCreateChannel() { return S.policy.channelCreation !== "admins" || S.admin; }

var CHEVRON_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" width="10" height="10"><polyline points="6 9 12 15 18 9"/></svg>';
var STAR_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/></svg>';
var STAR_FILLED_SVG = STAR_SVG.replace('fill="none"', 'fill="currentColor"');

// sideSection builds one collapsible sidebar section. key: "fav", a custom
// section id, "channels" or "dms"; place: the section id items dropped
// here go to ("" = no section).
function sideSection(key, name, collapsed, items, opts) {
  var sec = document.createElement("section");
  sec.className = "side-section";
  sec.dataset.sec = key;
  sec.dataset.place = opts.place;
  if (opts.manual) sec.dataset.manual = "1";
  var unread = collapsed ? items.filter(function (c) { return (c.unread || 0) > 0 || (c.threadUnread || 0) > 0 || c.mentions > 0; }).length : 0;
  var head = '<div class="side-head">' +
    '<button type="button" class="side-toggle" data-act="side-collapse" data-key="' + esc(key) + '" aria-expanded="' + (!collapsed) + '">' +
    '<span class="side-chevron">' + CHEVRON_SVG + "</span><span>" + esc(name) + "</span>" +
    (unread ? '<span class="side-dot" title="Unread conversations"></span>' : "") + "</button>" +
    (opts.extra || "") + "</div>";
  sec.innerHTML = head;
  var nav = document.createElement("nav");
  nav.className = "side-list";
  nav.hidden = collapsed;
  // A collapsed section still shows the open conversation.
  items.forEach(function (c) { if (!collapsed || c.id === S.current) nav.appendChild(sideItem(c)); });
  if (collapsed && nav.children.length) nav.hidden = false;
  if (!items.length && opts.empty) nav.innerHTML = '<p class="side-empty">' + opts.empty + "</p>";
  sec.appendChild(nav);
  if (!items.length && opts.hideEmpty) sec.classList.add("side-section-empty");
  return sec;
}

function renderSidebar() {
  var people = $("side-people");
  var box = $("side-convs");
  people.innerHTML = "";
  box.innerHTML = "";
  var convs = [];
  S.channels.forEach(function (c) { convs.push({ id: c.id, dm: isDM(c), name: channelName(c).toLowerCase(), last: c.lastId || 0 }); });
  var lay = HyttePrefs.layout(prefsView(), convs);
  var get = function (list) { return list.map(function (x) { return S.channels.get(x.id); }); };
  lay.sections.forEach(function (sec) {
    var fav = sec.id === HyttePrefs.FAV;
    box.appendChild(sideSection(sec.id, sec.name, sec.c, get(sec.items), {
      place: sec.id,
      manual: sec.sort === "manual",
      hideEmpty: fav,
      empty: fav ? "Drop here to add to favourites" : "Drag conversations here",
      extra: fav ? "" : '<button class="btn btn-sm btn-ghost side-sec-menu" data-act="section-menu" data-id="' + esc(sec.id) + '" title="Section options" aria-label="Section options">⋯</button>',
    }));
  });
  box.appendChild(sideSection("channels", "Channels", lay.c.channels, get(lay.channels), {
    place: "",
    extra: '<button class="btn btn-sm btn-ghost" data-act="new-channel" id="new-channel-btn" title="New channel" aria-label="New channel"' + (canCreateChannel() ? "" : " hidden") + ">+</button>",
  }));
  box.appendChild(sideSection("dms", "Direct messages", lay.c.dms, get(lay.dms), {
    place: "",
    empty: "Click someone below to start a conversation.",
    extra: '<button class="btn btn-sm btn-ghost" data-act="new-dm" title="New direct message" aria-label="New direct message">+</button>',
  }));
  renderFavButton();
  var names = Array.from(S.users.keys()).filter(function (n) { return n !== S.me; });
  var rank = { active: 0, away: 1, offline: 2 };
  names.sort(function (a, b) {
    return (rank[S.users.get(a)] - rank[S.users.get(b)]) || displayName(a).localeCompare(displayName(b));
  });
  names.forEach(function (n) {
    var shown = displayName(n);
    var b = document.createElement("button");
    b.type = "button";
    b.className = "side-item side-person " + (S.users.get(n) || "offline");
    b.dataset.act = "dm-user";
    b.dataset.user = n;
    b.title = shown === n ? "@" + n : shown + " (@" + n + ")";
    b.innerHTML = '<span class="side-avatar">' + avatarHTML(n, "avatar-xs") + presenceDot(n) + "</span>" +
      '<span class="side-name">' + esc(shown) + "</span>" + botBadgeHTML(n) + userStatusBadgeHTML(n);
    people.appendChild(b);
  });
  paintAvatars($("sidebar"));
  updateTitle();
  updateSidebarShortcuts();
}

function updateSidebarShortcuts() {
  var actCount = 0;
  S.channels.forEach(function (c) {
    actCount += c.mentions || 0;
    if (isDM(c)) actCount += (c.unread || 0) + (c.threadUnread || 0);
    else actCount += c.threadUnread || 0;
  });
  var ab = $("side-activity-badge");
  if (ab) {
    ab.hidden = actCount <= 0;
    if (actCount > 0) ab.textContent = Math.min(actCount, 99);
  }
  var sc = $("side-saved-count");
  if (sc) {
    var n = S.bookmarks ? S.bookmarks.size : 0;
    sc.hidden = n <= 0;
    if (n > 0) sc.textContent = n;
  }
  var actBtn = $("side-activity-btn");
  if (actBtn) actBtn.classList.toggle("active", S.activeDrawer === "activity");
  var savBtn = $("side-saved-btn");
  if (savBtn) savBtn.classList.toggle("active", S.activeDrawer === "saved");
  var schBtn = $("side-scheduled-btn");
  if (schBtn) {
    schBtn.hidden = S.scheduled.size === 0;
    schBtn.classList.toggle("active", S.activeDrawer === "scheduled");
    $("side-scheduled-count").textContent = S.scheduled.size;
  }
}

function updateTitle() {
  var mentions = 0, unread = false;
  S.channels.forEach(function (c) {
    mentions += c.mentions || 0;
    if (isDM(c)) mentions += (c.unread || 0) + (c.threadUnread || 0);
    if ((c.unread || 0) > 0 || (c.threadUnread || 0) > 0) unread = true;
  });
  var brandName = metaContent("brand-name") || "hytte";
  document.title = (mentions ? "(" + mentions + ") " : unread ? "• " : "") + brandName;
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
    if (ch.moreAfter && !ch.loadingAfter && p.scrollHeight - p.clientHeight - p.scrollTop < 150) loadHistoryAfter(ch);
    if (atBottom(p) && !ch.moreAfter) $("new-below").hidden = true;
  });
  $("panes").appendChild(p);
  ch.pane = p;
  return p;
}

function atBottom(el) { return el.scrollHeight - el.clientHeight - el.scrollTop < 60; }

function openChannel(ch, opts) {
  opts = opts || {};
  var prevId = S.current;
  var changed = prevId !== ch.id;
  if (changed && prevId && COMPOSERS.main && COMPOSERS.main.editingId === null) {
    saveComposerDraft(COMPOSERS.main, prevId, 0);
  }
  S.current = ch.id;
  var pane = paneFor(ch);
  document.querySelectorAll("#panes .pane").forEach(function (p) { p.hidden = p !== pane; });
  if (changed) {
    $("new-below").hidden = !ch.moreAfter;
    var main = COMPOSERS.main;
    if (main.editingId !== null) exitEdit(main);
    main.input.placeholder = "Message " + channelLabel(ch);
    restoreComposerDraft(main, ch.id, 0);
    if (S.activeDrawer === "pins") openPinsDrawer();
  }
  renderHeader();
  if (!ch.loaded && !ch.cacheRendered && S.outbox && (S.outbox.hasChannel(ch.id) || S.outbox.listQueue(ch.id, 0).length > 0)) {
    renderCachedChannel(ch);
  }
  if (!opts.skipLoad && !ch.loaded && !ch.loading && S.helloSeen && wsOnline()) loadHistory(ch, false);
  if (S.helloSeen && wsOnline()) markSeen(ch);
  renderSidebar();
  renderTyping();
  renderThreadJump();
}

function renderFavButton() {
  var b = $("conv-fav");
  if (!b) return;
  var ch = currentChannel();
  if (!ch || !window.HyttePrefs) { b.hidden = true; return; }
  var on = HyttePrefs.sectionOf(prefsView(), ch.id) === HyttePrefs.FAV;
  b.hidden = false;
  b.classList.toggle("on", on);
  b.innerHTML = on ? STAR_FILLED_SVG : STAR_SVG;
  b.title = on ? "Remove from favourites" : "Add to favourites";
  b.setAttribute("aria-label", b.title);
  b.setAttribute("aria-pressed", String(on));
}

function renderHeader() {
  updateScheduledHints();
  renderFavButton();
  var ch = currentChannel();
  if (!ch) return;
  $("conv-title").textContent = channelLabel(ch);
  var peer = dmPeer(ch);
  var peerSt = peer ? activeUserStatus(peer) : null;
  var topicEl = $("conv-topic");
  if (ch.topic) {
    topicEl.textContent = ch.topic;
  } else if (peerSt) {
    topicEl.innerHTML = (peerSt.emoji ? statusEmojiHTML(peerSt.emoji) + (peerSt.text ? " " : "") : "") + esc(peerSt.text);
  } else {
    topicEl.textContent = "";
  }
  var badge = $("conv-badge");
  badge.hidden = false;
  delete badge.dataset.act;
  if (ch.epoch > 0 && !hasWrapped(ch.id, ch.epoch)) {
    badge.className = "conv-badge locked";
    badge.innerHTML = LOCK_SVG + " waiting for keys";
    badge.title = "A member who is online shares this conversation's key with you automatically.";
  } else if (peer && keyChanged(peer)) {
    badge.className = "conv-badge insecure";
    badge.innerHTML = WARN_SVG + " security key changed";
    badge.title = peer + "'s security key changed. Compare safety numbers to be sure it's really them.";
    badge.dataset.act = "verify-dm";
  } else if (peer && isVerified(peer)) {
    badge.className = "conv-badge secure";
    badge.innerHTML = CHECK_SVG + " verified";
    badge.title = "You compared safety numbers with " + peer + ".";
    badge.dataset.act = "verify-dm";
  } else {
    badge.hidden = true;
  }
  var retEl = $("conv-retention");
  if (retEl) {
    var retLabel = window.HytteSessions ? HytteSessions.fmtRetention(ch.retentionSeconds) : "";
    retEl.hidden = !retLabel;
    if (retLabel) {
      retEl.textContent = "⏱ " + retLabel;
      retEl.title = "Messages older than " + retLabel + " are automatically deleted (pinned messages are kept)";
    }
  }
  var pinsBtn = $("conv-pins");
  if (pinsBtn) {
    var pc = ch.pinCount || 0;
    pinsBtn.innerHTML = PIN_SVG + (pc > 0 ? " " + pc : "");
    pinsBtn.classList.toggle("active", S.activeDrawer === "pins");
    pinsBtn.title = pc > 0 ? pc + (pc === 1 ? " pinned message" : " pinned messages") : "Pinned messages";
  }
  updateHeaderHuddleButton(ch);
  var mem = $("conv-members");
  mem.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M23 21v-2a4 4 0 00-3-3.87"/><path d="M16 3.13a4 4 0 010 7.75"/></svg> ' + memberCount(ch);
  renderKeyApprovalBanner();
}

// dmPeer is the other person of a 1:1 DM, null otherwise.
function dmPeer(ch) {
  if (!ch || ch.kind !== "dm") return null;
  return (ch.members || []).filter(function (m) { return m !== S.me; })[0] || null;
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
  if (h.tag === "index") return onIndexHistory(h);
  var ch = S.channels.get(h.channel);
  if (!ch) return;
  ackHistoryMessages((h.root ? [h.root] : []).concat(h.messages || []));
  indexMessages((h.root ? [h.root] : []).concat(h.messages || []), ch);
  if (h.parent) return onThreadHistory(ch, h);
  ch.loading = false;
  ch.more = h.more;
  ch.cacheRendered = false;
  var pane = paneFor(ch);
  clearCachedBanner(pane);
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
    appendOutboxCards(list, ch, 0);
    ch.loaded = true;
    regroup(list);
    renderThreadJump();
    var settle = function () { pane.scrollTop = pane.scrollHeight; };
    settle();
    Promise.all(cards.map(function (c) { return c._rendered; })).then(function () {
      settle();
      saveChannelHistoryToOutbox(ch.id, cards);
    });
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
var FLAG_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M4 22V4"/><path d="M4 4h13l-2 4 2 4H4"/></svg>';
var DEL_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/></svg>';
var LINK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M10 13a5 5 0 007.54.54l3-3a5 5 0 00-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 00-7.54-.54l-3 3a5 5 0 007.07 7.07l1.71-1.71"/></svg>';
var PIN_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 01-1.11 1.79l-1.78.9A2 2 0 005 15.24V16a1 1 0 001 1h12a1 1 0 001-1v-.76a2 2 0 00-1.11-1.79l-1.78-.9A2 2 0 0115 10.76V7a1 1 0 011-1 2 2 0 000-4H8a2 2 0 000 4 1 1 0 011 1z"/></svg>';
var BOOKMARK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M19 21l-7-5-7 5V5a2 2 0 012-2h10a2 2 0 012 2z"/></svg>';
var QUOTE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M3 21c3 0 7-1 7-8V5H3v7h4c0 3-1 5-4 5z"/><path d="M14 21c3 0 7-1 7-8V5h-7v7h4c0 3-1 5-4 5z"/></svg>';
var CLOCK_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15 14"/></svg>';
var VOICE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10v1a7 7 0 0014 0v-1"/><line x1="12" y1="18" x2="12" y2="22"/></svg>';
var FORWARD_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><polyline points="15 17 20 12 15 7"/><path d="M4 18v-2a4 4 0 014-4h12"/></svg>';

function canPinIn(ch) {
  return !!ch && (ch.kind !== "channel" || S.policy.pinning !== "admins" || S.admin);
}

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
  var shownAuthor = displayName(msg.author);
  var saved = S.bookmarks && S.bookmarks.has(msg.id);
  card.classList.toggle("pinned", !!msg.pinned);
  card.innerHTML =
    '<div class="msg-gutter"><button type="button" class="user-link" data-act="user-card" data-user="' + esc(msg.author) + '" title="@' + esc(msg.author) + '">' + avatarHTML(msg.author) + "</button>" +
    '<span class="msg-hover-time" title="' + esc(full) + '">' + time + "</span></div>" +
    '<div class="msg-main">' +
    '<div class="msg-head"><button type="button" class="msg-author user-link" data-act="user-card" data-user="' + esc(msg.author) + '" title="@' + esc(msg.author) + '">' + esc(shownAuthor) + "</button>" +
    botBadgeHTML(msg.author) +
    '<span class="msg-ts" title="' + esc(full) + '">' + time + "</span>" +
    '<span class="msg-edited"' + (msg.edited ? "" : " hidden") + ">(edited)</span>" +
    '<span class="msg-pinned-badge"' + (msg.pinned ? "" : " hidden") + ' title="Pinned in this conversation">' + PIN_SVG + " pinned</span>" +
    '<span class="msg-warn" hidden title="The signature doesn\'t match the sender: this message may not be from ' + esc(msg.author) + '">' + WARN_SVG + " unverified</span></div>" +
    '<button type="button" class="msg-quote" data-act="jump-ref" hidden></button>' +
    '<div class="msg-body"></div>' +
    '<div class="msg-poll"></div>' +
    '<div class="msg-refs"></div>' +
    '<div class="msg-reactions"></div>' +
    '<button type="button" class="msg-thread" data-act="open-thread" hidden></button>' +
    "</div>" +
    '<div class="msg-actions">' +
    (msg._cached
      ? '<button class="btn btn-sm btn-ghost" data-act="copy-link" title="Copy message link">' + LINK_SVG + "</button>" +
        '<button class="btn btn-sm btn-ghost" data-act="copy" title="Copy text">' + COPY_SVG + "</button>"
      : '<button class="btn btn-sm btn-ghost" data-act="react" title="Add reaction">' + REACT_SVG + "</button>" +
        (ctx === "channel" ? '<button class="btn btn-sm btn-ghost" data-act="reply" title="Reply in thread">' + REPLY_SVG + "</button>" : "") +
        '<button class="btn btn-sm btn-ghost" data-act="quote" title="Quote reply">' + QUOTE_SVG + "</button>" +
        '<button class="btn btn-sm btn-ghost" data-act="forward" title="Forward">' + FORWARD_SVG + "</button>" +
        '<button class="btn btn-sm btn-ghost" data-act="copy-link" title="Copy message link">' + LINK_SVG + "</button>" +
        (canPinIn(ch) ? '<button class="btn btn-sm btn-ghost' + (msg.pinned ? " active" : "") + '" data-act="pin" title="' + (msg.pinned ? "Unpin message" : "Pin message") + '">' + PIN_SVG + "</button>" : "") +
        '<button class="btn btn-sm btn-ghost' + (saved ? " active" : "") + '" data-act="bookmark" title="' + (saved ? "Remove from Saved" : "Save message") + '">' + BOOKMARK_SVG + "</button>" +
        '<button class="btn btn-sm btn-ghost" data-act="copy" title="Copy text">' + COPY_SVG + "</button>" +
        (isOwn(msg.author)
          ? '<button class="btn btn-sm btn-ghost" data-act="edit" title="Edit">' + EDIT_SVG + "</button>" +
            '<button class="btn btn-sm btn-ghost btn-danger-ghost" data-act="delete" title="Delete">' + DEL_SVG + "</button>"
          : '<button class="btn btn-sm btn-ghost" data-act="report" title="Report to admins">' + FLAG_SVG + "</button>")) +
    "</div>";
  card._msg = msg;
  paintAvatars(card);
  var body = card.querySelector(".msg-body");
  body._msg = msg;
  card._rendered = renderBody(body, ch).then(function (plain) {
    card.classList.toggle("mentioned", plain !== null && !isOwn(msg.author) && (mentionsMe(plain, false, msg.author) || !!keywordMe(plain)));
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

// openMessage decrypts a message: { text, att, verified } or { error:
// "nokey" (the key hasn't reached this device) | "bad" (can't be opened) }.
function openMessage(msg, ch) {
  if (msg && msg._cached) return Promise.resolve(msg._cached);
  var env = E2E.parseEnvelope(msg.content);
  if (!env) return Promise.resolve({ error: "bad" });
  return keyFor(ch.id, env.e).then(function (key) {
    if (!key) return { error: "nokey" };
    // The signature counts only if the signing key belongs to the author
    // the server names.
    var owner = S.keyOwner.get(env.k);
    var signPub = owner && owner.name === msg.author && keyTrusted(env.k) ? owner.sign : null;
    return E2E.decryptMessage({ content: msg.content, key: key, channel: ch.id, parent: msg.parent || 0, signPub: signPub })
      .then(function (r) {
        var p = r.payload || {};
        var verified = r.verified;
        if (r.uuid) {
          if (!Pins.checkSeen(S.seenUUIDs, r.uuid, msg.id, r.seq || 0)) verified = false;
          else saveSeenSoon();
        }
        return {
          text: typeof p.t === "string" ? p.t : "",
          att: Array.isArray(p.a) ? p.a : [],
          prev: Array.isArray(p.p) ? p.p.slice(0, Media.MAX_PREVIEWS) : [],
          imgs: p.i && typeof p.i === "object" && !Array.isArray(p.i) ? p.i : {},
          poll: p.poll && typeof p.poll === "object" && !Array.isArray(p.poll) ? p.poll : null,
          ui: p.ui && typeof p.ui === "object" && !Array.isArray(p.ui) ? p.ui : null,
          quote: window.HytteQuotes ? HytteQuotes.parseQuote(p.q) : null,
          fwd: window.HytteQuotes ? HytteQuotes.parseForward(p.f) : null,
          verified: verified,
          uuid: r.uuid || "",
          seq: r.seq || 0,
        };
      }, function () { return { error: "bad" }; });
  });
}

// plaintextOf is a message's text, null if it can't be read (yet).
function plaintextOf(msg, ch) {
  return openMessage(msg, ch).then(function (r) { return r.error ? null : r.text; });
}

function renderLocked(bodyEl, text) {
  bodyEl.innerHTML = "";
  var span = document.createElement("span");
  span.className = "chat-locked";
  span.textContent = text;
  bodyEl.appendChild(span);
}

function renderBody(bodyEl, ch) {
  var msg = bodyEl._msg || {};
  var seq = (bodyEl._renderSeq || 0) + 1;
  bodyEl._renderSeq = seq;
  return openMessage(msg, ch).then(function (r) {
    var plain = r.error ? null : r.text;
    if (bodyEl._renderSeq !== seq) return plain; // superseded by a newer render
    var card = bodyEl.closest(".msg");
    var warn = card && card.querySelector(".msg-warn");
    if (r.error) {
      delete bodyEl.dataset.plain;
      bodyEl._att = null;
      bodyEl._prev = null;
      bodyEl._imgs = null;
      bodyEl._quote = null;
      bodyEl._fwd = null;
      if (card) renderQuote(card, ch, null);
      if (warn) warn.hidden = true;
      renderLocked(bodyEl, r.error === "nokey"
        ? "🔒 Waiting for the key: a member who is online shares it automatically"
        : "⚠ This message can't be decrypted");
      if (card) renderBotUI(card, bodyEl, null);
      return null;
    }
    bodyEl.dataset.plain = r.text;
    bodyEl._att = r.att;
    bodyEl._prev = r.prev;
    bodyEl._imgs = r.imgs;
    bodyEl._uuid = r.uuid;
    bodyEl._seq = r.seq;
    bodyEl._quote = r.quote || null;
    bodyEl._fwd = r.fwd || null;
    if (warn) warn.hidden = r.verified;
    bodyEl._poll = r.poll;
    if (r.poll && card && card._msg && card._msg.poll) {
      bodyEl.innerHTML = "";
      renderPoll(card, ch, r.poll);
    } else {
      if (card) {
        var pb = card.querySelector(".msg-poll");
        if (pb) pb.innerHTML = "";
      }
      if (r.fwd) renderForward(bodyEl, r);
      else renderMarkdown(bodyEl, r.text, r.imgs);
    }
    if (!r.fwd || (r.poll && card && card._msg && card._msg.poll)) {
      renderFiles(bodyEl, r.att);
      renderPreviews(bodyEl, r.prev);
    }
    if (card) {
      renderRefs(card, r.fwd ? (r.fwd.c ? r.fwd.c + "\n" : "") + r.fwd.t : r.text);
      renderQuote(card, ch, r.quote);
      renderBotUI(card, bodyEl, r);
    }
    return plain;
  });
}

// Strict allowlist for message Markdown HTML (HYT-02, HYT-10).
// Interactive form/media elements, data-* attributes, id/name/style, and
// arbitrary classes are stripped so messages can never trigger UI actions,
// clobber DOM IDs, or cause automatic network fetches.
var MSG_PURIFY_CONFIG = {
  ALLOWED_TAGS: [
    "p", "br", "strong", "b", "em", "i", "del", "s",
    "code", "pre", "blockquote", "ul", "ol", "li",
    "a", "img", "h1", "h2", "h3", "h4", "h5", "h6",
    "hr", "table", "thead", "tbody", "tr", "th", "td", "span",
  ],
  ALLOWED_ATTR: ["href", "title", "alt", "src", "class"],
  ALLOW_DATA_ATTR: false,
  SANITIZE_NAMED_PROPS: true,
};

// External images never load from their own site (that would tell it who
// reads the message): the sender captured them into the encrypted message
// (payload "i"), and the src is parked in data-ext-src before the browser
// can request it. Also restrict class to hljs language-* on <code> only.
DOMPurify.addHook("afterSanitizeAttributes", function (node) {
  if (node.hasAttribute && node.hasAttribute("class")) {
    if (node.tagName === "CODE") {
      var kept = (node.getAttribute("class") || "").split(/\s+/).filter(function (c) {
        return /^language-[a-z0-9_+-]+$/i.test(c);
      });
      if (kept.length) node.setAttribute("class", kept.join(" "));
      else node.removeAttribute("class");
    } else {
      node.removeAttribute("class");
    }
  }
  if (node.tagName !== "IMG") return;
  var src = node.getAttribute("src") || "";
  if (/^(data:image\/|blob:)/i.test(src)) return;
  node.removeAttribute("src");
  node.removeAttribute("srcset");
  if (src) node.setAttribute("data-ext-src", src);
});

function renderMarkdown(bodyEl, raw, imgs) {
  bodyEl.innerHTML = DOMPurify.sanitize(marked.parse(applyEmoji(raw)), MSG_PURIFY_CONFIG);
  bodyEl.querySelectorAll("pre code").forEach(function (code) { hljs.highlightElement(code); });
  collapseLongCode(bodyEl);
  decorateMentions(bodyEl);
  decorateCustomEmoji(bodyEl);
  if (window.HytteRefs) {
    bodyEl.querySelectorAll("a[href]").forEach(function (a) {
      var ref = HytteRefs.parsePermalink(a.getAttribute("href"), location.origin);
      if (!ref) return;
      a.classList.add("msg-permalink");
      a.removeAttribute("target");
      a.addEventListener("click", function (ev) {
        ev.preventDefault();
        jumpToMessage(ref.id, ref.channel, ref.parent);
      });
    });
  }
  bodyEl.querySelectorAll("img").forEach(function (img) {
    var ext = img.getAttribute("data-ext-src");
    if (ext !== null) {
      var key = Media.normalize(ext);
      var att = key && imgs && imgs[key];
      var asLink = function () {
        var a = document.createElement("a");
        a.href = key || "#";
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        a.textContent = "🖼 " + (img.alt || ext);
        img.replaceWith(a);
      };
      if (!validAttachment(att)) return asLink();
      fileURL(att).then(function (u) { img.src = u; }, asLink);
    }
    img.classList.add("chat-img");
    img.addEventListener("click", function () { if (img.src) openLightbox(img.src); });
  });
}

function rerenderChannel(ch) {
  var all = [];
  document.querySelectorAll('.msg[data-channel="' + ch.id + '"] .msg-body').forEach(function (b) {
    var card = b.closest(".msg");
    var p = renderBody(b, ch).then(function (plain) {
      card.classList.toggle("mentioned", plain !== null && !isOwn(card.dataset.author) && (mentionsMe(plain, false, card.dataset.author) || !!keywordMe(plain)));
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

// mentionsMe reports whether plaintext by author addresses the current
// user: @me, @a-group-I'm-in, @channel, @all or @here (activeOnly checks sentActive for
// @here). The last three count only if author may notify everyone (D10.3).
function mentionsMe(plain, activeOnly, author) {
  if (!plain || !S.me) return false;
  var broadcast = broadcastAllowed(author);
  var me = S.me.toLowerCase();
  var mine = S.myGroups || {};
  var re = new RegExp(MENTION_RE.source, "g");
  var m;
  while ((m = re.exec(plain))) {
    var n = m[2].toLowerCase();
    // A group I'm in counts whatever the broadcast setting (1.3).
    if (n === me || mine[n] === true) return true;
    if (!broadcast) continue;
    if (n === "channel" || n === "all") return true;
    if (n === "here" && (!activeOnly || sentActive)) return true;
  }
  return false;
}

// broadcastAllowed: may author's @channel/@all/@here notify people?
function broadcastAllowed(author) {
  return S.policy.broadcast !== "admins" || S.admins.has(author);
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
      var grp = who ? null : groupByHandle(m[2]);
      if (!who && !grp) continue;
      any = true;
      var at = m.index + m[1].length;
      frag.appendChild(document.createTextNode(text.slice(last, at)));
      var span = document.createElement("span");
      span.className = "mention";
      if (grp) {
        span.classList.add("group");
        if (S.myGroups[grp.handle.toLowerCase()]) span.classList.add("me");
        span.setAttribute("role", "button");
        span.title = grp.name + " · " + grp.members.length + (grp.members.length === 1 ? " member" : " members");
        (function (gid) {
          span.addEventListener("click", function (ev) { ev.preventDefault(); showGroupCard(gid); });
        })(grp.id);
        span.textContent = "@" + grp.handle;
        frag.appendChild(span);
        last = at + 1 + m[2].length;
        continue;
      }
      var me = BROADCAST.indexOf(who) >= 0 || (S.me && who.toLowerCase() === S.me.toLowerCase());
      if (me) span.classList.add("me");
      if (BROADCAST.indexOf(who) < 0) {
        span.setAttribute("role", "button");
        (function (targetUser) {
          span.addEventListener("click", function (ev) {
            ev.preventDefault();
            showUserCard(targetUser);
          });
        })(who);
      }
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
    '<span class="chat-reaction-tip-emoji">' + reactionEmojiHTML(emoji) + "</span>" +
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

// renderReactions shows a message's reactions. The server knows them only
// by tag; the emoji is decrypted here with the key of the message's epoch.
function renderReactions(card, reactions) {
  var bar = card.querySelector(".msg-reactions");
  if (!bar) return;
  var id = Number(card.dataset.id);
  var ch = S.channels.get(Number(card.dataset.channel));
  var env = card._msg && E2E.parseEnvelope(card._msg.content);
  var seq = (bar._seq || 0) + 1;
  bar._seq = seq;
  var tags = Object.keys(reactions || {}).filter(function (t) { return reactions[t] && (reactions[t].users || []).length; });
  if (!tags.length || !ch || !env) {
    bar.innerHTML = "";
    bar.classList.remove("has-reactions");
    return;
  }
  Promise.all(tags.map(function (tag) { return reactionEmoji(ch, env.e, id, reactions[tag].enc, tag); })).then(function (emojis) {
    if (bar._seq !== seq) return;
    bar.innerHTML = "";
    tags.forEach(function (tag, i) {
      var emoji = emojis[i];
      if (!emoji) return;
      var authors = reactions[tag].users;
      var chip = document.createElement("button");
      chip.type = "button";
      chip.className = "chat-reaction" + (S.me && authors.includes(S.me) ? " active" : "");
      chip.onclick = function () { reactMessage(id, emoji); };
      chip.addEventListener("mouseenter", function () { showReactionTip(chip, emoji, authors); });
      chip.addEventListener("mouseleave", hideReactionTip);
      chip.addEventListener("blur", hideReactionTip);
      var em = document.createElement("span");
      em.className = "chat-reaction-emoji";
      var ce = customEmojiFromReaction(emoji);
      if (ce) {
        var img = document.createElement("img");
        img.className = "custom-emoji";
        img.src = ce.url;
        img.alt = emoji;
        em.appendChild(img);
      } else {
        em.textContent = emoji;
      }
      var ct = document.createElement("span");
      ct.className = "chat-reaction-count";
      ct.textContent = authors.length;
      chip.appendChild(em);
      chip.appendChild(ct);
      bar.appendChild(chip);
    });
    bar.classList.toggle("has-reactions", bar.children.length > 0);
  });
}

// reactionEmoji decrypts a reaction with the message's epoch key (or, after
// an edit under a newer key, any other epoch this device holds).
function reactionEmoji(ch, epoch, msgId, enc, expectedTag) {
  var epochs = [epoch].concat(Array.from((S.wrapped.get(ch.id) || new Map()).keys()).filter(function (e) { return e !== epoch; }));
  var attempt = function (i) {
    if (i >= epochs.length) return Promise.resolve(null);
    return keyFor(ch.id, epochs[i]).then(function (key) {
      if (!key) return attempt(i + 1);
      return E2E.decryptReaction(key, msgId, enc).then(function (emoji) {
        // I-8: reject spoofed or malformed reactions whose HMAC tag does not match.
        if (typeof emoji !== "string" || !emoji || emoji.length > 36 || /[\x00-\x1f\x7f]/.test(emoji)) return null;
        if (!expectedTag) return emoji;
        return E2E.reactionTag(key, msgId, emoji).then(function (actualTag) {
          return actualTag === expectedTag ? emoji : null;
        });
      }, function () { return attempt(i + 1); });
    });
  };
  return attempt(0);
}

function reactMessage(id, emoji) {
  var card = cardsFor(id)[0];
  var ch = card && S.channels.get(Number(card.dataset.channel));
  var env = card && card._msg && E2E.parseEnvelope(card._msg.content);
  if (!ch || !env) return;
  keyFor(ch.id, env.e).then(function (key) {
    if (!key) return toast("This message's key isn't on this device yet", "error");
    return Promise.all([E2E.reactionTag(key, Number(id), emoji), E2E.encryptReaction(key, Number(id), emoji)])
      .then(function (r) { wsSend("react", { id: Number(id), tag: r[0], enc: r[1] }); });
  });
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
  if (S.customEmoji && S.customEmoji.size) {
    S.customEmoji.forEach(function (ce) {
      out.push({ emoji: ":" + ce.name + ":", code: ce.name, custom: ce });
    });
  }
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
  if (S.customEmoji && S.customEmoji.size) {
    S.customEmoji.forEach(function (ce) {
      if (ce.name.includes(q)) out.push({ emoji: ":" + ce.name + ":", code: ce.name, custom: ce });
    });
  }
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
    if (e.custom) {
      var img = document.createElement("img");
      img.className = "custom-emoji";
      img.src = e.custom.url;
      img.alt = ":" + e.code + ":";
      b.appendChild(img);
    } else {
      b.textContent = e.emoji;
    }
    b.title = ":" + e.code + ":";
    b.onmousedown = function (ev) {
      ev.preventDefault();
      if (emojiPickerOnPick) emojiPickerOnPick(e.emoji);
      else if (reactionTargetId !== null) reactMessage(reactionTargetId, e.emoji);
      closeReactionPicker();
    };
    grid.appendChild(b);
  });
}

var emojiPickerOnPick = null;
var emojiPickerAnchor = null;

function closeReactionPicker() {
  var pick = $("chat-emoji-picker");
  if (pick) pick.hidden = true;
  reactionTargetId = null;
  emojiPickerOnPick = null;
  emojiPickerAnchor = null;
}

function positionEmojiPicker(pick, anchor) {
  var r = anchor.getBoundingClientRect();
  var pr = pick.getBoundingClientRect();
  var left = Math.max(8, Math.min(r.left, window.innerWidth - pr.width - 8));
  var top = r.bottom + 6;
  if (top + pr.height > window.innerHeight - 8) top = r.top - pr.height - 6;
  pick.style.left = left + "px";
  pick.style.top = Math.max(8, top) + "px";
}

function toggleEmojiPicker(anchor, onPick) {
  var pick = ensureReactionPicker();
  if (!pick.hidden && emojiPickerAnchor === anchor) {
    closeReactionPicker();
    return;
  }
  reactionTargetId = null;
  emojiPickerOnPick = onPick;
  emojiPickerAnchor = anchor;
  var search = pick.querySelector(".chat-emoji-search");
  search.value = "";
  renderEmojiGrid("");
  pick.hidden = false;
  positionEmojiPicker(pick, anchor);
  search.focus();
}

function toggleReactionPicker(id, anchor) {
  var pick = ensureReactionPicker();
  if (!pick.hidden && reactionTargetId === id) {
    closeReactionPicker();
    return;
  }
  reactionTargetId = id;
  emojiPickerOnPick = null;
  emojiPickerAnchor = anchor;
  var search = pick.querySelector(".chat-emoji-search");
  search.value = "";
  renderEmojiGrid("");
  pick.hidden = false;
  positionEmojiPicker(pick, anchor);
  search.focus();
}

// ══════════════════════════════════════════════════════════════════════════════
// INBOUND EVENTS
// ══════════════════════════════════════════════════════════════════════════════

function onChatMessage(msg) {
  var ch = S.channels.get(msg.channel);
  if (!ch) return;
  ackIncomingEnvelope(msg);
  indexMsg(msg, ch);
  clearTyper(ch.id, msg.parent || 0, msg.author);
  if (msg.parent) return onReply(ch, msg);

  ch.lastId = Math.max(ch.lastId || 0, msg.id);
  var viewing = S.current === ch.id && pageVisible();
  var plainP;
  if (ch.loaded && !ch.moreAfter) {
    var pane = paneFor(ch);
    var list = pane.querySelector(".msgs");
    var stick = atBottom(pane) || isOwn(msg.author);
    var card = buildMessage(msg, ch, "channel");
    insertLiveMessageCard(list, card);
    regroup(list);
    if (stick) pane.scrollTop = pane.scrollHeight;
    else if (S.current === ch.id) $("new-below").hidden = false;
    plainP = card._rendered.then(function (plain) {
      if (stick) pane.scrollTop = pane.scrollHeight;
      upsertCardToOutbox(ch.id, card);
      return plain;
    });
  } else {
    if (ch.loaded && ch.moreAfter && S.current === ch.id) $("new-below").hidden = false;
    plainP = openMessage(msg, ch).then(function (r) {
      if (!r.error && S.outbox && S.outbox.hasChannel(ch.id)) {
        S.outbox.upsertChannelMessage(ch.id, Object.assign({}, msg, r));
      }
      return r.error ? null : r.text;
    });
  }
  if (!isOwn(msg.author) && !viewing) {
    ch.unread = (ch.unread || 0) + 1;
    renderSidebar();
  }
  if (viewing) scheduleMarkRead(ch);
  plainP.then(function (plain) {
    if (isOwn(msg.author)) return;
    if (!viewing && plain !== null && (mentionsMe(plain, true, msg.author) || keywordMe(plain))) {
      ch.mentions = (ch.mentions || 0) + 1;
      renderSidebar();
    }
    // Mentions are only visible here, after decrypting: being mentioned
    // (directly or via @here/@channel/@all) follows the thread.
    if (plain !== null && mentionsMe(plain, true, msg.author)) {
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
    insertLiveMessageCard(list, card);
    regroup(list);
    if (stick) body.scrollTop = body.scrollHeight;
    plainP = card._rendered.then(function (plain) {
      if (stick) body.scrollTop = body.scrollHeight;
      return plain;
    });
  } else {
    plainP = plaintextOf(msg, ch);
  }
  if (viewingThread && !isOwn(msg.author)) {
    wsSend("markThreadRead", { channel: ch.id, id: msg.parent, replyId: msg.id });
  }
  plainP.then(function (plain) {
    if (isOwn(msg.author)) return;
    var follows = (msg.followers || []).indexOf(S.me) >= 0;
    var mentioned = plain !== null && mentionsMe(plain, true, msg.author);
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
  if (S.refCache) S.refCache.delete(msg.id);
  var known = S.index && S.index.docs.get(msg.id);
  if (known && known.v !== envVersion(msg)) indexMsg(msg, ch);
  cardsFor(msg.id).forEach(function (card) {
    var before = card._msg && card._msg.content;
    card._msg = Object.assign(card._msg || {}, msg);
    var body = card.querySelector(".msg-body");
    body._msg = card._msg;
    if (before !== msg.content) {
      renderBody(body, ch).then(function () {
        if (card.dataset.ctx === "channel") upsertCardToOutbox(ch.id, card);
      });
    } else if (card.dataset.ctx === "channel") {
      upsertCardToOutbox(ch.id, card);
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
  if (S.outbox) {
    S.outbox.updateThreadSummary(root.channel, root.id, {
      replies: root.replies, lastReply: root.lastReply, followers: root.followers,
    });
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
  if (S.index) S.index.remove(msg.id);
  if (S.outbox) S.outbox.removeMessage(msg.channel, msg.id);
  if (S.refCache) S.refCache.delete(msg.id);
  if (S.bookmarks && S.bookmarks.delete(msg.id)) updateSidebarShortcuts();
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
  autoKeys(S.channels.get(c.id));
}

function onChannelRemoved(ev) {
  if (S.index) S.index.removeChannel(ev.id);
  if (S.outbox) S.outbox.removeChannel(ev.id);
  var ch = S.channels.get(ev.id);
  if (!ch) return;
  if (ch.pane) ch.pane.remove();
  S.channels.delete(ev.id);
  S.huddles.delete(ev.id);
  S.wrapped.delete(ev.id);
  S.keyCache.forEach(function (_, k) { if (k.indexOf(ev.id + ":") === 0) S.keyCache.delete(k); });
  renderSidebar();
  if (S.current === ev.id) {
    S.current = null;
    go(S.channels.get(1) || S.channels.values().next().value);
  }
}

function onOpenChannel(ev) {
  var ch = S.channels.get(ev.id);
  if (!ch) return;
  // We just created it: make its first key now rather than after a delay.
  if (ch.epoch === 0) rotate(ch).catch(function () {});
  go(ch);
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
  if (S.outboxInFlight && S.outbox) {
    var qid = S.outboxInFlight;
    clearTimeout(S.outboxTimer);
    S.outboxInFlight = null;
    var failed = S.outbox.setStatus(qid, "failed", msg.message || "Rejected by server");
    if (failed) refreshOutboxCard(failed);
    flushOutbox();
  }
  if (S.schedWait) {
    S.schedWait.comp.sending = false;
    S.schedWait = null;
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
  m.forEach(function (exp, u) { if (exp > now) names.push(displayName(u)); else m.delete(u); });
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
  closeNotificationsFor(ch);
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
  if (isOwn(msg.author)) return;
  var st = notifySettings();
  if (window.NotifyRules && NotifyRules.isMutedNow(st)) return;
  var threadOpen = S.thread && S.thread.root === msg.parent;
  var viewing = pageVisible() && S.current === ch.id && (!msg.parent || threadOpen);
  if (viewing) return;
  var verdict = NotifyRules.decide({
    level: channelLevel(ch, "desktop"),
    direct: isDM(ch),
    follows: !!msg.parent && (msg.followers || []).indexOf(S.me) >= 0,
    mentioned: plain !== null && mentionsMe(plain, true, msg.author),
    keyword: plain !== null && !!keywordMe(plain),
  });
  if (verdict !== "loud") return;
  if (st.sound && window.Sounds) Sounds.play(st.soundName, st.volume);
  if (!desktopAllowed()) return;
  try {
    var where = channelLabel(ch) + (msg.parent ? " (thread)" : "");
    // Same tag as the service worker's push: one notification per message.
    var n = new Notification(displayName(msg.author) + " · " + where, {
      body: plain === null ? "🔒 encrypted message" : plainPreview(plain) || "(no text)",
      icon: "/static/images/icon-192.png",
      tag: "hytte-" + msg.id,
      silent: true, // the sound above follows the user's choice
    });
    n._channel = ch.id;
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

function openThread(ch, rootId, opts) {
  setTimeout(updateScheduledHints, 0);
  opts = opts || {};
  closeRightPanels("thread");
  var t = S.thread;
  if (t && (t.root !== rootId || t.channel !== ch.id) && COMPOSERS.thread && COMPOSERS.thread.editingId === null) {
    saveComposerDraft(COMPOSERS.thread, t.channel, t.root);
  }
  var panel = $("thread");
  panel.hidden = false;
  document.body.classList.add("thread-open");
  clearThreadUnread(ch, rootId);
  renderSidebar();
  renderThreadJump();
  if (!opts.forceReload && t && t.root === rootId && t.channel === ch.id && t.loaded) return;
  S.thread = { channel: ch.id, root: rootId, more: false, moreAfter: false, loading: true, loadingAfter: false, loaded: false, followers: [] };
  $("thread-where").textContent = channelLabel(ch);
  var body = $("thread-body");
  body.innerHTML = '<div class="thread-root"></div><div class="thread-sep"></div><div class="thread-replies msgs"></div>';
  body.onscroll = function () {
    if (body.scrollTop < 120) loadOlderThread();
    if (S.thread && S.thread.moreAfter && !S.thread.loadingAfter && body.scrollHeight - body.clientHeight - body.scrollTop < 120) {
      loadNewerThread();
    }
  };
  var comp = COMPOSERS.thread;
  if (comp.editingId !== null) exitEdit(comp);
  comp.input.placeholder = "Reply in thread…";
  restoreComposerDraft(comp, ch.id, rootId);
  renderFollow();
  renderTyping();
  if (!opts.skipLoad) wsSend("history", { channel: ch.id, parent: rootId, limit: S.pageSize });
}

// loadOlderThread loads the previous page of the open thread's replies.
function loadOlderThread() {
  var th = S.thread;
  if (!th || !th.more || th.loading) return;
  var first = $("thread-body").querySelector(".thread-replies .msg");
  if (!first) return;
  th.loading = true;
  wsSend("history", { channel: th.channel, parent: th.root, before: Number(first.dataset.id), limit: S.pageSize });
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
    appendOutboxCards(list, ch, h.parent);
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
  if (S.thread && COMPOSERS.thread && COMPOSERS.thread.editingId === null) {
    saveComposerDraft(COMPOSERS.thread, S.thread.channel, S.thread.root);
  }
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
    '<div class="chat-quote" hidden></div>' +
    '<div class="chat-voice" hidden></div>' +
    '<div class="chat-scheduled" hidden></div>' +
    '<div class="chat-ephemeral" hidden></div>' +
    '<div class="chat-previews"></div>' +
    '<div class="chat-attachments"></div>' +
    '<div class="chat-input-wrap">' +
    '<div class="chat-suggest" hidden></div>' +
    '<textarea class="chat-textarea" rows="1"></textarea>' +
    '<div class="composer-tools">' +
    '<button type="button" class="btn btn-sm btn-ghost" data-act="new-poll" title="Create encrypted poll (/poll)">' +
      '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><line x1="18" y1="20" x2="18" y2="10"/><line x1="12" y1="20" x2="12" y2="4"/><line x1="6" y1="20" x2="6" y2="14"/></svg></button>' +
    (metaFlag("chat-upload") && window.MediaRecorder && navigator.mediaDevices
      ? '<button type="button" class="btn btn-sm btn-ghost" data-act="voice-record" title="Record a voice message">' + VOICE_SVG + "</button>"
      : "") +
    (metaFlag("chat-upload")
      ? '<button type="button" class="btn btn-sm btn-ghost" data-act="attach" title="Attach a file">' +
        '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><path d="M21.44 11.05l-9.19 9.19a6 6 0 01-8.49-8.49l9.19-9.19a4 4 0 015.66 5.66l-9.2 9.19a2 2 0 01-2.83-2.83l8.49-8.48"/></svg></button>'
      : "") +
    '<button type="button" class="btn btn-sm btn-ghost" data-act="schedule" title="Schedule message…" aria-label="Schedule message">' + CLOCK_SVG + "</button>" +
    '<button type="button" class="btn btn-sm btn-accent" data-act="send" title="Send (Enter)">' +
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg></button>' +
    "</div></div>" +
    (kind === "main"
      ? '<div class="composer-hint"><b>Enter</b> send · <b>Shift+Enter</b> newline · <b>↑</b> edit last · <b>@</b> mention · <b>:</b> emoji · <code>/poll</code>' +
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
    previewBar: root.querySelector(".chat-previews"),
    previews: {},
    removedPreviews: {},
    previewTimer: null,
    editBar: root.querySelector(".chat-editing"),
    editingId: null,
    quoteBar: root.querySelector(".chat-quote"),
    quote: null,
    voiceBar: root.querySelector(".chat-voice"),
    rec: null,
    pending: [],
    sending: false,
    sug: { matches: [], index: 0, start: -1 },
  };
  root._composer = comp;
  var input = comp.input;
  input.addEventListener("keydown", function (e) { handleComposerKey(comp, e); });
  input.addEventListener("paste", function (e) { handleComposerPaste(comp, e); });
  input.addEventListener("input", function () {
    autosize(input);
    updateSuggest(comp);
    sendTyping(comp);
    schedulePreviews(comp);
    onComposerDraftInput(comp);
  });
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
    .filter(function (n) {
      if (n === S.me) return false;
      var p = profileOf(n);
      return n.toLowerCase().indexOf(q) >= 0 ||
        (p.nickname && p.nickname.toLowerCase().indexOf(q) >= 0) ||
        (p.fullName && p.fullName.toLowerCase().indexOf(q) >= 0);
    })
    .sort(function (a, b) {
      var sa = a.toLowerCase().indexOf(q) === 0 || displayName(a).toLowerCase().indexOf(q) === 0 ? 0 : 1;
      var sb = b.toLowerCase().indexOf(q) === 0 || displayName(b).toLowerCase().indexOf(q) === 0 ? 0 : 1;
      return sa - sb || displayName(a).localeCompare(displayName(b));
    })
    .map(function (n) {
      var shown = displayName(n);
      return {
        insert: "@" + n + " ",
        label: "@" + n,
        note: shown !== n ? shown : "",
        icon: avatarHTML(n, "avatar-xs") + presenceDot(n),
      };
    });
  if (window.HytteGroups) {
    var gs = HytteGroups.suggest(S.groups || [], q).slice(0, 3).map(function (g) {
      var n = t ? HytteGroups.reach([g], function (name) { return isChannelMember(t.ch, name); }, S.me) : g.members.length;
      return { insert: "@" + g.handle + " ", label: "@" + g.handle, note: g.name + " · " + n + (n === 1 ? " person" : " people") + " here", icon: '<span class="sug-at">' + GROUP_SVG + "</span>" };
    });
    out = out.slice(0, 8 - gs.length).concat(gs);
  }
  var hints = { channel: "notify everyone in this conversation", all: "notify everyone in this conversation", here: "notify everyone who is active now" };
  BROADCAST.forEach(function (b) {
    if (b.indexOf(q) === 0) out.push({ insert: "@" + b + " ", label: b, note: hints[b], icon: '<span class="sug-at">@</span>' });
  });
  return out.slice(0, 8);
}

var suggestFor = null;
function composerTargetForSuggest() { return suggestFor ? composerTarget(suggestFor) : null; }

function updateSuggest(comp) {
  var slash = slashSuggestions(comp);
  if (slash) {
    comp.sug = { matches: slash, index: 0, start: 0 };
    renderSuggest(comp);
    return;
  }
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
    var customHits = [];
    if (S.customEmoji && S.customEmoji.size) {
      S.customEmoji.forEach(function (ce) {
        if (ce.name.includes(q)) customHits.push(ce);
      });
      customHits.sort(function (a, b) {
        return (a.name.startsWith(q) ? 0 : 1) - (b.name.startsWith(q) ? 0 : 1) || a.name.localeCompare(b.name);
      });
    }
    var stdHits = EMOJI_NAMES
      .filter(function (name) { return name.includes(q) && (!S.customEmoji || !S.customEmoji.has(name)); })
      .sort(function (a, b) {
        return (a.startsWith(q) ? 0 : 1) - (b.startsWith(q) ? 0 : 1) || a.localeCompare(b);
      });
    matches = customHits.slice(0, 6).map(function (ce) {
      return {
        insert: ":" + ce.name + ": ",
        label: ":" + ce.name + ":",
        note: "custom",
        icon: '<span class="chat-suggest-emoji"><img class="custom-emoji" src="' + esc(ce.url) + '" alt=":' + esc(ce.name) + ':"></span>',
      };
    }).concat(stdHits.slice(0, 8).map(function (name) {
      return { insert: EMOJI[name] + " ", label: ":" + name + ":", icon: '<span class="chat-suggest-emoji">' + EMOJI[name] + "</span>" };
    })).slice(0, 8);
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
    attachFile(comp, file);
    return;
  }
  var reader = new FileReader();
  reader.onload = function () {
    var url = reader.result;
    if (url.length > INLINE_IMAGE_MAX) {
      toast("Image too large to inline — attach it instead", "error");
      return;
    }
    comp.pending.push({ preview: url, name: "pasted image", markdown: "![pasted image](" + url + ")" });
    renderAttachments(comp);
  };
  reader.readAsDataURL(file);
}

// uploadEncrypted encrypts a file with a fresh key and uploads only the
// ciphertext. The key, name and type go into the (encrypted) message.
function uploadEncrypted(file) {
  return file.arrayBuffer().then(E2E.encryptFile).then(function (enc) {
    var fd = new FormData();
    fd.append("file", new Blob([enc.data], { type: "application/octet-stream" }), "blob");
    return fetch("/chat/upload", {
      method: "POST",
      headers: { "X-CSRF-Token": csrf() },
      body: fd,
    }).then(function (r) {
      if (!r.ok) return r.text().then(function (t) { throw new Error(t.trim() || "HTTP " + r.status); });
      return r.json();
    }).then(function (res) {
      return { u: res.url, k: enc.key, n: String(file.name || "pasted image").slice(0, 200), m: file.type || "", s: file.size };
    });
  });
}

function attachFile(comp, file) {
  var item = { name: file.name || "pasted image", uploading: true };
  if (/^image\//.test(file.type)) item.preview = URL.createObjectURL(file);
  comp.pending.push(item);
  renderAttachments(comp);
  uploadEncrypted(file)
    .then(function (att) { item.att = att; item.uploading = false; renderAttachments(comp); })
    .catch(function (err) {
      var i = comp.pending.indexOf(item);
      if (i >= 0) comp.pending.splice(i, 1);
      renderAttachments(comp);
      toast("Upload failed: " + err.message, "error");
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
  files.forEach(function (file) { attachFile(comp, file); });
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
    chip.className = "chat-attachment" + (att.uploading ? " uploading" : "");
    if (att.preview) {
      var img = document.createElement("img");
      img.src = att.preview;
      img.alt = att.name;
      chip.appendChild(img);
    } else {
      var name = document.createElement("span");
      name.className = "chat-attachment-name";
      name.textContent = "📎 " + att.name;
      chip.appendChild(name);
    }
    chip.title = att.uploading ? "Encrypting and uploading…" : att.name;
    var rm = document.createElement("button");
    rm.type = "button";
    rm.className = "chat-attachment-remove";
    rm.title = "Remove";
    rm.textContent = "×";
    rm.onclick = function () { comp.pending.splice(i, 1); renderAttachments(comp); };
    chip.appendChild(rm);
    bar.appendChild(chip);
  });
  bar.classList.toggle("has-attachments", comp.pending.length > 0);
}

// composePayload is what gets encrypted: the text (with inline pasted
// images) and the uploaded, encrypted files.
function composePayload(comp, text) {
  var inline = comp.pending.filter(function (a) { return a.markdown; }).map(function (a) { return a.markdown; });
  var t = inline.length ? (text ? text + "\n\n" : "") + inline.join("\n\n") : text;
  var files = comp.pending.filter(function (a) { return a.att; }).map(function (a) { return a.att; });
  var out = { t: t, a: files };
  if (comp.quote && (t || files.length)) out.q = comp.quote;
  return out;
}

// ── Files in messages ───────────────────────────────────────────────────────

var fileURLs = new Map(); // upload url -> Promise<blob: URL>

// safeMime lets only raster images, video and audio render inline
// (Media.attachmentKind); anything else (SVG and HTML included) is a
// download, so a file can never run script here.
function safeMime(m) {
  return Media.attachmentKind(m) ? String(m).toLowerCase().split(";")[0].trim() : "application/octet-stream";
}

// canPlay: whether this browser can play type m (quicktime, flac etc. vary).
function canPlay(kind, m) {
  try { return document.createElement(kind).canPlayType(safeMime(m)) !== ""; } catch (e) { return false; }
}

function saveFile(a, name) {
  fileURL(a).then(function (u) {
    var l = document.createElement("a");
    l.href = u;
    l.download = name;
    l.click();
  }, function (err) { toast("Download failed: " + err.message, "error"); });
}

// mediaPlayer shows a video or audio attachment as a card that loads (fetch
// and decrypt) only when pressed, then turns into the browser's player.
// Nothing is downloaded just by scrolling past it.
function mediaPlayer(a, kind, name) {
  var wrap = el("div", "chat-media chat-media-" + kind);
  var start = el("button", "chat-media-start");
  start.type = "button";
  start.title = "Play " + name;
  start.appendChild(el("span", "chat-media-icon", kind === "video" ? "▶" : "♪"));
  start.appendChild(el("span", "chat-media-name", name + (a.s ? " · " + fmtSize(a.s) : "")));
  var save = el("button", "chat-media-save", "⤓");
  save.type = "button";
  save.title = "Download " + name;
  save.setAttribute("aria-label", "Download " + name);
  save.addEventListener("click", function () { saveFile(a, name); });
  start.addEventListener("click", function () {
    start.disabled = true;
    start.querySelector(".chat-media-icon").textContent = "…";
    fileURL(a).then(function (u) {
      var p = document.createElement(kind);
      p.className = "chat-" + kind;
      p.controls = true;
      p.preload = "metadata";
      if (kind === "video") p.playsInline = true;
      p.src = u;
      p.title = name;
      wrap.replaceChild(p, start);
      var pr = p.play();
      if (pr && pr.catch) pr.catch(function () {});
    }, function () {
      start.disabled = false;
      start.querySelector(".chat-media-icon").textContent = "⚠";
      start.title = name + " (can't be decrypted)";
    });
  });
  wrap.appendChild(start);
  wrap.appendChild(save);
  return wrap;
}

function validAttachment(a) {
  return !!a && typeof a.u === "string" && /^\/uploads\/[0-9a-f]{32}$/.test(a.u) && typeof a.k === "string";
}

function fileURL(a) {
  if (!fileURLs.has(a.u)) {
    var p = fetch(a.u, { credentials: "same-origin" })
      .then(function (r) { if (!r.ok) throw new Error("HTTP " + r.status); return r.arrayBuffer(); })
      .then(function (buf) { return E2E.decryptFile(a.k, buf); })
      .then(function (plain) { return URL.createObjectURL(new Blob([plain], { type: safeMime(a.m) })); });
    p.catch(function () { fileURLs.delete(a.u); });
    fileURLs.set(a.u, p);
  }
  return fileURLs.get(a.u);
}

function fmtSize(n) {
  if (n < 1024) return n + " B";
  if (n < 1048576) return (n / 1024).toFixed(0) + " KB";
  return (n / 1048576).toFixed(1) + " MB";
}

function renderFiles(bodyEl, att) {
  if (!att || !att.length) return;
  var box = document.createElement("div");
  box.className = "msg-files";
  att.forEach(function (a) {
    if (!validAttachment(a)) return;
    var name = String(a.n || "file").slice(0, 200);
    var kind = Media.attachmentKind(a.m);
    var voice = kind === "audio" && a.voice && window.HytteVoice ? HytteVoice.parse(a.voice) : null;
    if (voice && canPlay(kind, a.m)) {
      box.appendChild(voicePlayer(a, voice, name));
      return;
    }
    if ((kind === "video" || kind === "audio") && canPlay(kind, a.m)) {
      box.appendChild(mediaPlayer(a, kind, name));
      return;
    }
    if (kind === "image") {
      var img = document.createElement("img");
      img.className = "chat-img";
      img.alt = name;
      img.title = name;
      fileURL(a).then(function (u) { img.src = u; }, function () { img.alt = "⚠ " + name + " (can't be decrypted)"; });
      img.addEventListener("click", function () { if (img.src) openLightbox(img.src); });
      box.appendChild(img);
      return;
    }
    var b = document.createElement("button");
    b.type = "button";
    b.className = "chat-file";
    b.textContent = "📎 " + name + (a.s ? " · " + fmtSize(a.s) : "");
    b.addEventListener("click", function () { saveFile(a, name); });
    box.appendChild(b);
  });
  if (box.children.length) bodyEl.appendChild(box);
}

// ── Link previews (Phase 5) ─────────────────────────────────────────────────
//
// The sender's browser asks the server for a preview of each link (at most
// three), fetches the preview image through the server's media proxy,
// encrypts it like an attachment, and puts it all into the encrypted message
// (payload "p"; captured markdown images go into "i"). Readers render from
// the message alone: no request to the server or the site, until they press
// play on a video.

var PLAY_SVG = '<svg viewBox="0 0 68 48" width="56" height="40" aria-hidden="true"><path d="M66.5 7.7a8.5 8.5 0 0 0-6-6C55.3.3 34 .3 34 .3s-21.3 0-26.5 1.4a8.5 8.5 0 0 0-6 6C.1 12.9.1 24 .1 24s0 11.1 1.4 16.3a8.5 8.5 0 0 0 6 6C12.7 47.7 34 47.7 34 47.7s21.3 0 26.5-1.4a8.5 8.5 0 0 0 6-6c1.4-5.2 1.4-16.3 1.4-16.3s0-11.1-1.4-16.3z" fill="rgba(20,20,20,.8)"/><path d="M45 24 27 14v20z" fill="#fff"/></svg>';
var COLLAPSED_KEY = "hytte-collapsed-previews";

function collapsedPreviews() {
  try { return JSON.parse(localStorage.getItem(COLLAPSED_KEY)) || []; } catch (e) { return []; }
}

function setCollapsed(key, on) {
  var list = collapsedPreviews().filter(function (k) { return k !== key; });
  if (on) list.push(key);
  localStorage.setItem(COLLAPSED_KEY, JSON.stringify(list.slice(-500)));
}

function el(tag, cls, text) {
  var e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

function str(v, max) { return typeof v === "string" ? v.slice(0, max) : ""; }

function previewThumb(att, cls) {
  var img = el("img", cls);
  img.alt = "";
  if (validAttachment(att)) fileURL(att).then(function (u) { img.src = u; }, function () { img.remove(); });
  return img;
}

function renderPreviews(bodyEl, prev) {
  if (!prev || !prev.length) return;
  var card = bodyEl.closest(".msg");
  var id = card ? card.dataset.id : "";
  var box = el("div", "msg-previews");
  var collapsed = collapsedPreviews();
  prev.slice(0, Media.MAX_PREVIEWS).forEach(function (e, i) {
    var node = buildPreview(e, id + ":" + i, collapsed);
    if (node) box.appendChild(node);
  });
  if (box.children.length) bodyEl.appendChild(box);
}

// buildPreview renders one preview from untrusted (if signed and encrypted)
// data: text via textContent only, links checked, the player built from the
// link itself.
function buildPreview(e, key, collapsed) {
  if (!e || typeof e !== "object") return null;
  var url = Media.normalize(e.u);
  if (!url) return null;
  var host = new URL(url).hostname.replace(/^www\./, "");
  var yt = e.k === "youtube" ? Media.youtube(url) : null;
  var kind = yt ? "youtube" : ["media", "image", "card"].indexOf(e.k) >= 0 ? e.k : "card";
  var site = str(e.s, 80) || host;
  var title = str(e.t, 200);
  var desc = str(e.d, 400);

  var box = el("div", "preview preview-" + kind);
  var head = el("div", "preview-head");
  head.appendChild(el("span", "preview-site", site));
  var hide = el("button", "preview-toggle");
  hide.type = "button";
  head.appendChild(hide);
  box.appendChild(head);
  var body = el("div", "preview-body");
  box.appendChild(body);
  var setHidden = function (on) {
    box.classList.toggle("collapsed", on);
    hide.textContent = on ? "show preview" : "×";
    hide.title = on ? "Show the preview" : "Hide this preview (on this device)";
  };
  hide.addEventListener("click", function () {
    var on = !box.classList.contains("collapsed");
    setHidden(on);
    setCollapsed(key, on);
  });
  setHidden(collapsed.indexOf(key) >= 0);

  var link = function () {
    var a = el("a", "preview-title", title || url);
    a.href = url;
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    return a;
  };
  var player = function (start) {
    var p = el("button", "preview-player");
    p.type = "button";
    p.title = "Play";
    if (validAttachment(e.th)) p.appendChild(previewThumb(e.th, "preview-poster"));
    var play = el("span", "preview-play");
    play.innerHTML = PLAY_SVG;
    p.appendChild(play);
    p.addEventListener("click", function () { start(p); });
    return p;
  };

  if (kind === "youtube") {
    body.appendChild(player(function (p) {
      var f = document.createElement("iframe");
      f.className = "preview-frame";
      f.src = Media.embedURL(yt);
      f.title = title || "YouTube video";
      f.allow = "autoplay; encrypted-media; fullscreen; picture-in-picture";
      f.allowFullscreen = true;
      f.referrerPolicy = "strict-origin";
      f.setAttribute("sandbox", "allow-scripts allow-same-origin allow-presentation allow-popups");
      p.replaceWith(f);
    }));
    body.appendChild(link());
  } else if (kind === "media" && typeof e.v === "string" && (/^https?:\/\//i.test(e.v) || /^\/media\/p\?/.test(e.v))) {
    body.appendChild(player(function (p) {
      var mount = function (src) {
        var v = document.createElement("video");
        v.className = "preview-video";
        v.controls = true;
        v.autoplay = true;
        v.playsInline = true;
        v.src = src;
        p.replaceWith(v);
      };
      if (/^\/media\/p\?/.test(e.v)) return mount(e.v);
      apiPost("/media/sign", { url: e.v }).then(function (res) {
        if (res && res.url) mount(res.url);
      }).catch(function () { toast("Could not load video", "error"); });
    }));
    body.appendChild(link());
    if (desc) body.appendChild(el("p", "preview-desc", desc));
  } else if ((kind === "media" || kind === "image") && validAttachment(e.th)) {
    var big = previewThumb(e.th, "preview-image chat-img");
    big.addEventListener("click", function () { if (big.src) openLightbox(big.src); });
    body.appendChild(big);
    if (kind === "media") {
      body.appendChild(link());
      if (desc) body.appendChild(el("p", "preview-desc", desc));
    }
  } else {
    box.classList.add("preview-card");
    var text = el("div", "preview-text");
    text.appendChild(link());
    if (desc) text.appendChild(el("p", "preview-desc", desc));
    body.appendChild(text);
    if (validAttachment(e.th)) body.appendChild(previewThumb(e.th, "preview-thumb"));
  }
  return box;
}

// ── Composer side: fetch previews while typing, capture them on send

function schedulePreviews(comp) {
  clearTimeout(comp.previewTimer);
  comp.previewTimer = setTimeout(function () { updatePreviews(comp); }, 600);
}

function extractExternalLinks(text) {
  var links = Media.extractLinks(text).links;
  if (!window.HytteRefs) return links;
  return links.filter(function (u) { return !HytteRefs.parsePermalink(u, location.origin); });
}

function updatePreviews(comp) {
  var links = extractExternalLinks(comp.input.value);
  Object.keys(comp.previews).forEach(function (u) { if (links.indexOf(u) < 0) delete comp.previews[u]; });
  links.forEach(function (u) {
    if (comp.previews[u] || comp.removedPreviews[u]) return;
    var entry = comp.previews[u] = { url: u, state: "loading" };
    loadPreview(entry).then(function () { renderPreviewBar(comp); });
  });
  renderPreviewBar(comp);
}

function localYouTube(url) {
  var yt = Media.youtube(url);
  return yt ? { kind: "youtube", site: "YouTube" } : null;
}

function loadPreview(entry) {
  var done = function (data) {
    entry.data = data;
    entry.state = data ? "ready" : "none";
  };
  if (!previewsOn()) {
    done(localYouTube(entry.url));
    return Promise.resolve();
  }
  return apiPost("/media/unfurl", { url: entry.url })
    .then(function (d) { done(d && d.kind ? d : localYouTube(entry.url)); })
    .catch(function () { done(localYouTube(entry.url)); });
}

function renderPreviewBar(comp) {
  var bar = comp.previewBar;
  bar.innerHTML = "";
  Object.keys(comp.previews).forEach(function (u) {
    var p = comp.previews[u];
    if (p.state === "none") return;
    var chip = el("div", "chat-preview-chip" + (p.state === "loading" ? " loading" : ""));
    var label = p.state === "loading" ? "Loading preview…" : (p.data.title || p.data.site || new URL(u).hostname);
    chip.appendChild(el("span", "chat-preview-label", "🔗 " + label));
    chip.title = u;
    var rm = el("button", "chat-attachment-remove", "×");
    rm.type = "button";
    rm.title = "Send without this preview";
    rm.onclick = function () {
      comp.removedPreviews[u] = true;
      delete comp.previews[u];
      renderPreviewBar(comp);
    };
    chip.appendChild(rm);
    bar.appendChild(chip);
  });
  bar.classList.toggle("has-previews", bar.children.length > 0);
}

function resetPreviews(comp) {
  clearTimeout(comp.previewTimer);
  comp.previews = {};
  comp.removedPreviews = {};
  renderPreviewBar(comp);
}

// captureImage fetches a signed proxy path and uploads it encrypted.
function captureImage(path) {
  if (typeof path !== "string" || !/^\/media\/p\?/.test(path)) return Promise.reject(new Error("bad image"));
  return fetch(path, { credentials: "same-origin" }).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    return r.blob();
  }).then(function (b) {
    if (!/^image\//.test(b.type) || b.size > 16 << 20) throw new Error("not an image");
    return uploadEncrypted(new File([b], "preview", { type: b.type }));
  });
}

function previewEntry(url, d) {
  var e = { u: url, k: d.kind };
  if (d.site) e.s = d.site;
  if (d.title) e.t = d.title;
  if (d.description) e.d = d.description;
  if (d.video) e.v = d.video;
  if (d.width && d.height) { e.w = d.width; e.h = d.height; }
  if (!d.image) return Promise.resolve(e);
  return captureImage(d.image).then(function (att) { e.th = att; return e; }, function () { return e; });
}

// payloadExtras builds the preview ("p") and image ("i") parts of a
// message's payload for its text.
function payloadExtras(comp, text, opts) {
  opts = opts || {};
  if (comp && !opts.offline) {
    clearTimeout(comp.previewTimer);
    updatePreviews(comp);
  }
  var found = Media.extractLinks(text);
  var extLinks = extractExternalLinks(text);
  var waitLoaded = (comp && !opts.offline) ? waitFor(function () {
    return Object.keys(comp.previews).every(function (u) { return comp.previews[u].state !== "loading"; });
  }, 4000) : Promise.resolve(true);
  return waitLoaded.then(function () {
    var prev = Promise.all(extLinks.filter(function (u) {
      var p = comp && comp.previews[u];
      return p && (p.state === "ready" || p.state === "kept");
    }).map(function (u) {
      var p = comp.previews[u];
      return p.state === "kept" ? Promise.resolve(p.kept) : previewEntry(u, p.data);
    }));
    var imgs = {};
    var have = opts.imgs || {};
    var allowFetch = !opts.offline && (previewsOn() || opts.giphy);
    var caps = found.images.map(function (u) {
      if (validAttachment(have[u])) { imgs[u] = have[u]; return null; }
      if (!allowFetch) return null;
      if (opts.giphyProxy && opts.giphyProxy[u]) {
        return captureImage(opts.giphyProxy[u])
          .then(function (att) { if (att) imgs[u] = att; })
          .catch(function () {});
      }
      return apiPost("/media/unfurl", { url: u })
        .then(function (d) { if (d && d.kind === "image") return captureImage(d.image); })
        .then(function (att) { if (att) imgs[u] = att; })
        .catch(function () {});
    });
    return Promise.all([prev, Promise.all(caps)]).then(function (r) {
      var out = {};
      if (r[0].length) out.p = r[0];
      if (Object.keys(imgs).length) out.i = imgs;
      return out;
    });
  });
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
  var origBody = document.querySelector('.msg[data-id="' + id + '"] .msg-body');
  if (origBody && origBody._fwd) raw = origBody._fwd.c || "";
  clearQuote(comp);
  comp.pending = [];
  renderAttachments(comp);
  resetPreviews(comp);
  closeSuggest(comp);
  document.querySelectorAll(".msg.editing").forEach(function (c) { c.classList.remove("editing"); });
  comp.editingId = id;
  comp.input.value = raw;
  ((origBody && origBody._prev) || []).forEach(function (e) {
    var u = Media.normalize(e && e.u);
    if (u) comp.previews[u] = { url: u, state: "kept", kept: e, data: { title: e.t, site: e.s } };
  });
  Media.extractLinks(raw).links.forEach(function (u) {
    if (!comp.previews[u]) comp.removedPreviews[u] = true;
  });
  renderPreviewBar(comp);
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
  resetPreviews(comp);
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
  if (e.key === "Escape" && comp.rec) {
    e.preventDefault();
    discardVoice(comp);
    input.focus();
    return;
  }
  if (e.key === "Escape" && comp.quote) {
    e.preventDefault();
    clearQuote(comp);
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

// sealFor encrypts a payload for a channel (parent: thread root or 0) with
// its current key, making the key first if the channel has none or needs a
// new one after someone left. meta may supply { uuid, seq } for edits (HYT-19).
function sealFor(ch, parent, payload, meta) {
  return readyKey(ch).then(function (r) {
    return E2E.encryptMessage({
      key: r.key, signKey: S.ident.sign, channel: ch.id, epoch: r.epoch,
      parent: parent || 0, senderKey: S.ident.keyId, payload: payload,
      uuid: meta && meta.uuid, seq: meta && meta.seq,
    });
  });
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
  var items = Array.isArray(msg.items) && msg.items.length
    ? msg.items
    : (msg.markdown ? [{ url: msg.url, proxyUrl: msg.url, markdown: msg.markdown }] : []);
  p.resolve(items);
}

// pickGiphy opens a modal grid of matching GIFs with full arrow-key navigation.
// Resolves with the chosen item object, or null if cancelled.
function pickGiphy(query, items) {
  if (!items || !items.length) return Promise.resolve(null);
  if (items.length === 1) return Promise.resolve(items[0]);
  var html =
    '<div class="giphy-grid" id="giphy-grid" role="listbox" aria-label="Matching GIFs">' +
    items.map(function (it, i) {
      var src = it.proxyUrl || it.preview || it.url;
      return '<button type="button" class="giphy-tile' + (i === 0 ? " selected" : "") +
        '" role="option" aria-selected="' + (i === 0 ? "true" : "false") +
        '" data-idx="' + i + '" title="' + esc(it.title || query) + '">' +
        '<img src="' + esc(src) + '" alt="' + esc(it.title || query) + '" decoding="async"></button>';
    }).join("") +
    '</div><p class="modal-note giphy-foot">Arrow keys to browse · Enter to send · Esc to cancel · Powered by GIPHY</p>';

  var p = dialog("GIFs for \"" + query + "\"", html, "Send", "Cancel", "large");
  var grid = $("giphy-grid");
  var tiles = grid ? Array.from(grid.querySelectorAll(".giphy-tile")) : [];
  var idx = 0;

  function gridCols() {
    if (!grid) return 3;
    var tpl = window.getComputedStyle(grid).gridTemplateColumns || "";
    var n = tpl.trim().split(/\s+/).filter(Boolean).length;
    return n > 0 ? n : 3;
  }

  function select(next) {
    if (!tiles.length) return;
    next = Math.max(0, Math.min(tiles.length - 1, next));
    if (tiles[idx]) {
      tiles[idx].classList.remove("selected");
      tiles[idx].setAttribute("aria-selected", "false");
    }
    idx = next;
    tiles[idx].classList.add("selected");
    tiles[idx].setAttribute("aria-selected", "true");
    tiles[idx].focus();
    tiles[idx].scrollIntoView({ block: "nearest" });
  }

  function submitChoice() {
    $("dialog-form").requestSubmit ? $("dialog-form").requestSubmit() : $("dialog-ok").click();
  }

  tiles.forEach(function (tile, i) {
    tile.addEventListener("click", function () {
      select(i);
      submitChoice();
    });
  });

  function onKey(e) {
    if ($("dialog-modal").hidden || !grid || !grid.isConnected) return;
    var cols = gridCols();
    if (e.key === "ArrowRight") { e.preventDefault(); select(idx + 1); }
    else if (e.key === "ArrowLeft") { e.preventDefault(); select(idx - 1); }
    else if (e.key === "ArrowDown") { e.preventDefault(); select(idx + cols); }
    else if (e.key === "ArrowUp") { e.preventDefault(); select(idx - cols); }
    else if (e.key === "Enter" && document.activeElement !== $("dialog-cancel")) {
      e.preventDefault();
      submitChoice();
    }
  }
  document.addEventListener("keydown", onKey);
  if (tiles[0]) tiles[0].focus();

  return p.then(function (f) {
    document.removeEventListener("keydown", onKey);
    // Cancel any still-downloading preview thumbnails so they don't hold proxy slots.
    tiles.forEach(function (tile) {
      var img = tile.querySelector("img");
      if (img && !img.complete) img.removeAttribute("src");
    });
    return f ? items[idx] : null;
  });
}

function send(comp) {
  if (comp.sending) return;
  var t = composerTarget(comp);
  if (!t) return;
  var input = comp.input;
  var txt = input.value.trim();
  if (comp.pending.some(function (a) { return a.uploading; })) {
    toast("Still encrypting and uploading a file…", "warn");
    return;
  }
  var payload = composePayload(comp, txt);
  var editBody = comp.editingId !== null ? document.querySelector('.msg[data-id="' + comp.editingId + '"] .msg-body') : null;
  var editFwd = editBody && editBody._fwd;
  if (!payload.t && !payload.a.length && !editFwd) return;
  var online = wsOnline() && S.helloSeen;
  if (!online && (comp.editingId !== null || (!comp.pending.length && giphyCommand(txt) !== null))) {
    toast("Not connected — try again in a moment", "error");
    return;
  }
  closeSuggest(comp);

  // Bot slash commands (1.3) are sealed to the bot, never posted.
  var botCmd = comp.editingId === null && !comp.pending.length && window.HytteBotCmd && txt.charAt(0) === "/"
    ? HytteBotCmd.parse(txt, commandsHere(t.ch), builtinCommands()) : null;
  if (botCmd) {
    if (botCmd.error) toast(botCmd.error, "warn");
    else if (!online) toast("Not connected — try again in a moment", "error");
    else runBotCommand(comp, t, botCmd.command, botCmd.args);
    return;
  }

  if (!online) {
    comp.sending = true;
    payloadExtras(comp, payload.t, { offline: true })
      .then(function (extra) {
        enqueueOfflineMessage(t.ch, t.parent, Object.assign(payload, extra));
        input.value = "";
        clearComposerDraft(t.ch.id, t.parent);
        autosize(input);
        clearQuote(comp);
        comp.pending = [];
        renderAttachments(comp);
        resetPreviews(comp);
        input.focus();
      })
      .catch(function (err) { if (err && err.message) toast(err.message, "error"); })
      .then(function () { comp.sending = false; });
    return;
  }

  if (comp.editingId !== null) {
    var id = comp.editingId;
    var card = cardsFor(id)[0];
    var orig = card && card._msg;
    var origBody = card && card.querySelector(".msg-body");
    comp.sending = true;
    var oldAtt = (origBody && origBody._att) || [];
    var built = editFwd
      ? Promise.resolve(editedForwardPayload(origBody, txt))
      : payloadExtras(comp, txt, { imgs: origBody && origBody._imgs }).then(function (extra) {
          var p = Object.assign({ t: txt, a: oldAtt }, extra);
          if (origBody && origBody._quote) p.q = origBody._quote;
          return p;
        });
    built
      .then(function (p) {
        var meta = origBody && origBody._uuid ? { uuid: origBody._uuid, seq: (origBody._seq || 0) + 1 } : null;
        return sealFor(t.ch, orig ? orig.parent || 0 : t.parent, p, meta);
      })
      .then(function (content) {
        wsSend("editMessage", { id: id, content: content });
        exitEdit(comp);
        input.focus();
      })
      .catch(function (err) { toast(err.message, "error"); })
      .then(function () { comp.sending = false; });
    return;
  }

  if (comp.editingId === null && !comp.pending.length && window.HyttePolls) {
    var pollCmd = HyttePolls.parsePollCommand(txt);
    if (pollCmd) {
      input.value = "";
      clearComposerDraft(t.ch.id, t.parent);
      autosize(input);
      openPollModal(comp, pollCmd);
      return;
    }
  }

  var broadcast = hasBroadcastMention(txt);
  if (broadcast && !broadcastAllowed(S.me)) {
    toast("@" + broadcast + " doesn't notify anyone here: on this server only admins can use it", "warn");
    broadcast = null;
  }
  var n = memberCount(t.ch);
  var grpMentions = window.HytteGroups ? HytteGroups.mentioned(txt, S.groupIndex || {}) : [];
  var grpReach = grpMentions.length ? HytteGroups.reach(grpMentions, function (name) { return isChannelMember(t.ch, name); }, S.me) : 0;
  var confirmed = broadcast && n > 10
    ? confirmDialog("Notify " + n + " people?", "@" + broadcast + " notifies " +
        (broadcast === "here" ? "everyone active in " : "all " + n + " members of ") + channelLabel(t.ch) + ".", "Send")
    : grpReach > 10
      ? confirmDialog("Notify " + grpReach + " people?", grpMentions.map(function (g) { return "@" + g.handle; }).join(", ") +
          " notifies " + grpReach + " people in " + channelLabel(t.ch) + ".", "Send")
      : Promise.resolve(true);

  confirmed.then(function (ok) {
    if (!ok) return;
    // The server can't see "/giphy …" inside an encrypted message: resolve
    // the GIF first and encrypt the resulting markdown like any message.
    var giphyQuery = !comp.pending.length ? giphyCommand(txt) : null;
    comp.sending = true;
    var giphyProxy = null;
    var ready = giphyQuery !== null
      ? resolveGiphy(giphyQuery)
          .then(function (items) { return pickGiphy(giphyQuery, items); })
          .then(function (chosen) {
            if (!chosen) return null;
            var norm = Media.normalize(chosen.url);
            if (norm && (chosen.fullProxyUrl || chosen.proxyUrl)) {
              giphyProxy = {};
              giphyProxy[norm] = chosen.fullProxyUrl || chosen.proxyUrl;
            }
            var gp = { t: chosen.markdown, a: [] };
            if (comp.quote) gp.q = comp.quote;
            return gp;
          })
      : Promise.resolve(payload);
    ready
      .then(function (p) {
        if (!p) return null;
        return payloadExtras(comp, p.t, { giphy: giphyQuery !== null, giphyProxy: giphyProxy }).then(function (extra) { return Object.assign(p, extra); });
      })
      .then(function (p) { return p ? sealFor(t.ch, t.parent, p) : null; })
      .then(function (content) {
        if (!content) { input.focus(); return; }
        wsSend("newMessage", { channel: t.ch.id, parent: t.parent, content: content });
        input.value = "";
        clearComposerDraft(t.ch.id, t.parent);
        autosize(input);
        clearQuote(comp);
        comp.pending = [];
        renderAttachments(comp);
        resetPreviews(comp);
        input.focus();
      })
      .catch(function (err) { if (err && err.message) toast(err.message, "error"); })
      .then(function () { comp.sending = false; });
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// ENCRYPTION: identity, channel keys, rotation, key sharing, safety numbers
// ══════════════════════════════════════════════════════════════════════════════

function apiPost(url, body) {
  return fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf() },
    body: JSON.stringify(body || {}),
    credentials: "same-origin",
  }).then(function (r) {
    if (r.status === 204) return null;
    return r.json().catch(function () { return {}; }).then(function (d) {
      if (!r.ok) throw new Error(d.error || "HTTP " + r.status);
      return d;
    });
  });
}

// unlockedPrivate asks the server for the wrapped keys and opens them with
// the password (for an unlock, a password change or a new recovery key).
function unlockedPrivate(password) {
  return apiPost("/auth/keys").then(function (k) {
    return E2E.deriveAccount(password, k.salt, k.kdf).then(function (acc) {
      return E2E.unwrapBundle(acc.wrapKey, k.bundle, S.me)
        .catch(function () { throw new Error("Wrong password"); })
        .then(function (priv) { return { priv: priv, keys: k, auth: acc.auth }; });
    });
  });
}

// unlockIdentity makes this device's identity available: from this
// browser, or by asking for the password (after a "public computer" login
// was reloaded, or the keys were cleared).
var unlocking = null;
function unlockIdentity() {
  if (S.ident) return Promise.resolve(S.ident);
  if (unlocking) return unlocking;
  unlocking = Keystore.load(S.me).then(function (id) {
    if (id) return id;
    return new Promise(function (resolve) {
      var f = $("unlock-form");
      f.reset();
      showModal("unlock-modal");
      f.onsubmit = function (e) {
        e.preventDefault();
        var btn = f.querySelector('button[type="submit"]');
        btn.disabled = true;
        btn.textContent = "Unlocking…";
        unlockedPrivate(f.password.value)
          .then(function (u) {
            return E2E.importIdentity(u.priv).then(function (k) {
              return Keystore.save(S.me, u.keys.keyId, k, !f.public.checked).then(function () { return Keystore.load(S.me); });
            });
          })
          .then(function (id) { $("unlock-modal").hidden = true; resolve(id); })
          .catch(function (err) { toast(err.message, "error"); })
          .then(function () { btn.disabled = false; btn.textContent = "Unlock"; });
      };
    });
  }).then(function (id) {
    S.ident = { keyId: id.keyId, dh: id.dh, sign: id.sign, persist: !!id.persist };
    unlocking = null;
    return S.ident;
  });
  return unlocking;
}

function rebuildKeyIndex(users) {
  S.userKeys = new Map();
  S.keyOwner = new Map();
  users.forEach(indexUser);
}

function indexUser(u) {
  var keys = u.keys || [];
  S.userKeys.set(u.name, keys);
  keys.forEach(function (k) { S.keyOwner.set(k.id, { name: u.name, dh: k.dh, sign: k.sign }); });
}

function currentKeyOf(name) {
  var keys = S.userKeys.get(name) || [];
  return keys.length ? keys[keys.length - 1] : null;
}

function hasWrapped(chId, epoch) {
  var m = S.wrapped.get(chId);
  return !!(m && m.has(epoch));
}

// addWrapped files channel keys wrapped for this identity; returns the IDs
// of channels that got something new.
function addWrapped(rows) {
  var changed = new Set();
  rows.forEach(function (r) {
    if (!S.ident || r.recipient !== S.ident.keyId) return;
    if (!S.wrapped.has(r.channel)) S.wrapped.set(r.channel, new Map());
    var m = S.wrapped.get(r.channel);
    var old = m.get(r.epoch);
    if (old && old.wrapped === r.wrapped) return;
    m.set(r.epoch, r);
    S.keyCache.delete(r.channel + ":" + r.epoch);
    changed.add(r.channel);
  });
  return changed;
}

// keyFor resolves a channel's key of one epoch; null if this device doesn't
// have it (yet) or it doesn't open. An unwrappable share is rejected so the
// server drops the poisoned row and asks honest members to re-share (HYT-05b).
var rejectedShares = new Set();
function keyFor(chId, epoch) {
  var id = chId + ":" + epoch;
  if (S.keyCache.has(id)) return S.keyCache.get(id);
  // Trust decisions need this device's pins (H-2/H-3): wait for them.
  if (!S.pinsReady) return pinsLoaded().then(function () { return keyFor(chId, epoch); });
  var row = S.wrapped.has(chId) && S.wrapped.get(chId).get(epoch);
  var sender = row && S.keyOwner.get(row.sender);
  if (!row || !sender || !S.ident) return Promise.resolve(null);
  // Only unwrap shares from a pinned, approved key; the current epoch only
  // from a current member (or ourselves).
  if (!keyTrusted(row.sender) || (sender.name !== S.me && keyChanged(sender.name))) return Promise.resolve(null);
  var chNow = S.channels.get(chId);
  if (chNow && epoch === chNow.epoch && sender.name !== S.me && !isChannelMember(chNow, sender.name)) return Promise.resolve(null);
  var p = E2E.unwrapChannelKey(S.ident.dh, sender.dh, row.wrapped,
    { channel: chId, epoch: epoch, sender: row.sender, recipient: row.recipient })
    .then(function (raw) {
      // M-5: a share must match the epoch's published key commitment.
      if (!row.commit) return raw;
      return E2E.channelKeyCommit(raw, chId, epoch).then(function (c) {
        if (c !== row.commit) throw new Error("key share does not match the epoch's commitment");
        return raw;
      });
    })
    .then(E2E.channelKey)
    .catch(function () {
      var rk = chId + ":" + epoch + ":" + row.sender;
      if (!rejectedShares.has(rk)) {
        rejectedShares.add(rk);
        if (S.wrapped.has(chId) && S.wrapped.get(chId).get(epoch) === row) {
          S.wrapped.get(chId).delete(epoch);
          S.keyCache.delete(id);
        }
        wsSend("rejectKeyShare", { channel: chId, epoch: epoch, sender: row.sender });
      }
      return null;
    });
  S.keyCache.set(id, p);
  return p;
}

function isChannelMember(ch, name) {
  if (!ch || !name) return false;
  if (ch.kind === "channel") {
    if (isBotUser(name)) return (ch.bots || []).indexOf(name) >= 0;
    return S.users.has(name);
  }
  return (ch.members || []).indexOf(name) >= 0;
}

// memberRecipients: the current identity of every member who set up their account.
// Skips members whose identity key changed until explicitly approved (HYT-01b),
// unless includeChanged is true.
function memberRecipients(ch, includeChanged) {
  var names = channelMemberNames(ch);
  var out = [];
  names.forEach(function (n) {
    if (!includeChanged && n !== S.me && keyChanged(n)) return;
    var k = currentKeyOf(n);
    // H-1: a bot still waiting for a member's approval gets no new epochs.
    if (k && botNeedsApproval(ch, n) && hasKeyRequest(ch.id, k.id) && !approvedBots.has(ch.id + ":" + n)) return;
    if (k) out.push({ name: n, id: k.id, dh: k.dh });
  });
  return out;
}

// rotate starts the channel's next key epoch: a fresh random key, wrapped
// for every current member. The server takes only the first rotation from
// an epoch, so racing members are harmless.
var rotating = new Set();
function rotate(ch) {
  if (rotating.has(ch.id) || !S.ident) return Promise.resolve();
  rotating.add(ch.id);
  var from = ch.epoch, epoch = from + 1;
  var raw = E2E.newChannelKey();
  return E2E.channelKeyCommit(raw, ch.id, epoch).then(function (commit) {
    return Promise.all(memberRecipients(ch).map(function (r) {
      return E2E.wrapChannelKey(S.ident.dh, r.dh, raw, { channel: ch.id, epoch: epoch, sender: S.ident.keyId, recipient: r.id })
        .then(function (w) { return { epoch: epoch, recipient: r.id, wrapped: w, commit: commit }; });
    }));
  }).then(function (keys) {
    wsSend("rotateKey", { channel: ch.id, from: from, keys: keys });
  }).then(function () {
    setTimeout(function () { rotating.delete(ch.id); }, 3000);
  }, function (err) {
    rotating.delete(ch.id);
    throw err;
  });
}

// autoKeys: a channel without a key, or one waiting for a new key after
// someone left, gets one from whichever member is online first (after a
// random delay, so not everyone does it at once).
function autoKeys(ch) {
  if (!ch || !(ch.epoch === 0 || ch.rotate)) return;
  setTimeout(function () {
    var c = S.channels.get(ch.id);
    if (c && (c.epoch === 0 || c.rotate)) rotate(c).catch(function () {});
  }, 300 + Math.random() * 2500);
}

function waitFor(cond, ms) {
  return new Promise(function (resolve) {
    var t0 = Date.now();
    (function tick() {
      if (cond()) return resolve(true);
      if (Date.now() - t0 > ms) return resolve(false);
      setTimeout(tick, 100);
    })();
  });
}

// readyKey resolves the key to send with: the channel's current epoch,
// making it first if needed.
function readyKey(ch) {
  var c = S.channels.get(ch.id) || ch;
  var first = c.epoch === 0 || c.rotate ? rotate(c) : Promise.resolve();
  return first.then(function () {
    return waitFor(function () {
      var x = S.channels.get(ch.id);
      return x && x.epoch > 0 && !x.rotate && hasWrapped(x.id, x.epoch);
    }, 8000);
  }).then(function (ok) {
    var x = S.channels.get(ch.id);
    if (!ok || !x) throw new Error("This conversation's key hasn't reached this device yet: a member who is online shares it automatically.");
    return keyFor(x.id, x.epoch).then(function (key) {
      if (!key) throw new Error("This conversation's key can't be opened on this device");
      return { key: key, epoch: x.epoch };
    });
  });
}

function onChannelKeys(ev) {
  var changed = addWrapped(ev.keys || []);
  if (changed.size) retryPendingIndex();
  changed.forEach(function (id) {
    var ch = S.channels.get(id);
    if (!ch) return;
    rerenderChannel(ch).then(function () {
      if (ch.pane) saveChannelHistoryToOutbox(ch.id, Array.from(ch.pane.querySelectorAll(".msgs > .msg:not(.msg-pending)")));
    });
    if (S.current === id) renderHeader();
  });
  scheduleFulfil();
  if (changed.size) flushOutbox();
  if (changed.size) reencryptScheduled();
}

function onKeyRequests(ev) {
  S.requests = ev.requests || [];
  scheduleFulfil();
  renderKeyApprovalBanner();
}

// scheduleFulfil shares the keys of our channels with brand-new members who
// asked for them: every epoch this device holds, wrapped for their identity.
// Never auto-shares with a previously pinned user whose identity key changed
// (HYT-01b) — those require explicit user approval in renderKeyApprovalBanner.
var sharing = new Set();
function scheduleFulfil() {
  if (!S.ident || !S.pinsReady) return;
  S.requests.forEach(function (r) {
    var id = r.channel + ":" + r.key;
    var ch = S.channels.get(r.channel);
    var owner = S.keyOwner.get(r.key);
    var cur = owner && currentKeyOf(owner.name);
    if (sharing.has(id) || !ch || !owner || !cur || cur.id !== r.key || !S.wrapped.has(r.channel)) return;
    if (!isChannelMember(ch, owner.name)) return;
    if (owner.name !== S.me && keyChanged(owner.name)) return;
    if (!keyTrusted(r.key)) return;
    // H-1: a bot in a private conversation needs a member's explicit
    // approval (renderKeyApprovalBanner); never share with it automatically.
    if (botNeedsApproval(ch, owner.name)) return;
    sharing.add(id);
    setTimeout(function () {
      var still = S.requests.some(function (x) { return x.channel === r.channel && x.key === r.key; });
      var done = function () { setTimeout(function () { sharing.delete(id); }, 15000); };
      if (!still) { sharing.delete(id); return; }
      if (owner.name !== S.me && keyChanged(owner.name)) { sharing.delete(id); return; }
      shareHistoryFor(r.channel, r.key, owner).catch(function () {}).then(done);
    }, 200 + Math.random() * 1500);
  });
}

// shareHistoryFor wraps this device's keys of a conversation for keyId.
// Bots get only the current epoch unless a member explicitly chose to share
// the full history (H-1).
function shareHistoryFor(chId, keyId, owner, fullHistory) {
  if (!S.ident || !S.wrapped.has(chId)) return Promise.resolve();
  var epochs = Array.from(S.wrapped.get(chId).keys());
  if (isBotUser(owner.name) && !fullHistory) {
    var chB = S.channels.get(chId);
    epochs = chB && epochs.indexOf(chB.epoch) >= 0 ? [chB.epoch] : [];
  }
  return Promise.all(epochs.map(function (e) {
    return keyFor(chId, e).then(function (k) {
      if (!k) return null;
      return E2E.wrapChannelKey(S.ident.dh, owner.dh, k.raw, { channel: chId, epoch: e, sender: S.ident.keyId, recipient: keyId })
        .then(function (w) { return { epoch: e, recipient: keyId, wrapped: w }; });
    });
  })).then(function (keys) {
    keys = keys.filter(Boolean);
    if (keys.length) wsSend("shareKeys", { channel: chId, keys: keys });
  });
}

function acceptChangedPin(name) {
  var keys = S.userKeys.get(name) || [];
  if (!keys.length) return;
  S.pins[name] = Pins.approve(S.pins[name], keys);
  Keystore.savePins(S.me, S.pins);
}

// keyTrusted: identity key id is pinned on this device with exactly the
// bytes the server now reports, and approved (H-2/H-3).
function keyTrusted(id) {
  var owner = S.keyOwner.get(id);
  return !!(owner && S.pinsReady && Pins.trusted(S.pins[owner.name], id, owner));
}

// botNeedsApproval: bots in private conversations only get keys after a
// member explicitly approves them (H-1).
function botNeedsApproval(ch, name) {
  return !!(ch && ch.kind !== "channel" && name !== S.me && isBotUser(name));
}

// Bots a member approved in this session ("Share new messages only").
var approvedBots = new Set();
function hasKeyRequest(chId, keyId) {
  return S.requests.some(function (r) { return r.channel === chId && r.key === keyId; });
}

// The replay guard survives reloads: stored per user in IndexedDB.
var seenSaveTimer = 0;
function saveSeenSoon() {
  if (seenSaveTimer || !S.me) return;
  seenSaveTimer = setTimeout(function () {
    seenSaveTimer = 0;
    Keystore.saveSeen(S.me, Array.from(S.seenUUIDs.entries()));
  }, 2000);
}

var pinsWaiters = [];
function pinsLoaded() {
  if (S.pinsReady) return Promise.resolve();
  return new Promise(function (resolve) { pinsWaiters.push(resolve); });
}

function renderKeyApprovalBanner() {
  var el = $("key-approval-banner");
  if (!el) return;
  var ch = currentChannel();
  if (!ch || !S.pinsReady || !S.wrapped.has(ch.id)) { el.hidden = true; return; }
  var pending = [];
  var seen = new Set();
  S.requests.forEach(function (r) {
    if (r.channel !== ch.id) return;
    var owner = S.keyOwner.get(r.key);
    var cur = owner && currentKeyOf(owner.name);
    if (!owner || !cur || cur.id !== r.key || owner.name === S.me) return;
    var bot = botNeedsApproval(ch, owner.name) && !keyChanged(owner.name);
    if (!isChannelMember(ch, owner.name) || (!keyChanged(owner.name) && !bot)) return;
    if (seen.has(owner.name)) return;
    seen.add(owner.name);
    pending.push({ channel: r.channel, key: r.key, name: owner.name, bot: bot });
  });
  if (!pending.length) { el.hidden = true; return; }
  var p = pending[0];
  var shown = displayName(p.name);
  var why = p.bot
    ? "is a bot that was added to this private conversation. It can't read anything until a member approves it."
    : "'s security key changed. Keys are not shared automatically until you approve.";
  el.innerHTML =
    '<span>' + WARN_SVG + ' <b>' + esc(shown) + '</b> (@' + esc(p.name) + ")" + (p.bot ? " " : "") + esc(why) +
    (pending.length > 1 ? " (+" + (pending.length - 1) + " more)" : "") + '</span>' +
    '<span class="security-banner-actions">' +
    '<button type="button" class="btn btn-sm" data-act="verify-user" data-user="' + esc(p.name) + '">Compare safety number</button>' +
    '<button type="button" class="btn btn-sm btn-accent" data-act="approve-key-new" data-channel="' + p.channel + '" data-key="' + p.key + '" data-user="' + esc(p.name) + '">Share new messages only</button>' +
    '<button type="button" class="btn btn-sm" data-act="approve-key-history" data-channel="' + p.channel + '" data-key="' + p.key + '" data-user="' + esc(p.name) + '">Share full history</button>' +
    '</span>';
  el.hidden = false;
}

function onSetupNotice(ev) {
  S.setupNoticeAt = ev.ts || Math.floor(Date.now() / 1000);
  S.setupNoticeBy = ev.actor || "an admin";
  renderSetupNotice();
}

function renderSetupNotice() {
  var el = $("setup-notice-banner");
  if (!el) return;
  if (!S.setupNoticeAt) { el.hidden = true; return; }
  var when = fmtFull(S.setupNoticeAt * 1000);
  var by = S.setupNoticeBy ? "@" + S.setupNoticeBy : "an admin";
  el.innerHTML =
    '<span>' + WARN_SVG + ' <b>Security alert:</b> ' + esc(by) + ' generated a password setup link for your account on ' + esc(when) +
    '. If you did not request this, change your password and review your 2FA settings.</span>' +
    '<span class="security-banner-actions"><button type="button" class="btn btn-sm" data-act="dismiss-setup-notice">Dismiss</button></span>';
  el.hidden = false;
}

function onUser(ev) {
  var u = ev.user;
  var known = S.users.has(u.name);
  noteFlags(u);
  if (u.deleted) S.users.delete(u.name);
  else S.users.set(u.name, u.status);
  storeProfile(u);
  indexUser(u);
  checkPins();
  if (u.name === S.me) updateTopbarMe();
  refreshUserInMessages(u.name);
  renderSidebar();
  renderHeader();
  renderTyping();
  scheduleFulfil();
}

// ── Trust on first use + safety numbers ─────────────────────────────────────

// checkPins remembers everyone's identity keys on this device; a key we
// haven't seen for someone we already knew is a key change (they reset their
// account, or someone is impersonating them).
function checkPins() {
  if (!S.me) return Promise.resolve();
  // Messages decrypt only after the pins load (keyFor waits for them), so
  // the stored replay guard is merged in first.
  var seenP = S.seenLoaded ? Promise.resolve() : Keystore.seen(S.me).then(function (stored) {
    Pins.mergeSeen(S.seenUUIDs, stored);
    S.seenLoaded = true;
  });
  return seenP.then(function () { return Keystore.pins(S.me); }).then(function (pins) {
    var changed = [];
    // H-2/H-3: pin every key's bytes; a new key at any position or swapped
    // bytes under a pinned ID is a change that needs approval.
    S.userKeys.forEach(function (keys, name) {
      if (!keys.length) return;
      var r = Pins.observe(pins[name], keys);
      var cur = keys[keys.length - 1];
      if (r.changed && name === S.me && S.ident && cur.id === S.ident.keyId && !(r.pin.keys && r.pin.keys[cur.id])) {
        // Our own new identity (reset on this or another device): the
        // private key for this ID is the one this browser holds. Never
        // auto-approves swapped bytes under an already-pinned ID.
        r.pin = Pins.approve(r.pin, keys);
      }
      pins[name] = r.pin;
      if (r.newlyChanged && name !== S.me) changed.push(name);
    });
    S.pins = pins;
    S.pinsReady = true;
    Keystore.savePins(S.me, pins);
    pinsWaiters.splice(0).forEach(function (f) { f(); });
    changed.forEach(function (n) {
      toast(n + "'s security key changed. Compare safety numbers to be sure it's really them.", "warn");
    });
    renderSidebar();
    renderHeader();
    scheduleFulfil();
  });
}

function keyChanged(name) {
  var p = name && S.pins[name];
  return !!(p && p.changed);
}

function isVerified(name) {
  return !!(name && Pins.isVerified(S.pins[name], S.userKeys.get(name) || []));
}

function toggleVerifyPin(name) {
  var them = currentKeyOf(name);
  if (!them) return false;
  var verified = isVerified(name);
  S.pins[name] = Pins.setVerified(S.pins[name], S.userKeys.get(name) || [], !verified);
  Keystore.savePins(S.me, S.pins);
  renderHeader();
  renderSidebar();
  toast(verified ? displayName(name) + " is no longer marked as verified" : displayName(name) + " is verified", "success");
  return !verified;
}

function verifyUser(name) {
  var me = currentKeyOf(S.me), them = currentKeyOf(name);
  var shown = displayName(name);
  if (!me || !them) return toast(shown + " hasn't set up their account yet", "error");
  E2E.safetyNumber({ name: S.me, dh: me.dh, sign: me.sign }, { name: name, dh: them.dh, sign: them.sign }).then(function (num) {
    var verified = isVerified(name);
    var html =
      '<p class="modal-text">Compare this number with <b>' + esc(shown) + "</b> (@" + esc(name) + ") in person or on a call. " +
      "If it's the same on both screens, your conversations are encrypted for the right people and nobody, not even the server, can read along.</p>" +
      '<div class="safety-number">' + num.split(" ").map(function (g) { return "<span>" + g + "</span>"; }).join("") + "</div>" +
      (keyChanged(name) ? '<p class="modal-note warn">' + esc(shown) + "'s security key changed recently. That's normal after they reset their account; check the number to be sure.</p>" : "") +
      (verified ? '<p class="modal-note">' + CHECK_SVG + " You verified " + esc(shown) + ".</p>" : "");
    dialog("Safety number with " + shown, html, verified ? "Mark as not verified" : "Mark as verified").then(function (f) {
      if (f) toggleVerifyPin(name);
    });
  });
}

// ── Recovery key ────────────────────────────────────────────────────────────

function updateRecoveryHint() {
  var item = $("recovery-item");
  if (!item) return;
  item.querySelector("b").textContent = S.hasRecovery ? "" : "not saved";
  $("user-chip-dot").hidden = S.hasRecovery;
}

function downloadText(name, text) {
  var a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  a.download = name;
  a.click();
  setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
}

// ══════════════════════════════════════════════════════════════════════════════
// MOBILE: long-press message actions, installing the app (Phase 9)
// ══════════════════════════════════════════════════════════════════════════════

function clearTouchActions(except) {
  document.querySelectorAll(".msg.touch-actions").forEach(function (c) {
    if (c !== except) c.classList.remove("touch-actions");
  });
}

// initTouch: on touch screens there's no hover, so a long press on a
// message shows its action bar (react, reply, copy, edit, delete).
function initTouch() {
  var press = null;
  var LONG = 450, SLOP = 10;
  var cancel = function () {
    if (press) clearTimeout(press.timer);
    press = null;
  };
  document.addEventListener("touchstart", function (e) {
    if (e.target.closest(".msg-actions")) return;
    clearTouchActions();
    cancel();
    var card = e.target.closest(".msg");
    if (!card || card.classList.contains("editing") || e.touches.length !== 1 || e.target.closest("textarea, input")) return;
    var t = e.touches[0];
    press = { card: card, x: t.clientX, y: t.clientY, fired: false };
    press.timer = setTimeout(function () {
      if (!press) return;
      press.fired = true;
      card.classList.add("touch-actions");
      if (navigator.vibrate) navigator.vibrate(8);
    }, LONG);
  }, { passive: true });
  document.addEventListener("touchmove", function (e) {
    if (!press || press.fired) return;
    var t = e.touches[0];
    if (Math.abs(t.clientX - press.x) > SLOP || Math.abs(t.clientY - press.y) > SLOP) cancel();
  }, { passive: true });
  document.addEventListener("touchend", function (e) {
    // After a long press, don't also "click" what was under the finger.
    if (press && press.fired && e.cancelable) e.preventDefault();
    cancel();
  }, { passive: false });
  document.addEventListener("touchcancel", cancel);
  // Android opens the system menu on long press; the action bar replaces it.
  document.addEventListener("contextmenu", function (e) {
    if (e.target.closest(".msg") && window.matchMedia("(pointer: coarse)").matches) e.preventDefault();
  });
  document.addEventListener("scroll", function () { clearTouchActions(); }, true);
  document.addEventListener("click", function (e) {
    if (e.target.closest(".msg.touch-actions .msg-actions")) setTimeout(clearTouchActions, 0);
  });
}

var installPrompt = null;

function standalone() {
  return window.matchMedia("(display-mode: standalone)").matches || navigator.standalone === true;
}

function isIOS() {
  return /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
}

function updateInstallItem() {
  var el = $("install-item");
  if (el) el.hidden = standalone() || !(installPrompt || isIOS());
}

function initInstall() {
  window.addEventListener("beforeinstallprompt", function (e) {
    e.preventDefault();
    installPrompt = e;
    updateInstallItem();
  });
  window.addEventListener("appinstalled", function () {
    installPrompt = null;
    updateInstallItem();
    toast("hytte is installed", "success");
  });
  updateInstallItem();
}

function installApp() {
  if (installPrompt) {
    var p = installPrompt;
    installPrompt = null;
    p.prompt();
    p.userChoice.then(updateInstallItem, updateInstallItem);
    return;
  }
  dialog("Install hytte",
    '<p class="modal-text">In Safari, tap <b>Share</b> (the square with the arrow), then <b>Add to Home Screen</b>. Open hytte from the home screen afterwards.</p>' +
    '<p class="modal-note">On iPhone and iPad, push notifications only work in the installed app.</p>', null, "Close");
}

// ══════════════════════════════════════════════════════════════════════════════
// NOTIFICATIONS: settings, keywords, sounds, Web Push on this device (Phase 8)
// ══════════════════════════════════════════════════════════════════════════════

var PUSH_KEY = "hytte-push"; // this device wants push
S.keywords = [];

function loadNotify() {
  return fetch("/notify", { credentials: "same-origin" }).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    return r.json();
  }).then(function (st) {
    applyNotify(st);
    syncPush();
  }).catch(function (err) { console.warn("notification settings:", err); });
}

function applyNotify(st) {
  var prevKw = S.notify && S.notify.settings.keywords;
  S.notify = { settings: st.settings, channels: st.channels || {}, vapid: st.vapid || (S.notify && S.notify.vapid) || "" };
  updateMenuLabels();
  renderSidebar();
  if (st.settings.keywords === prevKw) return;
  openKeywords(st.settings.keywords).then(function (list) {
    S.keywords = list;
    S.channels.forEach(function (ch) { if (ch.loaded) rerenderChannel(ch); });
  });
}

function myPublicDH() {
  var k = S.ident && S.keyOwner && S.keyOwner.get(S.ident.keyId);
  return k ? k.dh : "";
}

function openKeywords(sealed) {
  if (!sealed) return Promise.resolve([]);
  return unlockIdentity().then(function (id) {
    return E2E.openForSelf(id.dh, myPublicDH(), id.keyId, "notify-keywords", sealed);
  }).then(NotifyRules.parseKeywords, function () { return []; });
}

function sealKeywords(list) {
  if (!list.length) return Promise.resolve("");
  return unlockIdentity().then(function (id) {
    return E2E.sealForSelf(id.dh, myPublicDH(), id.keyId, "notify-keywords", list.join("\n"));
  });
}

function keywordMe(plain) { return NotifyRules.keywordHit(plain, S.keywords); }

function closeNotificationsFor(ch) {
  liveNotifications.slice().forEach(function (n) {
    if (n._channel === ch.id) n.close();
  });
  if (!("serviceWorker" in navigator) || !navigator.serviceWorker.getRegistration) return;
  navigator.serviceWorker.getRegistration().then(function (reg) {
    if (!reg || !reg.getNotifications) return;
    return reg.getNotifications().then(function (list) {
      list.forEach(function (n) { if (n.data && n.data.channel === ch.id) n.close(); });
    });
  }).catch(function () {});
}

// ── Web Push on this device ─────────────────────────────────────────────────

function pushSupported() {
  return "serviceWorker" in navigator && "PushManager" in window && window.isSecureContext;
}

function vapidBytes(b64) {
  var s = b64.replace(/-/g, "+").replace(/_/g, "/");
  while (s.length % 4) s += "=";
  var bin = atob(s), out = new Uint8Array(bin.length);
  for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function pushRegistration() {
  return navigator.serviceWorker.register("/sw.js").then(function () { return navigator.serviceWorker.ready; });
}

// pushState: "unsupported" | "ios" (install to the home screen first) |
// "public" (keys not kept on this device) | "denied" | "on" | "off".
function pushState() {
  if (isIOS() && !standalone()) return Promise.resolve("ios");
  if (!pushSupported() || !S.notify || !S.notify.vapid) return Promise.resolve("unsupported");
  return Keystore.peek(S.me).then(function (kept) {
    if (!kept) return "public";
    if (Notification.permission === "denied") return "denied";
    if (localStorage.getItem(PUSH_KEY) !== "1") return "off";
    return navigator.serviceWorker.getRegistration("/").then(function (reg) {
      return reg ? reg.pushManager.getSubscription() : null;
    }).then(function (sub) { return sub ? "on" : "off"; });
  });
}

function subscribePush() {
  return pushRegistration().then(function (reg) {
    return reg.pushManager.getSubscription().then(function (sub) {
      return sub || reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: vapidBytes(S.notify.vapid) });
    });
  }).then(function (sub) { return apiPost("/push/subscribe", sub.toJSON()); });
}

// syncPush ties this device's subscription to the current session (a new
// login, or the old session expired) when push is on here.
function syncPush() {
  if (localStorage.getItem(PUSH_KEY) !== "1" || !pushSupported() || !S.notify || !S.notify.vapid) return;
  if (Notification.permission !== "granted") return;
  Keystore.peek(S.me).then(function (kept) {
    if (kept) return subscribePush();
  }).catch(function (err) { console.warn("push:", err); });
}

function stopPush() {
  localStorage.removeItem(PUSH_KEY);
  if (!pushSupported()) return Promise.resolve();
  return navigator.serviceWorker.getRegistration("/").then(function (reg) {
    return reg && reg.pushManager.getSubscription();
  }).then(function (sub) {
    if (!sub) return;
    var endpoint = sub.endpoint;
    return sub.unsubscribe().then(function () { return apiPost("/push/unsubscribe", { endpoint: endpoint }); });
  });
}

function togglePush(on, el) {
  var p;
  if (!on) {
    p = stopPush();
  } else {
    p = Notification.requestPermission().then(function (perm) {
      if (perm !== "granted") throw new Error("Notifications are blocked for this site in the browser settings");
      localStorage.setItem(PUSH_KEY, "1");
      return subscribePush();
    });
  }
  if (el) el.disabled = true;
  p.then(function () {
    toast(on ? "Push notifications are on for this device" : "Push notifications are off for this device", "success");
  }, function (err) {
    if (on) localStorage.removeItem(PUSH_KEY);
    toast(err.message || "Push failed", "error");
  }).then(renderPushStatus);
}

var PUSH_TEXT = {
  unsupported: "This browser or address can't receive push notifications (needs https:// or localhost).",
  ios: "On iPhone and iPad, push works in the installed app: tap Share, then “Add to Home Screen”, and open hytte from there.",
  public: "Not on a public computer: this device doesn't keep your keys, so it couldn't decrypt them.",
  denied: "Notifications are blocked for this site in the browser settings.",
  on: "On for this device — you'll get notifications when hytte is closed.",
  off: "Off for this device.",
};

function renderPushStatus() {
  var box = $("push-status");
  if (!box) return;
  pushState().then(function (st) {
    box.querySelector(".mfa-sub").textContent = PUSH_TEXT[st];
    var btn = box.querySelector("button");
    btn.hidden = st !== "on" && st !== "off";
    btn.dataset.act = st === "on" ? "push-disable" : "push-enable";
    btn.textContent = st === "on" ? "Turn off" : "Turn on";
    btn.className = "btn btn-sm" + (st === "on" ? "" : " btn-accent");
    btn.disabled = false;
  });
}

function desktopStatusText() {
  if (!("Notification" in window)) return "This browser doesn't support notifications.";
  if (Notification.permission === "granted") return "Allowed in this browser.";
  if (Notification.permission === "denied") return "Blocked in the browser settings: only sounds play.";
  return "Not allowed yet in this browser.";
}

function askDesktopPermission() {
  if (!("Notification" in window)) return;
  Notification.requestPermission().then(function () {
    var el = $("desktop-status");
    if (el) {
      el.querySelector(".mfa-sub").textContent = desktopStatusText();
      el.querySelector("button").hidden = Notification.permission !== "default";
    }
  });
}

function previewSound() {
  var f = $("dialog-form");
  Sounds.play(f.soundName.value, Number(f.volume.value));
}

function levelOptions(selected) {
  return ["all", "mentions", "nothing"].map(function (l) {
    return '<option value="' + l + '"' + (l === selected ? " selected" : "") + ">" + NOTIFY_LABELS[l] + "</option>";
  }).join("");
}

function openNotifySettings() {
  if (!S.notify) { loadNotify(); toast("Loading settings…", "info"); return; }
  var st = notifySettings();
  var qh = st.quietHours || { enabled: false, start: "22:00", end: "08:00", tz: detectedTZ() };
  var dndActive = st.dndUntil > Date.now();
  var dndText = dndActive ? "Paused until " + fmtFull(st.dndUntil) : "Not paused";
  var html = '<div class="mfa notify">' +
    '<section class="mfa-section"><div class="mfa-row"><div><b>Do Not Disturb</b><div class="mfa-sub" id="dnd-status-text">' + esc(dndText) + "</div></div>" +
    (dndActive ? '<button type="button" class="btn btn-sm btn-accent" data-act="dnd-preset" data-mins="0">Resume</button>' : "") +
    '</div><div class="dnd-presets">' +
    '<button type="button" class="btn btn-sm" data-act="dnd-preset" data-mins="30">30 min</button>' +
    '<button type="button" class="btn btn-sm" data-act="dnd-preset" data-mins="60">1 hour</button>' +
    '<button type="button" class="btn btn-sm" data-act="dnd-preset" data-mins="240">4 hours</button>' +
    '<button type="button" class="btn btn-sm" data-act="dnd-preset" data-mins="tomorrow">Until tomorrow 9:00</button>' +
    '<input type="hidden" name="dndUntil" value="' + Number(st.dndUntil || 0) + '"></div></section>' +

    '<section class="mfa-section"><label class="modal-check"><input type="checkbox" name="qhEnabled"' + (qh.enabled ? " checked" : "") + "><span>Quiet hours (daily schedule)</span></label>" +
    '<div class="qh-row">' +
    '<label class="auth-field"><span>From</span><input class="auth-input" type="time" name="qhStart" value="' + esc(qh.start || "22:00") + '"></label>' +
    '<label class="auth-field"><span>To</span><input class="auth-input" type="time" name="qhEnd" value="' + esc(qh.end || "08:00") + '"></label>' +
    '<label class="auth-field"><span>Timezone</span><input class="auth-input" type="text" name="qhTZ" maxlength="64" value="' + esc(qh.tz || detectedTZ()) + '" placeholder="UTC"></label>' +
    "</div><p class=\"modal-note\">Desktop sounds, popups, and Web Push wakeups are paused during Do Not Disturb and Quiet Hours.</p></section>" +

    '<section class="mfa-section"><label class="auth-field"><span>Desktop notifications (open tab)</span>' +
    '<select class="auth-input" name="desktop">' + levelOptions(st.desktop) + "</select></label>" +
    '<div class="mfa-row" id="desktop-status"><div class="mfa-sub">' + esc(desktopStatusText()) + "</div>" +
    '<button type="button" class="btn btn-sm" data-act="desktop-allow"' + (("Notification" in window) && Notification.permission === "default" ? "" : " hidden") + ">Allow</button></div></section>" +

    '<section class="mfa-section"><label class="auth-field"><span>Push notifications (phone, closed tab)</span>' +
    '<select class="auth-input" name="push">' + levelOptions(st.push) + "</select></label>" +
    '<div class="mfa-row" id="push-status"><div class="mfa-sub">…</div><button type="button" class="btn btn-sm" hidden>Turn on</button></div>' +
    '<p class="modal-note">Messages are end-to-end encrypted, so your device decrypts each push itself. Below “All messages”, other messages show only as a quiet “new messages” summary per conversation.</p></section>' +

    '<section class="mfa-section"><label class="modal-check"><input type="checkbox" name="sound"' + (st.sound ? " checked" : "") + "><span>Play a sound</span></label>" +
    '<div class="notify-sound"><select class="auth-input" name="soundName">' +
    Sounds.names.map(function (n) { return '<option value="' + n + '"' + (n === st.soundName ? " selected" : "") + ">" + esc(Sounds.label(n)) + "</option>"; }).join("") +
    '</select><input type="range" name="volume" min="0" max="100" step="5" value="' + Number(st.volume) + '" aria-label="Volume">' +
    '<button type="button" class="btn btn-sm" data-act="notify-preview">Preview</button></div></section>' +

    '<section class="mfa-section"><label class="auth-field"><span>Keywords</span>' +
    '<textarea class="auth-input" name="keywords" rows="3" maxlength="3000" placeholder="One per line, e.g. deploy, release notes">' + esc(S.keywords.join("\n")) + "</textarea></label>" +
    '<p class="modal-note">Messages with these words are highlighted and notify you, like a mention. Whole words, any case. They\'re encrypted to your own key, so the server can\'t read them.</p></section>' +
    "</div>";
  dialog("Notifications", html, "Save", "Cancel", true).then(function (f) {
    if (!f) return;
    var list = NotifyRules.parseKeywords(f.keywords.value);
    return sealKeywords(list).then(function (sealed) {
      var qhEnabled = !!f.qhEnabled.checked;
      var next = {
        desktop: f.desktop.value, push: f.push.value, sound: f.sound.checked,
        soundName: f.soundName.value, volume: Number(f.volume.value), keywords: sealed,
        dndUntil: Number(f.dndUntil.value) || 0,
        quietHours: {
          enabled: qhEnabled,
          start: f.qhStart.value || "22:00",
          end: f.qhEnd.value || "08:00",
          tz: (f.qhTZ.value || "").trim(),
        },
      };
      return apiPost("/notify", next).then(function () {
        S.keywords = list;
        if (S.notify) S.notify.settings = next;
        updateMenuLabels();
        S.channels.forEach(function (ch) { if (ch.loaded) rerenderChannel(ch); });
        toast("Notification settings saved", "success");
      });
    });
  }).catch(function (err) { toast(err.message, "error"); });
  renderPushStatus();
}

function openChannelNotify() {
  var ch = currentChannel();
  if (!ch || !S.notify) return;
  var own = S.notify.channels[ch.id] || "default";
  var opts = [
    ["default", "Default (" + NOTIFY_LABELS[notifySettings().desktop] + " on desktop, " + NOTIFY_LABELS[notifySettings().push] + " for push)"],
    ["all", NOTIFY_LABELS.all],
    ["mentions", NOTIFY_LABELS.mentions],
    ["nothing", "Nothing (muted)"],
  ];
  dialog("Notifications for " + channelLabel(ch),
    '<div class="radio-list">' + opts.map(function (o) {
      return '<label class="modal-check"><input type="radio" name="level" value="' + o[0] + '"' + (o[0] === own ? " checked" : "") + "><span>" + esc(o[1]) + "</span></label>";
    }).join("") + "</div>", "Save").then(function (f) {
    if (!f) return;
    var level = f.level.value;
    return apiPost("/notify/channel", { channel: ch.id, level: level }).then(function () {
      if (level === "default") delete S.notify.channels[ch.id];
      else S.notify.channels[ch.id] = level;
      renderSidebar();
    });
  }).catch(function (err) { toast(err.message, "error"); });
}

// ── Two-factor authentication (Phase 7) ────────────────────────────────────
//
// Changes need the password: it proves it's you (the server checks the
// derived auth key) and, for a passkey with PRF, unlocks the private keys
// so a copy can be wrapped for that passkey.

function mfaGet() {
  return fetch("/auth/mfa", { credentials: "same-origin" }).then(function (r) {
    return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; });
  });
}

// fmtDate formats a date given in unix seconds (fmtDay takes milliseconds).
function fmtDate(ts) {
  return ts ? new Date(ts * 1000).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "";
}

// askPassword asks for the password (plus extra fields) and checks it.
function askPassword(title, intro, ok, extra) {
  return dialog(title,
    '<p class="modal-text">' + intro + "</p>" + (extra || "") +
    '<label class="auth-field"><span>Password</span><input class="auth-input" type="password" name="password" autocomplete="current-password" required></label>',
    ok).then(function (f) {
    if (!f) return null;
    var fields = {};
    Array.prototype.forEach.call(f.elements, function (el) { if (el.name) fields[el.name] = el.value; });
    return unlockedPrivate(fields.password).then(function (u) { u.fields = fields; return u; });
  });
}

function openMFA() {
  mfaGet().then(function (st) {
    if (S.mfaRequired && (st.totp || (st.keys || []).length)) {
      location.reload(); // set up: the server lets us in now
      return;
    }
    var waOK = st.passkeysAvailable && window.WA && WA.supported();
    var html = '<div class="mfa">';
    html += '<section class="mfa-section"><div class="mfa-row"><div><b>Authenticator app</b><div class="mfa-sub">' +
      (st.totp ? "On since " + esc(fmtDate(st.totpCreated)) : "6-digit codes from an app like Aegis, 2FAS, Google Authenticator or 1Password. Works on any address, quick tunnels included.") +
      "</div></div>" +
      (st.totp
        ? '<button type="button" class="btn btn-sm" data-act="mfa-totp-remove">Remove</button>'
        : '<button type="button" class="btn btn-sm btn-accent" data-act="mfa-totp-add">Set up</button>') +
      "</div></section>";

    html += '<section class="mfa-section"><div class="mfa-row"><div><b>Security keys &amp; passkeys</b><div class="mfa-sub">' +
      "A YubiKey, or a passkey in your phone, computer or password manager. Passkeys that support it also unlock your messages without the password." +
      "</div></div>" +
      (waOK ? '<button type="button" class="btn btn-sm btn-accent" data-act="mfa-key-add">Add</button>' : "") + "</div>";
    if (!st.passkeysAvailable) {
      html += '<p class="modal-note">' + (st.quickTunnel
        ? "Not available on this quick-tunnel address: it changes on every restart, and a passkey only works on the address it was made for. Start hytte with a stable domain (<code>--domain</code>, e.g. with <code>--tunnel-token</code>)."
        : st.domain
          ? "Passkeys work on " + esc(st.domain) + ". Open hytte there to manage them."
          : "Passkeys need a stable address: start hytte with <code>--domain</code>, or open it on localhost.") + "</p>";
    } else if (!waOK) {
      html += '<p class="modal-note">This browser doesn\'t support passkeys.</p>';
    }
    (st.keys || []).forEach(function (k) {
      html += '<div class="mfa-key"><span class="mfa-key-name">🔑 ' + esc(k.name) + "</span>" +
        (k.hasPRF ? '<span class="mfa-badge" title="Signing in with this passkey also unlocks your messages">unlocks messages</span>' : "") +
        '<span class="mfa-sub">added ' + esc(fmtDate(k.createdAt)) + (k.lastUsedAt ? " · used " + esc(fmtDate(k.lastUsedAt)) : "") + "</span>" +
        '<button type="button" class="btn btn-sm btn-ghost" data-act="mfa-key-remove" data-id="' + Number(k.id) + '" data-name="' + esc(k.name) + '">Remove</button></div>';
    });
    html += "</section>";

    if (st.totp || (st.keys || []).length) {
      html += '<section class="mfa-section"><div class="mfa-row"><div><b>Backup codes</b><div class="mfa-sub">' +
        (st.recoveryLeft ? st.recoveryLeft + " unused. Each one works once if you lose your phone or key." : "None left: make new ones now.") +
        '</div></div><button type="button" class="btn btn-sm" data-act="mfa-codes">New codes</button></div></section>';
    }
    html += '<p class="modal-note">Two-factor authentication protects your account. Your messages are already end-to-end encrypted with keys only you hold.</p></div>';
    dialog("Two-factor authentication", html, null, "Close", true);
  }).catch(function (err) { toast(err.message, "error"); });
}

function showBackupCodes(codes, done) {
  if (!codes || !codes.length) return done ? done() : null;
  var text = "hytte backup codes for " + S.me + " on " + location.host + "\n\n" + codes.join("\n") +
    "\n\nEach code works once, instead of your authenticator app or security key.\n";
  dialog("Save your backup codes",
    '<p class="modal-text">If you lose your phone or security key, each of these codes lets you in once. They are shown only now: store them somewhere safe.</p>' +
    '<div class="backup-codes">' + codes.map(function (c) { return "<code>" + esc(c) + "</code>"; }).join("") + "</div>",
    "Download", "Done").then(function (f) {
    if (f) downloadText("hytte-backup-codes-" + S.me + ".txt", text);
    if (done) done();
  });
}

function totpAdd() {
  askPassword("Set up an authenticator app", "Enter your password to continue.", "Continue").then(function (u) {
    if (!u) return;
    return apiPost("/auth/mfa/totp/begin", { auth: u.auth }).then(function (d) {
      var step = function () {
        dialog("Scan this QR code",
          '<div class="totp-setup"><div class="totp-qr">' + d.qr + "</div>" +
          '<div><p class="modal-text">Scan it with your authenticator app, or enter this key:</p>' +
          '<code class="totp-secret">' + esc(d.secret.replace(/(.{4})/g, "$1 ").trim()) + "</code></div></div>" +
          '<label class="auth-field"><span>6-digit code from the app</span><input class="auth-input auth-mono" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" pattern="[0-9 ]{6,7}" required></label>',
          "Turn on").then(function (f) {
          if (!f) return openMFA();
          apiPost("/auth/mfa/totp/finish", { code: f.code.value.replace(/\s/g, "") }).then(function (res) {
            toast("Authenticator app is on", "success");
            showBackupCodes(res.recoveryCodes, openMFA);
            if (!res.recoveryCodes || !res.recoveryCodes.length) openMFA();
          }, function (err) { toast(err.message, "error"); step(); });
        });
      };
      step();
    });
  }).catch(function (err) { toast(err.message, "error"); });
}

function totpRemove() {
  askPassword("Remove the authenticator app?", "You'll no longer be asked for its codes.", "Remove").then(function (u) {
    if (!u) return;
    return apiPost("/auth/mfa/totp/delete", { auth: u.auth }).then(function () {
      toast("Authenticator app removed", "success");
      openMFA();
    });
  }).catch(function (err) { toast(err.message, "error"); });
}

function guessKeyName() {
  var ua = navigator.userAgent;
  var os = /iPhone|iPad/.test(ua) ? "iPhone" : /Android/.test(ua) ? "Android" : /Mac/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "";
  return os ? "Passkey on " + os : "Security key";
}

function keyAdd() {
  askPassword("Add a security key or passkey", "Give it a name, then confirm with your password.", "Continue",
    '<label class="auth-field"><span>Name</span><input class="auth-input" name="name" maxlength="60" required value="' + esc(guessKeyName()) + '"></label>')
    .then(function (u) {
      if (!u) return;
      return apiPost("/auth/mfa/webauthn/begin", { auth: u.auth, name: (u.fields.name || "").trim() || "Security key" }).then(function (b) {
        var pk = b.options.publicKey || b.options;
        var salt = pk.extensions && pk.extensions.prf && pk.extensions.prf.eval && pk.extensions.prf.eval.first;
        toast("Follow your browser's prompt…", "info");
        return WA.create(b.options).catch(function (err) { throw WA.friendly(err); }).then(function (r) {
          var bundleFor = function (prf) {
            return E2E.prfWrapKey(prf).then(function (wk) { return E2E.wrapBundle(wk, u.priv, S.me); });
          };
          return (r.prf ? bundleFor(r.prf) : Promise.resolve("")).then(function (bundle) {
            var headers = { "Content-Type": "application/json", "X-CSRF-Token": csrf() };
            if (bundle) headers["X-PRF-Bundle"] = bundle;
            return fetch("/auth/mfa/webauthn/finish?cid=" + encodeURIComponent(b.challengeId), {
              method: "POST", headers: headers, body: JSON.stringify(r.json), credentials: "same-origin",
            }).then(function (resp) {
              return resp.json().catch(function () { return {}; }).then(function (d) {
                if (!resp.ok) throw new Error(d.error || "HTTP " + resp.status);
                return d;
              });
            }).then(function (res) {
              // Some security keys give the PRF output only when used: ask once more.
              if (bundle || !r.prfEnabled || !salt) return res;
              toast("Touch your key once more to let it unlock your messages", "info");
              return WA.prfFor(r.json.rawId, salt).then(function (prf) {
                if (!prf) return res;
                return bundleFor(prf).then(function (b2) {
                  return apiPost("/auth/mfa/webauthn/prf", { credentialId: r.json.rawId, prfBundle: b2 });
                }).then(function () { res.key.hasPRF = true; return res; });
              }).catch(function () { return res; });
            });
          });
        });
      }).then(function (res) {
        toast("“" + res.key.name + "” added" + (res.key.hasPRF || res.key.hasPrf ? ": it can also unlock your messages" : ""), "success");
        showBackupCodes(res.recoveryCodes, openMFA);
        if (!res.recoveryCodes || !res.recoveryCodes.length) openMFA();
      });
    }).catch(function (err) { toast(err.message, "error"); });
}

function keyRemove(id, name) {
  askPassword("Remove “" + name + "”?", "It can no longer be used to sign in.", "Remove").then(function (u) {
    if (!u) return;
    return apiPost("/auth/mfa/webauthn/delete", { auth: u.auth, id: Number(id) }).then(function () {
      toast("Key removed", "success");
      openMFA();
    });
  }).catch(function (err) { toast(err.message, "error"); });
}

function newBackupCodes() {
  askPassword("New backup codes", "Your old backup codes stop working.", "Make new codes").then(function (u) {
    if (!u) return;
    return apiPost("/auth/mfa/recovery", { auth: u.auth }).then(function (res) { showBackupCodes(res.recoveryCodes, openMFA); });
  }).catch(function (err) { toast(err.message, "error"); });
}

function newRecoveryKey() {
  var intro = S.hasRecovery
    ? "A new recovery key replaces the old one, which stops working."
    : "If you forget your password, your recovery key is the only way to keep your encrypted conversations.";
  dialog("Recovery key",
    '<p class="modal-text">' + intro + " Enter your password to create one.</p>" +
    '<label class="auth-field"><span>Password</span><input class="auth-input" type="password" name="password" autocomplete="current-password" required></label>',
    "Create recovery key").then(function (f) {
    if (!f) return;
    var rk = E2E.newRecoveryKey();
    unlockedPrivate(f.password.value)
      .then(function (u) {
        return E2E.recoveryWrapKey(rk).then(function (wk) { return E2E.wrapBundle(wk, u.priv, S.me); });
      })
      .then(function (bundle) { return apiPost("/auth/recovery", { bundle: bundle }); })
      .then(function () {
        S.hasRecovery = true;
        updateRecoveryHint();
        var text = "hytte recovery key for " + S.me + " on " + location.host + "\n\n" + rk +
          "\n\nKeep it secret. With it and a setup link from your admin you can get back into your encrypted conversations.\n";
        dialog("Your recovery key",
          '<p class="modal-text">Store it somewhere safe, like a password manager. It is shown only now.</p>' +
          '<code class="recovery-key">' + esc(rk) + "</code>",
          "Download", "Done").then(function (g) {
          if (g) downloadText("hytte-recovery-key-" + S.me + ".txt", text);
        });
      })
      .catch(function (err) { toast(err.message, "error"); });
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
  stopHuddleMicMeter();
  var resolvers = dialogResolve;
  dialogResolve = null;
  // Blocking modals (unlock, insecure origin) only close themselves.
  document.querySelectorAll(".modal-backdrop:not(.modal-blocking)").forEach(function (m) { m.hidden = true; });
  if (resolvers) resolvers(null);
}

var dialogResolve = null;

// dialog opens the generic modal. body is HTML; ok: button label or null
// (information only). size: true (wide) or "large" (a fixed, big panel
// for content that grows, like the admin panel). Resolves with the form on
// submit, null on cancel.
function dialog(title, body, ok, cancel, size) {
  closeModals();
  $("dialog-form").classList.toggle("modal-wide", size === true);
  $("dialog-form").classList.toggle("modal-large", size === "large");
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
  if ($("dialog-ok").hidden) return;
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
    var p = profileOf(n);
    var shown = displayName(n);
    var search = (n + " " + shown + " " + (p.fullName || "")).toLowerCase();
    var handle = shown !== n ? '<small class="people-handle">@' + esc(n) + "</small>" : "";
    return '<label class="people-row" data-name="' + esc(search) + '">' +
      '<input type="checkbox" name="' + (name || "user") + '" value="' + esc(n) + '"' + (checked.indexOf(n) >= 0 ? " checked" : "") + ">" +
      avatarHTML(n, "avatar-xs") + presenceDot(n) + "<span>" + esc(shown) + handle + "</span></label>";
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
  updateCreateForm();
  showModal("create-modal");
  if (mode === "dm" && preselect && preselect.length) setTimeout(function () { $("create-submit").focus(); }, 0);
}

function updateCreateForm() {
  var f = $("create-form");
  f.classList.toggle("show-people", createMode === "dm" || f.private.checked);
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
  // The new conversation's first key is made once it exists (onOpenChannel).
  var ok = createMode === "dm"
    ? wsSend("openDM", { users: users })
    : wsSend("createChannel", {
        name: f.name.value.trim(), topic: f.topic.value.trim(), private: f.private.checked, members: users,
      });
  if (ok) closeModals();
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
  wsSend("openDM", { users: [name] });
}

// ── Conversation menu ───────────────────────────────────────────────────────

function convMenuItems(ch) {
  var items = [];
  if (window.HyttePrefs) {
    var inFav = HyttePrefs.sectionOf(prefsView(), ch.id) === HyttePrefs.FAV;
    items.push(["toggle-fav", inFav ? "Remove from favourites" : "Add to favourites"]);
    items.push(["move-to-section", "Move to section…"]);
  }
  if (!isDM(ch)) items.push(["set-topic", "Set topic"]);
  if (ch.kind === "private") items.push(["invite", "Invite people"]);
  items.push(["members", "Members"]);
  var own = S.notify && S.notify.channels[ch.id];
  items.push(["channel-notify", "Notifications: " + (own ? NOTIFY_LABELS[own] : "Default")]);
  if (ch.kind !== "channel" || S.admin) {
    var ret = window.HytteSessions && HytteSessions.fmtRetention(ch.retentionSeconds);
    items.push(["set-retention", "Message retention: " + (ret || "Off")]);
  }
  if (dmPeer(ch)) items.push(["verify-dm", "Safety number"]);
  items.push(["export", "Export (JSON)"]);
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
  var names = channelMemberNames(ch);
  names.sort(function (a, b) { return displayName(a).localeCompare(displayName(b)); });
  var html = '<div class="people-list">' + names.map(function (n) {
    var shown = displayName(n);
    var handle = shown !== n ? ' <small class="people-handle">@' + esc(n) + "</small>" : "";
    var verify = n !== S.me && currentKeyOf(n)
      ? '<button type="button" class="btn btn-sm btn-ghost" data-act="verify-user" data-user="' + esc(n) + '" title="Compare safety numbers">' +
        (isVerified(n) ? CHECK_SVG + " verified" : keyChanged(n) ? WARN_SVG + " key changed" : "verify") + "</button>"
      : "";
    return '<div class="people-row">' + avatarHTML(n, "avatar-xs") + presenceDot(n) +
      '<button type="button" class="user-link" data-act="user-card" data-user="' + esc(n) + '">' + esc(shown) + handle + (n === S.me ? " (you)" : "") +
      "</button>" + botBadgeHTML(n) + '<span class="people-status">' + esc(S.users.get(n) || "offline") + "</span>" + verify + "</div>";
  }).join("") + "</div>";
  dialog(channelLabel(ch) + " · " + names.length + (names.length === 1 ? " member" : " members"), html, null);
}

// showUserCard: profile popover with display name, @username, presence, and
// the Phase 4 safety number right on the card.
function showUserCard(name) {
  var me = name === S.me;
  var p = profileOf(name);
  var shown = displayName(name);
  var status = S.users.get(name) || "offline";
  var meKey = currentKeyOf(S.me), themKey = currentKeyOf(name);
  var hasKey = !!themKey;
  var trust;
  if (me) trust = '<p class="modal-note">This is you.</p>';
  else if (!hasKey) trust = '<p class="modal-note">' + esc(shown) + " hasn't set up their account yet.</p>";
  else if (keyChanged(name)) trust = '<p class="modal-note warn">' + WARN_SVG + " " + esc(shown) + "'s security key changed. Compare safety numbers to be sure it's really them.</p>";
  else if (isVerified(name)) trust = '<p class="modal-note user-card-ok">' + CHECK_SVG + " You verified " + esc(shown) + "'s security key.</p>";
  else trust = '<p class="modal-note">Compare this safety number in person or on a call to be sure your messages reach the right person.</p>';

  var fullLine = p.nickname && p.fullName ? '<div class="user-card-fullname">' + esc(p.fullName) + "</div>" : "";
  var curSt = activeUserStatus(name);
  var customStLine = curSt
    ? '<div class="user-card-custom-status">' + (curSt.emoji ? statusEmojiHTML(curSt.emoji) + (curSt.text ? " " : "") : "") + esc(curSt.text) + "</div>"
    : "";
  var safetySlot = !me && meKey && hasKey ? '<div class="user-card-safety" id="user-card-safety"></div>' : "";
  var actions = me
    ? '<div class="user-card-actions"><button type="button" class="btn" data-act="set-status">Set status</button><button type="button" class="btn btn-accent" data-act="profile">Edit profile</button></div>'
    : '<div class="user-card-actions">' +
      '<button type="button" class="btn" data-act="dm-user" data-user="' + esc(name) + '">Message</button>' +
      (hasKey ? '<button type="button" class="btn btn-accent" data-act="toggle-verify" data-user="' + esc(name) + '">' +
        (isVerified(name) ? "Mark as not verified" : "Mark as verified") + "</button>" : "") +
      "</div>";
  var html =
    '<div class="user-card">' + avatarHTML(name, "avatar-lg") +
    '<div><div class="user-card-name">' + esc(shown) + botBadgeHTML(name) + "</div>" + fullLine + customStLine +
    '<div class="user-card-status"><span class="auth-mono">@' + esc(name) + "</span> · " + presenceDot(name) + " " + esc(status) + "</div></div></div>" +
    trust + safetySlot + actions;
  dialog(shown, html, null);

  if (!me && meKey && hasKey) {
    E2E.safetyNumber({ name: S.me, dh: meKey.dh, sign: meKey.sign }, { name: name, dh: themKey.dh, sign: themKey.sign }).then(function (num) {
      var slot = $("user-card-safety");
      if (!slot) return;
      slot.innerHTML = '<div class="safety-number">' + num.split(" ").map(function (g) { return "<span>" + g + "</span>"; }).join("") + "</div>";
    });
  }
}

function inviteTo(ch) {
  var others = Array.from(S.users.keys()).filter(function (n) { return (ch.members || []).indexOf(n) < 0; }).sort();
  var note = '<p class="modal-note">They can read the whole history: a member who is online shares the keys with them automatically.</p>';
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
  confirmDialog("Leave " + channelLabel(ch) + "?", (ch.kind === "private"
    ? "You can only come back if a member invites you again."
    : "You won't get messages from this group any more.") +
    " The others get a new key, so you can't read anything sent after you left.", "Leave").then(function (ok) {
    if (ok) wsSend("leave", ch.id);
  });
}

// exportChannel decrypts a conversation's stored log in this browser and
// saves it as JSON.
function exportChannel(ch) {
  fetch("/chat/download?channel=" + ch.id, { credentials: "same-origin" }).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    return r.json();
  }).then(function (msgs) {
    return Promise.all(msgs.map(function (m) {
      return openMessage(m, ch).then(function (r) {
        return {
          id: m.id, parent: m.parent || 0, author: m.author, ts: m.ts, edited: !!m.edited,
          text: r.error ? null : r.text,
          files: r.error ? [] : r.att.map(function (a) { return a.n; }),
          verified: !r.error && r.verified,
          error: r.error ? (r.error === "nokey" ? "key not on this device" : "can't be decrypted") : undefined,
        };
      });
    }));
  }).then(function (msgs) {
    var blob = new Blob([JSON.stringify(msgs, null, 2)], { type: "application/json" });
    var a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = Math.floor(Date.now() / 1000) + "-" + (ch.name || "dm") + ".json";
    a.click();
    setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
  }).catch(function (err) { toast("Export failed: " + err.message, "error"); });
}

// ── Change password ─────────────────────────────────────────────────────────

// The keys stay the same: the browser opens them with the old password and
// wraps them again with the new one. The server never sees either password.
function submitChangePassword(e) {
  e.preventDefault();
  var f = e.target;
  var next = f.elements["new"].value;
  if (next !== f.new2.value) return toast("New passwords do not match", "error");
  if (next.length < 10) return toast("Use a password of at least 10 characters", "error");
  var btn = f.querySelector('button[type="submit"]');
  btn.disabled = true;
  btn.textContent = "Re-encrypting your keys…";
  unlockedPrivate(f.old.value)
    .catch(function (err) { throw new Error(err.message === "Wrong password" ? "Current password is wrong" : err.message); })
    .then(function (u) {
      return E2E.publicOf(u.priv).then(function (pub) {
        return E2E.accountFor(S.me, next, { priv: u.priv, pubDH: pub.pubDH, pubSign: pub.pubSign });
      }).then(function (acc) { return apiPost("/auth/change-password", Object.assign({ old: u.auth }, acc)); });
    })
    .then(function (res) {
      if (res && res.csrf) {
        var m = document.querySelector('meta[name="csrf-token"]');
        if (m) m.setAttribute("content", res.csrf);
        var li = document.querySelector('#logout-form input[name="csrf"]');
        if (li) li.value = res.csrf;
      }
      closeModals();
      toast("Password changed", "success");
    })
    .catch(function (err) { toast(err.message, "error"); })
    .then(function () { btn.disabled = false; btn.textContent = "Change password"; });
}

// ── Profile & avatar cropper (Phase 6) ──────────────────────────────────────

var cropState = null;       // { img, natW, natH, baseScale, zoom, cx, cy }
var avatarPendingRemove = false;

function resetCropper() {
  cropState = null;
  $("avatar-cropper").hidden = true;
  $("avatar-input").value = "";
  $("avatar-crop-zoom").value = "100";
}

function renderProfileAvatarPreview() {
  var el = $("profile-avatar-preview");
  var p = profileOf(S.me);
  var f = $("profile-form");
  var draftShown = (f && (f.nickname.value.trim() || f.fullName.value.trim())) || S.me;
  delete el.dataset.avatarUrl;
  if (!avatarPendingRemove && p.avatar) {
    paintAvatar(el, S.me);
    $("profile-avatar-remove").hidden = false;
  } else {
    paintInitials(el, S.me, draftShown);
    $("profile-avatar-remove").hidden = true;
  }
}

function renderProfileEmailState(data) {
  var badge = $("profile-email-status");
  var resend = $("profile-email-resend");
  var hint = $("profile-email-hint");
  var input = $("profile-email");
  var email = (data && data.email) || "";
  var verified = !!(data && data.emailVerified);
  var smtp = !!(data && data.smtpConfigured);
  input.dataset.savedEmail = email;
  input.dataset.verified = verified ? "1" : "0";
  input.dataset.smtp = smtp ? "1" : "0";
  if (!email) {
    badge.innerHTML = "";
    resend.hidden = true;
    hint.textContent = smtp
      ? "Private to you and server admins. Saving an address sends a verification email."
      : "Private to you and server admins. (Email delivery is not enabled on this server yet.)";
    return;
  }
  if (verified) {
    badge.innerHTML = '<span class="admin-tag">verified</span>';
    resend.hidden = true;
    hint.textContent = "Verified and ready for account recovery links and future notifications.";
  } else {
    badge.innerHTML = '<span class="admin-tag warn">unverified</span>';
    resend.hidden = !smtp;
    hint.textContent = smtp
      ? "Check your inbox for the verification link, or resend it."
      : "Unverified (SMTP is not enabled on this server yet).";
  }
}

function openProfile() {
  closeModals();
  var p = profileOf(S.me);
  var f = $("profile-form");
  f.reset();
  $("profile-username").value = "@" + S.me;
  f.fullName.value = p.fullName || "";
  f.nickname.value = p.nickname || "";
  f.email.value = "";
  $("profile-email-status").innerHTML = "";
  $("profile-email-resend").hidden = true;
  f.linkPreviews.checked = previewsOn();
  avatarPendingRemove = false;
  resetCropper();
  renderProfileAvatarPreview();
  showModal("profile-modal");
  fetch("/profile", { credentials: "same-origin", cache: "no-store" })
    .then(function (r) { return r.ok ? r.json() : null; })
    .then(function (d) {
      if (!d || $("profile-modal").hidden) return;
      if (!f.email.value) f.email.value = d.email || "";
      renderProfileEmailState(d);
    })
    .catch(function () {});
  setTimeout(function () { f.fullName.focus(); }, 0);
}

function clampCrop(cs) {
  var half = 128 / (cs.baseScale * cs.zoom);
  cs.cx = Math.max(half, Math.min(cs.natW - half, cs.cx));
  cs.cy = Math.max(half, Math.min(cs.natH - half, cs.cy));
}

function drawCrop() {
  if (!cropState) return;
  clampCrop(cropState);
  var canvas = $("avatar-crop-canvas");
  var ctx = canvas.getContext("2d");
  var half = 128 / (cropState.baseScale * cropState.zoom);
  ctx.clearRect(0, 0, 256, 256);
  ctx.drawImage(cropState.img, cropState.cx - half, cropState.cy - half, half * 2, half * 2, 0, 0, 256, 256);
}

function exportCroppedAvatar() {
  return new Promise(function (resolve, reject) {
    if (!cropState) return resolve(null);
    clampCrop(cropState);
    var out = document.createElement("canvas");
    out.width = 512;
    out.height = 512;
    var ctx = out.getContext("2d");
    var half = 128 / (cropState.baseScale * cropState.zoom);
    ctx.drawImage(cropState.img, cropState.cx - half, cropState.cy - half, half * 2, half * 2, 0, 0, 512, 512);
    out.toBlob(function (blob) {
      if (!blob) reject(new Error("Could not encode cropped image"));
      else resolve(blob);
    }, "image/png");
  });
}

function uploadAvatarBlob(blob) {
  var fd = new FormData();
  fd.append("avatar", blob, "avatar.png");
  return fetch("/profile/avatar", {
    method: "POST",
    headers: { "X-CSRF-Token": csrf() },
    body: fd,
    credentials: "same-origin",
  }).then(function (r) {
    return r.json().catch(function () { return {}; }).then(function (data) {
      if (!r.ok) throw new Error(data.error || "HTTP " + r.status);
      return data;
    });
  });
}

function initProfileModal() {
  var f = $("profile-form");
  var canvas = $("avatar-crop-canvas");
  var zoom = $("avatar-crop-zoom");
  var drag = null;

  $("profile-avatar-pick").addEventListener("click", function () { $("avatar-input").click(); });
  $("profile-avatar-remove").addEventListener("click", function () {
    avatarPendingRemove = true;
    resetCropper();
    renderProfileAvatarPreview();
  });
  $("avatar-crop-cancel").addEventListener("click", function () {
    resetCropper();
    renderProfileAvatarPreview();
  });
  $("profile-email-resend").addEventListener("click", function () {
    var btn = $("profile-email-resend");
    var input = $("profile-email");
    if (input.value.trim().toLowerCase() !== (input.dataset.savedEmail || "").toLowerCase()) {
      toast("Click Save profile first to verify the new email address", "warn");
      return;
    }
    btn.disabled = true;
    apiPost("/profile/email/verify", {})
      .then(function () { toast("Verification email sent to " + input.dataset.savedEmail, "success"); })
      .catch(function (err) { toast(err.message || "Could not send verification email", "error"); })
      .then(function () { btn.disabled = false; });
  });
  f.addEventListener("input", function (e) {
    if ((e.target.name === "fullName" || e.target.name === "nickname") && (avatarPendingRemove || !profileOf(S.me).avatar)) {
      renderProfileAvatarPreview();
    }
  });
  $("avatar-input").addEventListener("change", function (e) {
    var file = e.target.files && e.target.files[0];
    if (!file) return;
    if (file.size > 8 << 20) {
      toast("Image is too large (max 8 MB)", "error");
      e.target.value = "";
      return;
    }
    var url = URL.createObjectURL(file);
    var img = new Image();
    img.onload = function () {
      URL.revokeObjectURL(url);
      if (img.naturalWidth < 1 || img.naturalHeight < 1) {
        toast("Unsupported image", "error");
        return;
      }
      avatarPendingRemove = false;
      cropState = {
        img: img,
        natW: img.naturalWidth,
        natH: img.naturalHeight,
        baseScale: 256 / Math.min(img.naturalWidth, img.naturalHeight),
        zoom: 1,
        cx: img.naturalWidth / 2,
        cy: img.naturalHeight / 2,
      };
      zoom.value = "100";
      $("avatar-cropper").hidden = false;
      drawCrop();
    };
    img.onerror = function () {
      URL.revokeObjectURL(url);
      toast("Unsupported image: use PNG, JPEG, WebP or GIF", "error");
    };
    img.src = url;
  });

  zoom.addEventListener("input", function () {
    if (!cropState) return;
    cropState.zoom = Number(zoom.value) / 100;
    drawCrop();
  });
  canvas.addEventListener("wheel", function (e) {
    if (!cropState) return;
    e.preventDefault();
    var next = Math.max(100, Math.min(400, Number(zoom.value) - Math.sign(e.deltaY) * 15));
    zoom.value = String(next);
    cropState.zoom = next / 100;
    drawCrop();
  }, { passive: false });
  canvas.addEventListener("pointerdown", function (e) {
    if (!cropState) return;
    canvas.setPointerCapture(e.pointerId);
    drag = { id: e.pointerId, x: e.clientX, y: e.clientY, cx: cropState.cx, cy: cropState.cy };
  });
  canvas.addEventListener("pointermove", function (e) {
    if (!drag || !cropState || e.pointerId !== drag.id) return;
    var rect = canvas.getBoundingClientRect();
    var cssToCanvas = 256 / (rect.width || 256);
    var scale = cropState.baseScale * cropState.zoom;
    cropState.cx = drag.cx - ((e.clientX - drag.x) * cssToCanvas) / scale;
    cropState.cy = drag.cy - ((e.clientY - drag.y) * cssToCanvas) / scale;
    drawCrop();
  });
  var endDrag = function (e) { if (drag && e.pointerId === drag.id) drag = null; };
  canvas.addEventListener("pointerup", endDrag);
  canvas.addEventListener("pointercancel", endDrag);

  f.addEventListener("submit", function (e) {
    e.preventDefault();
    var btn = $("profile-submit");
    btn.disabled = true;
    btn.textContent = "Saving…";
    var avatarStep = cropState
      ? exportCroppedAvatar().then(uploadAvatarBlob)
      : avatarPendingRemove
        ? apiPost("/profile/avatar/delete", {})
        : Promise.resolve(null);
    avatarStep
      .then(function () {
        return apiPost("/profile", {
          fullName: f.fullName.value.trim(),
          nickname: f.nickname.value.trim(),
          email: f.email.value.trim(),
          linkPreviews: f.linkPreviews.checked,
        });
      })
      .then(function (saved) {
        if (saved) {
          storeProfile({
            name: S.me,
            fullName: saved.fullName,
            nickname: saved.nickname,
            avatar: saved.avatar || "",
          });
          applyLinkPreviews(saved.linkPreviews);
          updateTopbarMe();
          refreshUserInMessages(S.me);
          renderSidebar();
          renderHeader();
        }
        resetCropper();
        closeModals();
        if (saved && saved.verificationSent) {
          toast("Profile saved — check " + saved.email + " to verify your email", "success");
        } else if (saved && saved.emailError) {
          toast("Profile saved, but sending verification email failed: " + saved.emailError, "warn");
        } else {
          toast("Profile saved", "success");
        }
      })
      .catch(function (err) { toast(err.message || "Saving profile failed", "error"); })
      .then(function () { btn.disabled = false; btn.textContent = "Save profile"; });
  });
}


// ══════════════════════════════════════════════════════════════════════════════
// ADMIN & MODERATION (Phase 10)
// ══════════════════════════════════════════════════════════════════════════════
//
// Admins act on accounts, channels and settings, and on messages members
// report: they can't read conversations, only what a reporter chose to send.

function noteFlags(u) {
  if (u.admin) S.admins.add(u.name); else S.admins.delete(u.name);
  if (u.bot) S.bots.add(u.name); else S.bots.delete(u.name);
  if (u.deleted) S.deleted.add(u.name); else S.deleted.delete(u.name);
}

function updateAdminUI() {
  $("admin-item").hidden = !S.admin;
  $("admin-badge").textContent = S.admin && S.reports ? String(S.reports) : "";
  var ncb = $("new-channel-btn");
  if (ncb) ncb.hidden = !canCreateChannel();
  var roomBtn = $("side-room-btn");
  if (roomBtn) roomBtn.hidden = S.policy.disposableRooms === "off";
}

function onRole(ev) {
  S.admin = !!ev.admin;
  if (!S.admin) S.reports = 0;
  updateAdminUI();
  toast(S.admin ? "You are now an admin of this server." : "You are no longer an admin.", "success");
  if (S.admin && ws) ws.close(); // reconnect for the report count
}

function onPolicy(ev) {
  S.policy = ev.settings || S.policy;
  updateAdminUI();
}

function onReports(ev) {
  S.reports = ev.count || 0;
  updateAdminUI();
  if (adminTab === "reports" && !$("dialog-modal").hidden && $("dialog-body").querySelector(".admin")) openAdmin("reports");
}

function reportMessage(card) {
  var id = Number(card.dataset.id);
  var text = plainOf(id);
  if (text === null) return toast("This message can't be read on this device yet", "error");
  dialog("Report message",
    '<p class="modal-text">The admins will see this message\'s text, who wrote it and where. They can\'t read anything else in this conversation.</p>' +
    '<blockquote class="report-quote">' + esc(text) + "</blockquote>" +
    '<label class="auth-field"><span>Why are you reporting it?</span>' +
    '<textarea class="auth-input" name="reason" rows="3" maxlength="500" required></textarea></label>',
    "Report").then(function (f) {
    if (!f) return;
    wsSend("report", { id: id, reason: f.reason.value.trim(), content: text });
  });
}

var adminTab = "users";
var lastAdminState = null;
var smtpDraft = null;
var oidcDraft = null;
var ADMIN_TABS = [["users", "Users"], ["bots", "Bots"], ["channels", "Channels"], ["reports", "Reports"], ["storage", "Storage"], ["backups", "Backups"], ["groups", "Groups"], ["settings", "Settings"], ["audit", "Audit log"]];

function adminGet() {
  return fetch("/admin/state", { credentials: "same-origin", cache: "no-store" }).then(function (r) {
    return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; });
  });
}

function openAdmin(tab) {
  adminTab = tab || adminTab;
  adminGet().then(function (st) {
    lastAdminState = st;
    S.reports = st.reports.filter(function (r) { return !r.resolvedAt; }).length;
    updateAdminUI();
    var html = '<div class="admin"><nav class="admin-tabs" role="tablist">' + ADMIN_TABS.map(function (t) {
      var badge = t[0] === "reports" && S.reports ? ' <b class="menu-badge">' + S.reports + "</b>" : "";
      return '<button type="button" role="tab" class="admin-tab' + (t[0] === adminTab ? " active" : "") + '" data-act="admin-tab" data-tab="' + t[0] + '">' + t[1] + badge + "</button>";
    }).join("") + '</nav><div class="admin-pane">' + ADMIN_VIEWS[adminTab](st) + "</div></div>";
    var open = !$("dialog-modal").hidden && $("dialog-body").querySelector(".admin");
    if (open) {
      $("dialog-body").innerHTML = html;
      paintAvatars($("dialog-body"));
    } else {
      dialog("Admin", html, null, "Close", "large");
    }
    if (adminTab === "reports") verifyAdminReports(st.reports);
    if (adminTab === "storage") loadAdminStorage();
    if (adminTab === "backups") loadAdminBackups(st);
  }).catch(function (err) { toast(err.message, "error"); });
}

function adminBtn(act, label, data, danger) {
  var attrs = Object.keys(data).map(function (k) { return " data-" + k + '="' + esc(String(data[k])) + '"'; }).join("");
  return '<button type="button" class="btn btn-sm' + (danger ? " btn-danger-ghost" : "") + '" data-act="' + act + '"' + attrs + ">" + esc(label) + "</button>";
}

var ADMIN_VIEWS = {
  groups: function () { return '<p class="modal-note">Groups give a team one handle to mention. Who can create them is set in Settings.</p>' + groupsListHTML(); },
  users: function (st) {
    var smtpOn = !!(st.smtp && st.smtp.configured);
    var humanUsers = (st.users || []).filter(function (u) { return !u.bot; });
    var rows = humanUsers.map(function (u) {
      var me = u.name === S.me;
      var tags = (u.owner ? '<span class="admin-tag">owner</span>' : "") +
        (u.admin ? '<span class="admin-tag">admin</span>' : "") +
        (u.disabled ? '<span class="admin-tag warn">disabled</span>' : "") +
        (u.pending ? '<span class="admin-tag">not set up</span>' : "") +
        (u.mfa ? '<span class="admin-tag">2FA</span>' : "");
      var full = u.nickname || u.fullName;
      var admFlag = u.admin ? "1" : "0";
      var acts = [];
      if (!me) acts.push(adminBtn("admin-user", u.admin ? "Remove admin" : "Make admin", { id: u.id, op: u.admin ? "demote" : "promote", name: u.name, admin: admFlag }));
      else if (!u.admin) acts.push(adminBtn("admin-user", "Make admin", { id: u.id, op: "promote", name: u.name, admin: admFlag }));
      var linkLabel = u.pending && u.email && smtpOn ? "Resend invite" : "Setup link";
      acts.push(adminBtn("admin-user", linkLabel, { id: u.id, op: "setup-link", name: u.name, email: u.email || "", pending: u.pending ? "1" : "0", admin: admFlag }));
      acts.push(adminBtn("admin-user-email", "Email", { id: u.id, name: u.name, email: u.email || "", admin: admFlag }));
      if (u.mfa && !me) acts.push(adminBtn("admin-user", "Reset 2FA", { id: u.id, op: "reset-mfa", name: u.name, admin: admFlag }));
      if (!me) {
        acts.push(adminBtn("admin-user", u.disabled ? "Enable" : "Disable", { id: u.id, op: u.disabled ? "enable" : "disable", name: u.name, admin: admFlag }));
        acts.push(adminBtn("admin-user", "Delete", { id: u.id, op: "delete", name: u.name, admin: admFlag }, true));
      }
      var emailInfo = u.email
        ? esc(u.email) + " " + (u.emailVerified ? '<span class="admin-tag">verified</span>' : '<span class="admin-tag warn">unverified</span>') + " · "
        : "";
      return '<div class="admin-row"><div class="admin-who">' + avatarHTML(u.name, "avatar-xs") +
        "<div><b>" + esc(full || u.name) + "</b>" + (full ? ' <small class="people-handle">@' + esc(u.name) + "</small>" : "") + (me ? " (you)" : "") +
        '<div class="admin-sub">' + tags + emailInfo + "joined " + esc(fmtDate(u.createdAt)) + "</div></div></div>" +
        '<div class="admin-acts">' + acts.join("") + "</div></div>";
    }).join("");
    var invites = st.invites || [];
    var invRows = invites.map(function (iv) {
      var now = Math.floor(Date.now() / 1000);
      var revoked = iv.revokedAt > 0;
      var expired = !revoked && iv.expiresAt > 0 && now > iv.expiresAt;
      var maxed = !revoked && iv.maxUses > 0 && iv.useCount >= iv.maxUses;
      var active = !revoked && !expired && !maxed;
      var status = revoked ? '<span class="admin-tag warn">revoked</span>'
        : expired ? '<span class="admin-tag warn">expired</span>'
        : maxed ? '<span class="admin-tag">limit reached</span>'
        : '<span class="admin-tag">active</span>';
      var uses = iv.useCount + (iv.maxUses > 0 ? " / " + iv.maxUses : "") + " used";
      var exp = iv.expiresAt > 0 ? " · expires " + fmtDate(iv.expiresAt) : "";
      return '<div class="admin-row' + (active ? "" : " muted") + '"><div><b>' + esc(iv.label || "Invite #" + iv.id) + "</b> " + status +
        '<div class="admin-sub">' + esc(uses + exp) + (iv.createdBy ? " · by " + esc(iv.createdBy) : "") + "</div></div>" +
        '<div class="admin-acts">' + (active ? adminBtn("admin-invite-revoke", "Revoke", { id: iv.id }, true) : "") + "</div></div>";
    }).join("");
    var inviteSection =
      '<div class="admin-smtp" style="margin-top:16px"><div class="admin-bar"><div><b>Reusable invite links</b>' +
      '<div class="admin-sub">Share one link to let multiple people create accounts even when open sign-up is off.</div></div>' +
      adminBtn("admin-invite-create", "New invite link", {}) + "</div>" +
      (invRows || '<p class="modal-note">No invite links yet.</p>') + "</div>";
    return '<div class="admin-bar"><span class="admin-sub">' + humanUsers.length + " accounts</span>" +
      adminBtn("admin-create-user", "Add user", {}) + "</div>" + rows + inviteSection;
  },

  bots: function (st) {
    var bots = st.bots || [];
    var rows = bots.map(function (b) {
      var keyStatus = b.keyId > 0
        ? '<span class="admin-tag">E2E key #' + b.keyId + "</span>"
        : '<span class="admin-tag warn">awaiting hytte-bot init</span>';
      var disTag = b.disabled ? ' <span class="admin-tag warn">disabled</span>' : "";
      var chLabels = (b.channels || []).map(function (c) {
        return (c.kind === "private" ? "🔒 " : "#") + c.name;
      });
      var chText = chLabels.length ? esc(chLabels.join(", ")) : "<em>no channels assigned</em>";
      var activeTokens = (b.tokens || []).filter(function (t) { return !t.revokedAt; });
      var tokRows = activeTokens.map(function (t) {
        var used = t.lastUsedAt > 0 ? " · last used " + fmtDate(t.lastUsedAt) : " · never used";
        return '<div class="bot-token-row"><span class="auth-mono">' + esc(t.name) + "</span>" +
          '<span class="admin-sub">created ' + esc(fmtDate(t.createdAt) + used) + "</span>" +
          adminBtn("admin-bot-token-revoke", "Revoke", { id: t.id }, true) + "</div>";
      }).join("");
      var acts = [
        adminBtn("admin-bot-channels", "Channels", { id: b.id, name: b.username }),
        adminBtn("admin-bot-token-new", "New token", { id: b.id, name: b.username }),
        adminBtn("admin-user", b.disabled ? "Enable" : "Disable", { id: b.id, op: b.disabled ? "enable" : "disable", name: b.username, admin: "0" }),
        adminBtn("admin-user", "Delete", { id: b.id, op: "delete", name: b.username, admin: "0" }, true),
      ];
      return '<div class="admin-row bot-admin-row"><div class="admin-who">' + avatarHTML(b.username, "avatar-xs") +
        "<div><b>" + esc(b.fullName || b.username) + '</b> <span class="bot-badge">BOT</span>' +
        (b.fullName ? ' <small class="people-handle">@' + esc(b.username) + "</small>" : "") + " " + keyStatus + disTag +
        '<div class="admin-sub">Channels: ' + chText + " · created " + esc(fmtDate(b.createdAt)) + "</div>" +
        (tokRows ? '<div class="bot-token-list">' + tokRows + "</div>" : '<div class="admin-sub">No active tokens</div>') +
        '</div></div><div class="admin-acts">' + acts.join("") + "</div></div>";
    }).join("");
    return '<div class="admin-bar"><div><b>Bot accounts</b>' +
      '<div class="admin-sub">Bots have their own X25519/Ed25519 keys and only receive wrapped channel keys for conversations you explicitly assign.</div></div>' +
      adminBtn("admin-bot-create", "Create bot", {}) + "</div>" +
      (rows || '<p class="modal-note">No bots yet. Create one for CI notifications or webhook bridges (<code>hytte-bot</code>).</p>');
  },

  channels: function (st) {
    if (!st.channels.length) return '<p class="modal-note">No channels.</p>';
    return '<p class="modal-note">Direct messages are private conversations and aren\'t listed.</p>' + st.channels.map(function (c) {
      var general = c.id === 1;
      var acts = [adminBtn("admin-channel", "Rename", { id: c.id, op: "rename", name: c.name })];
      if (!general) {
        acts.push(c.archived
          ? adminBtn("admin-channel", "Restore", { id: c.id, op: "restore", name: c.name })
          : adminBtn("admin-channel", "Archive", { id: c.id, op: "archive", name: c.name }));
        acts.push(adminBtn("admin-channel", "Delete", { id: c.id, op: "delete", name: c.name }, true));
      }
      return '<div class="admin-row' + (c.archived ? " muted" : "") + '"><div><b>' + (c.kind === "private" ? "🔒 " : "#") + esc(c.name) + "</b>" +
        (c.archived ? ' <span class="admin-tag warn">archived</span>' : "") +
        '<div class="admin-sub">' + (c.kind === "private" ? c.members + " members · " : "everyone · ") + c.messages + " messages" +
        (c.topic ? " · " + esc(c.topic) : "") + "</div></div>" +
        '<div class="admin-acts">' + acts.join("") + "</div></div>";
    }).join("");
  },

  reports: function (st) {
    if (!st.reports.length) return '<p class="modal-note">No reports. Members can report a message from its actions (the flag).</p>';
    return st.reports.map(function (r) {
      var open = !r.resolvedAt;
      var where = r.channelName.charAt(0) === "(" ? r.channelName : "#" + r.channelName;
      return '<div class="admin-report' + (open ? "" : " muted") + '">' +
        '<div class="admin-sub"><b>' + esc(displayName(r.author)) + "</b> in " + esc(where) + " · reported by " + esc(displayName(r.reporter)) +
        " · " + esc(relTime(r.createdAt * 1000)) +
        ' <span class="admin-tag" data-report-verify="' + r.id + '">reporter-submitted (unverified)</span></div>' +
        '<blockquote class="report-quote">' + esc(r.content || "(no text)") + "</blockquote>" +
        '<div class="admin-sub">Reason: ' + esc(r.reason) + "</div>" +
        (open
          ? '<div class="admin-acts">' +
            (r.messageId ? adminBtn("admin-report", "Remove message", { id: r.id, op: "remove" }, true) : '<span class="admin-sub">Message already deleted</span>') +
            adminBtn("admin-report", "Dismiss", { id: r.id, op: "dismiss" }) + "</div>"
          : '<div class="admin-sub">' + (r.resolution === "removed" ? "Removed" : "Dismissed") + " by " + esc(r.resolvedBy) + " · " + esc(relTime(r.resolvedAt * 1000)) + "</div>") +
        "</div>";
    }).join("");
  },

  storage: function () {
    return '<div id="admin-storage-box"><p class="modal-note">Loading storage usage…</p></div>';
  },

  backups: function (st) {
    if (!st.isOwner) {
      return '<p class="modal-note">Only an instance owner can create, download, or restore server backups.</p>';
    }
    return '<div id="admin-backups-box"><p class="modal-note">Loading backups…</p></div>';
  },

  settings: function (st) {
    var locked = st.locked || [];
    var row = function (name, label, help, value, options) {
      var lock = locked.indexOf(name) >= 0;
      return '<div class="admin-row"><div><b>' + label + '</b><div class="admin-sub">' + help +
        (lock ? ' <span class="admin-tag">set by flag</span>' : "") + "</div></div>" +
        '<select class="auth-input admin-select" data-admin-setting="' + name + '"' + (lock ? " disabled" : "") + ">" +
        options.map(function (o) { return '<option value="' + o[0] + '"' + (o[0] === value ? " selected" : "") + ">" + o[1] + "</option>"; }).join("") +
        "</select></div>";
    };
    var s = st.settings;
    var m = Object.assign({ enabled: false, host: "", port: 587, username: "", hasPassword: false, from: "", fromName: "", tls: "starttls" }, st.smtp || {}, smtpDraft || {});
    smtpDraft = null;
    var dis = st.isOwner ? "" : " disabled";
    var statusTag = st.smtp && st.smtp.configured
      ? '<span class="admin-tag">active</span>'
      : (st.smtp && st.smtp.enabled ? '<span class="admin-tag warn">incomplete</span>' : '<span class="admin-tag">off</span>');
    var tlsOpts = [["starttls", "STARTTLS (port 587)"], ["tls", "Implicit TLS (port 465)"], ["none", "None (localhost relay)"]];
    var smtpBox = '<div class="admin-smtp" id="admin-smtp">' +
      '<div class="admin-smtp-head"><div><b>Email invites (SMTP)</b> ' + statusTag +
      '<div class="admin-sub">Send one-time setup links by email when creating accounts or issuing setup links. Message content stays end-to-end encrypted and is never emailed.</div></div></div>' +
      '<label class="modal-check"><input type="checkbox" data-smtp="enabled"' + (m.enabled ? " checked" : "") + dis + '><span>Enable emailing setup links</span></label>' +
      '<div class="admin-smtp-grid">' +
        '<label class="auth-field"><span>SMTP host</span><input class="auth-input" data-smtp="host" maxlength="253" placeholder="smtp.example.com" value="' + esc(m.host) + '" autocomplete="off"' + dis + "></label>" +
        '<label class="auth-field"><span>Port</span><input class="auth-input" type="number" min="1" max="65535" data-smtp="port" value="' + esc(String(m.port || 587)) + '"' + dis + "></label>" +
        '<label class="auth-field"><span>Encryption</span><select class="auth-input" data-smtp="tls"' + dis + ">" +
          tlsOpts.map(function (o) { return '<option value="' + o[0] + '"' + (o[0] === m.tls ? " selected" : "") + ">" + o[1] + "</option>"; }).join("") +
        "</select></label>" +
      "</div>" +
      '<div class="admin-smtp-grid">' +
        '<label class="auth-field"><span>Username (optional)</span><input class="auth-input" data-smtp="username" maxlength="254" value="' + esc(m.username) + '" autocomplete="off"' + dis + "></label>" +
        '<label class="auth-field"><span>Password (optional)</span><input class="auth-input" type="password" data-smtp="password" maxlength="512" placeholder="' +
          (st.smtp && st.smtp.hasPassword ? "•••••••• (leave blank to keep)" : "SMTP password") +
          '" value="' + esc(m.password || "") + '" autocomplete="new-password"' + dis + "></label>" +
      "</div>" +
      (st.smtp && st.smtp.hasPassword && st.isOwner
        ? '<label class="modal-check"><input type="checkbox" data-smtp="clearPassword"' + (m.clearPassword ? " checked" : "") + '><span>Clear saved password</span></label>'
        : "") +
      '<div class="admin-smtp-grid">' +
        '<label class="auth-field"><span>From address</span><input class="auth-input" type="email" data-smtp="from" maxlength="254" placeholder="chat@example.com" value="' + esc(m.from) + '" autocomplete="off"' + dis + "></label>" +
        '<label class="auth-field"><span>From name (optional)</span><input class="auth-input" data-smtp="fromName" maxlength="128" placeholder="hytte" value="' + esc(m.fromName) + '" autocomplete="off"' + dis + "></label>" +
      "</div>" +
      '<div class="admin-smtp-foot">' +
        (st.isOwner
          ? '<span class="admin-sub">Defaults load from <code>HYTTE_SMTP_*</code>; saving here overrides them.</span>' +
            '<div class="admin-acts"><button type="button" class="btn btn-sm" data-act="admin-smtp-test">Send test email</button>' +
            '<button type="button" class="btn btn-sm btn-accent" data-act="admin-smtp-save">Save email settings</button></div>'
          : '<span class="admin-sub">Only an instance owner can edit or test SMTP settings.</span>') +
      "</div></div>";
    return row("registration", "Sign-up", "Who can create an account on the login page.", s.registration ? "on" : "off",
        [["off", "Invite only"], ["on", "Anyone"]]) +
      row("channel_creation", "New channels", "Who can create channels. Anyone can still start direct messages.", s.channelCreation,
        [["everyone", "Everyone"], ["admins", "Admins only"]]) +
      row("require_mfa", "Two-factor authentication", "Required: accounts without it must set it up before they can chat.", s.requireMFA ? "on" : "off",
        [["off", "Optional"], ["on", "Required"]]) +
      row("single_session", "Concurrent sessions", "Multi-device lets browser, phone, and hytte-tui stay signed in at once. Single session signs out earlier devices on each new login.", s.singleSession ? "on" : "off",
        [["off", "Multi-device allowed"], ["on", "Single session only"]]) +
      row("disposable_rooms", "Disposable rooms (/room)", "Ephemeral zero-storage blind-relay rooms that vanish when everyone leaves or someone clicks Burn.", s.disposableRooms || "members",
        [["members", "Members only"], ["anyone", "Anyone with link"], ["off", "Disabled"]]) +
      row("groups", "User groups", "Who can create user groups (@team mentions). A group's creator and admins manage it.", s.groups || "admins",
        [["admins", "Admins only"], ["everyone", "Everyone"]]) +
      row("broadcast", "@channel, @all, @here", "Whose mentions of everyone notify people.", s.broadcast,
        [["everyone", "Everyone"], ["admins", "Admins only"]]) +
      row("pinning", "Pinning messages", "Who can pin and unpin messages in public channels.", s.pinning || "everyone",
        [["everyone", "Everyone"], ["admins", "Admins only"]]) +
      row("custom_emoji", "Custom server emoji", "Who can upload new custom emoji for this server.", s.customEmoji || "admins",
        [["admins", "Admins only"], ["everyone", "Everyone"]]) +
      smtpBox +
      renderAdminOIDCBox(st) +
      renderAdminBrandingBox(st);
  },

  audit: function (st) {
    if (!st.audit.length) return '<p class="modal-note">No admin actions yet.</p>';
    return '<p class="modal-note">Admin actions of the last year.</p><div class="admin-audit">' + st.audit.map(function (e) {
      return '<div class="admin-audit-row"><span class="admin-sub" title="' + esc(fmtFull(e.ts * 1000)) + '">' + esc(relTime(e.ts * 1000)) + "</span>" +
        "<span><b>" + esc(e.actor) + "</b> " + esc(e.action) + (e.target ? " <b>" + esc(e.target) + "</b>" : "") + (e.detail ? " " + esc(e.detail) : "") + "</span></div>";
    }).join("") + "</div>";
  },
};

var ADMIN_CONFIRM = {
  delete: ["Delete @%s?", "Their account, keys, profile and 1:1 conversations are removed. Their messages in channels and groups stay, shown as from a deleted user. This can't be undone.", "Delete"],
  disable: ["Disable @%s?", "They are logged out everywhere and can't sign in until an admin enables the account again.", "Disable"],
  enable: ["Enable @%s?", "They will be able to sign in again.", "Enable"],
  "reset-mfa": ["Reset 2FA of @%s?", "Their authenticator app, security keys and backup codes are removed and they are logged out.", "Reset"],
  promote: ["Make @%s an admin?", "They will gain access to the admin panel, user management and server settings.", "Promote"],
  demote: ["Remove admin role of @%s?", "They keep their account but lose access to this panel.", "Remove"],
  "setup-link": ["Create setup link for @%s?", "Generates a one-time password setup link and notifies the user.", "Create link"],
};

function verifyAdminReports(reports) {
  (reports || []).forEach(function (r) {
    if (!r.envelope || !r.channelId) return;
    var env = E2E.parseEnvelope(r.envelope);
    if (!env || !hasWrapped(r.channelId, env.e)) return;
    keyFor(r.channelId, env.e).then(function (key) {
      if (!key) return;
      var owner = S.keyOwner.get(env.k);
      var signPub = owner && owner.name === r.author && keyTrusted(env.k) ? owner.sign : null;
      return E2E.decryptMessage({ content: r.envelope, key: key, channel: r.channelId, parent: r.parentId || 0, signPub: signPub });
    }).then(function (dec) {
      if (!dec || !dec.payload) return;
      var badge = document.querySelector('[data-report-verify="' + r.id + '"]');
      if (!badge) return;
      var actual = typeof dec.payload.t === "string" ? dec.payload.t : "";
      if (dec.verified && actual === (r.content || "")) {
        badge.textContent = "verified against channel ciphertext";
        badge.className = "admin-tag";
      } else {
        badge.textContent = "mismatch with channel ciphertext!";
        badge.className = "admin-tag warn";
      }
    }).catch(function () {});
  });
}

function deriveStepUp(pw) {
  return apiPost("/auth/prelogin", { username: S.me })
    .then(function (p) { return E2E.deriveAccount(pw, p.salt, p.kdf); })
    .then(function (a) { return a.auth; });
}

function adminUser(el) {
  var op = el.dataset.op, name = el.dataset.name;
  var needStepUp = op === "promote" || op === "demote" || el.dataset.admin === "1";
  var smtpOn = !!(lastAdminState && lastAdminState.smtp && lastAdminState.smtp.configured);
  var c = ADMIN_CONFIRM[op] || ["Confirm action on @%s?", "Proceed with " + op + "?", "Confirm"];
  if (op === "setup-link" && smtpOn && el.dataset.email) {
    c = el.dataset.pending === "1"
      ? ["Resend invite to @%s?", "Generates a fresh one-time setup link (replacing any earlier unused link) and emails it to " + el.dataset.email + ".", "Send invite"]
      : ["Email setup link to @%s?", "Generates a one-time password setup link, notifies the user, and emails the link to " + el.dataset.email + ".", "Send link"];
  }
  var askEmail = op === "setup-link" && smtpOn && !el.dataset.email;
  var emailField = askEmail
    ? '<label class="auth-field"><span>Email link to (optional)</span><input class="auth-input" type="email" name="email" maxlength="254" placeholder="alice@example.com" autocomplete="off"></label>'
    : "";
  var ask = (needStepUp || askEmail)
    ? dialog(c[0].replace("%s", name),
        '<p class="modal-text">' + esc(c[1]) + "</p>" + emailField +
        (needStepUp ? '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>' : ""),
        c[2]).then(function (f) {
          if (!f) return null;
          var extra = askEmail && f.email.value.trim() ? { email: f.email.value.trim() } : {};
          if (!needStepUp) return extra;
          return deriveStepUp(f.pw.value).then(function (auth) { extra.auth = auth; return extra; });
        })
    : confirmDialog(c[0].replace("%s", name), c[1], c[2]).then(function (ok) { return ok ? {} : null; });
  ask.then(function (extra) {
    if (!extra) return openAdmin();
    return apiPost("/admin/user", Object.assign({ id: Number(el.dataset.id), action: op }, extra)).then(function (res) {
      if (res && res.link) return showSetupLink(name, res);
      toast("Done", "success");
      openAdmin();
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
}

function adminUserEmail(el) {
  var id = Number(el.dataset.id), name = el.dataset.name, cur = el.dataset.email || "";
  var needStepUp = el.dataset.admin === "1";
  dialog("Email for @" + name,
    '<label class="auth-field"><span>Email address (leave blank to clear)</span><input class="auth-input" type="email" name="email" maxlength="254" value="' + esc(cur) + '" placeholder="alice@example.com" autocomplete="off"></label>' +
    '<p class="modal-note">Visible only to admins and used to send one-time setup links.</p>' +
    (needStepUp ? '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>' : ""),
    "Save").then(function (f) {
    if (!f) return openAdmin();
    var email = f.email.value.trim();
    var send = function (auth) {
      return apiPost("/admin/user", Object.assign({ id: id, action: "email", email: email }, auth ? { auth: auth } : {})).then(function () {
        toast(email ? "Email saved" : "Email cleared", "success");
        openAdmin();
      });
    };
    return needStepUp ? deriveStepUp(f.pw.value).then(send) : send(null);
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
}

function showSetupLink(name, res) {
  var link = typeof res === "string" ? res : res.link;
  var note = "Send this link to @" + esc(name) + ". It works once, for a limited time. They choose a new password; with their recovery key they keep their message history.";
  if (res && typeof res === "object") {
    if (res.emailed) {
      toast("Invite emailed to " + res.email, "success");
      note = "Invite emailed to " + esc(res.email) + ". You can also copy the one-time setup link below:";
    } else if (res.emailError) {
      toast("Email failed — copy link manually", "warn");
      note = "Could not send email to " + esc(res.email) + " (" + esc(res.emailError) + "). Copy and send this one-time setup link manually:";
    } else if (res.email) {
      note = "Saved " + esc(res.email) + " (SMTP is off, so no email was sent). Send this one-time link to @" + esc(name) + ":";
    }
  }
  return dialog("Setup link for @" + name,
    '<p class="modal-text">' + note + "</p>" +
    '<input class="auth-input" readonly value="' + esc(link) + '" onfocus="this.select()">',
    "Copy", "Back").then(function (f) {
    if (f) copyText(link).then(function () { toast("Copied!", "success"); }, function () {});
    openAdmin();
  });
}

function adminCreateUser() {
  var smtpOn = !!(lastAdminState && lastAdminState.smtp && lastAdminState.smtp.configured);
  var note = smtpOn
    ? "If you enter an email, hytte sends them the one-time setup link automatically and shows it to copy."
    : "You get a setup link to send them; an optional email is saved for resending invites.";
  dialog("Add user",
    '<label class="auth-field"><span>Username</span><input class="auth-input" name="name" maxlength="32" pattern="[A-Za-z0-9_\\-]{1,32}" required autocomplete="off"></label>' +
    '<label class="auth-field"><span>Email (optional)</span><input class="auth-input" type="email" name="email" maxlength="254" placeholder="alice@example.com" autocomplete="off"></label>' +
    '<p class="modal-note">' + esc(note) + "</p>", smtpOn ? "Create & send" : "Create").then(function (f) {
    if (!f) return openAdmin();
    var name = f.name.value.trim(), email = f.email.value.trim();
    return apiPost("/admin/user", { action: "create", name: name, email: email }).then(function (res) { return showSetupLink(name, res); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
}

function readSmtpForm() {
  var box = $("admin-smtp");
  if (!box) return null;
  var get = function (k) { var el = box.querySelector('[data-smtp="' + k + '"]'); return el ? el.value.trim() : ""; };
  var pw = box.querySelector('[data-smtp="password"]');
  var clr = box.querySelector('[data-smtp="clearPassword"]');
  var en = box.querySelector('[data-smtp="enabled"]');
  return {
    enabled: !!(en && en.checked),
    host: get("host"),
    port: Number(get("port")) || 587,
    tls: get("tls") || "starttls",
    username: get("username"),
    password: pw ? pw.value : "",
    clearPassword: !!(clr && clr.checked),
    from: get("from"),
    fromName: get("fromName"),
  };
}

function adminSmtpSave() {
  var form = readSmtpForm();
  if (!form) return;
  if (form.enabled && (!form.host || !form.from)) {
    return toast("Enter an SMTP host and From address to enable email invites", "error");
  }
  smtpDraft = form;
  dialog("Save email settings?",
    '<p class="modal-text">Confirm with your owner password to update the server\'s SMTP settings.</p>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Save").then(function (f) {
    if (!f) return openAdmin("settings");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/smtp", Object.assign({}, form, { auth: auth }));
    }).then(function () {
      smtpDraft = null;
      toast("Email settings saved", "success");
      openAdmin("settings");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("settings"); });
}

function adminSmtpTest() {
  var form = readSmtpForm();
  var saved = (lastAdminState && lastAdminState.smtp) || {};
  if (form && (form.host !== (saved.host || "") || form.port !== (saved.port || 587) || form.tls !== (saved.tls || "starttls") ||
      form.username !== (saved.username || "") || form.password !== "" || form.clearPassword ||
      form.from !== (saved.from || "") || form.fromName !== (saved.fromName || ""))) {
    return toast("Save your email settings first before sending a test", "warn");
  }
  if (!saved.host || !saved.from) {
    return toast("Save an SMTP host and From address first", "error");
  }
  var me = ((lastAdminState && lastAdminState.users) || []).find(function (u) { return u.name === S.me; });
  var defTo = (me && me.email) || saved.from || "";
  dialog("Send test email",
    '<p class="modal-text">Sends a test message through <b>' + esc(saved.host + ":" + saved.port) + "</b>.</p>" +
    '<label class="auth-field"><span>Recipient email</span><input class="auth-input" type="email" name="to" maxlength="254" value="' + esc(defTo) + '" placeholder="you@example.com" required autocomplete="off"></label>',
    "Send test").then(function (f) {
    if (!f) return openAdmin("settings");
    var to = f.to.value.trim();
    return apiPost("/admin/smtp/test", { to: to }).then(function () {
      toast("Test email sent to " + to, "success");
      openAdmin("settings");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("settings"); });
}

function adminChannel(el) {
  var op = el.dataset.op, name = el.dataset.name, id = Number(el.dataset.id);
  var ask;
  if (op === "rename") {
    ask = dialog("Rename #" + name,
      '<label class="auth-field"><span>New name</span><input class="auth-input" name="name" value="' + esc(name) + '" maxlength="32" pattern="[a-z0-9][a-z0-9_\\-]{0,31}" required autocomplete="off"></label>',
      "Rename").then(function (f) { return f ? { name: f.name.value.trim().toLowerCase() } : null; });
  } else if (op === "delete") {
    ask = confirmDialog("Delete #" + name + "?", "The channel and all its messages are deleted for everyone. This can't be undone; archiving hides it and can be undone.", "Delete")
      .then(function (ok) { return ok ? {} : null; });
  } else if (op === "archive") {
    ask = confirmDialog("Archive #" + name + "?", "It disappears for everyone, messages included, until an admin restores it.", "Archive")
      .then(function (ok) { return ok ? {} : null; });
  } else if (op === "restore") {
    ask = confirmDialog("Restore #" + name + "?", "The channel and its messages become visible to members again.", "Restore")
      .then(function (ok) { return ok ? {} : null; });
  } else {
    ask = confirmDialog("Confirm channel action?", "Run " + op + " on #" + name + "?", "Confirm")
      .then(function (ok) { return ok ? {} : null; });
  }
  ask.then(function (extra) {
    if (!extra) return openAdmin();
    return apiPost("/admin/channel", Object.assign({ id: id, action: op }, extra)).then(function () {
      toast("Done", "success");
      openAdmin();
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
}

function adminReport(el) {
  var op = el.dataset.op;
  var ask = op === "remove"
    ? confirmDialog("Remove this message?", "It is deleted for everyone (with its replies, if it starts a thread).", "Remove")
    : confirmDialog("Dismiss this report?", "The message stays and the report is marked resolved.", "Dismiss");
  ask.then(function (ok) {
    if (!ok) return openAdmin();
    return apiPost("/admin/report", { id: Number(el.dataset.id), action: op }).then(function () { openAdmin(); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
}

document.addEventListener("change", function (e) {
  var sel = e.target.closest && e.target.closest("[data-admin-setting]");
  if (!sel || sel.closest(".msg-body")) return;
  var name = sel.dataset.adminSetting, val = sel.value;
  confirmDialog("Change server setting?", "Set \"" + name + "\" to \"" + val + "\"?", "Save").then(function (ok) {
    if (!ok) return openAdmin();
    return apiPost("/admin/setting", { name: name, value: val })
      .then(function () { toast("Saved", "success"); openAdmin(); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin(); });
});

// mfaGate: the server requires MFA and this account has none. Only setting
// it up (or logging out) is possible; then the page reloads into the app.
function mfaGate() {
  showModal("mfa-required-modal");
}


// ══════════════════════════════════════════════════════════════════════════════
// SEARCH (Phase 11): on this device only
// ══════════════════════════════════════════════════════════════════════════════
//
// The server can't search: it has no plaintext. This browser indexes what
// it decrypts (live messages, loaded history) and, on devices that keep
// their keys, reads all history in the background (D11.2). The index is
// encrypted at rest (searchstore.js, D11.1).

var IDX = { opening: null, running: false, waiting: null, total: 0, done: 0, failed: false };

function envVersion(msg) { return String(msg.content || "").slice(-24); }

function startIndex() {
  if (!S.ident || !window.SearchStore) return;
  if (S.index && S.index.keyId !== S.ident.keyId) { S.index.close(); S.index = null; IDX.opening = null; }
  if (!IDX.opening) {
    IDX.opening = new SearchStore.Index(S.me).open(S.ident, myPublicDH()).then(function (idx) {
      S.index = idx;
      return idx;
    });
  }
  IDX.opening.then(function () {
    retryPendingIndex();
    if (S.index.persist) backfill();
    renderSearchStatus();
  });
}

function indexMessages(msgs, ch) { msgs.forEach(function (m) { indexMsg(m, ch, true); }); }

// indexMsg decrypts a message into the index; one whose key hasn't arrived
// waits in the pending list. quiet: don't refresh open search results
// (history and backfill come in bulk).
function indexMsg(msg, ch, quiet) {
  if (!S.index || !msg || !msg.id) return Promise.resolve();
  return openMessage(msg, ch).then(function (r) {
    if (r.error === "nokey") {
      S.index.addPending({ id: msg.id, channel: ch.id, parent: msg.parent || 0, author: msg.author, ts: msg.ts, content: msg.content });
      return;
    }
    if (r.error) return;
    var old = S.index.docs.get(msg.id);
    var f = Search.flags(r.text, r.att, r.imgs, r.prev);
    S.index.put({
      id: msg.id, c: ch.id, p: msg.parent || 0, a: msg.author, ts: msg.ts || 0, t: r.text,
      f: f.f, i: f.i, l: f.l,
      // rc: replies of this root that are indexed (threads are read in full
      // when it grows); v: which version of the message this is.
      rc: old ? old.rc || 0 : 0, v: envVersion(msg),
    });
    if (!quiet && searchOpen()) scheduleSearch();
  });
}

function retryPendingIndex() {
  if (!S.index) return;
  S.index.takePending().forEach(function (m) {
    var ch = S.channels.get(m.channel);
    if (ch) indexMsg(m, ch);
  });
}

// ── Background backfill (devices that keep their keys) ──────────────────────

function onIndexHistory(h) {
  var w = IDX.waiting;
  if (!w || w.channel !== h.channel || w.parent !== (h.parent || 0) || w.before !== (h.before || 0)) return;
  IDX.waiting = null;
  clearTimeout(w.timer);
  w.resolve(h.failed ? null : h);
}

function fetchIndexPage(channel, parent, before) {
  return new Promise(function (resolve) {
    if (!ws || ws.readyState !== WebSocket.OPEN) return resolve(null);
    var w = { channel: channel, parent: parent, before: before, resolve: resolve };
    w.timer = setTimeout(function () { if (IDX.waiting === w) { IDX.waiting = null; resolve(null); } }, 20000);
    IDX.waiting = w;
    ws.send(JSON.stringify({ type: "history", content: { channel: channel, parent: parent, before: before, limit: 100, tag: "index" } }));
  });
}

function pause(ms) { return new Promise(function (r) { setTimeout(r, ms); }); }

// indexPage indexes one page; for roots whose thread grew it returns them.
async function indexPage(ch, h) {
  var threads = [];
  await Promise.all(h.messages.map(function (m) {
    var old = S.index.docs.get(m.id);
    if (!m.parent && m.replies > 0 && (!old || (old.rc || 0) < m.replies)) threads.push(m);
    if (old && old.v === envVersion(m)) return null;
    return indexMsg(m, ch, true);
  }));
  return threads;
}

// indexChannel brings one conversation's index up to date: first the new
// messages since last time (down to "hi"), then older history (below "lo")
// until the beginning. Progress is saved after every page.
async function indexChannel(id) {
  var st = S.index.channelState(id);
  var ch = S.channels.get(id);
  if (!ch) return true;
  var threads = [];
  var before = 0, top = 0;
  var fresh = !st.hi; // never indexed: this walk goes all the way down
  for (;;) {
    var h = await fetchIndexPage(id, 0, before);
    if (!h) return false;
    if (!S.channels.has(id)) return true;
    threads = threads.concat(await indexPage(ch, h));
    var ids = h.messages.map(function (m) { return m.id; });
    if (!ids.length) { if (fresh) st.done = true; break; }
    var min = Math.min.apply(null, ids);
    if (!top) top = Math.max.apply(null, ids);
    if (fresh) { st.hi = top; st.lo = min; S.index.touchState(); }
    if (!h.more) { st.done = true; st.lo = st.lo ? Math.min(st.lo, min) : min; break; }
    if (!fresh && min <= st.hi) break; // reached what's indexed
    before = min;
    await pause(250);
  }
  if (top) st.hi = Math.max(st.hi, top);
  S.index.touchState();
  // Older history, from where the last session stopped.
  while (!st.done && st.lo) {
    var older = await fetchIndexPage(id, 0, st.lo);
    if (!older) return false;
    if (!S.channels.has(id)) return true;
    threads = threads.concat(await indexPage(ch, older));
    var oids = older.messages.map(function (m) { return m.id; });
    if (oids.length) st.lo = Math.min.apply(null, oids);
    if (!older.more || !oids.length) st.done = true;
    S.index.touchState();
    await pause(250);
  }
  for (var i = 0; i < threads.length; i++) {
    if (!(await indexThread(ch, threads[i]))) return false;
  }
  return true;
}

async function indexThread(ch, root) {
  var before = 0;
  for (;;) {
    var h = await fetchIndexPage(ch.id, root.id, before);
    if (!h) return false;
    await indexPage(ch, h);
    var ids = h.messages.map(function (m) { return m.id; });
    if (!h.more || !ids.length) break;
    before = Math.min.apply(null, ids);
    await pause(250);
  }
  var doc = S.index.docs.get(root.id);
  if (doc) { doc.rc = root.replies; S.index.put(doc); }
  return true;
}

async function backfill() {
  if (IDX.running) return;
  IDX.running = true;
  IDX.failed = false;
  try {
    var ids = Array.from(S.channels.values())
      .sort(function (a, b) { return (b.lastId || 0) - (a.lastId || 0); })
      .map(function (c) { return c.id; });
    IDX.total = ids.length;
    IDX.done = 0;
    renderSearchStatus();
    for (var i = 0; i < ids.length; i++) {
      if (!(await indexChannel(ids[i]))) { IDX.failed = true; break; } // disconnected: the next hello resumes
      IDX.done++;
      renderSearchStatus();
      if (searchOpen() && lastQuery) runSearch(); // more history is searchable now
    }
  } catch (err) {
    console.warn("search index:", err);
    IDX.failed = true;
  } finally {
    IDX.running = false;
    if (S.index) S.index.flush();
    renderSearchStatus();
  }
}

// ── Search UI ───────────────────────────────────────────────────────────────

var searchTimer = null;
var lastQuery = null;

function searchOpen() { return !$("search-panel").hidden; }

function openSearchPanel() {
  closeRightPanels("search");
  $("search-panel").hidden = false;
  document.body.classList.add("search-open");
}

function closeSearchPanel() {
  $("search-panel").hidden = true;
  document.body.classList.remove("search-open");
  closeSearchSuggest();
}

function scheduleSearch() {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(runSearch, 150);
}

function searchContext() {
  var fold = Search.fold;
  return {
    author: function (doc, name) {
      var n = fold(name);
      return fold(doc.a) === n || fold(displayName(doc.a)).indexOf(n) >= 0;
    },
    channel: function (doc, spec) {
      var ch = S.channels.get(doc.c);
      if (!ch) return false;
      var n = fold(spec.replace(/^[#@]/, ""));
      var members = function () {
        return (ch.members || []).some(function (m) { return m !== S.me && (fold(m) === n || fold(displayName(m)).indexOf(n) >= 0); });
      };
      if (spec.charAt(0) === "#") return !isDM(ch) && fold(ch.name) === n;
      if (spec.charAt(0) === "@") return isDM(ch) && members();
      return isDM(ch) ? members() : fold(ch.name) === n;
    },
    mentionsMe: function (doc) { return mentionsMe(doc.t, false, doc.a); },
  };
}

function runSearch() {
  var q = $("search-input").value;
  var p = Search.parse(q);
  if (Search.empty(p) && !p.errors.length) {
    lastQuery = null;
    if (!q.trim()) closeSearchPanel();
    return;
  }
  openSearchPanel();
  lastQuery = p;
  var docs = [];
  if (S.index) S.index.docs.forEach(function (d) { if (S.channels.has(d.c)) docs.push(d); });
  var res = Search.run(docs, p, searchContext());
  renderResults(res, p);
}

function renderSearchStatus() {
  var el = $("search-status");
  if (!el) return;
  var n = S.index ? S.index.docs.size : 0;
  var text;
  if (!S.index) text = "Preparing search…";
  else if (!S.index.persist) text = "Public computer: only messages loaded in this session are searched (" + n + ").";
  else if (IDX.running) text = "Indexing your history on this device… " + IDX.done + " of " + IDX.total + " conversations, " + n + " messages so far.";
  else if (IDX.failed) text = "Indexing paused (offline): " + n + " messages searchable. It continues when you're back.";
  else text = n + " messages searchable on this device.";
  el.textContent = text;
}

function renderResults(res, p) {
  renderSearchStatus();
  var box = $("search-results");
  if (p.errors.length) {
    box.innerHTML = '<p class="search-empty">' + p.errors.map(esc).join("<br>") + "</p>";
    return;
  }
  if (!res.hits.length) {
    box.innerHTML = '<p class="search-empty">No messages found.</p>';
    return;
  }
  // Grouped by conversation (newest hit first), newest messages first.
  var groups = new Map();
  res.hits.forEach(function (d) {
    if (!groups.has(d.c)) groups.set(d.c, []);
    groups.get(d.c).push(d);
  });
  var html = '<p class="search-count">' + (res.total > res.hits.length
    ? "Newest " + res.hits.length + " of " + res.total + " results"
    : res.total + (res.total === 1 ? " result" : " results")) + "</p>";
  groups.forEach(function (list, cid) {
    var ch = S.channels.get(cid);
    html += '<section class="search-group"><h3 class="search-where">' + esc(channelLabel(ch)) + "</h3>";
    list.forEach(function (d) {
      var snip = Search.snippet(d.t, p.terms).map(function (s) {
        return s.hit ? "<mark>" + esc(s.text) + "</mark>" : esc(s.text);
      }).join("") || '<i class="search-noText">' + (d.f ? "[attachment]" : "(no text)") + "</i>";
      html += '<button type="button" class="search-hit" data-act="search-open" data-channel="' + d.c + '" data-id="' + d.id + '" data-parent="' + (d.p || 0) + '">' +
        avatarHTML(d.a, "avatar-xs") +
        '<span class="search-hit-main"><span class="search-hit-head"><b>' + esc(displayName(d.a)) + "</b>" +
        '<span class="search-hit-time" title="' + esc(d.ts ? fmtFull(d.ts) : "") + '">' + esc(d.ts ? fmtDay(d.ts) + " " + fmtTime(d.ts) : "") + "</span>" +
        (d.p ? '<span class="search-hit-tag">in thread</span>' : "") + "</span>" +
        '<span class="search-hit-text">' + snip + "</span></span></button>";
    });
    html += "</section>";
  });
  var q = $("search-input").value;
  var top = box.dataset.q === q ? box.scrollTop : 0; // the same search, refreshed: stay put
  box.dataset.q = q;
  box.innerHTML = html;
  box.scrollTop = top;
  paintAvatars(box);
}

// revealMessage opens a message in its conversation (or thread) using
// jumpToMessage (server context window when needed) and highlights it.
function revealMessage(chId, id, parent) {
  if (parent) closeSearchPanel();
  else if (window.innerWidth < 1100) closeSearchPanel();
  jumpToMessage(id, chId, parent || 0);
}

// ── Autocomplete for from: and in: ──────────────────────────────────────────

var suggestIndex = -1;

function closeSearchSuggest() {
  $("search-suggest").hidden = true;
  suggestIndex = -1;
}

function updateSearchSuggest() {
  var input = $("search-input");
  var k = Search.suggestKey(input.value.slice(0, input.selectionEnd));
  if (!k) return closeSearchSuggest();
  var part = Search.fold(k.partial.replace(/^[#@]/, ""));
  var items = [];
  var match = function (name, shown) { return !part || Search.fold(name).indexOf(part) === 0 || Search.fold(shown).indexOf(part) >= 0; };
  if (k.key === "from") {
    Array.from(S.users.keys()).sort().forEach(function (n) {
      if (match(n, displayName(n))) items.push({ value: n, label: displayName(n), sub: "@" + n, user: n });
    });
  } else {
    S.channels.forEach(function (ch) {
      if (isDM(ch)) {
        var peer = dmPeer(ch);
        if (peer && match(peer, displayName(peer))) items.push({ value: "@" + peer, label: displayName(peer), sub: "direct message", user: peer });
      } else if (match(ch.name, ch.name)) {
        items.push({ value: "#" + ch.name, label: "#" + ch.name, sub: ch.kind === "private" ? "private channel" : "channel" });
      }
    });
  }
  items = items.slice(0, 8);
  if (!items.length) return closeSearchSuggest();
  var box = $("search-suggest");
  box.innerHTML = items.map(function (it, i) {
    return '<button type="button" role="option" data-act="search-suggest" data-value="' + esc(it.value) + '"' + (i === 0 ? ' class="active"' : "") + ">" +
      (it.user ? avatarHTML(it.user, "avatar-xs") : "") + "<span>" + esc(it.label) + "</span><small>" + esc(it.sub) + "</small></button>";
  }).join("");
  paintAvatars(box);
  suggestIndex = 0;
  box.hidden = false;
}

function pickSuggest(value) {
  var input = $("search-input");
  var head = input.value.slice(0, input.selectionEnd);
  var tail = input.value.slice(input.selectionEnd);
  var k = Search.suggestKey(head);
  if (!k) return;
  var token = /\s/.test(value) ? '"' + value + '"' : value;
  input.value = head.slice(0, k.start) + token + " " + tail.replace(/^\S*\s?/, "");
  var at = k.start + token.length + 1;
  input.setSelectionRange(at, at);
  input.focus();
  closeSearchSuggest();
  scheduleSearch();
}

function initSearch() {
  var input = $("search-input");
  input.addEventListener("input", function () { updateSearchSuggest(); scheduleSearch(); });
  input.addEventListener("focus", function () { if (input.value.trim()) runSearch(); });
  input.addEventListener("keydown", function (e) {
    var box = $("search-suggest");
    var opts = box.hidden ? [] : box.querySelectorAll("button");
    if (opts.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
      e.preventDefault();
      suggestIndex = (suggestIndex + (e.key === "ArrowDown" ? 1 : -1) + opts.length) % opts.length;
      opts.forEach(function (b, i) { b.classList.toggle("active", i === suggestIndex); });
      return;
    }
    if (opts.length && (e.key === "Enter" || e.key === "Tab") && suggestIndex >= 0) {
      e.preventDefault();
      pickSuggest(opts[suggestIndex].dataset.value);
      return;
    }
    if (e.key === "Enter") { e.preventDefault(); clearTimeout(searchTimer); runSearch(); return; }
    if (e.key === "Escape") {
      e.stopPropagation();
      if (!box.hidden) return closeSearchSuggest();
      input.value = "";
      closeSearchPanel();
      input.blur();
    }
  });
  input.addEventListener("blur", function () { setTimeout(closeSearchSuggest, 150); });
  document.addEventListener("keydown", function (e) {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k") {
      e.preventDefault();
      openSwitcher();
    } else if ((e.ctrlKey || e.metaKey) && e.shiftKey && !e.altKey && e.key.toLowerCase() === "f") {
      e.preventDefault();
      input.focus();
      input.select();
    }
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// PHASE 1: PERMALINKS, JUMP MARKS, PINS, BOOKMARKS, ACTIVITY, SWITCHER, DRAFTS
// ══════════════════════════════════════════════════════════════════════════════

function closeRightPanels(except) {
  if (except !== "thread" && S.thread) {
    closeThreadPanel();
    var cur = currentChannel();
    if (cur && /\/t\/\d+$/.test(location.hash)) history.replaceState(null, "", hashFor(cur));
  }
  if (except !== "search" && searchOpen()) closeSearchPanel();
  ["pins", "saved", "activity", "scheduled"].forEach(function (name) {
    if (name === except) return;
    var p = $(name + "-panel");
    if (p) p.hidden = true;
  });
  if (except === "pins" || except === "saved" || except === "activity" || except === "scheduled") {
    S.activeDrawer = except;
    document.body.classList.add("drawer-open");
  } else {
    S.activeDrawer = null;
    document.body.classList.remove("drawer-open");
  }
  renderHeader();
  updateSidebarShortcuts();
}

function flashCard(card) {
  if (!card) return;
  card.scrollIntoView({ block: "center" });
  card.classList.remove("flash");
  void card.offsetWidth;
  card.classList.add("flash");
}

function jumpToMessage(msgId, chId, parentId) {
  msgId = Number(msgId) || 0;
  chId = Number(chId) || 0;
  parentId = Number(parentId) || 0;
  if (!msgId) return;
  if (window.innerWidth < 1100 && S.activeDrawer) closeRightPanels(null);
  var ch = chId ? S.channels.get(chId) : null;
  if (ch) {
    if (parentId) {
      if (S.thread && S.thread.channel === ch.id && S.thread.root === parentId && S.thread.loaded) {
        var existingReply = $("thread-body").querySelector('.msg[data-id="' + msgId + '"]');
        if (existingReply) {
          openChannel(ch);
          flashCard(existingReply);
          return;
        }
      }
    } else if (ch.loaded && ch.pane) {
      var existing = ch.pane.querySelector('.msg[data-id="' + msgId + '"]');
      if (existing) {
        openChannel(ch);
        history.replaceState(null, "", hashFor(ch));
        flashCard(existing);
        return;
      }
    }
  }
  wsSend("messageContext", { id: msgId, half: 25 });
}

function onMessageContext(ev) {
  if (ev.unavailable) {
    toast("That message is no longer available", "error");
    return;
  }
  var ch = S.channels.get(ev.channel);
  if (!ch) {
    toast("You don't have access to that conversation", "error");
    return;
  }
  indexMessages((ev.root ? [ev.root] : []).concat(ev.messages || []), ch);
  if (ev.parent) {
    openChannel(ch);
    openThread(ch, ev.parent, { skipLoad: true, forceReload: true });
    var t = S.thread;
    t.loading = false;
    t.more = !!ev.moreBefore;
    t.moreAfter = !!ev.moreAfter;
    t.loaded = true;
    var tbody = $("thread-body");
    var tlist = tbody.querySelector(".thread-replies");
    if (ev.root) {
      var rootWrap = tbody.querySelector(".thread-root");
      rootWrap.innerHTML = "";
      rootWrap.appendChild(buildMessage(ev.root, ch, "root"));
      t.followers = ev.root.followers || [];
      var rn = ev.root.replies || 0;
      tbody.querySelector(".thread-sep").innerHTML = "<span>" + rn + (rn === 1 ? " reply" : " replies") + "</span>";
      renderFollow();
    }
    var rcards = (ev.messages || []).map(function (m) { return buildMessage(m, ch, "reply"); });
    tlist.innerHTML = "";
    rcards.forEach(function (c) { tlist.appendChild(c); });
    regroup(tlist);
    history.replaceState(null, "", hashFor(ch, ev.parent));
    var rtarget = tbody.querySelector('.msg[data-id="' + ev.target + '"]');
    var settleReply = function () { flashCard(rtarget); };
    settleReply();
    Promise.all(rcards.map(function (c) { return c._rendered; })).then(settleReply);
    return;
  }

  openChannel(ch, { skipLoad: true });
  closeThreadPanel();
  ch.loading = false;
  ch.loadingAfter = false;
  ch.more = !!ev.moreBefore;
  ch.moreAfter = !!ev.moreAfter;
  ch.loaded = true;
  var pane = paneFor(ch);
  var list = pane.querySelector(".msgs");
  var start = pane.querySelector(".pane-start");
  start.hidden = ch.more;
  start.innerHTML = startText(ch);
  var cards = (ev.messages || []).map(function (m) { return buildMessage(m, ch, "channel"); });
  list.innerHTML = "";
  cards.forEach(function (c) { list.appendChild(c); });
  regroup(list);
  $("new-below").hidden = !ch.moreAfter;
  history.replaceState(null, "", hashFor(ch));
  var target = list.querySelector('.msg[data-id="' + ev.target + '"]');
  var settle = function () { flashCard(target); };
  settle();
  Promise.all(cards.map(function (c) { return c._rendered; })).then(settle);
}

function loadHistoryAfter(ch) {
  if (!ch || !ch.moreAfter || ch.loadingAfter || !ch.pane) return;
  var msgs = ch.pane.querySelectorAll(".msgs .msg");
  var last = msgs[msgs.length - 1];
  if (!last) return;
  ch.loadingAfter = true;
  if (!wsSend("historyAfter", { channel: ch.id, after: Number(last.dataset.id), limit: S.pageSize })) ch.loadingAfter = false;
}

function loadNewerThread() {
  var th = S.thread;
  if (!th || !th.moreAfter || th.loadingAfter) return;
  var msgs = $("thread-body").querySelectorAll(".thread-replies .msg");
  var last = msgs[msgs.length - 1];
  if (!last) return;
  th.loadingAfter = true;
  if (!wsSend("historyAfter", { channel: th.channel, parent: th.root, after: Number(last.dataset.id), limit: S.pageSize })) th.loadingAfter = false;
}

function onHistoryAfter(ev) {
  var ch = S.channels.get(ev.channel);
  if (!ch) return;
  indexMessages(ev.messages || [], ch);
  if (ev.parent) {
    var t = S.thread;
    if (!t || t.channel !== ch.id || t.root !== ev.parent) return;
    t.loadingAfter = false;
    t.moreAfter = !!ev.more;
    var list = $("thread-body").querySelector(".thread-replies");
    (ev.messages || []).forEach(function (m) {
      if (!list.querySelector('.msg[data-id="' + m.id + '"]')) list.appendChild(buildMessage(m, ch, "reply"));
    });
    regroup(list);
    return;
  }
  ch.loadingAfter = false;
  ch.moreAfter = !!ev.more;
  var pane = paneFor(ch);
  var clist = pane.querySelector(".msgs");
  (ev.messages || []).forEach(function (m) {
    if (!clist.querySelector('.msg[data-id="' + m.id + '"]')) clist.appendChild(buildMessage(m, ch, "channel"));
  });
  regroup(clist);
  if (!ch.moreAfter && S.current === ch.id && atBottom(pane)) $("new-below").hidden = true;
}

// ── Inline Jump-Mark Reference Cards (Phase 1.1) ────────────────────────────

function fetchRefMessage(id) {
  id = Number(id);
  if (!id) return Promise.resolve({ unavailable: true });
  if (S.refCache.has(id)) return S.refCache.get(id);
  var p = new Promise(function (resolve) {
    var list = S.refPending.get(id);
    if (!list) {
      list = [];
      S.refPending.set(id, list);
      if (!ws || ws.readyState !== WebSocket.OPEN) {
        S.refPending.delete(id);
        resolve({ unavailable: true });
        return;
      }
      ws.send(JSON.stringify({ type: "getMessage", content: { id: id } }));
      setTimeout(function () {
        var waiters = S.refPending.get(id);
        if (!waiters) return;
        S.refPending.delete(id);
        waiters.forEach(function (fn) { fn({ unavailable: true }); });
      }, 8000);
    }
    list.push(resolve);
  });
  S.refCache.set(id, p);
  return p;
}

function onRefMessage(ev) {
  var waiters = S.refPending.get(ev.id);
  if (!waiters) return;
  S.refPending.delete(ev.id);
  var res = ev.unavailable || !ev.message ? { unavailable: true } : { message: ev.message };
  if (res.unavailable) S.refCache.delete(ev.id);
  waiters.forEach(function (fn) { fn(res); });
}

function renderRefs(card, plainText) {
  var box = card.querySelector(".msg-refs");
  if (!box) return;
  if (!window.HytteRefs || !plainText) {
    box.innerHTML = "";
    return;
  }
  var refs = HytteRefs.extractPermalinks(plainText, location.origin);
  var selfId = Number(card.dataset.id);
  refs = refs.filter(function (r) { return r.id !== selfId; });
  if (!refs.length) {
    box.innerHTML = "";
    return;
  }
  var seq = (box._seq || 0) + 1;
  box._seq = seq;
  box.innerHTML = "";
  refs.forEach(function (ref) {
    var holder = el("div", "msg-ref msg-ref-loading");
    holder.textContent = "Loading referenced message…";
    box.appendChild(holder);
    fetchRefMessage(ref.id).then(function (res) {
      if (box._seq !== seq) return;
      if (res.unavailable || !res.message) {
        holder.className = "msg-ref msg-ref-unavail";
        holder.textContent = "Referenced message unavailable";
        return;
      }
      var m = res.message;
      var ch = S.channels.get(m.channel);
      if (!ch) {
        holder.className = "msg-ref msg-ref-unavail";
        holder.textContent = "Referenced message unavailable";
        return;
      }
      return openMessage(m, ch).then(function (dec) {
        if (box._seq !== seq) return;
        holder.className = "msg-ref";
        holder.innerHTML = "";
        var head = el("div", "msg-ref-head");
        var who = el("span", "msg-ref-author");
        who.innerHTML = avatarHTML(m.author, "avatar-xs") + "<b>" + esc(displayName(m.author)) + "</b>";
        head.appendChild(who);
        head.appendChild(el("span", "msg-ref-where", channelLabel(ch) + (m.parent ? " · thread" : "")));
        if (m.ts) {
          var ts = el("span", "msg-ref-time", fmtDay(m.ts) + " " + fmtTime(m.ts));
          ts.title = fmtFull(m.ts);
          head.appendChild(ts);
        }
        var jump = el("button", "btn btn-sm btn-ghost msg-ref-jump", "Jump →");
        jump.type = "button";
        jump.dataset.act = "jump-ref";
        jump.dataset.channel = String(m.channel);
        jump.dataset.parent = String(m.parent || 0);
        jump.dataset.id = String(m.id);
        head.appendChild(jump);
        holder.appendChild(head);

        var snip = el("div", "msg-ref-text");
        if (dec.error) {
          snip.classList.add("muted");
          snip.textContent = dec.error === "nokey"
            ? "🔒 Encrypted message (key not on this device)"
            : "⚠ Referenced message can't be decrypted";
        } else {
          var preview = window.NotifyRules ? NotifyRules.preview(dec.text, 240) : String(dec.text || "").slice(0, 240);
          if (preview) {
            snip.textContent = preview;
          } else if (dec.att && dec.att.length) {
            snip.classList.add("muted");
            snip.textContent = "📎 " + dec.att.length + (dec.att.length === 1 ? " attachment" : " attachments");
          } else {
            snip.classList.add("muted");
            snip.textContent = "(empty message)";
          }
          if (preview && dec.att && dec.att.length) {
            var attNote = el("span", "msg-ref-att", " · 📎 " + dec.att.length);
            snip.appendChild(attNote);
          }
        }
        holder.appendChild(snip);
        paintAvatars(holder);
      });
    });
  });
}

// ── User groups (1.3) ────────────────────────────────────────────────────────
//
// Public on the server (handle, name, members), like the people list. A
// mention of a group is a mention of each member who is in the
// conversation; the reader's browser decides, as for any mention.

var GROUP_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M17 21v-2a4 4 0 00-4-4H5a4 4 0 00-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M23 21v-2a4 4 0 00-3-3.87"/><path d="M16 3.13a4 4 0 010 7.75"/></svg>';

function setGroups(list) {
  if (!window.HytteGroups) return;
  S.groups = list.map(HytteGroups.normalize).filter(Boolean).sort(function (a, b) { return a.handle.localeCompare(b.handle); });
  S.groupIndex = HytteGroups.index(S.groups);
  S.myGroups = Object.create(null);
  HytteGroups.mine(S.groups, S.me).forEach(function (h) { S.myGroups[h.toLowerCase()] = true; });
}

function groupByHandle(name) { return (S.groupIndex && S.groupIndex[String(name).toLowerCase()]) || null; }
function groupByID(id) { return (S.groups || []).filter(function (g) { return g.id === id; })[0] || null; }
function canCreateGroup() { return S.policy.groups === "everyone" || S.admin; }
function canManageGroup(g) { return !!g && (S.admin || g.createdBy === S.me); }

function onGroup(ev) {
  var g = window.HytteGroups && HytteGroups.normalize(ev.group);
  if (!g) return;
  setGroups((S.groups || []).filter(function (x) { return x.id !== g.id; }).concat([g]));
  groupsChanged();
}

function onGroupRemoved(ev) {
  setGroups((S.groups || []).filter(function (x) { return x.id !== ev.id; }));
  groupsChanged();
}

// groupsChanged refreshes an open groups list (dialog or admin tab).
function groupsChanged() {
  var box = document.querySelector("#dialog-body .groups-list");
  if (box) box.outerHTML = groupsListHTML();
}

function groupCountLabel(n, mine) {
  if (!mine) return n + (n === 1 ? " member" : " members");
  return n === 1 ? "just you" : "you + " + (n - 1) + (n === 2 ? " other" : " others");
}

function groupsListHTML() {
  var gs = S.groups || [];
  var rows = gs.length
    ? gs.map(function (g) {
      var mine = S.myGroups[g.handle.toLowerCase()];
      return '<button type="button" class="group-row" data-act="group-card" data-id="' + g.id + '">' +
        '<span class="group-icon">' + GROUP_SVG + "</span>" +
        '<span class="group-row-main"><b>@' + esc(g.handle) + "</b> " + esc(g.name) +
        (g.description ? '<small class="group-row-desc">' + esc(g.description) + "</small>" : "") + "</span>" +
        '<span class="group-row-count">' + groupCountLabel(g.members.length, mine) + "</span></button>";
    }).join("")
    : '<p class="modal-note">No user groups yet. A group gets a handle like <b>@backend</b> that mentions all its members at once.</p>';
  var foot = canCreateGroup()
    ? '<div class="groups-foot"><button type="button" class="btn btn-accent" data-act="new-group">New group</button></div>'
    : '<p class="modal-note">Only admins can create user groups on this server.</p>';
  return '<div class="groups-list">' + rows + foot + "</div>";
}

function openGroupsDialog() {
  closeMenus();
  dialog("User groups", groupsListHTML(), null);
}

function showGroupCard(id) {
  var g = groupByID(id);
  if (!g) return;
  var member = !!S.myGroups[g.handle.toLowerCase()];
  var people = g.members.length
    ? '<div class="group-members">' + g.members.map(function (n) {
      return '<button type="button" class="group-member" data-act="user-card" data-user="' + esc(n) + '">' +
        avatarHTML(n, "avatar-xs") + presenceDot(n) + "<span>" + esc(displayName(n)) + "</span></button>";
    }).join("") + "</div>"
    : '<p class="modal-note">Nobody is in this group yet.</p>';
  var acts = '<div class="user-card-actions">' +
    (g.members.length ? '<button type="button" class="btn" data-act="mention-group" data-handle="' + esc(g.handle) + '">Mention</button>' : "") +
    (member ? '<button type="button" class="btn" data-act="leave-group" data-id="' + g.id + '">Leave</button>' : "") +
    (canManageGroup(g)
      ? '<button type="button" class="btn danger" data-act="delete-group" data-id="' + g.id + '">Delete</button>' +
        '<button type="button" class="btn btn-accent" data-act="edit-group" data-id="' + g.id + '">Edit</button>'
      : "") + "</div>";
  var html = '<div class="group-card"><span class="group-icon group-icon-lg">' + GROUP_SVG + "</span>" +
    '<div><div class="user-card-name">' + esc(g.name) + '</div><div class="auth-mono">@' + esc(g.handle) + "</div></div></div>" +
    (g.description ? '<p class="group-desc">' + esc(g.description) + "</p>" : "") +
    '<p class="modal-note">' + g.members.length + (g.members.length === 1 ? " member" : " members") +
    (g.createdBy ? " · created by " + esc(displayName(g.createdBy)) : "") +
    ". Mentioning @" + esc(g.handle) + " notifies its members who are in the conversation.</p>" + people + acts;
  dialog(g.name, html, null);
  paintAvatars($("dialog-body"));
}

// editGroup creates (id 0) or edits a group.
function editGroup(id) {
  var g = id ? groupByID(id) : null;
  if (id && !g) return;
  var people = Array.from(S.users.keys()).sort(function (a, b) { return displayName(a).localeCompare(displayName(b)); });
  var html = (g ? "" : '<label class="auth-field"><span>Handle</span><input class="auth-input" name="handle" maxlength="32" placeholder="backend" autocomplete="off" spellcheck="false"></label>') +
    '<label class="auth-field"><span>Name</span><input class="auth-input" name="name" maxlength="64" placeholder="Backend team" value="' + esc(g ? g.name : "") + '"></label>' +
    '<label class="auth-field"><span>Description (optional)</span><input class="auth-input" name="description" maxlength="250" value="' + esc(g ? g.description : "") + '"></label>' +
    '<div class="auth-field"><span>Members</span>' + peopleChecklist(people, g ? g.members : [S.me], "member") + "</div>";
  dialog(g ? "Edit @" + g.handle : "New user group", html, g ? "Save" : "Create group").then(function (f) {
    if (!f) return;
    var name = f.name.value.trim(), description = f.description.value.trim();
    var members = checkedValues(f, "member");
    if (!name) return toast("Give the group a name", "warn");
    if (!g) {
      var handle = f.handle.value.trim().replace(/^@/, "");
      var bad = HytteGroups.checkHandle(handle, function (h) { return !!knownMention(h) || !!groupByHandle(h); });
      if (bad) return toast(bad, "warn");
      wsSend("createGroup", { handle: handle, name: name, description: description, members: members });
      return;
    }
    if (name !== g.name || description !== g.description) wsSend("updateGroup", { id: g.id, name: name, description: description });
    var diff = HytteGroups.memberDiff(g.members, members);
    if (diff.add.length || diff.remove.length) wsSend("groupMembers", { id: g.id, add: diff.add, remove: diff.remove });
  });
  paintAvatars($("dialog-body"));
  var hi = document.querySelector('#dialog-body input[name="handle"]');
  if (hi) hi.focus();
}

function mentionGroup(handle) {
  closeModals();
  var comp = $("composer-main") && $("composer-main").querySelector(".composer");
  comp = comp && comp._composer;
  if (!comp) return;
  var v = comp.input.value;
  comp.input.value = v + (v && !/\s$/.test(v) ? " " : "") + "@" + handle + " ";
  autosize(comp.input);
  comp.input.focus();
}

// ── Bot slash commands & buttons (1.3) ──────────────────────────────────────
//
// A command or a click is sealed to the bot's identity key and signed with
// ours (E2E.sealTo); the server relays it without storing it. Bots answer
// with a normal message, which may carry buttons, or an ephemeral reply
// sealed to us, shown above the composer until dismissed or reloaded.

var BOT_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14" aria-hidden="true"><rect x="4" y="8" width="16" height="12" rx="2"/><path d="M12 8V4"/><circle cx="12" cy="3" r="1"/><circle cx="9" cy="14" r="1"/><circle cx="15" cy="14" r="1"/></svg>';

function setBotCommands(map) {
  var out = Object.create(null);
  if (map && typeof map === "object") {
    Object.keys(map).forEach(function (bot) { if (Array.isArray(map[bot])) out[bot] = map[bot]; });
  }
  S.botCommands = out;
}

function onBotCommands(ev) {
  if (!ev || typeof ev.bot !== "string") return;
  var next = Object.assign(Object.create(null), S.botCommands || {});
  if (Array.isArray(ev.commands) && ev.commands.length) next[ev.bot] = ev.commands;
  else delete next[ev.bot];
  S.botCommands = next;
}

// botsHere: bots in ch that hold its key (not waiting for approval, H-1).
function botsHere(ch) {
  return channelMemberNames(ch).filter(function (n) {
    if (!isBotUser(n)) return false;
    var k = currentKeyOf(n);
    return !!k && !hasKeyRequest(ch.id, k.id);
  });
}

function builtinCommands() {
  return metaFlag("giphy-enabled") ? ["poll", "giphy"] : ["poll"];
}

function commandsHere(ch) {
  return window.HytteBotCmd && ch ? HytteBotCmd.index(S.botCommands || {}, botsHere(ch), builtinCommands()) : [];
}

// slashSuggestions: "/…" typed at the start of the composer.
function slashSuggestions(comp) {
  var input = comp.input;
  if (input.selectionStart !== input.selectionEnd || !window.HytteBotCmd) return null;
  var m = /^\/([a-z0-9_@.-]*)$/i.exec(input.value.slice(0, input.selectionStart));
  var t = m && composerTarget(comp);
  if (!t || comp.editingId !== null) return null;
  var q = m[1].toLowerCase();
  var out = [];
  builtinCommands().forEach(function (b) {
    if (b.indexOf(q) === 0) {
      out.push({ insert: "/" + b + " ", label: "/" + b + (b === "giphy" ? " <search>" : " <question>"),
        note: b === "poll" ? "Create an encrypted poll" : "Search for a GIF", icon: '<span class="chat-suggest-emoji">/</span>' });
    }
  });
  HytteBotCmd.suggest(q, commandsHere(t.ch)).forEach(function (c) {
    out.push({
      insert: c.label + " ", label: c.label + (c.usage ? " " + c.usage : ""),
      note: (c.description ? c.description + " · " : "") + c.bot,
      icon: '<span class="chat-suggest-emoji">' + BOT_SVG + "</span>",
    });
  });
  return out.length ? out.slice(0, 8) : null;
}

// trustedKeyOf: name's current identity key, if pinned and approved here.
function trustedKeyOf(name) {
  var k = currentKeyOf(name);
  var owner = k && S.keyOwner.get(k.id);
  return k && owner && owner.name === name && keyTrusted(k.id) ? k : null;
}

function sealToUser(name, context, body) {
  if (!S.ident) return Promise.reject(new Error("Unlock your keys first"));
  var k = trustedKeyOf(name);
  if (!k) return Promise.reject(new Error(name + "'s identity key isn't approved on this device: check it in their profile first"));
  return E2E.sealTo({ sign: S.ident.sign, keyId: S.ident.keyId }, k.dh, k.id, context, body);
}

function runBotCommand(comp, t, cmd, args) {
  comp.sending = true;
  sealToUser(cmd.bot, "bot-command", HytteBotCmd.commandBody(cmd.name, args, t.ch.id, t.parent, Date.now()))
    .then(function (sealed) {
      if (!wsSend("botCommand", { bot: cmd.bot, channel: t.ch.id, parent: t.parent || 0, sealed: sealed })) {
        throw new Error("Not connected — try again in a moment");
      }
      clearComposerAfterSend(comp, t);
      addEphemeral({ channel: t.ch.id, parent: t.parent || 0, from: cmd.bot, mine: true,
        text: "/" + cmd.name + (args ? " " + args : "") });
    })
    .catch(function (err) { toast(err.message, "error"); })
    .then(function () { comp.sending = false; });
}

// Ephemeral replies: in memory only, newest last, a few per conversation.
var ephemeralSeq = 0;
function addEphemeral(e) {
  e.id = ++ephemeralSeq;
  e.ts = Date.now();
  S.ephemerals = (S.ephemerals || []).concat([e]);
  var same = S.ephemerals.filter(function (x) { return x.channel === e.channel && x.parent === e.parent; });
  if (same.length > 5) {
    var drop = same[0];
    S.ephemerals = S.ephemerals.filter(function (x) { return x !== drop; });
  }
  updateEphemerals();
}

function dismissEphemeral(id) {
  S.ephemerals = (S.ephemerals || []).filter(function (x) { return x.id !== id; });
  updateEphemerals();
}

function updateEphemerals() {
  document.querySelectorAll(".composer").forEach(function (root) {
    var comp = root._composer, box = root.querySelector(".chat-ephemeral");
    if (!comp || !box) return;
    var t = composerTarget(comp);
    var list = t ? (S.ephemerals || []).filter(function (e) { return e.channel === t.ch.id && e.parent === (t.parent || 0); }) : [];
    box.hidden = !list.length;
    box.innerHTML = list.map(function (e) {
      return '<div class="ephemeral" data-id="' + e.id + '">' +
        '<div class="ephemeral-head">' + BOT_SVG + " " +
        (e.mine ? "You sent a command to <b>" + esc(e.from) + "</b>" : "<b>" + esc(e.from) + "</b>" + botBadgeHTML(e.from)) +
        ' <span class="ephemeral-note">· Only visible to you</span>' +
        '<button type="button" class="btn btn-sm btn-ghost" data-act="dismiss-ephemeral" data-id="' + e.id + '">Dismiss</button></div>' +
        '<div class="ephemeral-body"></div></div>';
    }).join("");
    list.forEach(function (e) {
      var body = box.querySelector('.ephemeral[data-id="' + e.id + '"] .ephemeral-body');
      if (!body) return;
      if (e.mine) body.innerHTML = "<code>" + esc(e.text) + "</code>";
      else renderMarkdown(body, e.text, {});
    });
  });
}

function onBotEphemeral(ev) {
  if (!ev || !S.ident || typeof ev.sealed !== "string" || !isBotUser(ev.from) || !window.HytteBotCmd) return;
  E2E.openSealed(S.ident.dh, S.ident.keyId, "bot-ephemeral", ev.sealed).then(function (n) {
    var k = trustedKeyOf(ev.from);
    var owner = k && S.keyOwner.get(k.id);
    if (!k || k.id !== n.senderKey) return false;
    return n.verify(owner.sign).then(function (ok) {
      var text = ok ? HytteBotCmd.ephemeral(n.body, ev, Date.now()) : null;
      if (text === null) return;
      addEphemeral({ channel: ev.channel, parent: ev.parent || 0, from: ev.from, text: text });
    });
  }).catch(function () { /* not for us, or tampered: ignore */ });
}

// renderBotUI: buttons and a select under a verified bot message.
function renderBotUI(card, bodyEl, r) {
  var box = card.querySelector(".msg-botui");
  var msg = card._msg;
  var ui = r && !r.error && r.verified && r.ui && msg && isBotUser(msg.author) && window.HytteBotCmd
    ? HytteBotCmd.layout(r.ui) : null;
  if (!ui) {
    if (box) box.remove();
    return;
  }
  if (!box) {
    box = document.createElement("div");
    box.className = "msg-botui";
    bodyEl.insertAdjacentElement("afterend", box);
  }
  box._ui = ui;
  box.innerHTML = ui.rows.map(function (row, ri) {
    return '<div class="botui-row">' + row.map(function (b, bi) {
      return '<button type="button" class="btn btn-sm botui-btn botui-' + b.style + '" data-act="bot-ui" data-row="' + ri +
        '" data-i="' + bi + '">' + esc(b.label) + "</button>";
    }).join("") + "</div>";
  }).join("") + (ui.select
    ? '<select class="botui-select" aria-label="' + esc(ui.select.placeholder) + '"><option value="" selected disabled>' +
      esc(ui.select.placeholder) + "</option>" + ui.select.options.map(function (o, i) {
        return '<option value="' + i + '">' + esc(o.label) + "</option>";
      }).join("") + "</select>"
    : "");
  var sel = box.querySelector(".botui-select");
  if (sel) {
    sel.addEventListener("change", function () {
      var o = ui.select.options[Number(sel.value)];
      if (o) botInteract(card, ui.select.id, o.value, sel);
    });
  }
}

function clickBotButton(el) {
  var card = el.closest(".msg"), box = el.closest(".msg-botui");
  var b = box && box._ui && (box._ui.rows[Number(el.dataset.row)] || [])[Number(el.dataset.i)];
  if (!card || !b) return;
  var go = b.confirm ? confirmDialog(b.label + "?", b.confirm, b.label) : Promise.resolve(true);
  go.then(function (ok) { if (ok) botInteract(card, b.id, "", el); });
}

function botInteract(card, action, value, el) {
  var msg = card._msg;
  if (!msg || !msg.id) return;
  if (!wsOnline()) {
    toast("Not connected — try again in a moment", "error");
    return;
  }
  if (el) {
    el.disabled = true;
    setTimeout(function () { el.disabled = false; }, 1500);
  }
  sealToUser(msg.author, "bot-interaction", HytteBotCmd.interactionBody(msg.id, action, value, msg.channel, Date.now()))
    .then(function (sealed) { wsSend("botInteraction", { message: msg.id, sealed: sealed }); })
    .catch(function (err) { toast(err.message, "error"); });
}

// ── Scheduled send (1.3) ─────────────────────────────────────────────────────
//
// The message is encrypted when it is scheduled; the server posts the
// envelope at its time. These are this account's waiting messages, kept in
// sync between tabs by scheduledItem / scheduledRemoved events.

function scheduleWhen(ms) {
  var day = HytteScheduled.dayWord(ms, Date.now()) || new Date(ms).toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  return day + " at " + fmtTime(ms);
}

function onScheduledList(ev) {
  if (!window.HytteScheduled) return;
  S.scheduled = new Map();
  (ev.items || []).forEach(function (raw) {
    var it = HytteScheduled.normalize(raw);
    if (it) S.scheduled.set(it.id, it);
  });
  scheduledChanged();
  reencryptScheduled();
}

function onScheduledItem(ev) {
  if (!window.HytteScheduled) return;
  var it = HytteScheduled.normalize(ev.item);
  if (!it) return;
  S.scheduled.set(it.id, it);
  var w = S.schedWait;
  if (w && w.content === it.content) {
    S.schedWait = null;
    w.comp.sending = false;
    if (w.comp.input.value.trim() === w.txt) clearComposerAfterSend(w.comp, w.target);
    toast("Scheduled for " + scheduleWhen(it.sendAt), "success");
  }
  scheduledChanged();
  if (it.status === "reencrypt") reencryptScheduled();
}

function onScheduledRemoved(ev) {
  S.scheduled.delete(ev.id);
  scheduledChanged();
}

function scheduledChanged() {
  updateSidebarShortcuts();
  updateScheduledHints();
  if (S.activeDrawer === "scheduled") renderScheduledDrawer();
}

// updateScheduledHints shows "N scheduled messages" above each composer.
function updateScheduledHints() {
  updateEphemerals();
  if (!window.HytteScheduled) return;
  var items = Array.from(S.scheduled.values());
  document.querySelectorAll(".composer").forEach(function (root) {
    var comp = root._composer, bar = root.querySelector(".chat-scheduled");
    if (!comp || !bar) return;
    var t = composerTarget(comp);
    var n = t ? HytteScheduled.countFor(items, t.ch.id, t.parent) : 0;
    bar.hidden = n === 0;
    if (n) {
      bar.innerHTML = CLOCK_SVG + "<span>" + n + (n === 1 ? " scheduled message" : " scheduled messages") + "</span>" +
        '<button type="button" class="btn btn-sm btn-ghost" data-act="open-scheduled">View</button>';
    }
  });
}

function clearComposerAfterSend(comp, t) {
  comp.input.value = "";
  clearComposerDraft(t.ch.id, t.parent);
  autosize(comp.input);
  clearQuote(comp);
  comp.pending = [];
  renderAttachments(comp);
  resetPreviews(comp);
  comp.input.focus();
}

// pickSendTime asks when to send: presets or a custom date and time.
// Resolves with unix ms, or null if cancelled.
function pickSendTime(title, current) {
  var now = Date.now();
  var presets = HytteScheduled.presets(now);
  var custom = HytteScheduled.toLocalInput(current || presets[1].at);
  var html = '<div class="fwd-list sched-presets" role="radiogroup" aria-label="When">' +
    presets.map(function (p, i) {
      return '<label class="fwd-option"><input type="radio" name="when" value="' + p.at + '"' + (i === 0 && !current ? " checked" : "") + "> " +
        esc(p.label) + ' <span class="muted">' + esc(scheduleWhen(p.at)) + "</span></label>";
    }).join("") +
    '<label class="fwd-option"><input type="radio" name="when" value="custom"' + (current ? " checked" : "") + "> Pick a date and time</label>" +
    "</div>" +
    '<label class="auth-field"><span>Date and time</span><input class="auth-input" type="datetime-local" name="at" value="' + esc(custom) + '"' +
    ' min="' + esc(HytteScheduled.toLocalInput(now)) + '" max="' + esc(HytteScheduled.toLocalInput(now + HytteScheduled.MAX_AHEAD)) + '"></label>';
  var p = dialog(title, html, "Schedule").then(function (f) {
    if (!f) return null;
    var sel = f.querySelector('input[name="when"]:checked');
    var when = !sel || sel.value === "custom" ? HytteScheduled.fromLocalInput(f.at.value) : Number(sel.value);
    var err = HytteScheduled.check(when, Date.now());
    if (err) { toast(err, "warn"); return null; }
    return when;
  });
  var at = document.querySelector('#dialog-body input[name="at"]');
  if (at) at.addEventListener("input", function () {
    var c = document.querySelector('#dialog-body input[name="when"][value="custom"]');
    if (c) c.checked = true;
  });
  return p;
}

function scheduleFromComposer(comp) {
  if (!window.HytteScheduled || comp.sending) return;
  var t = composerTarget(comp);
  if (!t) return;
  if (comp.editingId !== null) return toast("Finish editing first", "warn");
  if (!wsOnline() || !S.helloSeen) return toast("Not connected — try again in a moment", "error");
  if (comp.pending.some(function (a) { return a.uploading; })) return toast("Still encrypting and uploading a file…", "warn");
  var txt = comp.input.value.trim();
  if (!comp.pending.length && (giphyCommand(txt) !== null || (window.HyttePolls && HyttePolls.parsePollCommand(txt)))) {
    return toast("GIFs and polls can't be scheduled", "warn");
  }
  var payload = composePayload(comp, txt);
  if (!payload.t && !payload.a.length) return toast("Write a message to schedule first", "warn");
  closeSuggest(comp);
  pickSendTime("Schedule message").then(function (when) {
    if (!when) return;
    if (payload.a.length && HytteScheduled.attachmentRisk(t.ch.retentionSeconds || 0, when, Date.now())) {
      toast("Messages here disappear: files can only be scheduled within that time", "warn");
      return;
    }
    comp.sending = true;
    return payloadExtras(comp, payload.t, {})
      .then(function (extra) { return sealFor(t.ch, t.parent, Object.assign(payload, extra)); })
      .then(function (content) {
        S.schedWait = { content: content, comp: comp, txt: txt, target: t };
        if (!wsSend("scheduleMessage", { channel: t.ch.id, parent: t.parent, content: content, sendAt: when })) {
          S.schedWait = null;
          comp.sending = false;
        }
      });
  }).catch(function (err) {
    comp.sending = false;
    if (err && err.message) toast(err.message, "error");
  });
}

// openScheduled decrypts one of this account's scheduled messages. Only an
// envelope this identity signed counts: the server must not be able to
// hand us someone else's message to edit or re-sign as ours.
function openScheduled(it) {
  var ch = S.channels.get(it.channel);
  var env = E2E.parseEnvelope(it.content);
  var me = S.ident && S.keyOwner.get(S.ident.keyId);
  if (!ch || !env || !me || env.k !== S.ident.keyId) return Promise.resolve(null);
  return keyFor(ch.id, env.e).then(function (key) {
    if (!key) return null;
    return E2E.decryptMessage({ content: it.content, key: key, channel: ch.id, parent: it.parent, signPub: me.sign })
      .then(function (r) { return r.verified ? { payload: r.payload || {}, epoch: env.e } : null; }, function () { return null; });
  });
}

// reencryptScheduled encrypts waiting messages again for their
// conversation's current key: the server asked (the key changed when it
// was due), or this browser sees a newer key than the one used.
var schedReencrypting = new Set();
function reencryptScheduled() {
  if (!window.HytteScheduled || !S.ident) return;
  S.scheduled.forEach(function (it) {
    var ch = S.channels.get(it.channel);
    var env = E2E.parseEnvelope(it.content);
    if (!ch || !env || !HytteScheduled.needsReencrypt(it, env.e, ch)) return;
    var tag = it.id + ":" + it.content.length + ":" + it.content.slice(-16);
    if (schedReencrypting.has(tag)) return;
    schedReencrypting.add(tag);
    var late = it.status === "reencrypt" && it.sendAt <= Date.now();
    openScheduled(it).then(function (opened) {
      if (!opened) {
        it.stuck = true;
        if (S.activeDrawer === "scheduled") renderScheduledDrawer();
        return;
      }
      return sealFor(ch, it.parent, opened.payload).then(function (content) {
        if (wsSend("editScheduled", { id: it.id, content: content }) && late) {
          toast("Sending a scheduled message late because the conversation key changed", "warn");
        }
      });
    }).catch(function () {
      schedReencrypting.delete(tag); // try again with the next key update
    });
  });
}

function openScheduledDrawer() {
  closeRightPanels("scheduled");
  $("scheduled-panel").hidden = false;
  renderScheduledDrawer();
}

function renderScheduledDrawer() {
  var box = $("scheduled-list");
  var items = HytteScheduled.sorted(Array.from(S.scheduled.values()));
  if (!items.length) {
    box.innerHTML = '<p class="drawer-empty">Nothing scheduled. Use the clock button next to Send to send a message later.</p>';
    return;
  }
  Promise.all(items.map(function (it) { return openScheduled(it).then(function (o) { return { it: it, opened: o }; }); })).then(function (rows) {
    if (S.activeDrawer !== "scheduled") return;
    box.innerHTML = "";
    rows.forEach(function (row) {
      var it = row.it, ch = S.channels.get(it.channel);
      var card = el("div", "drawer-card sched-card sched-" + it.status);
      card.dataset.id = String(it.id);
      var head = el("div", "drawer-card-head");
      head.innerHTML = '<span class="drawer-card-who"><b>' + esc(ch ? channelLabel(ch) : "Conversation unavailable") + "</b>" +
        '<span class="drawer-card-meta">' + (it.parent ? "in a thread" : "") + "</span></span>" +
        '<span class="drawer-card-time" title="' + esc(fmtFull(it.sendAt)) + '">' + esc(scheduleWhen(it.sendAt)) + "</span>";
      card.appendChild(head);
      var state = "";
      if (it.status === "failed") state = "⚠ Not sent: " + (it.error || "it can't be sent any more");
      else if (it.status === "reencrypt" || it.stuck) {
        state = row.opened ? "Waiting for the new conversation key…" : "⚠ Can't be re-encrypted on this device: the conversation key changed";
      }
      if (state) card.appendChild(el("div", "sched-state", state));
      var body = el("div", "drawer-card-body");
      if (!row.opened) {
        body.classList.add("muted");
        body.textContent = "🔒 Can't be opened on this device";
      } else {
        var p = row.opened.payload, text = typeof p.t === "string" ? p.t : "";
        var preview = window.NotifyRules ? NotifyRules.preview(text, 280) : text.slice(0, 280);
        var files = Array.isArray(p.a) ? p.a.length : 0;
        body.textContent = preview || (files ? "📎 " + files + " attachment(s)" : "(empty message)");
      }
      card.appendChild(body);
      var foot = el("div", "drawer-card-foot");
      var btn = function (act, label, cls) {
        var b = el("button", "btn btn-sm " + (cls || "btn-ghost"), label);
        b.type = "button";
        b.dataset.act = act;
        b.dataset.id = String(it.id);
        foot.appendChild(b);
      };
      if (ch && it.status !== "reencrypt") btn("sched-send-now", "Send now");
      if (ch) btn("sched-reschedule", "Reschedule…");
      if (ch && row.opened && it.status !== "reencrypt") btn("sched-edit", "Edit");
      btn("sched-cancel", it.status === "failed" ? "Delete" : "Cancel", "btn-ghost danger");
      card.appendChild(foot);
      box.appendChild(card);
    });
  });
}

function rescheduleItem(id) {
  var it = S.scheduled.get(id);
  if (!it) return;
  pickSendTime("Reschedule message", it.sendAt).then(function (when) {
    if (when) wsSend("rescheduleMessage", { id: id, sendAt: when });
  });
}

function editScheduledItem(id) {
  var it = S.scheduled.get(id);
  var ch = it && S.channels.get(it.channel);
  if (!ch) return;
  openScheduled(it).then(function (opened) {
    if (!opened) return toast("This message can't be opened on this device", "error");
    var p = opened.payload;
    var text = typeof p.t === "string" ? p.t : "";
    return dialog("Edit scheduled message",
      '<label class="auth-field"><span>Message</span><textarea class="auth-input sched-edit-text" name="text" rows="5">' + esc(text) + "</textarea></label>", "Save")
      .then(function (f) {
        if (!f) return;
        var txt = f.text.value.trim();
        var files = Array.isArray(p.a) ? p.a : [];
        if (!txt && !files.length) return toast("A message can't be empty: cancel it instead", "warn");
        // Link previews belong to the old text: make new ones.
        return payloadExtras(null, txt, { imgs: p.i }).then(function (extra) {
          var next = Object.assign({}, p, { t: txt, a: files }, extra);
          if (!extra.p) delete next.p;
          if (!extra.i) delete next.i;
          return sealFor(ch, it.parent, next);
        }).then(function (content) { wsSend("editScheduled", { id: id, content: content }); });
      });
  }).catch(function (err) { if (err && err.message) toast(err.message, "error"); });
}

function cancelScheduledItem(id) {
  var it = S.scheduled.get(id);
  if (!it) return;
  var failed = it.status === "failed";
  confirmDialog(failed ? "Delete this message?" : "Cancel this scheduled message?",
    failed ? "It was never sent." : "It won't be sent, and can't be brought back.", failed ? "Delete" : "Cancel message")
    .then(function (ok) { if (ok) wsSend("cancelScheduled", { id: id }); });
}

// ── Sidebar sections & favourites (1.3) ──────────────────────────────────────
//
// The preferences are sealed to this account's identity key ("sidebar-prefs")
// and synced through the server with a version counter. Local changes are
// kept as operations: pending (not sent yet) and inflight (sent, waiting
// for the server's echo with our rid). A conflict means another device saved
// first: its version becomes the base and our operations are replayed on it.

var PREFS = { base: null, version: 0, loaded: false, pending: [], inflight: null, timer: null, queue: Promise.resolve() };

function prefsView() {
  if (!window.HyttePrefs) return null;
  var ops = (PREFS.inflight ? PREFS.inflight.ops : []).concat(PREFS.pending);
  return HyttePrefs.applyAll(PREFS.base || HyttePrefs.defaults(), ops);
}

function startPrefs() {
  if (!window.HyttePrefs) return;
  if (PREFS.inflight) {
    // Sent before the connection dropped, maybe never stored: send again.
    PREFS.pending = PREFS.inflight.ops.concat(PREFS.pending);
    PREFS.inflight = null;
  }
  PREFS.loaded = false;
  wsSend("getPrefs", {});
}

function openPrefs(data) {
  if (!data) return Promise.resolve(HyttePrefs.defaults());
  return unlockIdentity().then(function (id) {
    return E2E.openForSelf(id.dh, myPublicDH(), id.keyId, "sidebar-prefs", data);
  }).then(function (json) {
    return HyttePrefs.normalize(JSON.parse(json));
  }, function () {
    // Sealed for keys this account no longer has (a reset): start over;
    // the next change overwrites it.
    return HyttePrefs.defaults();
  });
}

function onPrefs(ev) {
  PREFS.queue = PREFS.queue.then(function () {
    if (PREFS.loaded && ev.version < PREFS.version) return;
    return openPrefs(ev.data).then(function (st) {
      PREFS.base = st;
      PREFS.version = ev.version;
      PREFS.loaded = true;
      if (PREFS.inflight && ev.rid && ev.rid === PREFS.inflight.rid) PREFS.inflight = null;
      renderSidebar();
      flushPrefs();
    });
  });
}

function onPrefsConflict(ev) {
  PREFS.queue = PREFS.queue.then(function () {
    if (!PREFS.inflight || ev.rid !== PREFS.inflight.rid) return;
    return openPrefs(ev.data).then(function (st) {
      PREFS.base = st;
      PREFS.version = ev.version;
      PREFS.pending = PREFS.inflight.ops.concat(PREFS.pending);
      PREFS.inflight = null;
      renderSidebar();
      flushPrefs();
    });
  });
}

function changePrefs(op) {
  if (!window.HyttePrefs) return;
  PREFS.pending.push(op);
  renderSidebar();
  clearTimeout(PREFS.timer);
  PREFS.timer = setTimeout(flushPrefs, 400);
}

function flushPrefs() {
  if (!PREFS.loaded || PREFS.inflight || !PREFS.pending.length) return;
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  var ops = PREFS.pending;
  PREFS.pending = [];
  var rid = Array.from(crypto.getRandomValues(new Uint8Array(8)), function (b) { return (b + 256).toString(16).slice(1); }).join("");
  PREFS.inflight = { rid: rid, ops: ops };
  var next = HyttePrefs.applyAll(PREFS.base, ops);
  var version = PREFS.version;
  unlockIdentity().then(function (id) {
    return E2E.sealForSelf(id.dh, myPublicDH(), id.keyId, "sidebar-prefs", JSON.stringify(next));
  }).then(function (data) {
    if (!PREFS.inflight || PREFS.inflight.rid !== rid) return;
    if (!ws || ws.readyState !== WebSocket.OPEN) throw new Error("offline");
    ws.send(JSON.stringify({ type: "setPrefs", content: { data: data, version: version, rid: rid } }));
  }).catch(function () {
    if (PREFS.inflight && PREFS.inflight.rid === rid) {
      PREFS.pending = ops.concat(PREFS.pending);
      PREFS.inflight = null;
    }
  });
}

function toggleFav(chId) {
  var inFav = HyttePrefs.sectionOf(prefsView(), chId) === HyttePrefs.FAV;
  changePrefs({ op: "place", ch: chId, to: inFav ? "" : HyttePrefs.FAV });
}

function newSectionID() {
  return HyttePrefs.newSectionID(crypto.getRandomValues(new Uint8Array(8)));
}

// pickSection asks which section a conversation goes to (or a new one).
function pickSection(chId) {
  var ch = S.channels.get(chId);
  if (!ch) return;
  var st = prefsView();
  var cur = HyttePrefs.sectionOf(st, chId);
  var opt = function (val, label, checked) {
    return '<label class="fwd-option"><input type="radio" name="sec" value="' + esc(val) + '"' + (checked ? " checked" : "") + "> " + label + "</label>";
  };
  var html = '<div class="fwd-list" role="radiogroup" aria-label="Sections">' +
    opt("", isDM(ch) ? "Direct messages (no section)" : "Channels (no section)", cur === "") +
    st.sections.map(function (s) { return opt(s.id, esc(s.name), cur === s.id); }).join("") +
    opt("+new", "New section…", false) + "</div>" +
    '<label class="auth-field"><span>New section name</span><input class="auth-input" name="newName" maxlength="40" placeholder="e.g. Projects"></label>';
  dialog("Move " + channelLabel(ch) + " to…", html, "Move").then(function (f) {
    if (!f) return;
    var sel = f.querySelector('input[name="sec"]:checked');
    var val = sel ? sel.value : "";
    var name = f.newName.value.trim();
    if (val === "+new" || (name && val === "")) {
      if (!name) return toast("Give the new section a name", "warn");
      if (st.sections.length - 1 >= HyttePrefs.MAX_SECTIONS) return toast("You have the most sections there can be", "warn");
      var id = newSectionID();
      changePrefs({ op: "addSection", id: id, name: name });
      val = id;
    }
    changePrefs({ op: "place", ch: chId, to: val });
  });
  var nameInput = document.querySelector('#dialog-body input[name="newName"]');
  if (nameInput) nameInput.addEventListener("input", function () {
    var n = document.querySelector('#dialog-body input[name="sec"][value="+new"]');
    if (n && nameInput.value.trim()) n.checked = true;
  });
}

function newSection() {
  if (prefsView().sections.length - 1 >= HyttePrefs.MAX_SECTIONS) return toast("You have the most sections there can be", "warn");
  dialog("New section", '<label class="auth-field"><span>Name</span><input class="auth-input" name="name" maxlength="40" placeholder="e.g. Projects"></label>', "Create")
    .then(function (f) { if (f && f.name.value.trim()) changePrefs({ op: "addSection", id: newSectionID(), name: f.name.value.trim() }); });
}

function renameSection(id) {
  var sec = prefsView().sections.filter(function (s) { return s.id === id; })[0];
  if (!sec) return;
  dialog("Rename section", '<label class="auth-field"><span>Name</span><input class="auth-input" name="name" maxlength="40" value="' + esc(sec.name) + '"></label>', "Rename")
    .then(function (f) { if (f && f.name.value.trim()) changePrefs({ op: "renameSection", id: id, name: f.name.value }); });
}

function deleteSection(id) {
  var sec = prefsView().sections.filter(function (s) { return s.id === id; })[0];
  if (!sec) return;
  confirmDialog("Delete " + sec.name + "?", "Its conversations go back to Channels and Direct messages. Nobody else is affected.", "Delete")
    .then(function (ok) { if (ok) changePrefs({ op: "deleteSection", id: id }); });
}

function moveSectionBy(id, delta) {
  var secs = prefsView().sections;
  var i = secs.map(function (s) { return s.id; }).indexOf(id);
  if (i > 0) changePrefs({ op: "moveSection", id: id, index: i + delta });
}

function showSideMenu(x, y, items, data) {
  var m = $("side-ctx-menu");
  closeMenus();
  m.dataset.ch = data.ch || "";
  m.dataset.sec = data.sec || "";
  m.innerHTML = items.map(function (it) {
    return '<button type="button" role="menuitem" data-act="side-ctx" data-what="' + it[0] + '"' + (it[2] ? ' class="' + it[2] + '"' : "") + "><span>" + esc(it[1]) + "</span></button>";
  }).join("");
  m.hidden = false;
  var r = m.getBoundingClientRect();
  m.style.left = Math.max(4, Math.min(x, window.innerWidth - r.width - 4)) + "px";
  m.style.top = Math.max(4, Math.min(y, window.innerHeight - r.height - 4)) + "px";
  var first = m.querySelector("button");
  if (first) first.focus();
}

function openSectionMenu(id, anchor, x, y) {
  var st = prefsView();
  var i = st.sections.map(function (s) { return s.id; }).indexOf(id);
  if (i <= 0) return;
  var sec = st.sections[i];
  var sorts = [["manual", "Sort: my order"], ["alpha", "Sort: A–Z"], ["recent", "Sort: recent activity"]];
  var items = [["sec-rename", "Rename…"]].concat(sorts.map(function (s) {
    return ["sec-sort-" + s[0], (sec.sort === s[0] ? "✓ " : "") + s[1]];
  }));
  if (i > 1) items.push(["sec-up", "Move up"]);
  if (i < st.sections.length - 1) items.push(["sec-down", "Move down"]);
  items.push(["sec-new", "New section…"]);
  items.push(["sec-delete", "Delete section", "danger"]);
  if (x === undefined) { var r = anchor.getBoundingClientRect(); x = r.left; y = r.bottom + 2; }
  showSideMenu(x, y, items, { sec: id });
}

document.addEventListener("contextmenu", function (e) {
  if (!window.HyttePrefs || !e.target.closest) return;
  var a = e.target.closest(".side-conv");
  if (!a) {
    // Elsewhere in the conversation list: a custom section gets its own
    // menu, anything else offers a new section.
    if (!e.target.closest("#side-convs")) return;
    e.preventDefault();
    var secEl = e.target.closest(".side-section");
    var key = secEl ? secEl.dataset.sec : "";
    if (key && key !== HyttePrefs.FAV && key !== "channels" && key !== "dms") openSectionMenu(key, secEl, e.clientX, e.clientY);
    else showSideMenu(e.clientX, e.clientY, [["sec-new", "New section…"]], {});
    return;
  }
  e.preventDefault();
  var id = Number(a.dataset.ch);
  var where = HyttePrefs.sectionOf(prefsView(), id);
  var items = [["fav", where === HyttePrefs.FAV ? "Remove from favourites" : "Add to favourites"], ["move", "Move to section…"]];
  if (where && where !== HyttePrefs.FAV) items.push(["unplace", "Remove from section"]);
  var x = e.clientX, y = e.clientY;
  if (!x && !y) { var r = a.getBoundingClientRect(); x = r.left + 24; y = r.bottom; }
  showSideMenu(x, y, items, { ch: String(id) });
});

// Drag and drop between sections. Within a section sorted "my order",
// the drop position sets the order.
var sideDrag = null;
document.addEventListener("dragstart", function (e) {
  var a = e.target.closest && e.target.closest(".side-conv");
  if (!a) return;
  sideDrag = Number(a.dataset.ch);
  e.dataTransfer.effectAllowed = "move";
  e.dataTransfer.setData("text/x-hytte-conv", a.dataset.ch);
  document.body.classList.add("side-dragging");
});
document.addEventListener("dragend", function () {
  sideDrag = null;
  document.body.classList.remove("side-dragging");
  document.querySelectorAll(".side-drop-before, .side-drop-into").forEach(function (n) { n.classList.remove("side-drop-before", "side-drop-into"); });
});
function sideDropTarget(e) {
  if (sideDrag === null) return null;
  var sec = e.target.closest && e.target.closest("#side-convs .side-section");
  if (!sec) return null;
  var before = null;
  if (sec.dataset.manual) {
    var items = Array.from(sec.querySelectorAll(".side-conv"));
    before = items.find(function (it) { var r = it.getBoundingClientRect(); return e.clientY < r.top + r.height / 2; }) || null;
  }
  return { sec: sec, before: before };
}
document.addEventListener("dragover", function (e) {
  var t = sideDropTarget(e);
  if (!t) return;
  e.preventDefault();
  e.dataTransfer.dropEffect = "move";
  document.querySelectorAll(".side-drop-before, .side-drop-into").forEach(function (n) { n.classList.remove("side-drop-before", "side-drop-into"); });
  if (t.before) t.before.classList.add("side-drop-before");
  else t.sec.classList.add("side-drop-into");
});
document.addEventListener("drop", function (e) {
  var t = sideDropTarget(e);
  if (!t) return;
  e.preventDefault();
  var id = sideDrag;
  var to = t.sec.dataset.place || "";
  var op = { op: "place", ch: id, to: to };
  if (to && t.before) {
    var ids = Array.from(t.sec.querySelectorAll(".side-conv")).map(function (n) { return Number(n.dataset.ch); }).filter(function (x) { return x !== id; });
    op.index = ids.indexOf(Number(t.before.dataset.ch));
  }
  changePrefs(op);
});

// ── Voice messages (1.3) ─────────────────────────────────────────────────────

var playingVoice = null; // the Audio element playing now, one at a time

// voicePlayer is the compact player for a voice message: play/pause, a
// waveform that shows progress and seeks, speed and download. Nothing is
// fetched until play (or a seek) is pressed.
function voicePlayer(a, v, name) {
  var wrap = el("div", "voice");
  var play = el("button", "voice-play", "▶");
  play.type = "button";
  play.title = "Play voice message";
  play.setAttribute("aria-label", "Play voice message");
  var wave = el("div", "voice-wave");
  wave.tabIndex = 0;
  wave.setAttribute("role", "slider");
  wave.setAttribute("aria-label", "Voice message position");
  wave.setAttribute("aria-valuemin", "0");
  wave.setAttribute("aria-valuemax", String(Math.round(v.d)));
  wave.setAttribute("aria-valuenow", "0");
  var bars = v.bars.map(function (b) {
    var s = el("span", "voice-bar");
    s.style.height = Math.max(10, Math.round((b / 255) * 100)) + "%";
    wave.appendChild(s);
    return s;
  });
  var time = el("span", "voice-time", HytteVoice.fmtDuration(v.d));
  var speed = el("button", "voice-speed", "1×");
  speed.type = "button";
  speed.title = "Playback speed";
  var save = el("button", "chat-media-save", "⤓");
  save.type = "button";
  save.title = "Download " + name;
  save.setAttribute("aria-label", "Download " + name);
  save.addEventListener("click", function () { saveFile(a, name); });
  [play, wave, time, speed, save].forEach(function (n) { wrap.appendChild(n); });

  var audio = null, loading = null, rate = 1;
  function total() { return audio && isFinite(audio.duration) && audio.duration > 0 ? audio.duration : v.d; }
  function paint() {
    var t = audio ? audio.currentTime : 0;
    var frac = Math.min(1, t / total());
    var n = Math.round(frac * bars.length);
    bars.forEach(function (b, i) { b.classList.toggle("played", i < n); });
    time.textContent = t > 0 ? HytteVoice.fmtDuration(t) + " / " + HytteVoice.fmtDuration(total()) : HytteVoice.fmtDuration(v.d);
    wave.setAttribute("aria-valuenow", String(Math.round(t)));
  }
  function setIcon(p) {
    play.textContent = p ? "❚❚" : "▶";
    play.title = p ? "Pause" : "Play voice message";
    play.setAttribute("aria-label", play.title);
  }
  function ensure() {
    if (audio) return Promise.resolve(audio);
    if (loading) return loading;
    play.disabled = true;
    play.textContent = "…";
    loading = fileURL(a).then(function (u) {
      audio = new Audio(u);
      audio.preload = "auto";
      audio.playbackRate = rate;
      audio.addEventListener("timeupdate", paint);
      audio.addEventListener("play", function () {
        if (playingVoice && playingVoice !== audio) playingVoice.pause();
        playingVoice = audio;
        setIcon(true);
      });
      audio.addEventListener("pause", function () { setIcon(false); });
      audio.addEventListener("ended", function () { setIcon(false); audio.currentTime = 0; paint(); });
      play.disabled = false;
      setIcon(false);
      return audio;
    }, function (err) {
      loading = null;
      play.disabled = false;
      play.textContent = "⚠";
      play.title = "Voice message can't be decrypted";
      throw err;
    });
    return loading;
  }
  function start(p) { var r = p.play(); if (r && r.catch) r.catch(function () {}); }
  function seek(frac) {
    ensure().then(function (p) {
      p.currentTime = Math.max(0, Math.min(1, frac)) * total();
      paint();
      if (p.paused) start(p);
    }, function () {});
  }
  play.addEventListener("click", function () {
    ensure().then(function (p) { if (p.paused) start(p); else p.pause(); }, function () {});
  });
  wave.addEventListener("click", function (e) {
    var r = wave.getBoundingClientRect();
    if (r.width > 0) seek((e.clientX - r.left) / r.width);
  });
  wave.addEventListener("keydown", function (e) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    var t = audio ? audio.currentTime : 0;
    seek((t + (e.key === "ArrowRight" ? 5 : -5)) / total());
  });
  speed.addEventListener("click", function () {
    rate = rate === 1 ? 1.5 : rate === 1.5 ? 2 : 1;
    speed.textContent = rate + "×";
    if (audio) audio.playbackRate = rate;
  });
  return wrap;
}

function renderVoiceBar(comp) {
  var r = comp.rec;
  var bar = comp.voiceBar;
  if (!r) {
    bar.hidden = true;
    bar.innerHTML = "";
    return;
  }
  bar.hidden = false;
  if (r.state === "recording") {
    bar.innerHTML =
      '<span class="voice-rec-dot" aria-hidden="true"></span>' +
      '<span class="voice-rec-time">' + HytteVoice.fmtDuration(r.elapsed) + " / " + HytteVoice.fmtDuration(HytteVoice.MAX_SECONDS) + "</span>" +
      '<span class="voice-rec-level"><span class="voice-rec-level-fill"></span></span>' +
      '<span class="voice-rec-label">Recording… <b>Esc</b> to cancel</span>' +
      '<button type="button" class="btn btn-sm btn-ghost" data-act="voice-discard">Cancel</button>' +
      '<button type="button" class="btn btn-sm btn-accent" data-act="voice-stop">Stop</button>';
    return;
  }
  bar.innerHTML =
    '<button type="button" class="btn btn-sm btn-ghost voice-preview-btn" data-act="voice-preview" title="Listen">' + (r.previewing ? "❚❚" : "▶") + "</button>" +
    '<span class="voice-rec-label">' + VOICE_SVG + " Voice message · " + HytteVoice.fmtDuration(r.elapsed) + "</span>" +
    '<button type="button" class="btn btn-sm btn-ghost btn-danger-ghost" data-act="voice-discard">Delete</button>' +
    '<button type="button" class="btn btn-sm btn-accent" data-act="voice-send"' + (r.sending ? " disabled" : "") + ">" +
    (r.sending ? "Sending…" : "Send") + "</button>";
}

function stopVoiceTracks(r) {
  if (r.tick) clearInterval(r.tick);
  r.tick = null;
  if (r.stream) r.stream.getTracks().forEach(function (t) { t.stop(); });
  if (r.ctx && r.ctx.state !== "closed") r.ctx.close().catch(function () {});
}

function startVoice(comp) {
  if (comp.rec || !window.HytteVoice) return;
  if (comp.editingId !== null) exitEdit(comp);
  var target = composerTarget(comp);
  if (!target) return;
  var mime = HytteVoice.pickMime(function (m) { return MediaRecorder.isTypeSupported(m); });
  var r = { state: "starting", target: target, chunks: [], levels: [], elapsed: 0, mime: mime };
  comp.rec = r;
  navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } }).then(function (stream) {
    if (comp.rec !== r) { stream.getTracks().forEach(function (t) { t.stop(); }); return; }
    r.stream = stream;
    var opts = { audioBitsPerSecond: HytteVoice.BITRATE };
    if (mime) opts.mimeType = mime;
    r.recorder = new MediaRecorder(stream, opts);
    r.mime = r.recorder.mimeType || mime || "audio/webm";
    r.recorder.ondataavailable = function (e) { if (e.data && e.data.size) r.chunks.push(e.data); };
    r.recorder.onstop = function () {
      stopVoiceTracks(r);
      if (comp.rec !== r) return;
      r.blob = new Blob(r.chunks, { type: HytteVoice.baseMime(r.mime) });
      r.state = "review";
      renderVoiceBar(comp);
    };
    try {
      var AC = window.AudioContext || window.webkitAudioContext;
      r.ctx = new AC();
      r.analyser = r.ctx.createAnalyser();
      r.analyser.fftSize = 1024;
      r.ctx.createMediaStreamSource(stream).connect(r.analyser);
    } catch (_) { r.analyser = null; }
    var buf = r.analyser ? new Float32Array(r.analyser.fftSize) : null;
    r.started = performance.now();
    r.recorder.start(1000);
    r.state = "recording";
    renderVoiceBar(comp);
    r.tick = setInterval(function () {
      r.elapsed = (performance.now() - r.started) / 1000;
      var level = 0;
      if (r.analyser) {
        r.analyser.getFloatTimeDomainData(buf);
        var sum = 0;
        for (var i = 0; i < buf.length; i++) sum += buf[i] * buf[i];
        level = Math.min(1, Math.sqrt(sum / buf.length) * 4);
      }
      r.levels.push(level);
      var t = comp.voiceBar.querySelector(".voice-rec-time");
      if (t) t.textContent = HytteVoice.fmtDuration(r.elapsed) + " / " + HytteVoice.fmtDuration(HytteVoice.MAX_SECONDS);
      var fill = comp.voiceBar.querySelector(".voice-rec-level-fill");
      if (fill) fill.style.width = Math.round(level * 100) + "%";
      if (r.elapsed >= HytteVoice.MAX_SECONDS) stopVoice(comp);
    }, 50);
  }).catch(function (err) {
    if (comp.rec === r) comp.rec = null;
    renderVoiceBar(comp);
    toast(err && err.name === "NotAllowedError"
      ? "Microphone access was denied: allow it in the browser to record"
      : "Can't record: " + ((err && err.message) || "no microphone"), "error");
  });
}

function stopVoice(comp) {
  var r = comp.rec;
  if (!r || r.state !== "recording") return;
  r.elapsed = (performance.now() - r.started) / 1000;
  r.state = "stopping";
  if (r.tick) clearInterval(r.tick);
  r.tick = null;
  try { r.recorder.stop(); } catch (_) { stopVoiceTracks(r); }
}

function discardVoice(comp) {
  var r = comp.rec;
  if (!r) return;
  comp.rec = null;
  if (r.recorder && r.recorder.state !== "inactive") {
    try { r.recorder.stop(); } catch (_) { /* already stopped */ }
  }
  stopVoiceTracks(r);
  if (r.preview) { r.preview.pause(); URL.revokeObjectURL(r.preview.src); }
  renderVoiceBar(comp);
}

function toggleVoicePreview(comp) {
  var r = comp.rec;
  if (!r || !r.blob) return;
  if (!r.preview) {
    r.preview = new Audio(URL.createObjectURL(r.blob));
    r.preview.addEventListener("ended", function () { r.previewing = false; renderVoiceBar(comp); });
  }
  if (r.previewing) { r.preview.pause(); r.previewing = false; }
  else {
    var p = r.preview.play();
    if (p && p.catch) p.catch(function () {});
    r.previewing = true;
  }
  renderVoiceBar(comp);
}

function sendVoice(comp) {
  var r = comp.rec;
  if (!r || r.state !== "review" || r.sending) return;
  if (r.elapsed < HytteVoice.MIN_SECONDS || !r.blob || !r.blob.size) {
    toast("That recording is too short", "warn");
    return;
  }
  if (!(wsOnline() && S.helloSeen)) return toast("Not connected — try again in a moment", "error");
  if (r.preview) { r.preview.pause(); r.previewing = false; }
  r.sending = true;
  renderVoiceBar(comp);
  var file = new File([r.blob], HytteVoice.fileName(new Date(), r.mime), { type: HytteVoice.baseMime(r.mime) });
  uploadEncrypted(file).then(function (att) {
    att.voice = HytteVoice.meta(r.elapsed, r.levels);
    var payload = { t: "", a: [att] };
    if (comp.quote) payload.q = comp.quote;
    return sealFor(r.target.ch, r.target.parent, payload);
  }).then(function (content) {
    wsSend("newMessage", { channel: r.target.ch.id, parent: r.target.parent, content: content });
    clearQuote(comp);
    discardVoice(comp);
  }).catch(function (err) {
    r.sending = false;
    renderVoiceBar(comp);
    toast("Voice message not sent: " + ((err && err.message) || "upload failed"), "error");
  });
}

// ── Quote-replies & forwarding (1.3) ──────────────────────────────────────────

// quoteSnippet is the one-line preview of a decrypted message for a quote.
function quoteSnippet(dec) {
  if (!dec || dec.error) {
    return { text: dec && dec.error === "nokey" ? "🔒 Encrypted message (key not on this device)" : "⚠ Message can't be decrypted", muted: true };
  }
  var text = dec.fwd ? (dec.fwd.c || dec.fwd.t) : dec.text;
  var x = HytteQuotes.excerpt(HytteQuotes.restoreMentions(text), 240);
  if (x) return { text: x, muted: false };
  var v = dec.att && dec.att[0] && dec.att[0].voice && window.HytteVoice ? HytteVoice.parse(dec.att[0].voice) : null;
  if (v) return { text: "🎤 Voice message (" + HytteVoice.fmtDuration(v.d) + ")", muted: true };
  if (dec.att && dec.att.length) return { text: "📎 " + dec.att.length + (dec.att.length === 1 ? " attachment" : " attachments"), muted: true };
  if (dec.poll) return { text: "📊 Poll", muted: true };
  return { text: "(empty message)", muted: true };
}

function paintQuote(box, author, ts, snip, note) {
  box.innerHTML = "";
  var head = el("span", "msg-quote-head");
  head.innerHTML = avatarHTML(author, "avatar-xs") + "<b>" + esc(displayName(author)) + "</b>";
  if (ts) {
    var t = el("span", "msg-quote-time", fmtDay(ts) + " " + fmtTime(ts));
    t.title = fmtFull(ts);
    head.appendChild(t);
  }
  if (note) head.appendChild(el("span", "msg-quote-note", note));
  box.appendChild(head);
  var body = el("span", "msg-quote-text" + (snip.muted ? " muted" : ""), snip.text);
  box.appendChild(body);
  paintAvatars(box);
}

// loadedMessage finds a message already rendered in channel chId.
function loadedMessage(id, chId) {
  var cards = cardsFor(id);
  for (var i = 0; i < cards.length; i++) {
    if (cards[i]._msg && Number(cards[i].dataset.channel) === chId) return cards[i]._msg;
  }
  return null;
}

// renderQuote shows what a reply quotes. The quoted message itself is shown
// whenever it can be loaded, so a quote can't put words in someone's mouth;
// the excerpt embedded by the quoter is only shown, marked as such, when the
// original is gone.
function renderQuote(card, ch, q) {
  var box = card.querySelector(".msg-quote");
  if (!box) return;
  var seq = (box._seq || 0) + 1;
  box._seq = seq;
  if (!q || !window.HytteQuotes) {
    box.hidden = true;
    box.innerHTML = "";
    return;
  }
  box.hidden = false;
  box.disabled = true;
  box.className = "msg-quote msg-quote-loading";
  box.textContent = "Loading quoted message…";
  var local = loadedMessage(q.id, ch.id);
  (local ? Promise.resolve({ message: local }) : fetchRefMessage(q.id)).then(function (res) {
    if (box._seq !== seq) return;
    var real = res && !res.unavailable ? res.message : null;
    var verdict = HytteQuotes.quoteVerdict(q, real, ch.id);
    if (verdict === "real") {
      return openMessage(real, ch).then(function (dec) {
        if (box._seq !== seq) return;
        box.className = "msg-quote";
        box.disabled = false;
        box.dataset.id = String(real.id);
        box.dataset.channel = String(real.channel);
        box.dataset.parent = String(real.parent || 0);
        box.title = "Jump to the quoted message";
        paintQuote(box, real.author, real.ts, quoteSnippet(dec), "");
      });
    }
    box.className = "msg-quote msg-quote-gone";
    box.disabled = true;
    box.removeAttribute("title");
    if (verdict === "foreign" || !q.x) {
      paintQuote(box, q.a, q.ts, { text: "Quoted message is no longer available", muted: true }, "");
      return;
    }
    paintQuote(box, q.a, q.ts, { text: q.x, muted: false }, "original deleted · as quoted by " + displayName(card.dataset.author));
  });
}

function clearQuote(comp) {
  comp.quote = null;
  if (!comp.quoteBar) return;
  comp.quoteBar.hidden = true;
  comp.quoteBar.innerHTML = "";
}

function setQuote(comp, q, dec) {
  comp.quote = q;
  var snip = quoteSnippet(dec);
  comp.quoteBar.innerHTML =
    '<span class="chat-quote-label">' + QUOTE_SVG + " Replying to <b>" + esc(displayName(q.a)) + "</b></span>" +
    '<span class="chat-quote-text">' + esc(snip.text) + "</span>" +
    '<button type="button" class="btn btn-sm btn-ghost" data-act="cancel-quote" title="Remove quote (Esc)">×</button>';
  comp.quoteBar.hidden = false;
}

function startQuote(card) {
  var ch = S.channels.get(Number(card.dataset.channel));
  var msg = card._msg;
  if (!ch || !msg || !window.HytteQuotes) return;
  var comp = card.dataset.ctx === "channel" ? COMPOSERS.main : COMPOSERS.thread;
  if (!comp) return;
  openMessage(msg, ch).then(function (dec) {
    if (dec.error) return toast("This message can't be read on this device yet", "error");
    var q = HytteQuotes.buildQuote(msg, {
      text: dec.fwd ? (dec.fwd.c || dec.fwd.t) : HytteQuotes.restoreMentions(dec.text),
      att: dec.att,
    }, !(Number(ch.retentionSeconds) > 0));
    if (!q) return;
    if (comp.editingId !== null) exitEdit(comp);
    setQuote(comp, q, dec);
    comp.input.focus();
  });
}

// editedForwardPayload rebuilds a forwarded message with a new comment,
// keeping the forwarded text, files, images and previews as they were.
function editedForwardPayload(body, comment) {
  var p = HytteQuotes.editForward(body._fwd, comment);
  p.a = body._att || [];
  if (body._imgs && Object.keys(body._imgs).length) p.i = body._imgs;
  if (body._prev && body._prev.length) p.p = body._prev;
  return p;
}

function renderForward(bodyEl, r) {
  var f = r.fwd;
  if (f.c) renderMarkdown(bodyEl, f.c, r.imgs);
  else bodyEl.innerHTML = "";
  var box = el("div", "msg-fwd");
  var head = el("div", "msg-fwd-head");
  head.innerHTML = FORWARD_SVG + " <span>Forwarded · originally from <b>" + esc(displayName(f.a)) + "</b> " +
    '<span class="msg-fwd-handle">@' + esc(f.a) + "</span>" +
    (f.from ? " · " + esc(f.from) : "") +
    (f.ts ? " · " + esc(fmtDay(f.ts) + " " + fmtTime(f.ts)) : "") + "</span>";
  head.title = "The person who forwarded this says it came from @" + f.a +
    ". The original signature stays in the source conversation and can't be checked here.";
  box.appendChild(head);
  var inner = el("div", "msg-fwd-body");
  box.appendChild(inner);
  bodyEl.appendChild(box);
  if (f.t) renderMarkdown(inner, f.t, r.imgs);
  renderFiles(inner, r.att);
  renderPreviews(inner, r.prev);
}

// reuploadAttachments decrypts each file and uploads it again under a new
// key, so a forward shares nothing (no key, no upload) with the original.
function reuploadAttachments(att) {
  return Promise.all((att || []).filter(validAttachment).map(function (a) {
    return fetch(a.u, { credentials: "same-origin" })
      .then(function (r) { if (!r.ok) throw new Error("HTTP " + r.status); return r.arrayBuffer(); })
      .then(function (buf) { return E2E.decryptFile(a.k, buf); })
      .then(function (plain) {
        return uploadEncrypted(new File([plain], String(a.n || "file").slice(0, 200), { type: typeof a.m === "string" ? a.m : "" }));
      })
      .then(function (n) {
        if (a.voice && typeof a.voice === "object") n.voice = a.voice;
        return n;
      });
  }));
}

// pickForwardTarget asks where to forward to. Resolves { ch, comment,
// includeFrom } or null.
function pickForwardTarget(src) {
  var list = Array.from(S.channels.values()).sort(function (a, b) {
    return (b.lastId || 0) - (a.lastId || 0) || channelLabel(a).localeCompare(channelLabel(b));
  });
  if (!list.length) return Promise.resolve(null);
  var html =
    '<label class="auth-field"><span>Forward to</span>' +
    '<input id="fwd-filter" class="auth-input" type="search" placeholder="Find a conversation" autocomplete="off"></label>' +
    '<div class="fwd-list" role="radiogroup" aria-label="Conversations">' +
    list.map(function (c, i) {
      return '<label class="fwd-option" data-label="' + esc(channelLabel(c).toLowerCase()) + '">' +
        '<input type="radio" name="target" value="' + c.id + '"' + (i === 0 ? " checked" : "") + "> " +
        esc(channelLabel(c)) + (c.id === src.id ? ' <span class="muted">(this conversation)</span>' : "") + "</label>";
    }).join("") + "</div>" +
    '<label class="auth-field"><span>Add a message (optional)</span>' +
    '<textarea name="comment" class="auth-input" rows="2" maxlength="4000"></textarea></label>' +
    '<label class="modal-check"><input type="checkbox" name="includeFrom" checked> Say where it came from (' + esc(channelLabel(src)) + ")</label>" +
    '<p class="modal-note">The text is encrypted again for the new conversation and files are uploaded again. ' +
    "Its members see who wrote it originally, as stated by you.</p>";
  var p = dialog("Forward message", html, "Forward");
  var filter = $("fwd-filter");
  if (filter) {
    filter.addEventListener("input", function () {
      var q = filter.value.trim().toLowerCase();
      var first = null;
      document.querySelectorAll("#dialog-body .fwd-option").forEach(function (o) {
        var show = !q || o.dataset.label.indexOf(q) >= 0;
        o.hidden = !show;
        if (show && !first) first = o;
      });
      var checked = document.querySelector("#dialog-body .fwd-option input:checked");
      if (first && (!checked || checked.closest(".fwd-option").hidden)) first.querySelector("input").checked = true;
    });
    filter.addEventListener("keydown", function (e) { if (e.key === "Enter") { e.preventDefault(); $("dialog-ok").click(); } });
    filter.focus();
  }
  return p.then(function (f) {
    if (!f) return null;
    var sel = f.querySelector('input[name="target"]:checked');
    var ch = sel && S.channels.get(Number(sel.value));
    if (!ch) return null;
    return { ch: ch, comment: f.comment.value, includeFrom: f.includeFrom.checked };
  });
}

function startForward(card) {
  var ch = S.channels.get(Number(card.dataset.channel));
  var msg = card._msg;
  if (!ch || !msg || !window.HytteQuotes) return;
  openMessage(msg, ch).then(function (dec) {
    var why = HytteQuotes.forwardBlock(ch, dec);
    if (why) return toast(why, "warn");
    return pickForwardTarget(ch).then(function (sel) {
      if (!sel) return;
      if (!(wsOnline() && S.helloSeen)) return toast("Not connected — try again in a moment", "error");
      if (dec.att && dec.att.length) toast("Encrypting and uploading files again…");
      return reuploadAttachments(dec.att).then(function (att) {
        var payload = HytteQuotes.buildForward({
          author: msg.author, ts: msg.ts, text: dec.text, imgs: dec.imgs, prev: dec.prev, fwd: dec.fwd,
        }, att, { comment: sel.comment, from: sel.includeFrom ? channelLabel(ch) : "" });
        return sealFor(sel.ch, 0, payload);
      }).then(function (content) {
        wsSend("newMessage", { channel: sel.ch.id, parent: 0, content: content });
        toast("Forwarded to " + channelLabel(sel.ch), "success");
      });
    });
  }).catch(function (err) { toast("Forward failed: " + ((err && err.message) || "unknown error"), "error"); });
}

// ── Pinned Messages & Personal Bookmarks (Phase 1.2) ────────────────────────

function openPinsDrawer() {
  var ch = currentChannel();
  if (!ch) return;
  closeRightPanels("pins");
  $("pins-panel").hidden = false;
  $("pins-where").textContent = channelLabel(ch);
  $("pins-list").innerHTML = '<p class="drawer-empty">Loading pinned messages…</p>';
  wsSend("listPins", { channel: ch.id });
}

function onPinsList(ev) {
  var ch = S.channels.get(ev.channel);
  if (!ch) return;
  ch.pinCount = (ev.pins || []).length;
  renderHeader();
  if (S.activeDrawer !== "pins" || S.current !== ch.id) return;
  var box = $("pins-list");
  var pins = ev.pins || [];
  if (!pins.length) {
    box.innerHTML = '<p class="drawer-empty">No pinned messages in ' + esc(channelLabel(ch)) + ' yet.</p>';
    return;
  }
  renderDrawerCards(box, pins.map(function (p) {
    return {
      msg: p.message,
      ch: ch,
      meta: p.pinnedBy ? "Pinned by " + displayName(p.pinnedBy) : "Pinned",
      action: canPinIn(ch) ? { act: "unpin-item", label: "Unpin", id: p.message.id } : null,
    };
  }));
}

function onChannelPin(ev) {
  var ch = S.channels.get(ev.channel);
  if (ch) {
    ch.pinCount = ev.pinCount || 0;
    if (S.current === ch.id) renderHeader();
  }
  cardsFor(ev.messageId).forEach(function (card) {
    if (card._msg) card._msg.pinned = !!ev.pinned;
    card.classList.toggle("pinned", !!ev.pinned);
    var badge = card.querySelector(".msg-pinned-badge");
    if (badge) badge.hidden = !ev.pinned;
    var btn = card.querySelector('[data-act="pin"]');
    if (btn) {
      btn.classList.toggle("active", !!ev.pinned);
      btn.title = ev.pinned ? "Unpin message" : "Pin message";
    }
  });
  if (S.activeDrawer === "pins" && S.current === ev.channel) {
    wsSend("listPins", { channel: ev.channel });
  }
}

function openSavedDrawer() {
  closeRightPanels("saved");
  $("saved-panel").hidden = false;
  $("saved-list").innerHTML = '<p class="drawer-empty">Loading saved messages…</p>';
  wsSend("listBookmarks", {});
}

function onBookmarksList(ev) {
  var bms = ev.bookmarks || [];
  S.bookmarks = new Set(bms.map(function (b) { return b.message.id; }));
  updateSidebarShortcuts();
  if (S.activeDrawer !== "saved") return;
  var box = $("saved-list");
  if (!bms.length) {
    box.innerHTML = '<p class="drawer-empty">No saved messages yet. Click the bookmark icon on any message to save it here.</p>';
    return;
  }
  var items = [];
  bms.forEach(function (b) {
    var ch = S.channels.get(b.message.channel);
    if (!ch) return;
    items.push({
      msg: b.message,
      ch: ch,
      meta: channelLabel(ch) + (b.message.parent ? " · thread" : ""),
      action: { act: "remove-bookmark-item", label: "Remove", id: b.message.id },
    });
  });
  if (!items.length) {
    box.innerHTML = '<p class="drawer-empty">No saved messages yet.</p>';
    return;
  }
  renderDrawerCards(box, items);
}

function onBookmarkEvent(ev) {
  if (ev.saved) S.bookmarks.add(ev.id);
  else S.bookmarks.delete(ev.id);
  updateSidebarShortcuts();
  cardsFor(ev.id).forEach(function (card) {
    var btn = card.querySelector('[data-act="bookmark"]');
    if (btn) {
      btn.classList.toggle("active", !!ev.saved);
      btn.title = ev.saved ? "Remove from Saved" : "Save message";
    }
  });
  if (S.activeDrawer === "saved") wsSend("listBookmarks", {});
}

function renderDrawerCards(box, items) {
  box.innerHTML = "";
  Promise.all(items.map(function (it) {
    return openMessage(it.msg, it.ch).then(function (dec) { return { it: it, dec: dec }; });
  })).then(function (rows) {
    box.innerHTML = "";
    rows.forEach(function (row) {
      var it = row.it, m = it.msg, dec = row.dec;
      var card = el("div", "drawer-card");
      var head = el("div", "drawer-card-head");
      head.innerHTML = avatarHTML(m.author, "avatar-xs") +
        '<span class="drawer-card-who"><b>' + esc(displayName(m.author)) + "</b>" +
        '<span class="drawer-card-meta">' + esc(it.meta) + "</span></span>" +
        '<span class="drawer-card-time" title="' + esc(m.ts ? fmtFull(m.ts) : "") + '">' + esc(m.ts ? fmtDay(m.ts) + " " + fmtTime(m.ts) : "") + "</span>";
      card.appendChild(head);

      var body = el("div", "drawer-card-body");
      if (dec.error) {
        body.classList.add("muted");
        body.textContent = dec.error === "nokey" ? "🔒 Key not on this device yet" : "⚠ Can't be decrypted";
      } else {
        var preview = window.NotifyRules ? NotifyRules.preview(dec.text, 280) : String(dec.text || "").slice(0, 280);
        body.textContent = preview || (dec.att && dec.att.length ? "📎 " + dec.att.length + " attachment(s)" : "(empty message)");
      }
      card.appendChild(body);

      var foot = el("div", "drawer-card-foot");
      var jump = el("button", "btn btn-sm btn-ghost", "Jump →");
      jump.type = "button";
      jump.dataset.act = "jump-ref";
      jump.dataset.channel = String(m.channel);
      jump.dataset.parent = String(m.parent || 0);
      jump.dataset.id = String(m.id);
      foot.appendChild(jump);
      if (it.action) {
        var actBtn = el("button", "btn btn-sm btn-ghost", it.action.label);
        actBtn.type = "button";
        actBtn.dataset.act = it.action.act;
        actBtn.dataset.id = String(it.action.id);
        foot.appendChild(actBtn);
      }
      card.appendChild(foot);
      box.appendChild(card);
    });
    paintAvatars(box);
  });
}

// ── Activity / Unreads Inbox (Phase 1.3) ────────────────────────────────────

function openActivityDrawer() {
  closeRightPanels("activity");
  $("activity-panel").hidden = false;
  $("activity-list").innerHTML = '<p class="drawer-empty">Loading activity…</p>';
  wsSend("listActivity", {});
}

function onActivityList(ev) {
  S.activityThreads = ev.threads || [];
  if (S.activeDrawer === "activity") renderActivityDrawer();
}

function renderActivityDrawer() {
  var box = $("activity-list");
  var unreadDMs = sortedChannels(function (c) {
    return isDM(c) && ((c.unread || 0) > 0 || (c.threadUnread || 0) > 0);
  });
  var threads = S.activityThreads || [];
  var mentions = [];
  if (S.index) {
    S.index.docs.forEach(function (d) {
      if (!S.channels.has(d.c) || isOwn(d.a)) return;
      if (mentionsMe(d.t, false, d.a) || !!keywordMe(d.t)) mentions.push(d);
    });
    mentions.sort(function (a, b) { return (b.ts - a.ts) || (b.id - a.id); });
    mentions = mentions.slice(0, 25);
  }
  if (!unreadDMs.length && !threads.length && !mentions.length) {
    box.innerHTML = '<p class="drawer-empty">All caught up — no unread DMs, threads, or recent mentions.</p>';
    return;
  }

  Promise.all(threads.map(function (m) {
    var ch = S.channels.get(m.channel);
    if (!ch) return Promise.resolve(null);
    return openMessage(m, ch).then(function (dec) { return { m: m, ch: ch, dec: dec }; });
  })).then(function (decThreads) {
    box.innerHTML = "";
    if (unreadDMs.length) {
      var dmSec = el("section", "activity-section");
      dmSec.appendChild(el("h3", "activity-heading", "Unread Direct Messages"));
      unreadDMs.forEach(function (ch) {
        var count = (ch.unread || 0) + (ch.threadUnread || 0);
        var row = el("div", "activity-row");
        var btn = el("button", "activity-row-main");
        btn.type = "button";
        btn.dataset.act = "activity-open-channel";
        btn.dataset.channel = String(ch.id);
        var peer = dmPeer(ch);
        btn.innerHTML = (peer ? avatarHTML(peer, "avatar-xs") : '<span class="side-icon side-count">' + (ch.members || []).length + "</span>") +
          '<span class="activity-row-label">' + esc(channelName(ch)) + "</span>" +
          '<span class="badge">' + Math.min(count, 99) + "</span>";
        row.appendChild(btn);
        var mr = el("button", "btn btn-sm btn-ghost", "Mark read");
        mr.type = "button";
        mr.dataset.act = "activity-mark-read";
        mr.dataset.channel = String(ch.id);
        row.appendChild(mr);
        dmSec.appendChild(row);
      });
      box.appendChild(dmSec);
    }

    var validThreads = decThreads.filter(Boolean);
    if (validThreads.length) {
      var thSec = el("section", "activity-section");
      thSec.appendChild(el("h3", "activity-heading", "Unread Threads"));
      validThreads.forEach(function (item) {
        var m = item.m, ch = item.ch, dec = item.dec;
        var snip = dec.error ? "🔒 Encrypted thread" : (window.NotifyRules ? NotifyRules.preview(dec.text, 140) : String(dec.text || "").slice(0, 140));
        var card = el("button", "search-hit activity-hit");
        card.type = "button";
        card.dataset.act = "activity-open-thread";
        card.dataset.channel = String(ch.id);
        card.dataset.root = String(m.id);
        card.innerHTML = avatarHTML(m.author, "avatar-xs") +
          '<span class="search-hit-main"><span class="search-hit-head"><b>' + esc(displayName(m.author)) + "</b>" +
          '<span class="search-hit-tag">' + esc(channelLabel(ch)) + "</span>" +
          '<span class="badge badge-thread">' + (m.unreadReplies || 1) + " new</span></span>" +
          '<span class="search-hit-text">' + esc(snip || "(attachment)") + "</span></span>";
        thSec.appendChild(card);
      });
      box.appendChild(thSec);
    }

    if (mentions.length) {
      var mSec = el("section", "activity-section");
      mSec.appendChild(el("h3", "activity-heading", "Recent Mentions & Keywords"));
      mentions.forEach(function (d) {
        var ch = S.channels.get(d.c);
        if (!ch) return;
        var snip = window.NotifyRules ? NotifyRules.preview(d.t, 160) : String(d.t || "").slice(0, 160);
        var card = el("button", "search-hit activity-hit");
        card.type = "button";
        card.dataset.act = "jump-ref";
        card.dataset.channel = String(d.c);
        card.dataset.parent = String(d.p || 0);
        card.dataset.id = String(d.id);
        card.innerHTML = avatarHTML(d.a, "avatar-xs") +
          '<span class="search-hit-main"><span class="search-hit-head"><b>' + esc(displayName(d.a)) + "</b>" +
          '<span class="search-hit-tag">' + esc(channelLabel(ch)) + (d.p ? " · thread" : "") + "</span>" +
          '<span class="search-hit-time">' + esc(d.ts ? fmtDay(d.ts) + " " + fmtTime(d.ts) : "") + "</span></span>" +
          '<span class="search-hit-text">' + esc(snip) + "</span></span>";
        mSec.appendChild(card);
      });
      box.appendChild(mSec);
    }
    paintAvatars(box);
  });
}

// ── Quick Switcher (Ctrl/Cmd+K, Phase 1.4) ──────────────────────────────────

var SW = { items: [], index: 0 };

function buildSwitcherItems() {
  var items = [];
  items.push({ id: "view:activity", kind: "view", label: "Activity", sub: "Unread DMs, threads & mentions", keywords: "unreads inbox notifications" });
  items.push({ id: "view:saved", kind: "view", label: "Saved", sub: "Your bookmarked messages", keywords: "bookmarks starred" });
  var dmPeers = new Set();
  S.channels.forEach(function (ch) {
    var peer = dmPeer(ch);
    if (peer) dmPeers.add(peer);
    var unread = (ch.unread || 0) + (ch.threadUnread || 0);
    items.push({
      id: "ch:" + ch.id,
      kind: isDM(ch) ? "dm" : "channel",
      ch: ch,
      user: peer || "",
      label: isDM(ch) ? channelName(ch) : "#" + ch.name,
      sub: isDM(ch) ? (peer ? "@" + peer : "Group DM") : (ch.topic || (ch.kind === "private" ? "Private channel" : "Channel")),
      keywords: (ch.members || []).join(" "),
      unread: unread,
      mentions: ch.mentions || 0,
      active: ch.id === S.current,
    });
  });
  S.users.forEach(function (st, u) {
    if (u === S.me || dmPeers.has(u)) return;
    items.push({
      id: "user:" + u,
      kind: "person",
      user: u,
      label: displayName(u),
      sub: "@" + u + " · start DM",
      keywords: u,
      unread: 0,
      mentions: 0,
    });
  });
  return items;
}

function openSwitcher() {
  if (!S.helloSeen) return;
  closeMenus();
  var modal = $("switcher-modal");
  var input = $("switcher-input");
  modal.hidden = false;
  input.value = "";
  SW.index = 0;
  renderSwitcher();
  input.focus();
}

function closeSwitcher() {
  $("switcher-modal").hidden = true;
}

function renderSwitcher() {
  var q = $("switcher-input").value;
  var list = $("switcher-list");
  if (!window.QuickSwitcher) return;
  if (q.trim().charAt(0) === "?") {
    SW.items = [{ id: "search", kind: "search", query: q.trim().slice(1).trim(), label: 'Search messages for "' + q.trim().slice(1).trim() + '"' }];
  } else {
    SW.items = QuickSwitcher.rank(buildSwitcherItems(), q, 10);
    if (q.trim()) {
      SW.items.push({ id: "search", kind: "search", query: q.trim(), label: 'Search messages for "' + q.trim() + '"', sub: "Press Tab" });
    }
  }
  if (SW.index >= SW.items.length) SW.index = 0;
  if (!SW.items.length) {
    list.innerHTML = '<p class="drawer-empty">No matching conversations.</p>';
    return;
  }
  list.innerHTML = SW.items.map(function (it, i) {
    var icon;
    if (it.kind === "channel") icon = '<span class="switcher-item-icon">' + (it.ch.kind === "private" ? LOCK_SVG : "#") + "</span>";
    else if (it.kind === "dm" && it.user) icon = '<span class="side-avatar">' + avatarHTML(it.user, "avatar-xs") + presenceDot(it.user) + "</span>";
    else if (it.kind === "dm") icon = '<span class="side-icon side-count">' + ((it.ch.members || []).length) + "</span>";
    else if (it.kind === "person") icon = '<span class="side-avatar">' + avatarHTML(it.user, "avatar-xs") + presenceDot(it.user) + "</span>";
    else if (it.kind === "search") icon = '<span class="switcher-item-icon">🔎</span>';
    else icon = '<span class="switcher-item-icon">' + (it.id === "view:saved" ? BOOKMARK_SVG : "●") + "</span>";
    var badge = it.mentions > 0
      ? '<span class="badge">' + Math.min(it.mentions, 99) + "</span>"
      : it.unread > 0 ? '<span class="badge badge-thread">' + Math.min(it.unread, 99) + "</span>" : "";
    return '<button type="button" role="option" class="switcher-item' + (i === SW.index ? " active" : "") + '" data-sw-idx="' + i + '">' +
      icon + '<span class="switcher-item-text"><b>' + esc(it.label) + "</b>" +
      (it.sub ? "<small>" + esc(it.sub) + "</small>" : "") + "</span>" + badge + "</button>";
  }).join("");
  paintAvatars(list);
}

function acceptSwitcher(idx) {
  var it = SW.items[idx == null ? SW.index : idx];
  if (!it) return;
  closeSwitcher();
  if (it.kind === "channel" || it.kind === "dm") {
    go(it.ch);
  } else if (it.kind === "person") {
    dmUser(it.user);
  } else if (it.id === "view:activity") {
    openActivityDrawer();
  } else if (it.id === "view:saved") {
    openSavedDrawer();
  } else if (it.kind === "search") {
    var sInput = $("search-input");
    sInput.value = it.query || "";
    sInput.focus();
    if (sInput.value.trim()) runSearch();
  }
}

function initSwitcher() {
  var input = $("switcher-input");
  var list = $("switcher-list");
  if (!input || !list) return;
  input.addEventListener("input", function () { SW.index = 0; renderSwitcher(); });
  input.addEventListener("keydown", function (e) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (SW.items.length) { SW.index = (SW.index + 1) % SW.items.length; renderSwitcher(); }
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      if (SW.items.length) { SW.index = (SW.index - 1 + SW.items.length) % SW.items.length; renderSwitcher(); }
    } else if (e.key === "Enter") {
      e.preventDefault();
      acceptSwitcher(SW.index);
    } else if (e.key === "Tab") {
      e.preventDefault();
      var q = input.value.trim().replace(/^\?/, "").trim();
      closeSwitcher();
      var sInput = $("search-input");
      if (q) sInput.value = q;
      sInput.focus();
      sInput.select();
      if (q) runSearch();
    } else if (e.key === "Escape") {
      e.preventDefault();
      closeSwitcher();
    }
  });
  list.addEventListener("mousedown", function (e) {
    var btn = e.target.closest("[data-sw-idx]");
    if (!btn) return;
    e.preventDefault();
    acceptSwitcher(Number(btn.dataset.swIdx));
  });
}

// ── Local Encrypted Drafts (Phase 1.4) ──────────────────────────────────────

function startDrafts() {
  if (!S.ident || !window.DraftStore) return;
  if (S.drafts && S.drafts.keyId !== S.ident.keyId) { S.drafts.close(); S.drafts = null; }
  if (!S.drafts) {
    S.drafts = new DraftStore.Drafts(S.me);
    S.drafts.onChange = function () {
      var cur = currentChannel();
      if (cur && COMPOSERS.main && COMPOSERS.main.editingId === null && !COMPOSERS.main.input.value) {
        restoreComposerDraft(COMPOSERS.main, cur.id, 0);
      }
      if (S.thread && COMPOSERS.thread && COMPOSERS.thread.editingId === null && !COMPOSERS.thread.input.value) {
        restoreComposerDraft(COMPOSERS.thread, S.thread.channel, S.thread.root);
      }
      renderSidebar();
    };
    S.drafts.open(S.ident, myPublicDH());
  }
}

function draftKeyFor(chId, parentId) {
  if (!window.DraftStore || !chId) return "";
  return parentId ? DraftStore.threadKey(chId, parentId) : DraftStore.channelKey(chId);
}

function saveComposerDraft(comp, chId, parentId) {
  if (!S.drafts || !comp || comp.editingId !== null) return;
  var k = draftKeyFor(chId, parentId);
  if (!k) return;
  if (S.drafts.set(k, comp.input.value)) renderSidebar();
}

function restoreComposerDraft(comp, chId, parentId) {
  if (!comp || comp.editingId !== null) return;
  var k = draftKeyFor(chId, parentId);
  var val = S.drafts && k ? S.drafts.get(k) : "";
  if (comp.input.value !== val) {
    comp.input.value = val;
    autosize(comp.input);
    resetPreviews(comp);
    if (val) schedulePreviews(comp);
  }
}

function clearComposerDraft(chId, parentId) {
  if (!S.drafts) return;
  var k = draftKeyFor(chId, parentId);
  if (k && S.drafts.del(k)) renderSidebar();
}

function onComposerDraftInput(comp) {
  if (!S.drafts || comp.editingId !== null) return;
  var t = composerTarget(comp);
  if (!t) return;
  if (S.drafts.set(draftKeyFor(t.ch.id, t.parent), comp.input.value)) renderSidebar();
}

// ── Offline Encrypted Channel Cache & Outgoing Queue (Phase 4.3) ────────────

function startOutbox(hello) {
  if (!S.ident || !window.OutboxStore) return Promise.resolve(null);
  if (S.outbox && S.outbox.keyId !== S.ident.keyId) {
    S.outbox.close();
    S.outbox = null;
  }
  var needOpen = false;
  if (!S.outbox) {
    S.outbox = new OutboxStore.Outbox(S.me);
    S.outbox.onQueueChange = function () { updateOfflineBanner(false); };
    needOpen = true;
  } else if (!S.outbox.key && myPublicDH()) {
    needOpen = true;
  }
  var p = needOpen ? S.outbox.open(S.ident, myPublicDH()) : Promise.resolve(S.outbox);
  return p.then(function (ob) {
    if (!ob || S.outbox !== ob) return ob;
    if (hello) {
      ob.setMeta({
        channels: (hello.channels || []).map(function (c) {
          return {
            id: c.id, name: c.name, kind: c.kind, topic: c.topic || "",
            members: c.members || [], bots: c.bots || [], epoch: c.epoch || 0, pinCount: c.pinCount || 0,
            retentionSeconds: c.retentionSeconds || 0,
          };
        }),
        users: (hello.users || []).map(function (u) {
          return {
            name: u.name, fullName: u.fullName || "", nickname: u.nickname || "",
            avatar: u.avatar || "", statusEmoji: u.statusEmoji || "",
            statusText: u.statusText || "", statusExpiresAt: u.statusExpiresAt || 0,
            admin: !!u.admin, bot: !!u.bot, deleted: !!u.deleted,
          };
        }),
        customEmoji: hello.customEmoji || [],
      });
      // Re-attach any queued items into currently open channel/thread views.
      var cur = currentChannel();
      if (cur && cur.pane && cur.loaded) {
        var list = cur.pane.querySelector(".msgs");
        appendOutboxCards(list, cur, 0);
        regroup(list);
      }
      flushOutbox();
      return ob;
    }
    if (!S.helloSeen) hydrateFromOutboxCache();
    return ob;
  });
}

function hydrateFromOutboxCache() {
  if (S.helloSeen || !S.outbox) return;
  var meta = S.outbox.getMeta();
  if (!meta || !Array.isArray(meta.channels) || !meta.channels.length) return;
  S.channels = new Map();
  meta.channels.forEach(function (c) {
    S.channels.set(c.id, fresh(Object.assign({}, c)));
  });
  S.users = new Map();
  S.profiles = new Map();
  S.admins = new Set();
  S.bots = new Set();
  S.deleted = new Set();
  (meta.users || []).forEach(function (u) {
    noteFlags(u);
    if (!u.deleted) S.users.set(u.name, "offline");
    storeProfile(u);
  });
  if (Array.isArray(meta.customEmoji) && meta.customEmoji.length) {
    setCustomEmojiList(meta.customEmoji);
  }
  S.hydratedCache = true;
  updateTopbarMe();
  renderSidebar();
  route(S.current);
}

function renderCachedChannel(ch) {
  if (!ch || !S.outbox) return;
  var cached = S.outbox.getChannelMessages(ch.id);
  var queued = S.outbox.listQueue(ch.id, 0);
  if (!cached.length && !queued.length) return;

  var pane = paneFor(ch);
  var list = pane.querySelector(".msgs");
  list.innerHTML = "";
  ch.cacheRendered = true;

  var banner = pane.querySelector(".pane-cached-banner");
  if (!banner) {
    banner = document.createElement("div");
    banner.className = "pane-cached-banner";
    pane.insertBefore(banner, list);
  }
  banner.textContent = "Offline snapshot · showing cached messages stored encrypted on this device";
  banner.hidden = wsOnline() && S.helloSeen;

  var cards = cached.map(function (entry) {
    var msg = {
      id: entry.id,
      channel: ch.id,
      parent: 0,
      author: entry.author,
      ts: entry.ts,
      edited: !!entry.edited,
      pinned: !!entry.pinned,
      replies: entry.replies || 0,
      lastReply: entry.lastReply || 0,
      followers: entry.followers || [],
      _cached: {
        text: entry.text || "",
        att: entry.att || [],
        prev: entry.prev || [],
        imgs: {},
        poll: entry.poll || null,
        verified: entry.verified !== false,
      },
    };
    return buildMessage(msg, ch, "channel");
  });
  cards.forEach(function (c) { list.appendChild(c); });
  appendOutboxCards(list, ch, 0);
  regroup(list);
  var settle = function () { pane.scrollTop = pane.scrollHeight; };
  settle();
  Promise.all(cards.map(function (c) { return c._rendered; })).then(settle);
}

function clearCachedBanner(pane) {
  if (!pane) return;
  var banner = pane.querySelector(".pane-cached-banner");
  if (banner) banner.remove();
}

function insertLiveMessageCard(list, card) {
  var firstPending = list.querySelector(":scope > .msg-pending");
  if (firstPending) list.insertBefore(card, firstPending);
  else list.appendChild(card);
}

function cacheEntryFromCard(card, chId) {
  if (!card || card.classList.contains("msg-pending")) return null;
  var msg = card._msg;
  var body = card.querySelector(".msg-body");
  if (!msg || !msg.id || !body || typeof body.dataset.plain !== "string") return null;
  return {
    id: msg.id,
    channel: chId,
    parent: 0,
    author: msg.author,
    ts: msg.ts || 0,
    edited: !!msg.edited,
    pinned: !!msg.pinned,
    replies: msg.replies || 0,
    lastReply: msg.lastReply || 0,
    followers: msg.followers || [],
    text: body.dataset.plain,
    att: body._att || [],
    prev: body._prev || [],
    poll: body._poll || null,
    verified: !(card.querySelector(".msg-warn") && !card.querySelector(".msg-warn").hidden),
  };
}

function saveChannelHistoryToOutbox(chId, cards) {
  if (!S.outbox || !Array.isArray(cards)) return;
  var entries = [];
  cards.forEach(function (card) {
    var e = cacheEntryFromCard(card, chId);
    if (e) entries.push(e);
  });
  if (entries.length) S.outbox.setChannelMessages(chId, entries);
}

function upsertCardToOutbox(chId, card) {
  if (!S.outbox) return;
  var e = cacheEntryFromCard(card, chId);
  if (!e) return;
  if (S.outbox.hasChannel(chId)) S.outbox.upsertChannelMessage(chId, e);
  else S.outbox.setChannelMessages(chId, [e]);
}

function outboxStatusHTML(item) {
  if (item.status === "sending") {
    return '<span class="msg-outbox-state">Sending…</span>';
  }
  if (item.status === "failed") {
    return '<span class="msg-outbox-state" title="' + esc(item.error || "Failed to send") + '">⚠ ' +
      esc(item.error || "Failed to send") + "</span>" +
      '<span class="msg-outbox-actions">' +
      '<button type="button" class="btn btn-sm btn-ghost msg-outbox-btn" data-act="outbox-retry" data-qid="' + esc(item.qid) + '">Retry</button>' +
      '<button type="button" class="btn btn-sm btn-ghost btn-danger-ghost msg-outbox-btn" data-act="outbox-cancel" data-qid="' + esc(item.qid) + '">Cancel</button>' +
      "</span>";
  }
  return '<span class="msg-outbox-state">Pending…</span>' +
    '<span class="msg-outbox-actions">' +
    '<button type="button" class="btn btn-sm btn-ghost msg-outbox-btn" data-act="outbox-retry" data-qid="' + esc(item.qid) + '">Retry</button>' +
    '<button type="button" class="btn btn-sm btn-ghost btn-danger-ghost msg-outbox-btn" data-act="outbox-cancel" data-qid="' + esc(item.qid) + '">Cancel</button>' +
    "</span>";
}

function buildOutboxCard(item, ch) {
  var card = document.createElement("div");
  card.className = "msg own msg-pending" + (item.status === "failed" ? " msg-failed" : "");
  card.dataset.qid = item.qid;
  card.dataset.channel = ch.id;
  card.dataset.ctx = item.parent ? "reply" : "channel";
  card.dataset.author = S.me;
  card.dataset.ts = item.createdAt || Date.now();

  var time = fmtTime(item.createdAt || Date.now());
  var full = fmtFull(item.createdAt || Date.now());
  var shownAuthor = displayName(S.me);
  card.innerHTML =
    '<div class="msg-gutter"><button type="button" class="user-link" data-act="user-card" data-user="' + esc(S.me) + '" title="@' + esc(S.me) + '">' + avatarHTML(S.me) + "</button>" +
    '<span class="msg-hover-time" title="' + esc(full) + '">' + time + "</span></div>" +
    '<div class="msg-main">' +
    '<div class="msg-head"><button type="button" class="msg-author user-link" data-act="user-card" data-user="' + esc(S.me) + '" title="@' + esc(S.me) + '">' + esc(shownAuthor) + "</button>" +
    '<span class="msg-ts" title="' + esc(full) + '">' + time + "</span></div>" +
    '<div class="msg-body"></div>' +
    '<div class="msg-outbox-bar">' + outboxStatusHTML(item) + "</div>" +
    "</div>";

  paintAvatars(card);
  var body = card.querySelector(".msg-body");
  var p = item.payload || {};
  var raw = typeof p.t === "string" ? p.t : "";
  body.dataset.plain = raw;
  renderMarkdown(body, raw, p.i || {});
  renderFiles(body, Array.isArray(p.a) ? p.a : []);
  renderPreviews(body, Array.isArray(p.p) ? p.p : []);
  return card;
}

function refreshOutboxCard(item) {
  if (!item) return;
  document.querySelectorAll('.msg-pending[data-qid="' + CSS.escape(item.qid) + '"]').forEach(function (card) {
    card.classList.toggle("msg-failed", item.status === "failed");
    var bar = card.querySelector(".msg-outbox-bar");
    if (bar) bar.innerHTML = outboxStatusHTML(item);
  });
}

function removeOutboxCard(qid) {
  if (!qid) return;
  document.querySelectorAll('.msg-pending[data-qid="' + CSS.escape(qid) + '"]').forEach(function (card) {
    var list = card.parentElement;
    card.remove();
    if (list) regroup(list);
  });
}

function appendOutboxCards(list, ch, parentId) {
  if (!list || !ch || !S.outbox) return;
  var items = S.outbox.listQueue(ch.id, parentId || 0);
  items.forEach(function (item) {
    if (list.querySelector('.msg-pending[data-qid="' + CSS.escape(item.qid) + '"]')) {
      refreshOutboxCard(item);
      return;
    }
    list.appendChild(buildOutboxCard(item, ch));
  });
}

function enqueueOfflineMessage(ch, parentId, payload) {
  if (!S.outbox && window.OutboxStore) {
    S.outbox = new OutboxStore.Outbox(S.me);
    S.outbox.onQueueChange = function () { updateOfflineBanner(false); };
  }
  if (!S.outbox) return;
  var item = S.outbox.enqueue({
    channel: ch.id,
    parent: parentId || 0,
    payload: payload,
    createdAt: Date.now(),
  });
  if (!item) return;

  if (parentId && S.thread && S.thread.channel === ch.id && S.thread.root === parentId) {
    var tbody = $("thread-body");
    var tlist = tbody && tbody.querySelector(".thread-replies");
    if (tlist) {
      tlist.appendChild(buildOutboxCard(item, ch));
      regroup(tlist);
      tbody.scrollTop = tbody.scrollHeight;
    }
  } else {
    var pane = paneFor(ch);
    var list = pane.querySelector(".msgs");
    list.appendChild(buildOutboxCard(item, ch));
    regroup(list);
    pane.scrollTop = pane.scrollHeight;
  }
  updateOfflineBanner(true);
  if (wsOnline() && S.helloSeen) flushOutbox();
}

function retryOutboxItem(qid) {
  if (!S.outbox || !qid) return;
  var item = S.outbox.setStatus(qid, "pending", "");
  if (!item) return;
  refreshOutboxCard(item);
  if (wsOnline() && S.helloSeen) {
    flushOutbox();
  } else {
    connectWS();
    toast("Queued — will send as soon as connected", "warn");
  }
}

function cancelOutboxItem(qid) {
  if (!S.outbox || !qid) return;
  if (S.outboxInFlight === qid) {
    clearTimeout(S.outboxTimer);
    S.outboxInFlight = null;
  }
  var removed = S.outbox.remove(qid);
  removeOutboxCard(qid);
  updateOfflineBanner(false);
  if (removed && wsOnline() && S.helloSeen) flushOutbox();
}

function resetInFlightOutbox() {
  clearTimeout(S.outboxTimer);
  S.outboxTimer = null;
  if (S.outboxInFlight && S.outbox) {
    var item = S.outbox.setStatus(S.outboxInFlight, "pending", "");
    if (item) refreshOutboxCard(item);
  }
  S.outboxInFlight = null;
}

function ackIncomingEnvelope(msg) {
  if (!S.outbox || !msg || !msg.content) return;
  var env = E2E.parseEnvelope(msg.content);
  if (!env || !env.u) return;
  var acked = S.outbox.ackByUUID(env.u);
  if (!acked) return;
  if (S.outboxInFlight === acked.qid) {
    clearTimeout(S.outboxTimer);
    S.outboxInFlight = null;
  }
  removeOutboxCard(acked.qid);
  updateOfflineBanner(false);
  flushOutbox();
}

function ackHistoryMessages(msgs) {
  if (!S.outbox || !Array.isArray(msgs) || !msgs.length) return;
  var uuids = [];
  msgs.forEach(function (m) {
    var env = m && m.content && E2E.parseEnvelope(m.content);
    if (env && env.u) uuids.push(env.u);
  });
  if (!uuids.length) return;
  var acked = S.outbox.ackUUIDs(uuids);
  acked.forEach(function (it) {
    if (S.outboxInFlight === it.qid) {
      clearTimeout(S.outboxTimer);
      S.outboxInFlight = null;
    }
    removeOutboxCard(it.qid);
  });
}

function flushOutbox() {
  if (!S.outbox || !wsOnline() || !S.helloSeen) return;
  if (S.outboxInFlight) return;

  var pending = S.outbox.listQueue().filter(function (it) { return it.status === "pending"; });
  if (!pending.length) return;

  var item = pending[0];
  var ch = S.channels.get(item.channel);
  if (!ch) {
    var unavail = S.outbox.setStatus(item.qid, "failed", "Conversation unavailable");
    if (unavail) refreshOutboxCard(unavail);
    flushOutbox();
    return;
  }
  // Wait for onChannelKeys if the conversation's current epoch key hasn't arrived yet.
  if (ch.epoch > 0 && !ch.rotatePending && !hasWrapped(ch.id, ch.epoch)) {
    return;
  }

  S.outboxInFlight = item.qid;
  S.outbox.setStatus(item.qid, "sending", "");
  refreshOutboxCard(item);

  clearTimeout(S.outboxTimer);
  S.outboxTimer = setTimeout(function () {
    if (S.outboxInFlight !== item.qid) return;
    S.outboxInFlight = null;
    var cur = S.outbox && S.outbox.getItem(item.qid);
    if (cur) {
      var st = wsOnline() ? "failed" : "pending";
      var errMsg = wsOnline() ? "Send timed out" : "";
      S.outbox.setStatus(item.qid, st, errMsg);
      refreshOutboxCard(cur);
    }
    if (wsOnline()) flushOutbox();
  }, 12000);

  // Encrypt fresh with the conversation's current key epoch (transparently
  // adapting if the channel key rotated while offline) and keep item.uuid.
  sealFor(ch, item.parent, item.payload, { uuid: item.uuid, seq: 0 })
    .then(function (content) {
      if (S.outboxInFlight !== item.qid) return;
      if (!wsOnline()) {
        clearTimeout(S.outboxTimer);
        S.outboxInFlight = null;
        S.outbox.setStatus(item.qid, "pending", "");
        refreshOutboxCard(item);
        return;
      }
      ws.send(JSON.stringify({
        type: "newMessage",
        content: { channel: ch.id, parent: item.parent, content: content },
      }));
    })
    .catch(function (err) {
      if (S.outboxInFlight === item.qid) {
        clearTimeout(S.outboxTimer);
        S.outboxInFlight = null;
      }
      var failed = S.outbox.setStatus(item.qid, "failed", (err && err.message) || "Encryption failed");
      if (failed) refreshOutboxCard(failed);
      flushOutbox();
    });
}

function clearCachedAppShell() {
  try {
    if ("serviceWorker" in navigator && navigator.serviceWorker.controller) {
      navigator.serviceWorker.controller.postMessage({ type: "logout" });
    }
    if (window.caches) {
      caches.keys().then(function (keys) {
        keys.forEach(function (k) {
          if (k.indexOf("hytte-shell-") === 0) {
            caches.open(k).then(function (c) { c.delete("/__app_shell__"); }).catch(function () {});
          }
        });
      }).catch(function () {});
    }
  } catch (_) { /* ignore */ }
}

// ══════════════════════════════════════════════════════════════════════════════
// PHASE 2: ENCRYPTED POLLS, CUSTOM STATUSES, DND/QUIET HOURS, CUSTOM EMOJI
// ══════════════════════════════════════════════════════════════════════════════

// ── Encrypted Polls (Phase 2.1) ─────────────────────────────────────────────

function fmtLocalDateInput(ms) {
  var d = new Date(ms);
  var pad = function (n) { return String(n).padStart(2, "0"); };
  return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate());
}

function fmtLocalTimeInput(ms) {
  var d = new Date(ms);
  var pad = function (n) { return String(n).padStart(2, "0"); };
  return pad(d.getHours()) + ":" + pad(d.getMinutes());
}

function parseLocalDateTime(dateStr, timeStr) {
  if (!dateStr || !timeStr) return 0;
  var dm = /^(\d{4})-(\d{2})-(\d{2})$/.exec(dateStr);
  var tm = /^(\d{2}):(\d{2})$/.exec(timeStr);
  if (!dm || !tm) return 0;
  var d = new Date(Number(dm[1]), Number(dm[2]) - 1, Number(dm[3]), Number(tm[1]), Number(tm[2]), 0, 0);
  var ms = d.getTime();
  return Number.isFinite(ms) ? ms : 0;
}

function customExpiryHTML(boxId, dateName, timeName, summaryId, defaultMs, hidden) {
  var minDate = fmtLocalDateInput(Date.now());
  var defDate = fmtLocalDateInput(defaultMs);
  var defTime = fmtLocalTimeInput(defaultMs);
  return '<div class="custom-expiry-box" id="' + boxId + '"' + (hidden ? " hidden" : "") + ">" +
    '<div class="custom-expiry-grid">' +
      '<label class="auth-field"><span>Date</span>' +
      '<input class="auth-input" type="date" name="' + dateName + '" min="' + minDate + '" value="' + defDate + '"></label>' +
      '<label class="auth-field"><span>Time</span>' +
      '<input class="auth-input" type="time" name="' + timeName + '" value="' + defTime + '"></label>' +
    "</div>" +
    '<div class="custom-expiry-summary" id="' + summaryId + '"></div>' +
    "</div>";
}

function bindCustomExpiry(selectEl, boxId, dateEl, timeEl, summaryId, verb) {
  var box = $(boxId);
  var sum = $(summaryId);
  if (!selectEl || !box) return;
  var refresh = function () {
    var custom = selectEl.value === "custom";
    box.hidden = !custom;
    if (dateEl) dateEl.required = custom;
    if (timeEl) timeEl.required = custom;
    if (!custom || !sum) return;
    var ms = parseLocalDateTime(dateEl && dateEl.value, timeEl && timeEl.value);
    if (!ms) {
      sum.textContent = "Pick a date and time.";
      sum.classList.add("warn");
    } else if (ms <= Date.now()) {
      sum.textContent = "Please choose a time in the future.";
      sum.classList.add("warn");
    } else {
      sum.textContent = verb + " " + fmtFull(ms);
      sum.classList.remove("warn");
    }
  };
  selectEl.addEventListener("change", refresh);
  if (dateEl) dateEl.addEventListener("input", refresh);
  if (timeEl) timeEl.addEventListener("input", refresh);
  refresh();
}

function resolveExpiryValue(selectVal, dateVal, timeVal) {
  if (selectVal === "custom") {
    var ms = parseLocalDateTime(dateVal, timeVal);
    if (!ms || ms <= Date.now()) return { ok: false, error: "Choose a future date and time" };
    return { ok: true, ms: ms };
  }
  var sec = Number(selectVal) || 0;
  return { ok: true, ms: sec > 0 ? Date.now() + sec * 1000 : 0 };
}

function openPollModal(comp, prefill) {
  var target = composerTarget(comp || COMPOSERS.main);
  if (!target) return;
  prefill = prefill || {};
  var opts = (prefill.options && prefill.options.length >= 2) ? prefill.options.slice(0, 10) : ["", ""];
  var optRow = function (val, idx) {
    return '<div class="poll-opt-row">' +
      '<input class="auth-input" type="text" name="opt" maxlength="100" placeholder="Option ' + (idx + 1) + '" value="' + esc(val) + '" autocomplete="off">' +
      '<button type="button" class="btn btn-sm btn-ghost poll-opt-rm" data-act="poll-rm-opt" title="Remove option">&times;</button></div>';
  };
  var defaultCloseMs = Date.now() + 24 * 3600 * 1000;
  var html =
    '<div class="poll-form">' +
    '<label class="auth-field"><span>Question</span>' +
    '<input class="auth-input" type="text" name="question" maxlength="200" placeholder="What should we decide?" value="' + esc(prefill.question || "") + '" required autocomplete="off"></label>' +
    '<div class="auth-field"><span>Options</span><div class="poll-opt-list" id="poll-opt-list">' +
    opts.map(optRow).join("") +
    '</div><button type="button" class="btn btn-sm btn-ghost" data-act="poll-add-opt">+ Add option</button></div>' +
    '<label class="modal-check"><input type="checkbox" name="multi"><span>Allow multiple choices</span></label>' +
    '<label class="modal-check"><input type="checkbox" name="anonymous"><span>Anonymous votes (server &amp; voters never see who picked what)</span></label>' +
    '<label class="auth-field"><span>Auto-close</span>' +
    '<select class="auth-input" name="duration">' +
    '<option value="0">Never (close manually)</option>' +
    '<option value="3600">In 1 hour</option>' +
    '<option value="86400">In 24 hours</option>' +
    '<option value="604800">In 7 days</option>' +
    '<option value="custom">Custom date &amp; time…</option>' +
    '</select></label>' +
    customExpiryHTML("poll-custom-expiry", "closeDate", "closeTime", "poll-expiry-summary", defaultCloseMs, true) +
    '<p class="modal-note">Questions and option labels are end-to-end encrypted; votes use keyed HMAC tags so the server only counts tallies.</p>' +
    "</div>";

  var dlg = dialog("New encrypted poll", html, "Create poll", "Cancel", true);
  var f0 = $("dialog-form");
  if (f0) bindCustomExpiry(f0.duration, "poll-custom-expiry", f0.closeDate, f0.closeTime, "poll-expiry-summary", "Closes");
  dlg.then(function (f) {
    if (!f) return;
    var optInputs = Array.from(f.querySelectorAll('input[name="opt"]'));
    var rawOpts = optInputs.map(function (el) { return el.value; });
    var exp = resolveExpiryValue(f.duration.value, f.closeDate && f.closeDate.value, f.closeTime && f.closeTime.value);
    if (!exp.ok) {
      toast(exp.error, "error");
      return;
    }
    var res = HyttePolls.validatePoll({
      question: f.question.value,
      options: rawOpts,
      multi: !!f.multi.checked,
      anonymous: !!f.anonymous.checked,
      closesAt: exp.ms,
    });
    if (!res.ok) {
      toast(res.error, "error");
      return;
    }
    var pollDef = res.poll;
    var payload = { t: HyttePolls.summarizePoll(pollDef), a: [], poll: pollDef };
    return sealFor(target.ch, target.parent, payload).then(function (content) {
      wsSend("createPoll", {
        channel: target.ch.id,
        parent: target.parent,
        content: content,
        multi: pollDef.multi,
        anonymous: pollDef.anonymous,
        closesAt: pollDef.closesAt,
      });
    });
  }).catch(function (err) { if (err && err.message) toast(err.message, "error"); });
}

function renderPoll(card, ch, pollDef) {
  var box = card.querySelector(".msg-poll");
  if (!box || !pollDef || !window.HyttePolls) return;
  var msg = card._msg || {};
  var env = E2E.parseEnvelope(msg.content);
  if (!env) return;
  var seq = (box._seq || 0) + 1;
  box._seq = seq;

  keyFor(ch.id, env.e).then(function (key) {
    if (!key || box._seq !== seq) return;
    return Promise.all((pollDef.options || []).map(function (o) {
      return E2E.pollTag(key, msg.id, o.id);
    })).then(function (tags) {
      if (box._seq !== seq) return;
      var st = Object.assign({}, msg.poll || {});
      if (S.pollMyTags.has(msg.id)) st.myTags = S.pollMyTags.get(msg.id);
      else if (Array.isArray(st.myTags)) S.pollMyTags.set(msg.id, st.myTags);

      var tally = HyttePolls.computeTallies(pollDef, st, tags, S.me);
      var closed = !!(st.closedAt > 0 || (st.closesAt > 0 && Date.now() >= st.closesAt));
      var canClose = !closed && (isOwn(msg.author) || S.admin);

      box.innerHTML = "";
      var wrap = el("div", "poll-card" + (closed ? " poll-closed" : ""));
      var head = el("div", "poll-head");
      head.appendChild(el("div", "poll-question", pollDef.question));
      var badges = [];
      if (pollDef.anonymous) badges.push("Anonymous");
      if (pollDef.multi) badges.push("Multiple choice");
      if (closed) badges.push("Closed");
      else if (st.closesAt > 0) badges.push("Closes " + fmtFull(st.closesAt));
      if (badges.length) head.appendChild(el("div", "poll-badges", badges.join(" · ")));
      wrap.appendChild(head);

      var list = el("div", "poll-options");
      tally.rows.forEach(function (row) {
        var btn = el("button", "poll-opt" + (row.voted ? " voted" : ""));
        btn.type = "button";
        btn.disabled = closed;
        btn.dataset.act = "vote-poll";
        btn.dataset.id = String(msg.id);
        btn.dataset.tag = row.tag;
        if (!pollDef.anonymous && row.users.length) {
          btn.title = row.users.map(displayName).join(", ");
        }
        var fill = el("span", "poll-opt-fill");
        fill.style.width = row.pct + "%";
        btn.appendChild(fill);
        var content = el("span", "poll-opt-content");
        content.appendChild(el("span", "poll-opt-check", row.voted ? "✓" : ""));
        content.appendChild(el("span", "poll-opt-label", row.label));
        var meta = el("span", "poll-opt-stat", row.count + (tally.totalVoters > 0 ? " (" + row.pct + "%)" : ""));
        content.appendChild(meta);
        btn.appendChild(content);
        list.appendChild(btn);
      });
      wrap.appendChild(list);

      var foot = el("div", "poll-foot");
      var votersText = tally.totalVoters + (tally.totalVoters === 1 ? " voter" : " voters");
      foot.appendChild(el("span", "poll-foot-count", votersText));
      if (canClose) {
        var closeBtn = el("button", "btn btn-sm btn-ghost", "Close poll");
        closeBtn.type = "button";
        closeBtn.dataset.act = "close-poll";
        closeBtn.dataset.id = String(msg.id);
        foot.appendChild(closeBtn);
      }
      wrap.appendChild(foot);
      box.appendChild(wrap);
    });
  });
}

function onPollUpdate(ev) {
  var ch = S.channels.get(ev.channel);
  if (!ch) return;
  cardsFor(ev.id).forEach(function (card) {
    if (!card._msg) return;
    var prevMy = S.pollMyTags.get(ev.id) || (card._msg.poll && card._msg.poll.myTags) || null;
    card._msg.poll = Object.assign({}, ev.poll || {});
    if (prevMy) card._msg.poll.myTags = prevMy;
    var body = card.querySelector(".msg-body");
    if (body && body._poll) renderPoll(card, ch, body._poll);
  });
}

function onPollMyVotes(ev) {
  S.pollMyTags.set(ev.id, Array.isArray(ev.myTags) ? ev.myTags : []);
  cardsFor(ev.id).forEach(function (card) {
    var ch = S.channels.get(Number(card.dataset.channel));
    if (card._msg && card._msg.poll) card._msg.poll.myTags = S.pollMyTags.get(ev.id);
    var body = card.querySelector(".msg-body");
    if (ch && body && body._poll) renderPoll(card, ch, body._poll);
  });
}

// ── Custom Statuses & DND Helpers (Phase 2.2) ───────────────────────────────

function detectedTZ() {
  try { return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch (_) { return "UTC"; }
}

function activeUserStatus(name) {
  if (!name) return null;
  var p = S.profiles.get(name);
  if (!p) return null;
  if (p.statusExpiresAt > 0 && Date.now() >= p.statusExpiresAt) return null;
  if (!p.statusEmoji && !p.statusText) return null;
  return { emoji: p.statusEmoji || "", text: p.statusText || "", expiresAt: p.statusExpiresAt || 0 };
}

function statusEmojiHTML(raw) {
  var s = String(raw || "").trim();
  if (!s) return "";
  return reactionEmojiHTML(s);
}

function userStatusBadgeHTML(name) {
  var st = activeUserStatus(name);
  if (!st) return "";
  var tip = ((st.emoji ? st.emoji + " " : "") + st.text).trim();
  return '<span class="user-status-badge" title="' + esc(tip) + '">' + statusEmojiHTML(st.emoji || "💬") + "</span>";
}

function updateMyStatusUI() {
  var st = activeUserStatus(S.me);
  var chip = $("user-chip-status");
  if (chip) {
    chip.hidden = !st;
    chip.innerHTML = st ? statusEmojiHTML(st.emoji || "💬") : "";
    chip.title = st ? ((st.emoji ? st.emoji + " " : "") + st.text).trim() : "";
  }
  var lbl = $("status-label");
  if (lbl) {
    if (!st) {
      lbl.textContent = "";
    } else {
      lbl.innerHTML = (st.emoji ? statusEmojiHTML(st.emoji) + (st.text ? " " : "") : "") + esc((st.text || "").slice(0, 16));
    }
  }
}

function onUserStatus(ev) {
  var p = S.profiles.get(ev.user) || { fullName: "", nickname: "", avatar: "" };
  p.statusEmoji = ev.statusEmoji || "";
  p.statusText = ev.statusText || "";
  p.statusExpiresAt = ev.statusExpiresAt || 0;
  S.profiles.set(ev.user, p);
  if (ev.user === S.me) updateMyStatusUI();
  renderSidebar();
  renderHeader();
}

function openStatusModal() {
  var cur = activeUserStatus(S.me) || { emoji: "", text: "", expiresAt: 0 };
  var hasExistingExpiry = cur.expiresAt > Date.now();
  var defaultExpMs = hasExistingExpiry ? cur.expiresAt : Date.now() + 2 * 3600 * 1000;
  var presets = [
    ["📅", "In a meeting", 3600],
    ["🎯", "Focusing", 7200],
    ["🍽️", "Out for lunch", 3600],
    ["🌴", "Out of office", 86400],
  ];
  var html =
    '<div class="status-form">' +
    '<div class="status-presets">' +
    presets.map(function (p) {
      return '<button type="button" class="btn btn-sm" data-act="status-preset" data-emoji="' + esc(p[0]) +
        '" data-text="' + esc(p[1]) + '" data-sec="' + p[2] + '">' + esc(p[0] + " " + p[1]) + "</button>";
    }).join("") +
    "</div>" +
    '<div class="status-inputs">' +
    '<div class="auth-field status-emoji-field"><span>Emoji</span>' +
    '<div class="status-emoji-wrap">' +
    '<button type="button" class="btn status-emoji-btn" id="status-emoji-btn" data-act="status-emoji-pick" title="Choose emoji (including custom server emoji)">' + (cur.emoji ? statusEmojiHTML(cur.emoji) : "😊") + "</button>" +
    '<input type="hidden" name="emoji" value="' + esc(cur.emoji) + '">' +
    "</div></div>" +
    '<label class="auth-field status-text-field"><span>Status</span>' +
    '<input class="auth-input" type="text" name="text" maxlength="100" placeholder="What\'s your status?" value="' + esc(cur.text) + '" autocomplete="off"></label>' +
    "</div>" +
    '<label class="auth-field"><span>Clear after</span>' +
    '<select class="auth-input" name="clearAfter">' +
    '<option value="0"' + (hasExistingExpiry ? "" : " selected") + ">Don't clear</option>" +
    '<option value="1800">30 minutes</option>' +
    '<option value="3600">1 hour</option>' +
    '<option value="7200">2 hours</option>' +
    '<option value="14400">4 hours</option>' +
    '<option value="86400">24 hours</option>' +
    '<option value="custom"' + (hasExistingExpiry ? " selected" : "") + ">Custom date &amp; time…</option>" +
    "</select></label>" +
    customExpiryHTML("status-custom-expiry", "expDate", "expTime", "status-expiry-summary", defaultExpMs, !hasExistingExpiry) +
    (cur.emoji || cur.text ? '<button type="button" class="btn btn-sm btn-ghost" data-act="status-clear">Clear current status</button>' : "") +
    "</div>";
  var dlg = dialog("Set your status", html, "Save status", "Cancel");
  var f0 = $("dialog-form");
  if (f0) bindCustomExpiry(f0.clearAfter, "status-custom-expiry", f0.expDate, f0.expTime, "status-expiry-summary", "Clears");
  dlg.then(function (f) {
    if (!f) return;
    var emoji = f.emoji.value.trim();
    var text = f.text.value.trim();
    var expMs = 0;
    if (emoji || text) {
      var exp = resolveExpiryValue(f.clearAfter.value, f.expDate && f.expDate.value, f.expTime && f.expTime.value);
      if (!exp.ok) {
        toast(exp.error, "error");
        return;
      }
      expMs = exp.ms;
    }
    wsSend("setStatus", { emoji: emoji, text: text, expiresAt: expMs });
  });
}

// ── Custom Server Emoji (Phase 2.3) ─────────────────────────────────────────

function setCustomEmojiList(list) {
  S.customEmoji = new Map();
  (list || []).forEach(function (ce) {
    if (ce && ce.name) S.customEmoji.set(ce.name.toLowerCase(), ce);
  });
  _emojiCatalog = null;
}

function onCustomEmojiEvent(ev) {
  setCustomEmojiList(ev.emoji || []);
  updateMyStatusUI();
  renderSidebar();
  renderHeader();
  S.channels.forEach(function (ch) { if (ch.loaded) rerenderChannel(ch); });
  if ($("custom-emoji-grid")) renderCustomEmojiModalList();
}

function customEmojiFromReaction(emoji) {
  var m = /^:([a-z0-9][a-z0-9_-]{1,31}):$/.exec(String(emoji || ""));
  return m && S.customEmoji ? (S.customEmoji.get(m[1]) || null) : null;
}

function reactionEmojiHTML(emoji) {
  var ce = customEmojiFromReaction(emoji);
  if (ce) return '<img class="custom-emoji" src="' + esc(ce.url) + '" alt="' + esc(emoji) + '">';
  return esc(emoji);
}

var CUSTOM_EMOJI_RE = /:([a-z0-9][a-z0-9_-]{1,31}):/g;

// decorateCustomEmoji replaces :custom_name: in plain text nodes (outside code
// and links) with trusted <img> elements after DOMPurify runs.
function decorateCustomEmoji(root) {
  if (!S.customEmoji || !S.customEmoji.size) return;
  var walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
    acceptNode: function (n) {
      return n.parentElement.closest("code, pre, a") ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT;
    },
  });
  var nodes = [];
  while (walker.nextNode()) if (walker.currentNode.nodeValue.indexOf(":") >= 0) nodes.push(walker.currentNode);
  nodes.forEach(function (node) {
    var text = node.nodeValue;
    var re = new RegExp(CUSTOM_EMOJI_RE.source, "g");
    var frag = document.createDocumentFragment();
    var last = 0, m, any = false;
    while ((m = re.exec(text))) {
      var ce = S.customEmoji.get(m[1]);
      if (!ce) continue;
      any = true;
      if (m.index > last) frag.appendChild(document.createTextNode(text.slice(last, m.index)));
      var img = document.createElement("img");
      img.className = "custom-emoji";
      img.src = ce.url;
      img.alt = ":" + ce.name + ":";
      img.title = ":" + ce.name + ":";
      frag.appendChild(img);
      last = m.index + m[0].length;
    }
    if (!any) return;
    if (last < text.length) frag.appendChild(document.createTextNode(text.slice(last)));
    node.parentNode.replaceChild(frag, node);
  });
}

function canUploadEmoji() {
  return S.admin || S.policy.customEmoji === "everyone";
}

function renderCustomEmojiModalList() {
  var grid = $("custom-emoji-grid");
  if (!grid) return;
  var list = Array.from(S.customEmoji.values()).sort(function (a, b) { return a.name.localeCompare(b.name); });
  if (!list.length) {
    grid.innerHTML = '<p class="modal-note">No custom emoji uploaded on this server yet.</p>';
    return;
  }
  grid.innerHTML = list.map(function (ce) {
    var canDel = S.admin || (ce.createdBy && ce.createdBy === S.me);
    return '<div class="ce-row">' +
      '<img class="custom-emoji custom-emoji-lg" src="' + esc(ce.url) + '" alt=":' + esc(ce.name) + ':">' +
      '<div class="ce-meta"><span class="auth-mono">:' + esc(ce.name) + ":</span>" +
      (ce.createdBy ? '<small>by ' + esc(displayName(ce.createdBy)) + "</small>" : "") + "</div>" +
      (canDel ? '<button type="button" class="btn btn-sm btn-ghost btn-danger-ghost" data-act="emoji-delete" data-name="' + esc(ce.name) + '">Delete</button>' : "") +
      "</div>";
  }).join("");
}

function openCustomEmojiModal() {
  var uploadBox = canUploadEmoji()
    ? '<div class="ce-upload">' +
      '<div class="ce-picker-row">' +
        '<div class="ce-preview" id="ce-preview"><span class="ce-preview-empty">✨</span></div>' +
        '<div class="ce-picker-controls">' +
          '<div class="ce-picker-btns">' +
            '<button type="button" class="btn btn-sm" data-act="emoji-pick">Choose image</button>' +
            '<span class="ce-file-label" id="ce-file-label">No image selected</span>' +
          '</div>' +
          '<small class="auth-hint">PNG, WebP or GIF · max 256 KiB (static images resized to 128 px).</small>' +
        '</div>' +
        '<input type="file" id="ce-file" accept="image/png,image/webp,image/gif" hidden>' +
      '</div>' +
      '<div class="ce-name-row">' +
        '<label class="auth-field"><span>Shortcode name</span>' +
        '<input class="auth-input auth-mono" type="text" id="ce-name" maxlength="32" placeholder="e.g. party_parrot" pattern="[a-z0-9][a-z0-9_-]{1,31}" autocomplete="off"></label>' +
        '<button type="button" class="btn btn-accent ce-submit" data-act="emoji-upload">Upload</button>' +
      '</div>' +
      "</div>"
    : '<p class="modal-note">Only server admins can upload new custom emoji. You can use any emoji below with <code>:name:</code> or in reactions.</p>';
  var html = uploadBox + '<div class="ce-grid" id="custom-emoji-grid"></div>';
  dialog("Custom server emoji", html, null, "Close", true);
  renderCustomEmojiModalList();
  var fileEl = $("ce-file");
  if (fileEl) {
    fileEl.addEventListener("change", function () {
      var file = fileEl.files && fileEl.files[0];
      var lbl = $("ce-file-label");
      var prev = $("ce-preview");
      if (!file) {
        if (lbl) lbl.textContent = "No image selected";
        if (prev) prev.innerHTML = '<span class="ce-preview-empty">✨</span>';
        return;
      }
      if (lbl) lbl.textContent = file.name + " · " + fmtSize(file.size);
      if (prev) {
        var url = URL.createObjectURL(file);
        prev.innerHTML = "";
        var img = document.createElement("img");
        img.src = url;
        img.alt = file.name;
        img.onload = function () { URL.revokeObjectURL(url); };
        prev.appendChild(img);
      }
      var nameEl = $("ce-name");
      if (nameEl && !nameEl.value.trim()) {
        var suggested = file.name.replace(/\.[^.]+$/, "").toLowerCase().replace(/[^a-z0-9_-]+/g, "_").replace(/^[^a-z0-9]+/, "").slice(0, 32);
        if (suggested.length >= 2) nameEl.value = suggested;
      }
    });
  }
}

function uploadCustomEmoji() {
  var nameEl = $("ce-name"), fileEl = $("ce-file");
  if (!nameEl || !fileEl) return;
  var name = nameEl.value.trim().toLowerCase();
  var file = fileEl.files && fileEl.files[0];
  if (!/^[a-z0-9][a-z0-9_-]{1,31}$/.test(name)) {
    toast("Emoji name must be 2–32 characters: a-z, 0-9, '-' or '_'", "error");
    return;
  }
  if (!file) {
    toast("Choose a PNG, WebP, or GIF image", "error");
    return;
  }
  var fd = new FormData();
  fd.append("name", name);
  fd.append("file", file);
  fetch("/emoji", {
    method: "POST",
    credentials: "same-origin",
    headers: { "X-CSRF-Token": csrf() },
    body: fd,
  }).then(function (r) {
    return r.json().catch(function () { return {}; }).then(function (d) {
      if (!r.ok) throw new Error(d.error || "HTTP " + r.status);
      return d;
    });
  }).then(function (ce) {
    nameEl.value = "";
    fileEl.value = "";
    var lbl = $("ce-file-label");
    if (lbl) lbl.textContent = "No image selected";
    var prev = $("ce-preview");
    if (prev) prev.innerHTML = '<span class="ce-preview-empty">✨</span>';
    toast("Added :" + ce.name + ":", "success");
  }).catch(function (err) { toast(err.message || "Upload failed", "error"); });
}

function deleteCustomEmoji(name) {
  fetch("/emoji/" + encodeURIComponent(name), {
    method: "DELETE",
    credentials: "same-origin",
    headers: { "X-CSRF-Token": csrf() },
  }).then(function (r) {
    if (!r.ok) return r.json().catch(function () { return {}; }).then(function (d) { throw new Error(d.error || "HTTP " + r.status); });
  }).then(function () {
    toast("Deleted :" + name + ":", "success");
  }).catch(function (err) { toast(err.message || "Delete failed", "error"); });
}

// ══════════════════════════════════════════════════════════════════════════════
// PHASE 3: ACTIVE SESSIONS, OIDC/SSO, RETENTION, BRANDING, INVITES, STORAGE
// ══════════════════════════════════════════════════════════════════════════════

// ── 3.1 Active Sessions & Device Management ─────────────────────────────────

function openSessionsModal() {
  fetch("/auth/sessions", { credentials: "same-origin", cache: "no-store" })
    .then(function (r) { return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; }); })
    .then(function (data) {
      var list = data.sessions || [];
      var others = list.filter(function (s) { return !s.current; }).length;
      var rows = list.map(function (s) {
        var dev = window.HytteSessions ? HytteSessions.parseUA(s.userAgent) : (s.userAgent || "Browser");
        var badges = (s.current ? '<span class="admin-tag">this device</span>' : "") +
          (s.hasPush ? '<span class="admin-tag">push enabled</span>' : "");
        var sub = "Signed in " + fmtDate(s.createdAt) +
          (s.lastSeenAt ? " · active " + relTime(s.lastSeenAt * 1000) : "");
        return '<div class="admin-row"><div><b>' + esc(dev) + "</b> " + badges +
          '<div class="admin-sub">' + esc(sub) + "</div></div>" +
          '<div class="admin-acts">' +
          (!s.current ? '<button type="button" class="btn btn-sm btn-danger-ghost" data-act="session-revoke" data-id="' + esc(s.id) + '">Sign out</button>' : "") +
          "</div></div>";
      }).join("");
      var html =
        '<div class="admin-bar"><span class="admin-sub">' + list.length + (list.length === 1 ? " active session" : " active sessions") + "</span>" +
        (others > 0 ? '<button type="button" class="btn btn-sm btn-danger-ghost" data-act="session-revoke-others">Sign out all other devices</button>' : "") +
        "</div>" + (rows || '<p class="modal-note">No active sessions found.</p>');
      dialog("Active sessions", html, null, "Close", true);
    }).catch(function (err) { toast(err.message || "Could not load sessions", "error"); });
}

// ── 3.2 OIDC / SSO User Management & First-Time E2E Setup ───────────────────

function openSSOManageModal() {
  fetch("/auth/oidc/status", { credentials: "same-origin", cache: "no-store" })
    .then(function (r) { return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; }); })
    .then(function (st) {
      var ids = st.identities || [];
      var rows = ids.map(function (oi) {
        return '<div class="admin-row"><div><b>' + esc(oi.email || oi.subject) + "</b>" +
          '<div class="admin-sub">' + esc(oi.issuer) + " · linked " + esc(fmtDate(oi.linkedAt)) + "</div></div>" +
          '<div class="admin-acts"><button type="button" class="btn btn-sm btn-danger-ghost" data-act="sso-unlink" data-issuer="' + esc(oi.issuer) + '" data-subject="' + esc(oi.subject) + '">Unlink</button></div></div>';
      }).join("");
      var html =
        '<p class="modal-note">Link your account to this server\'s single sign-on provider (Keycloak, Authentik, Authelia, Pocket ID, etc.) while keeping your existing end-to-end encryption keys and chat history.</p>' +
        (rows || '<p class="modal-note">No SSO identities linked to your account yet.</p>') +
        (st.configured ? '<div class="modal-actions" style="justify-content:flex-start;margin-top:12px"><button type="button" class="btn btn-accent" data-act="sso-link">Link ' + esc(st.buttonLabel || "SSO") + "</button></div>" : '<p class="modal-note">Single sign-on is not currently enabled on this server.</p>');
      dialog("Single sign-on (SSO)", html, null, "Close", true);
    }).catch(function (err) { toast(err.message || "Could not load SSO status", "error"); });
}

// setupOIDCKeys runs once after just-in-time OIDC account creation so the user
// generates their X25519/Ed25519 identity keys and local unlock passphrase.
function setupOIDCKeys() {
  return new Promise(function (resolve) {
    var modal = $("e2e-setup-modal");
    var form = $("e2e-setup-form");
    modal.hidden = false;
    form.password.focus();
    form.onsubmit = function (e) {
      e.preventDefault();
      var pw = form.password.value;
      if (pw.length < 10) return toast("Use a passphrase of at least 10 characters", "error");
      if (pw !== form.password2.value) return toast("The passphrases don't match", "error");
      var btn = form.querySelector('button[type="submit"].btn-accent');
      btn.disabled = true;
      btn.textContent = "Creating keys…";
      var identity;
      E2E.generateIdentity()
        .then(function (id) {
          identity = id;
          return E2E.accountFor(S.me, pw, id);
        })
        .then(function (acc) {
          return apiPost("/auth/oidc/setup-keys", acc);
        })
        .then(function (res) {
          return E2E.importIdentity(identity.priv).then(function (k) {
            return Keystore.save(S.me, res.keyId, k, !form.public.checked);
          });
        })
        .then(function () {
          modal.hidden = true;
          form.reset();
          resolve();
        })
        .catch(function (err) {
          toast(err.message || "Could not create encryption keys", "error");
          btn.disabled = false;
          btn.textContent = "Create encryption keys";
        });
    };
  });
}

// ── 3.3 Disappearing Messages / Channel Retention ───────────────────────────

function openRetentionModal() {
  var ch = currentChannel();
  if (!ch) return;
  if (ch.kind === "channel" && !S.admin) {
    toast("Only admins can change message retention in public channels", "warn");
    return;
  }
  var cur = Number(ch.retentionSeconds) || 0;
  var opts = [
    [0, "Off (keep messages forever)"],
    [86400, "24 hours"],
    [604800, "7 days"],
    [2592000, "30 days"],
    [7776000, "90 days"],
  ];
  var html =
    '<p class="modal-note">Messages older than the selected period are automatically deleted from the server (pinned messages are kept).</p>' +
    '<div class="radio-list">' + opts.map(function (o) {
      return '<label class="modal-check"><input type="radio" name="seconds" value="' + o[0] + '"' + (o[0] === cur ? " checked" : "") + "><span>" + esc(o[1]) + "</span></label>";
    }).join("") + "</div>";
  dialog("Message retention · " + channelLabel(ch), html, "Save").then(function (f) {
    if (!f) return;
    wsSend("setRetention", { channel: ch.id, seconds: Number(f.seconds.value) || 0 });
  });
}

function onChannelPruned(ev) {
  var ch = S.channels.get(ev.channel);
  var cutoff = Number(ev.cutoffMs) || 0;
  if (!ch || !cutoff) return;
  if (ch.pane) {
    var list = ch.pane.querySelector(".msgs");
    if (list) {
      var removed = false;
      list.querySelectorAll(".msg").forEach(function (card) {
        var ts = Number(card.dataset.ts) || 0;
        if (ts > 0 && ts < cutoff && !card.classList.contains("pinned")) {
          card.remove();
          removed = true;
        }
      });
      if (removed) regroup(list);
    }
  }
  if (S.index) {
    var drop = [];
    S.index.docs.forEach(function (d) {
      if (d.c === ch.id && d.ts > 0 && d.ts < cutoff) drop.push(d.id);
    });
    drop.forEach(function (id) { S.index.remove(id); });
  }
  if (S.outbox) S.outbox.pruneChannelBefore(ch.id, cutoff);
}

// ── 3.2/3.4/3.5 Admin OIDC, Branding, Invites & Storage ─────────────────────

function renderAdminOIDCBox(st) {
  var o = Object.assign({
    enabled: false, issuer: "", clientId: "", hasClientSecret: false,
    scopes: "openid profile email", buttonLabel: "Sign in with SSO",
    autoRegister: false, disableLocalLogin: false, adminClaim: "", adminValue: "", trustIdpMfa: false,
  }, st.oidc || {}, oidcDraft || {});
  oidcDraft = null;
  var dis = st.isOwner ? "" : " disabled";
  var statusTag = st.oidc && st.oidc.configured
    ? '<span class="admin-tag">enabled</span>'
    : o.enabled ? '<span class="admin-tag warn">incomplete</span>' : '<span class="admin-tag">off</span>';
  var cb = location.origin + "/auth/oidc/callback";
  return '<div class="admin-smtp" id="admin-oidc" style="margin-top:14px">' +
    '<div class="admin-bar"><div><b>Single Sign-On (OIDC)</b> ' + statusTag +
      '<div class="admin-sub">Works with Keycloak, Authentik, Authelia, Pocket ID, Entra ID, and Google Workspace. Callback URL: <code>' + esc(cb) + "</code></div></div>" +
      '<label class="modal-check admin-smtp-toggle"><input type="checkbox" data-oidc="enabled"' + (o.enabled ? " checked" : "") + dis + "><span>Enabled</span></label></div>" +
    '<div class="admin-smtp-grid">' +
      '<label class="auth-field"><span>Issuer URL</span><input class="auth-input" data-oidc="issuer" maxlength="512" placeholder="https://keycloak.example.com/realms/myteam" value="' + esc(o.issuer) + '" autocomplete="off"' + dis + "></label>" +
      '<label class="auth-field"><span>Client ID</span><input class="auth-input" data-oidc="clientId" maxlength="256" placeholder="hytte" value="' + esc(o.clientId) + '" autocomplete="off"' + dis + "></label>" +
    "</div>" +
    '<div class="admin-smtp-grid">' +
      '<label class="auth-field"><span>Client secret <small>(optional for PKCE)</small></span><input class="auth-input" type="password" data-oidc="clientSecret" maxlength="512" placeholder="' + (o.hasClientSecret ? "•••••••• (saved — leave blank to keep)" : "Optional client secret") + '" autocomplete="new-password"' + dis + "></label>" +
      '<label class="auth-field"><span>Button label</span><input class="auth-input" data-oidc="buttonLabel" maxlength="64" placeholder="Sign in with Keycloak" value="' + esc(o.buttonLabel) + '" autocomplete="off"' + dis + "></label>" +
    "</div>" +
    '<div class="admin-smtp-grid">' +
      '<label class="auth-field"><span>Scopes</span><input class="auth-input auth-mono" data-oidc="scopes" maxlength="256" value="' + esc(o.scopes) + '" autocomplete="off"' + dis + "></label>" +
      '<label class="auth-field"><span>Admin role claim (optional)</span><input class="auth-input auth-mono" data-oidc="adminClaim" maxlength="128" placeholder="groups or realm_access.roles" value="' + esc(o.adminClaim) + '" autocomplete="off"' + dis + "></label>" +
    "</div>" +
    '<div class="admin-smtp-grid">' +
      '<label class="auth-field"><span>Admin role value</span><input class="auth-input auth-mono" data-oidc="adminValue" maxlength="128" placeholder="hytte-admins" value="' + esc(o.adminValue) + '" autocomplete="off"' + dis + "></label>" +
      '<div class="oidc-checks">' +
        '<label class="modal-check"><input type="checkbox" data-oidc="autoRegister"' + (o.autoRegister ? " checked" : "") + dis + '><span>Auto-create accounts on first SSO login</span></label>' +
        '<label class="modal-check"><input type="checkbox" data-oidc="trustIdpMfa"' + (o.trustIdpMfa ? " checked" : "") + dis + '><span>Trust IdP MFA (satisfies require MFA)</span></label>' +
        '<label class="modal-check"><input type="checkbox" data-oidc="disableLocalLogin"' + (o.disableLocalLogin ? " checked" : "") + dis + '><span>Disable local password login</span></label>' +
      "</div>" +
    "</div>" +
    (o.hasClientSecret && st.isOwner ? '<label class="modal-check admin-smtp-clear"><input type="checkbox" data-oidc="clearSecret"><span>Clear saved client secret</span></label>' : "") +
    '<div class="admin-smtp-foot">' +
      (st.isOwner
        ? '<span class="admin-sub">Defaults load from <code>HYTTE_OIDC_*</code>; saving here overrides them.</span>' +
          '<div class="admin-acts"><button type="button" class="btn btn-sm" data-act="admin-oidc-test">Test discovery</button>' +
          '<button type="button" class="btn btn-sm btn-accent" data-act="admin-oidc-save">Save SSO settings</button></div>'
        : '<span class="admin-sub">Only an instance owner can edit or test SSO settings.</span>') +
    "</div></div>";
}

function readOIDCForm() {
  var box = $("admin-oidc");
  if (!box) return null;
  var get = function (k) { var e = box.querySelector('[data-oidc="' + k + '"]'); return e ? e.value.trim() : ""; };
  var chk = function (k) { var e = box.querySelector('[data-oidc="' + k + '"]'); return !!(e && e.checked); };
  var secEl = box.querySelector('[data-oidc="clientSecret"]');
  return {
    enabled: chk("enabled"),
    issuer: get("issuer"),
    clientId: get("clientId"),
    clientSecret: secEl ? secEl.value : "",
    clearSecret: chk("clearSecret"),
    scopes: get("scopes") || "openid profile email",
    buttonLabel: get("buttonLabel") || "Sign in with SSO",
    adminClaim: get("adminClaim"),
    adminValue: get("adminValue"),
    autoRegister: chk("autoRegister"),
    trustIdpMfa: chk("trustIdpMfa"),
    disableLocalLogin: chk("disableLocalLogin"),
  };
}

function adminOIDCSave() {
  var form = readOIDCForm();
  if (!form) return;
  if (form.enabled && (!form.issuer || !form.clientId)) {
    return toast("Enter an Issuer URL and Client ID to enable SSO", "error");
  }
  oidcDraft = form;
  dialog("Save SSO settings?",
    '<p class="modal-text">Confirm with your owner password to update the server\'s OpenID Connect settings.</p>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Save").then(function (f) {
    if (!f) return openAdmin("settings");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/oidc", Object.assign({}, form, { auth: auth }));
    }).then(function () {
      oidcDraft = null;
      toast("SSO settings saved", "success");
      openAdmin("settings");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("settings"); });
}

function adminOIDCTest() {
  var form = readOIDCForm();
  var issuer = (form && form.issuer) || (lastAdminState && lastAdminState.oidc && lastAdminState.oidc.issuer) || "";
  if (!issuer) return toast("Enter an Issuer URL first", "error");
  apiPost("/admin/oidc/test", { issuer: issuer }).then(function (res) {
    toast("Discovery OK (" + res.jwksKeys + " signing keys found for " + res.issuer + ")", "success");
  }).catch(function (err) { toast(err.message || "Discovery failed", "error"); });
}

function renderAdminBrandingBox(st) {
  var b = st.branding || { name: "hytte", welcome: "", logoUrl: "" };
  var dis = st.isOwner ? "" : " disabled";
  return '<div class="admin-smtp" id="admin-branding" style="margin-top:14px">' +
    '<div class="admin-bar"><div><b>Workspace branding</b>' +
      '<div class="admin-sub">Customize the instance name, logo, and login tagline.</div></div></div>' +
    '<div class="ce-picker-row" style="margin-bottom:8px">' +
      '<div class="ce-preview" id="brand-logo-preview">' +
        (b.logoUrl ? '<img src="' + esc(b.logoUrl) + '" alt="logo">' : '<span class="ce-preview-empty">🏠</span>') +
      "</div>" +
      '<div class="ce-picker-controls"><div class="ce-picker-btns">' +
        (st.isOwner ? '<button type="button" class="btn btn-sm" data-act="admin-brand-logo-pick">Upload logo</button>' : "") +
        (st.isOwner && b.logoUrl ? '<button type="button" class="btn btn-sm btn-ghost" data-act="admin-brand-logo-del">Remove</button>' : "") +
      '</div><small class="auth-hint">PNG, WebP or JPEG · resized to 128 px (max 1 MiB).</small></div>' +
      '<input type="file" id="brand-logo-file" accept="image/png,image/webp,image/jpeg" hidden>' +
    "</div>" +
    '<div class="admin-smtp-grid">' +
      '<label class="auth-field"><span>Workspace name</span><input class="auth-input" data-brand="name" maxlength="48" value="' + esc(b.name || "hytte") + '"' + dis + "></label>" +
      '<label class="auth-field"><span>Login tagline / welcome</span><input class="auth-input" data-brand="welcome" maxlength="200" value="' + esc(b.welcome || "") + '"' + dis + "></label>" +
    "</div>" +
    '<div class="admin-smtp-foot">' +
      (st.isOwner
        ? '<span class="admin-sub">Reload the page after saving to see header updates.</span>' +
          '<button type="button" class="btn btn-sm btn-accent" data-act="admin-brand-save">Save branding</button>'
        : '<span class="admin-sub">Only an instance owner can edit workspace branding.</span>') +
    "</div></div>";
}

function adminBrandSave() {
  var box = $("admin-branding");
  if (!box) return;
  var name = (box.querySelector('[data-brand="name"]').value || "").trim();
  var welcome = (box.querySelector('[data-brand="welcome"]').value || "").trim();
  dialog("Save workspace branding?",
    '<p class="modal-text">Confirm with your owner password to update branding.</p>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Save").then(function (f) {
    if (!f) return openAdmin("settings");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/branding", { name: name, welcome: welcome, auth: auth });
    }).then(function () {
      toast("Branding saved", "success");
      openAdmin("settings");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("settings"); });
}

function adminBrandLogoPick() {
  var inp = $("brand-logo-file");
  if (!inp) return;
  inp.onchange = function () {
    var file = inp.files && inp.files[0];
    if (!file) return;
    var fd = new FormData();
    fd.append("file", file);
    fetch("/admin/branding/logo", {
      method: "POST", credentials: "same-origin", headers: { "X-CSRF-Token": csrf() }, body: fd,
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; });
    }).then(function () {
      toast("Workspace logo updated", "success");
      openAdmin("settings");
    }).catch(function (err) { toast(err.message || "Logo upload failed", "error"); });
  };
  inp.click();
}

function adminBrandLogoDel() {
  fetch("/admin/branding/logo", {
    method: "DELETE", credentials: "same-origin", headers: { "X-CSRF-Token": csrf() },
  }).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    toast("Workspace logo removed", "success");
    openAdmin("settings");
  }).catch(function (err) { toast(err.message || "Could not remove logo", "error"); });
}

function adminInviteCreate() {
  var html =
    '<label class="auth-field"><span>Label <small>(optional)</small></span>' +
    '<input class="auth-input" name="label" maxlength="80" placeholder="e.g. Engineering onboarding" autocomplete="off"></label>' +
    '<label class="auth-field"><span>Max uses <small>(0 = unlimited)</small></span>' +
    '<input class="auth-input" type="number" name="maxUses" min="0" max="10000" value="10"></label>' +
    '<label class="auth-field"><span>Expires after</span>' +
    '<select class="auth-input" name="ttlHours">' +
    '<option value="24">24 hours</option><option value="168" selected>7 days</option><option value="720">30 days</option><option value="never">Never</option>' +
    "</select></label>";
  dialog("New reusable invite link", html, "Create link").then(function (f) {
    if (!f) return openAdmin("users");
    return apiPost("/admin/invites", {
      label: f.label.value.trim(),
      maxUses: Number(f.maxUses.value) || 0,
      ttlHours: Number(f.ttlHours.value) || 0,
      neverExpire: f.ttlHours.value === "never",
    }).then(function (res) {
      var link = (res && res.link) || "";
      copyText(link).catch(function () {});
      return dialog("Invite link created",
        '<p class="modal-note">Share this link with the people you want to invite. It is only displayed once.</p>' +
        '<code class="recovery-key" style="font-size:12px;word-break:break-all">' + esc(link) + "</code>",
        null, "Done").then(function () { openAdmin("users"); });
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("users"); });
}

function adminInviteRevoke(id) {
  confirmDialog("Revoke invite link?", "People with this link will no longer be able to sign up. Existing accounts are unaffected.", "Revoke")
    .then(function (ok) {
      if (!ok) return openAdmin("users");
      return apiPost("/admin/invites/revoke", { id: id }).then(function () {
        toast("Invite link revoked", "success");
        openAdmin("users");
      });
    }).catch(function (err) { toast(err.message, "error"); openAdmin("users"); });
}

// ── Admin → Bots (Phase 5.2) ──
function botChannelPicker(selected) {
  // H-1: only private channels this admin is a member of can be offered
  // (the server refuses the others and keeps the bot's memberships there).
  var chans = ((lastAdminState && lastAdminState.channels) || []).filter(function (c) {
    return !c.archived && (c.kind !== "private" || S.channels.has(c.id));
  });
  if (!chans.length) return '<p class="modal-note">No channels yet.</p>';
  var sel = new Set(selected || []);
  return '<div class="bot-channel-pick">' + chans.map(function (c) {
    return '<label class="bot-channel-opt"><input type="checkbox" name="ch" value="' + c.id + '"' + (sel.has(c.id) ? " checked" : "") + "> " +
      (c.kind === "private" ? "🔒 " : "#") + esc(c.name) + "</label>";
  }).join("") + "</div>";
}

function pickedChannels(f) {
  return checkedValues(f, "ch").map(Number);
}

function showBotToken(name, token) {
  copyText(token).catch(function () {});
  var host = location.origin;
  return dialog("Token for @" + name,
    '<p class="modal-note">Copied to the clipboard. It is only displayed once — store it in your CI secrets or bot config.</p>' +
    '<code class="recovery-key" style="font-size:12px;word-break:break-all">' + esc(token) + "</code>" +
    '<p class="modal-note">Initialize the bot\'s E2E identity:</p>' +
    '<code class="recovery-key" style="font-size:12px;word-break:break-all">hytte-bot init --server ' + esc(host) + " --token " + esc(token) + "</code>",
    null, "Done").then(function () { openAdmin("bots"); });
}

function adminBotCreate() {
  var html =
    '<label class="auth-field"><span>Username</span>' +
    '<input class="auth-input" name="username" maxlength="32" placeholder="e.g. deploybot" autocomplete="off" required></label>' +
    '<label class="auth-field"><span>Display name <small>(optional)</small></span>' +
    '<input class="auth-input" name="fullName" maxlength="80" placeholder="e.g. Deploy Bot" autocomplete="off"></label>' +
    '<label class="auth-field"><span>Token name <small>(optional)</small></span>' +
    '<input class="auth-input" name="tokenName" maxlength="64" placeholder="e.g. github-actions" autocomplete="off"></label>' +
    '<div class="auth-field"><span>Channels</span>' + botChannelPicker([]) + "</div>" +
    '<p class="modal-note">The bot can only read and post in the channels you assign. Members re-share the channel key with it once it has run <code>hytte-bot init</code>.</p>';
  dialog("Create bot", html, "Create bot").then(function (f) {
    if (!f) return openAdmin("bots");
    return apiPost("/admin/bots", {
      username: f.username.value.trim(),
      fullName: f.fullName.value.trim(),
      tokenName: f.tokenName.value.trim(),
      channels: pickedChannels(f),
    }).then(function (res) { return showBotToken(res.username, res.token); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("bots"); });
}

function adminBotChannels(el) {
  var id = Number(el.dataset.id), name = el.dataset.name;
  var bot = ((lastAdminState && lastAdminState.bots) || []).find(function (b) { return b.id === id; });
  var cur = ((bot && bot.channels) || []).map(function (c) { return c.id; });
  dialog("Channels for @" + name, botChannelPicker(cur) +
    '<p class="modal-note">Removing a channel rotates its key so the bot can\'t read future messages.</p>', "Save")
    .then(function (f) {
      if (!f) return openAdmin("bots");
      return apiPost("/admin/bots/channels", { userId: id, channels: pickedChannels(f) }).then(function () {
        toast("Bot channels updated", "success");
        openAdmin("bots");
      });
    }).catch(function (err) { toast(err.message, "error"); openAdmin("bots"); });
}

function adminBotTokenNew(el) {
  var id = Number(el.dataset.id), name = el.dataset.name;
  dialog("New token for @" + name,
    '<label class="auth-field"><span>Token name</span><input class="auth-input" name="name" maxlength="64" placeholder="e.g. grafana-bridge" autocomplete="off"></label>',
    "Create token").then(function (f) {
      if (!f) return openAdmin("bots");
      return apiPost("/admin/bots/tokens", { userId: id, name: f.name.value.trim() })
        .then(function (res) { return showBotToken(name, res.token); });
    }).catch(function (err) { toast(err.message, "error"); openAdmin("bots"); });
}

function adminBotTokenRevoke(el) {
  confirmDialog("Revoke bot token?", "Clients using this token are disconnected immediately and can no longer sign in.", "Revoke")
    .then(function (ok) {
      if (!ok) return openAdmin("bots");
      return apiPost("/admin/bots/tokens/revoke", { id: Number(el.dataset.id) }).then(function () {
        toast("Token revoked", "success");
        openAdmin("bots");
      });
    }).catch(function (err) { toast(err.message, "error"); openAdmin("bots"); });
}

function loadAdminStorage() {
  fetch("/admin/storage", { credentials: "same-origin", cache: "no-store" })
    .then(function (r) { return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; }); })
    .then(function (st) {
      var box = $("admin-storage-box");
      if (!box) return;
      var up = st.uploads || { totalFiles: 0, totalBytes: 0, byUser: [], byChannel: [] };
      var dbTotal = (st.dbBytes || 0) + (st.walBytes || 0) + (st.shmBytes || 0);
      var userRows = (up.byUser || []).map(function (u) {
        return '<div class="admin-row"><div><b>' + esc(displayName(u.username)) + '</b> <small class="people-handle">@' + esc(u.username) + "</small></div>" +
          '<div class="admin-sub">' + u.files + " files · <b>" + esc(fmtSize(u.bytes)) + "</b></div></div>";
      }).join("") || '<p class="modal-note">No uploads yet.</p>';
      var chRows = (up.byChannel || []).map(function (c) {
        var label = c.kind === "unassigned" ? "(unassigned)" : (c.name ? "#" + c.name : c.kind + " #" + c.channelId);
        return '<div class="admin-row"><div><b>' + esc(label) + "</b></div>" +
          '<div class="admin-sub">' + c.files + " files · <b>" + esc(fmtSize(c.bytes)) + "</b></div></div>";
      }).join("") || '<p class="modal-note">No channel uploads yet.</p>';
      box.innerHTML =
        '<div class="storage-cards">' +
          '<div class="storage-card"><span class="admin-sub">SQLite DB (+WAL)</span><b>' + esc(fmtSize(dbTotal)) + "</b></div>" +
          '<div class="storage-card"><span class="admin-sub">Encrypted uploads (' + up.totalFiles + ')</span><b>' + esc(fmtSize(up.totalBytes)) + "</b></div>" +
          '<div class="storage-card"><span class="admin-sub">Orphaned files (' + (st.orphanCount || 0) + ')</span><b>' + esc(fmtSize(st.orphanBytes || 0)) + "</b></div>" +
        "</div>" +
        '<div class="admin-bar" style="margin:12px 0"><span class="admin-sub">Maintenance</span><div class="admin-acts">' +
          (st.orphanCount > 0 ? '<button type="button" class="btn btn-sm" data-act="admin-storage-clean" data-mode="orphans">Clean up orphans</button>' : "") +
          '<button type="button" class="btn btn-sm btn-danger-ghost" data-act="admin-storage-clean" data-mode="old">Prune old uploads…</button>' +
        "</div></div>" +
        '<h4 class="storage-subhead">By user</h4>' + userRows +
        '<h4 class="storage-subhead">By conversation</h4>' + chRows;
    }).catch(function (err) {
      var box = $("admin-storage-box");
      if (box) box.innerHTML = '<p class="modal-note">' + esc(err.message || "Could not load storage stats") + "</p>";
    });
}

function adminStorageClean(mode) {
  var isOrphans = mode === "orphans";
  var extra = isOrphans
    ? '<p class="modal-text">Delete unreferenced upload files on disk? Active message attachments are not affected.</p>'
    : '<p class="modal-text">Delete encrypted upload files older than the specified number of days. Messages referencing them will show an unavailable attachment.</p>' +
      '<label class="auth-field"><span>Delete uploads older than (days)</span><input class="auth-input" type="number" name="days" min="1" max="3650" value="90" required></label>';
  dialog(isOrphans ? "Clean up orphaned files?" : "Prune old uploads?",
    extra + '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    isOrphans ? "Clean up" : "Prune").then(function (f) {
    if (!f) return openAdmin("storage");
    var payload = { orphans: isOrphans, olderThanDays: isOrphans ? 0 : (Number(f.days.value) || 0) };
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/storage/cleanup", Object.assign(payload, { auth: auth }));
    }).then(function (res) {
      toast("Removed " + res.removedFiles + " files (" + fmtSize(res.freedBytes) + " freed)", "success");
      openAdmin("storage");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("storage"); });
}

function loadAdminBackups(st) {
  if (!st || !st.isOwner) return;
  fetch("/admin/backups", { credentials: "same-origin", cache: "no-store" })
    .then(function (r) { return r.json().then(function (d) { if (!r.ok) throw new Error(d.error || "HTTP " + r.status); return d; }); })
    .then(function (b) {
      var box = $("admin-backups-box");
      if (!box) return;
      var schedTag = b.backupDirConfigured
        ? (b.interval
          ? '<span class="admin-tag">every ' + esc(b.interval) + (b.keep > 0 ? " · keep " + b.keep : "") + "</span>"
          : '<span class="admin-tag">backup dir enabled</span>')
        : '<span class="admin-tag">manual only</span>';
      var savedHtml = "";
      if (b.backupDirConfigured) {
        var rows = (b.backups || []).map(function (it) {
          var when = it.createdAt ? new Date(it.createdAt).toLocaleString() : "";
          var acts = [
            adminBtn("admin-backup-saved-download", "Download", { name: it.name }),
          ];
          if (b.canRestore) {
            acts.push(adminBtn("admin-backup-restore-saved", "Restore", { name: it.name }));
          }
          acts.push(adminBtn("admin-backup-saved-delete", "Delete", { name: it.name }, true));
          return '<div class="admin-row"><div><b>' + esc(it.name) + '</b><div class="admin-sub">' +
            esc(fmtSize(it.size)) + (when ? " · " + esc(when) : "") + '</div></div>' +
            '<div class="admin-acts">' + acts.join("") + "</div></div>";
        }).join("") || '<p class="modal-note">No saved backups in the backup directory yet.</p>';
        savedHtml =
          '<div class="admin-bar backup-bar"><span class="storage-subhead">Saved backups ' + schedTag + '</span>' +
            '<div class="admin-acts"><button type="button" class="btn btn-sm" data-act="admin-backup-create">Save snapshot now</button></div></div>' +
          rows;
      } else {
        savedHtml = '<p class="modal-note">Tip: start hytte with <code>--backup-dir</code> (or <code>HYTTE_BACKUP_DIR</code>) to store automatic snapshots on the server.</p>';
      }
      box.innerHTML =
        '<div class="backup-card">' +
          '<div class="backup-card-head"><div><b>Hot Backup</b> ' + schedTag +
            '<div class="admin-sub">Creates a crash-consistent snapshot (SQLite VACUUM INTO + encrypted uploads, avatars, custom emoji, branding, and SHA-256 manifest) without interrupting active chats.</div></div>' +
            '<div class="admin-acts"><button type="button" class="btn btn-sm btn-accent" data-act="admin-backup-download">Download backup (.tar.gz)</button></div></div>' +
        "</div>" +
        savedHtml +
        '<div class="backup-card backup-card-danger">' +
          '<div class="backup-card-head"><div><b>Restore from Archive</b>' +
            '<div class="admin-sub">Verifies every SHA-256 checksum and SQLite integrity before replacing live data. Once verified, hytte reloads cleanly in-process and signs all devices out.</div></div>' +
            '<div class="admin-acts">' +
              (b.canRestore
                ? '<button type="button" class="btn btn-sm btn-danger-ghost" data-act="admin-backup-restore-upload">Restore from .tar.gz…</button>'
                : '<span class="admin-tag">CLI only</span>') +
            "</div></div>" +
        "</div>";
    }).catch(function (err) {
      var box = $("admin-backups-box");
      if (box) box.innerHTML = '<p class="modal-note">' + esc(err.message || "Could not load backups") + "</p>";
    });
}

function downloadBackupResponse(r, fallbackName) {
  if (!r.ok) {
    return r.json().catch(function () { return {}; }).then(function (d) {
      throw new Error(d.error || "HTTP " + r.status);
    });
  }
  var cd = r.headers.get("Content-Disposition") || "";
  var m = /filename="([^"]+)"/.exec(cd);
  var filename = (m && m[1]) || fallbackName || "hytte-backup.tar.gz";
  return r.blob().then(function (blob) {
    var url = URL.createObjectURL(blob);
    var a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
    return filename;
  });
}

function adminBackupDownload() {
  dialog("Download live backup",
    '<p class="modal-text">Creates a fresh hot snapshot of the database and encrypted assets and downloads it as a <code>.tar.gz</code> archive.</p>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Download").then(function (f) {
    if (!f) return openAdmin("backups");
    toast("Creating hot backup…", "info");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return fetch("/admin/backup/download", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf() },
        body: JSON.stringify({ auth: auth }),
        credentials: "same-origin",
      });
    }).then(function (r) { return downloadBackupResponse(r, "hytte-backup.tar.gz"); })
      .then(function (fn) { toast("Downloaded " + fn, "success"); openAdmin("backups"); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
}

function adminBackupCreate() {
  dialog("Save snapshot on server",
    '<p class="modal-text">Creates a timestamped backup archive inside the configured backup directory.</p>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Create snapshot").then(function (f) {
    if (!f) return openAdmin("backups");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/backups/create", { auth: auth });
    }).then(function (res) {
      toast("Saved " + res.name, "success");
      openAdmin("backups");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
}

function adminBackupSavedDownload(name) {
  dialog("Download " + name,
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Download").then(function (f) {
    if (!f) return openAdmin("backups");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return fetch("/admin/backups/download", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf() },
        body: JSON.stringify({ name: name, auth: auth }),
        credentials: "same-origin",
      });
    }).then(function (r) { return downloadBackupResponse(r, name); })
      .then(function (fn) { toast("Downloaded " + fn, "success"); openAdmin("backups"); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
}

function adminBackupSavedDelete(name) {
  dialog("Delete backup?",
    '<p class="modal-text">Permanently delete <code>' + esc(name) + "</code> from the server backup directory?</p>" +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Delete").then(function (f) {
    if (!f) return openAdmin("backups");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/backups/delete", { name: name, auth: auth });
    }).then(function () {
      toast("Deleted " + name, "success");
      openAdmin("backups");
    });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
}

function waitForRestoreReload() {
  toast("Backup verified — hytte is restoring and reloading…", "info");
  var attempts = 0;
  var poll = function () {
    attempts++;
    fetch("/healthz", { cache: "no-store" }).then(function (r) {
      if (r.ok && attempts >= 2) {
        location.href = "/auth/login";
        return;
      }
      if (attempts < 45) setTimeout(poll, 1000);
    }).catch(function () {
      if (attempts < 45) setTimeout(poll, 1000);
    });
  };
  setTimeout(poll, 1200);
}

function adminBackupRestoreSaved(name) {
  dialog("Restore from " + name + "?",
    '<p class="modal-text">This replaces the live database and encrypted assets with <code>' + esc(name) + "</code> and reloads the server. All current users will be signed out.</p>" +
    '<label class="auth-field"><span>Type RESTORE to confirm</span><input class="auth-input" name="confirm" placeholder="RESTORE" autocomplete="off" required></label>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Restore & reload").then(function (f) {
    if (!f) return openAdmin("backups");
    var confirmVal = (f.confirm.value || "").trim();
    if (confirmVal !== "RESTORE") throw new Error("Type RESTORE to confirm");
    return deriveStepUp(f.pw.value).then(function (auth) {
      return apiPost("/admin/backup/restore", { name: name, auth: auth, confirm: confirmVal });
    }).then(function () { waitForRestoreReload(); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
}

function adminBackupRestoreUpload() {
  dialog("Restore from backup file",
    '<p class="modal-text">Upload a hytte <code>.tar.gz</code> backup archive. Its manifest, SHA-256 checksums, and SQLite integrity are verified before touching live data.</p>' +
    '<label class="auth-field"><span>Backup archive (.tar.gz)</span><input class="auth-input" type="file" name="file" accept=".tar.gz,.tgz,application/gzip" required></label>' +
    '<label class="auth-field"><span>Type RESTORE to confirm</span><input class="auth-input" name="confirm" placeholder="RESTORE" autocomplete="off" required></label>' +
    '<label class="auth-field"><span>Your password (required)</span><input class="auth-input" type="password" name="pw" autocomplete="current-password" required></label>',
    "Verify & restore").then(function (f) {
    if (!f) return openAdmin("backups");
    var file = f.file && f.file.files && f.file.files[0];
    if (!file) throw new Error("Choose a .tar.gz backup archive");
    var confirmVal = (f.confirm.value || "").trim();
    if (confirmVal !== "RESTORE") throw new Error("Type RESTORE to confirm");
    toast("Uploading and verifying backup archive…", "info");
    return deriveStepUp(f.pw.value).then(function (auth) {
      var fd = new FormData();
      fd.append("auth", auth);
      fd.append("confirm", confirmVal);
      fd.append("file", file, file.name);
      return fetch("/admin/backup/restore", {
        method: "POST",
        headers: { "X-CSRF-Token": csrf() },
        body: fd,
        credentials: "same-origin",
      });
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (!r.ok) throw new Error(d.error || "HTTP " + r.status);
        return d;
      });
    }).then(function () { waitForRestoreReload(); });
  }).catch(function (err) { toast(err.message, "error"); openAdmin("backups"); });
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
// HUDDLES (Phase 6 — WebRTC audio/video huddles)
// ══════════════════════════════════════════════════════════════════════════════

var HUDDLE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M3 18v-6a9 9 0 0118 0v6"/><path d="M21 19a2 2 0 01-2 2h-1a2 2 0 01-2-2v-3a2 2 0 012-2h3zM3 19a2 2 0 002 2h1a2 2 0 002-2v-3a2 2 0 00-2-2H3z"/></svg>';
var MIC_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M12 1a3 3 0 00-3 3v8a3 3 0 006 0V4a3 3 0 00-3-3z"/><path d="M19 10v2a7 7 0 01-14 0v-2"/><line x1="12" y1="19" x2="12" y2="23"/><line x1="8" y1="23" x2="16" y2="23"/></svg>';
var MIC_OFF_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><line x1="1" y1="1" x2="23" y2="23"/><path d="M9 9v3a3 3 0 005.12 2.12M15 9.34V4a3 3 0 00-5.94-.6"/><path d="M17 16.95A7 7 0 015 12v-2m14 0v2a7 7 0 01-.11 1.23"/><line x1="12" y1="19" x2="12" y2="23"/><line x1="8" y1="23" x2="16" y2="23"/></svg>';
var CAM_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><polygon points="23 7 16 12 23 17 23 7"/><rect x="1" y="5" width="15" height="14" rx="2" ry="2"/></svg>';
var CAM_OFF_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M16 16v1a2 2 0 01-2 2H3a2 2 0 01-2-2V7a2 2 0 012-2h2m5.66 0H14a2 2 0 012 2v3.34l1 1L23 7v10"/><line x1="1" y1="1" x2="23" y2="23"/></svg>';
var SCREEN_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><rect x="2" y="3" width="20" height="14" rx="2" ry="2"/><line x1="8" y1="21" x2="16" y2="21"/><line x1="12" y1="17" x2="12" y2="21"/></svg>';

var HUDDLE = null;
var huddleClockTimer = null;
var huddleMicMeter = null;
var huddleDeviceModalMode = "join";
var huddleDeviceTargetCh = null;
var huddleAudioEls = new Map(); // peerId -> HTMLAudioElement
var huddleLastLayoutKey = "";
var huddleTheater = false;
var huddleFallbackFS = false;

function isHuddleNativeFS() {
  var stage = $("huddle-stage");
  if (!stage) return false;
  return document.fullscreenElement === stage || document.webkitFullscreenElement === stage;
}

function isHuddleFullscreen() {
  return isHuddleNativeFS() || huddleFallbackFS;
}

function updateHuddleViewButtons() {
  var stage = $("huddle-stage");
  var conv = $("conv");
  var fs = isHuddleFullscreen();
  if (stage) {
    stage.classList.toggle("huddle-stage-fs", huddleFallbackFS);
    stage.classList.toggle("huddle-stage-theater", huddleTheater && !fs);
  }
  if (conv) {
    conv.classList.toggle("conv-huddle-theater", huddleTheater && !fs && !!(stage && !stage.hidden));
  }
  var fsBtn = $("huddle-btn-fs");
  if (fsBtn) {
    fsBtn.classList.toggle("active", fs);
    fsBtn.title = fs ? "Exit fullscreen (F / Esc)" : "Fullscreen (F)";
    fsBtn.setAttribute("aria-label", fs ? "Exit fullscreen" : "Fullscreen");
  }
  var thBtn = $("huddle-btn-theater");
  if (thBtn) {
    thBtn.classList.toggle("active", huddleTheater && !fs);
    thBtn.title = huddleTheater ? "Restore split view" : "Expand huddle inside window";
    thBtn.setAttribute("aria-label", huddleTheater ? "Restore split view" : "Expand huddle inside window");
  }
}

function exitHuddleFullscreen() {
  if (isHuddleNativeFS()) {
    var exit = document.exitFullscreen || document.webkitExitFullscreen;
    if (exit) { try { exit.call(document); } catch (_) {} }
  }
  if (huddleFallbackFS) {
    huddleFallbackFS = false;
  }
  updateHuddleViewButtons();
}

function toggleHuddleFullscreen() {
  var stage = $("huddle-stage");
  if (!stage || stage.hidden) return;
  if (isHuddleFullscreen()) {
    exitHuddleFullscreen();
    return;
  }
  var req = stage.requestFullscreen || stage.webkitRequestFullscreen;
  if (req) {
    try {
      var p = req.call(stage);
      if (p && typeof p.catch === "function") {
        p.catch(function () {
          huddleFallbackFS = true;
          updateHuddleViewButtons();
        });
      }
      return;
    } catch (_) {}
  }
  huddleFallbackFS = true;
  updateHuddleViewButtons();
}

function toggleHuddleTheater() {
  var stage = $("huddle-stage");
  if (!stage || stage.hidden) return;
  if (isHuddleFullscreen()) exitHuddleFullscreen();
  huddleTheater = !huddleTheater;
  updateHuddleViewButtons();
}

function initHuddle() {
  if (!window.HytteHuddle) return;
  HUDDLE = HytteHuddle.createController({
    send: function (msg) {
      if (!msg || !msg.type) return;
      var type = msg.type;
      var body = Object.assign({}, msg);
      delete body.type;
      if (!wsOnline()) {
        if (type === "huddleJoin") toast("Not connected — try again in a moment", "error");
        return;
      }
      ws.send(JSON.stringify({ type: type, content: body }));
    },
    fetchIce: function () {
      return fetch("/chat/huddle/ice", { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error("ICE config failed (" + r.status + ")");
        return r.json();
      });
    },
    onChange: function (snap) {
      renderHuddleUI(snap);
      renderSidebar();
      renderHeader();
    },
    onError: function (msg) {
      toast(msg, "error");
    },
    onKicked: function (_chId, reason) {
      toast(reason || "Removed from huddle", "warn");
    },
  });

  var devForm = $("huddle-device-form");
  if (devForm) {
    devForm.addEventListener("submit", function (e) {
      e.preventDefault();
      var devices = {
        audioInId: ($("huddle-dev-mic") && $("huddle-dev-mic").value) || "",
        audioOutId: ($("huddle-dev-spk") && $("huddle-dev-spk").value) || "",
        videoInId: ($("huddle-dev-cam") && $("huddle-dev-cam").value) || "",
      };
      var mode = huddleDeviceModalMode;
      var targetCh = huddleDeviceTargetCh;
      var joinMuted = !!($("huddle-opt-muted") && $("huddle-opt-muted").checked);
      var joinPtt = !!($("huddle-opt-ptt") && $("huddle-opt-ptt").checked);
      var mdBox = $("huddle-multidevice-opts");
      var mdVisible = !!(mdBox && !mdBox.hidden);
      var mdCompanion = mdVisible && !!($("huddle-md-companion") && $("huddle-md-companion").checked);
      var mdReplace = mdVisible && !mdCompanion;
      closeModals();
      if (mode === "join" && targetCh) {
        // Brief yield after stopping the mic meter stream so Linux/PulseAudio/
        // PipeWire USB audio devices finish releasing capture before re-opening.
        setTimeout(function () {
          HUDDLE.join(targetCh, {
            muted: joinMuted || mdCompanion,
            ptt: mdCompanion ? false : joinPtt,
            listenOnly: mdCompanion,
            companion: mdCompanion,
            replaceOther: mdReplace,
            devices: devices,
          });
        }, 60);
      } else {
        HUDDLE.setDevices(devices);
        toast("Audio/video devices updated", "success");
      }
    });
  }

  var micSel = $("huddle-dev-mic");
  if (micSel) {
    micSel.addEventListener("change", function () {
      startHuddleMicMeterPreview(micSel.value);
    });
  }

  document.addEventListener("keydown", onHuddleKeyDown);
  document.addEventListener("keyup", onHuddleKeyUp);
  document.addEventListener("fullscreenchange", updateHuddleViewButtons);
  document.addEventListener("webkitfullscreenchange", updateHuddleViewButtons);
  var gridEl = $("huddle-grid");
  if (gridEl) {
    gridEl.addEventListener("dblclick", function (e) {
      if (e.target.closest(".huddle-tile")) {
        e.preventDefault();
        toggleHuddleFullscreen();
      }
    });
  }
  window.addEventListener("blur", function () {
    if (HUDDLE && HUDDLE.getSnapshot().pttHeld) HUDDLE.setPTTHeld(false);
  });
  window.addEventListener("beforeunload", function () {
    if (HUDDLE && HUDDLE.getSnapshot().active) HUDDLE.leave(true);
  });
}

function isEditableTarget(el) {
  if (!el) return false;
  var tag = (el.tagName || "").toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  return !!el.isContentEditable;
}

function onHuddleKeyDown(e) {
  if (!HUDDLE) return;
  var snap = HUDDLE.getSnapshot();
  if (!snap.active) return;
  if (document.querySelector(".modal-backdrop:not([hidden])")) return;
  if (isEditableTarget(e.target) || e.ctrlKey || e.metaKey || e.altKey) return;

  if (e.key === "m" || e.key === "M") {
    e.preventDefault();
    HUDDLE.toggleMute();
    return;
  }
  if ((e.key === "f" || e.key === "F") && snap.expanded) {
    e.preventDefault();
    toggleHuddleFullscreen();
    return;
  }
  if (e.code === "Space" && snap.ptt) {
    e.preventDefault();
    if (!e.repeat) HUDDLE.setPTTHeld(true);
  }
}

function onHuddleKeyUp(e) {
  if (!HUDDLE) return;
  var snap = HUDDLE.getSnapshot();
  if (!snap.active || !snap.ptt) return;
  if (e.code === "Space" && snap.pttHeld) {
    e.preventDefault();
    HUDDLE.setPTTHeld(false);
  }
}

function onHuddleParticipants(msg) {
  if (!msg || !msg.channel) return;
  var arr = Array.isArray(msg.peers) ? msg.peers : [];
  if (arr.length) S.huddles.set(msg.channel, arr);
  else S.huddles.delete(msg.channel);
  if (HUDDLE) HUDDLE.handleEvent(msg);
  renderSidebar();
  renderHeader();
}

function onHuddleEvent(msg) {
  if (HUDDLE) HUDDLE.handleEvent(msg);
}

function onHuddleSocketClosed() {
  if (HUDDLE && HUDDLE.getSnapshot().active) {
    HUDDLE.leave(false);
    toast("Connection lost — left huddle", "warn");
  }
}

function updateHeaderHuddleButton(ch) {
  var btn = $("conv-huddle");
  if (!btn || !ch) return;
  var peers = S.huddles.get(ch.id) || [];
  var snap = HUDDLE ? HUDDLE.getSnapshot() : { active: false };
  var inHere = snap.active && snap.channelId === ch.id;
  btn.classList.toggle("active", inHere);
  btn.classList.toggle("huddle-live", !inHere && peers.length > 0);
  if (inHere) {
    var count = Math.max(peers.length, snap.peers.length + 1);
    btn.innerHTML = HUDDLE_SVG + ' <span class="conv-huddle-lbl">In huddle · ' + count + "</span>";
    btn.title = snap.expanded ? "Minimize huddle stage" : "Expand huddle stage";
  } else if (peers.length > 0) {
    btn.innerHTML = HUDDLE_SVG + ' <span class="conv-huddle-lbl">Join · ' + peers.length + "</span>";
    btn.title = "Join active huddle (" + peers.map(function (p) { return displayName(p.user); }).join(", ") + ")";
  } else {
    btn.innerHTML = HUDDLE_SVG + ' <span class="conv-huddle-lbl">Huddle</span>';
    btn.title = "Start audio/video huddle in " + channelLabel(ch);
  }
}

function onHuddleHeaderClick() {
  if (!HUDDLE) return;
  var ch = currentChannel();
  if (!ch) return;
  var snap = HUDDLE.getSnapshot();
  if (snap.active && snap.channelId === ch.id) {
    HUDDLE.setExpanded(!snap.expanded);
    return;
  }
  if (snap.active && snap.channelId !== ch.id) {
    var prev = S.channels.get(snap.channelId);
    var prevLabel = prev ? channelLabel(prev) : "your current huddle";
    confirmDialog("Switch huddle to " + channelLabel(ch) + "?",
      "You will leave the huddle in " + prevLabel + " and join " + channelLabel(ch) + ".",
      "Switch huddle").then(function (ok) {
      if (ok) openHuddleDeviceModal("join", ch.id);
    });
    return;
  }
  openHuddleDeviceModal("join", ch.id);
}

function focusActiveHuddle() {
  if (!HUDDLE) return;
  var snap = HUDDLE.getSnapshot();
  if (!snap.active || !snap.channelId) return;
  var ch = S.channels.get(snap.channelId);
  if (ch && S.current !== ch.id) go(ch);
  HUDDLE.setExpanded(true);
}

function stopHuddleMicMeter() {
  if (huddleMicMeter) {
    try { huddleMicMeter.stop(); } catch (_) {}
    huddleMicMeter = null;
  }
  var bar = $("huddle-mic-meter");
  if (bar) bar.value = 0;
}

function startHuddleMicMeterPreview(deviceId) {
  stopHuddleMicMeter();
  if (!window.HytteHuddle) return;
  var bar = $("huddle-mic-meter");
  HytteHuddle.startMicMeter(deviceId, function (lvl) {
    if (bar) bar.value = Math.round(lvl * 100);
  }).then(function (handle) {
    var modal = $("huddle-device-modal");
    if (!modal || modal.hidden) {
      handle.stop();
      return;
    }
    huddleMicMeter = handle;
  }).catch(function () {
    if (bar) bar.value = 0;
  });
}

function populateDeviceSelect(sel, items, selectedId, defaultLabel) {
  if (!sel) return;
  sel.innerHTML = "";
  var defOpt = document.createElement("option");
  defOpt.value = "";
  defOpt.textContent = defaultLabel;
  sel.appendChild(defOpt);
  (items || []).forEach(function (d) {
    var opt = document.createElement("option");
    opt.value = d.deviceId;
    opt.textContent = d.label;
    sel.appendChild(opt);
  });
  sel.value = selectedId || "";
}

function findOtherDeviceHuddleChannel(targetChId) {
  var snap = HUDDLE ? HUDDLE.getSnapshot() : { active: false };
  var found = null;
  S.huddles.forEach(function (peers, chId) {
    if (!Array.isArray(peers) || !S.me) return;
    var mine = peers.filter(function (p) { return p && p.user === S.me; });
    if (!mine.length) return;
    if (snap.active && snap.channelId === chId && mine.length <= 1) return;
    if (chId === targetChId || found === null) found = chId;
  });
  return found;
}

function openHuddleDeviceModal(mode, targetChannelId) {
  if (!window.HytteHuddle) return;
  if (isHuddleFullscreen()) exitHuddleFullscreen();
  closeModals();
  huddleDeviceModalMode = mode || "join";
  huddleDeviceTargetCh = targetChannelId || null;

  var ch = targetChannelId ? S.channels.get(targetChannelId) : null;
  var titleEl = $("huddle-device-title");
  var submitEl = $("huddle-device-submit");
  var prejoinOpts = $("huddle-prejoin-opts");
  var noteEl = $("huddle-device-note");

  if (huddleDeviceModalMode === "join") {
    if (titleEl) titleEl.textContent = ch ? "Join huddle · " + channelLabel(ch) : "Join huddle";
    if (submitEl) submitEl.textContent = "Join huddle";
    if (prejoinOpts) prejoinOpts.hidden = false;
    if (noteEl) noteEl.hidden = false;
    var mdBox = $("huddle-multidevice-opts");
    var mdNote = $("huddle-multidevice-note");
    var mdRep = $("huddle-md-replace");
    var mdComp = $("huddle-md-companion");
    var otherChId = findOtherDeviceHuddleChannel(targetChannelId);
    if (mdBox) {
      mdBox.hidden = !otherChId;
      if (otherChId) {
        var otherCh = S.channels.get(otherChId);
        var sameRoom = otherChId === targetChannelId;
        if (mdNote) {
          mdNote.textContent = sameRoom
            ? "You are already in this huddle on another device."
            : "You are already in a huddle in " + (otherCh ? channelLabel(otherCh) : "another channel") + " on another device.";
        }
        if (mdRep) mdRep.checked = true;
        if (mdComp) {
          mdComp.checked = false;
          mdComp.disabled = !sameRoom;
        }
      }
    }
  } else {
    if (titleEl) titleEl.textContent = "Audio & video devices";
    if (submitEl) submitEl.textContent = "Apply";
    if (prejoinOpts) prejoinOpts.hidden = true;
    if (noteEl) noteEl.hidden = true;
  }

  var modal = $("huddle-device-modal");
  if (modal) modal.hidden = false;

  var saved = HUDDLE ? HUDDLE.getSnapshot().devices : HytteHuddle.loadSavedDevices();

  // Start mic meter first (triggers browser permission prompt if needed so
  // enumerateDevices returns real hardware labels instead of blank strings).
  HytteHuddle.startMicMeter(saved.audioInId, function (lvl) {
    var bar = $("huddle-mic-meter");
    if (bar) bar.value = Math.round(lvl * 100);
  }).then(function (handle) {
    if (!modal || modal.hidden) {
      handle.stop();
      return null;
    }
    huddleMicMeter = handle;
    return HytteHuddle.probeDevices();
  }, function () {
    return HytteHuddle.probeDevices();
  }).then(function (devs) {
    if (!devs || !modal || modal.hidden) return;
    populateDeviceSelect($("huddle-dev-mic"), devs.audioInputs, saved.audioInId, "Default microphone");
    populateDeviceSelect($("huddle-dev-cam"), devs.videoInputs, saved.videoInId, "Default camera");
    var spkWrap = $("huddle-dev-spk-wrap");
    if (spkWrap) spkWrap.hidden = !devs.canSetSinkId || !devs.audioOutputs.length;
    populateDeviceSelect($("huddle-dev-spk"), devs.audioOutputs, saved.audioOutId, "Default speaker");
  }).catch(function () {});
}

function syncHuddleAudioElements(snap) {
  var bin = $("huddle-audio-bin");
  if (!bin) return;
  if (!snap.active) {
    huddleAudioEls.forEach(function (el) {
      try { el.srcObject = null; el.remove(); } catch (_) {}
    });
    huddleAudioEls.clear();
    return;
  }
  var keep = {};
  (snap.peers || []).forEach(function (p) {
    keep[p.peerId] = true;
    var el = huddleAudioEls.get(p.peerId);
    if (!el) {
      el = document.createElement("audio");
      el.autoplay = true;
      el.playsInline = true;
      el.dataset.peer = p.peerId;
      bin.appendChild(el);
      huddleAudioEls.set(p.peerId, el);
    }
    var aStream = p.audioStream || null;
    var sinkId = (snap.devices && snap.devices.audioOutId) || "";
    el.muted = !!snap.deafened;
    var applyPlay = function () {
      if (aStream && el.paused) {
        var playP = el.play();
        if (playP && typeof playP.catch === "function") playP.catch(function () {});
      }
    };
    if (aStream) {
      if (el.srcObject !== aStream) {
        el.srcObject = aStream;
      }
      if (typeof el.setSinkId === "function" && (el.sinkId || "") !== sinkId) {
        el.setSinkId(sinkId).then(applyPlay, function (err) {
          if (console && console.warn) console.warn("[huddle] setSinkId failed:", err);
          applyPlay();
        });
      } else {
        applyPlay();
      }
    } else if (el.srcObject) {
      el.srcObject = null;
    }
  });
  huddleAudioEls.forEach(function (el, pid) {
    if (!keep[pid]) {
      try { el.srcObject = null; el.remove(); } catch (_) {}
      huddleAudioEls.delete(pid);
    }
  });
}

function updateHuddleClocks(snap) {
  if (!snap || !snap.active || !window.HytteHuddle) return;
  var dur = HytteHuddle.formatDuration(Date.now() - (snap.joinedAt || Date.now()));
  var barTime = $("huddle-bar-time");
  if (barTime) barTime.textContent = dur;
  var meta = $("huddle-stage-meta");
  if (meta) {
    var total = (snap.peers ? snap.peers.length : 0) + 1;
    meta.textContent = total + (total === 1 ? " participant" : " participants") + " · " + dur;
  }
}

function buildTileModelList(snap) {
  var list = [{
    peerId: snap.peerId || "self",
    user: S.me || "You",
    isSelf: true,
    muted: !!snap.muted,
    cam: !!snap.cam,
    screen: !!snap.screen,
    speaking: !!snap.speaking,
    companion: !!snap.companion,
    stream: snap.localPreviewStream,
    hasVideo: !!(snap.localPreviewStream && snap.localPreviewStream.getVideoTracks().length),
    quality: "good",
    rttMs: null,
    lossPct: 0,
  }];
  (snap.peers || []).forEach(function (p) {
    list.push({
      peerId: p.peerId,
      user: p.user,
      isSelf: false,
      muted: !!p.muted,
      cam: !!p.cam,
      screen: !!p.screen,
      speaking: !!p.speaking,
      companion: !!p.companion,
      stream: p.videoStream || null,
      hasVideo: !!p.hasVideo,
      quality: p.quality || "connecting",
      rttMs: p.rttMs,
      lossPct: p.lossPct,
    });
  });
  return list;
}

function createHuddleTileElement(t) {
  var card = document.createElement("div");
  card.className = "huddle-tile";
  card.dataset.peer = t.peerId;
  card.dataset.act = "huddle-pin";
  card.title = "Click to spotlight / unpin · Double-click for fullscreen";

  var media = document.createElement("div");
  media.className = "huddle-tile-media";
  var video = document.createElement("video");
  video.className = "huddle-video";
  video.autoplay = true;
  video.playsInline = true;
  video.muted = true; // Audio always plays from persistent #huddle-audio-bin
  video.hidden = true;
  media.appendChild(video);

  var avWrap = document.createElement("div");
  avWrap.className = "huddle-tile-avatar";
  avWrap.innerHTML = avatarHTML(t.user, "avatar-xl");
  media.appendChild(avWrap);
  card.appendChild(media);

  var foot = document.createElement("div");
  foot.className = "huddle-tile-foot";
  foot.innerHTML =
    '<span class="huddle-tile-name"></span>' +
    '<span class="huddle-tile-badges"></span>';
  card.appendChild(foot);

  paintAvatars(card);
  return card;
}

function updateHuddleTileElement(card, t, isSpotlight) {
  card.classList.toggle("huddle-speaking", !!t.speaking);
  card.classList.toggle("huddle-tile-spot", !!isSpotlight);
  card.classList.toggle("huddle-tile-has-video", !!t.hasVideo);

  var video = card.querySelector("video.huddle-video");
  var avWrap = card.querySelector(".huddle-tile-avatar");
  if (video && avWrap) {
    if (t.hasVideo && t.stream) {
      video.hidden = false;
      avWrap.hidden = true;
      video.classList.toggle("huddle-video-mirror", !!(t.isSelf && !t.screen));
      if (video.srcObject !== t.stream) {
        video.srcObject = t.stream;
      }
      if (video.paused) {
        var p = video.play();
        if (p && typeof p.catch === "function") p.catch(function () {});
      }
    } else {
      video.hidden = true;
      avWrap.hidden = false;
      if (video.srcObject) video.srcObject = null;
    }
  }

  var nameEl = card.querySelector(".huddle-tile-name");
  if (nameEl) {
    nameEl.textContent = displayName(t.user) + (t.isSelf ? " (you)" : "");
  }
  var badgesEl = card.querySelector(".huddle-tile-badges");
  if (badgesEl) {
    var html = "";
    if (t.companion) html += '<span class="huddle-pill">Companion</span>';
    if (t.screen) html += '<span class="huddle-pill huddle-pill-screen">Screen</span>';
    if (t.muted) html += '<span class="huddle-pill huddle-pill-muted" title="Muted">' + MIC_OFF_SVG + "</span>";
    if (!t.isSelf) {
      var qTitle = "Connection: " + t.quality;
      if (typeof t.rttMs === "number") qTitle += " · " + t.rttMs + "ms RTT";
      if (t.lossPct > 0) qTitle += " · " + t.lossPct + "% loss";
      html += '<span class="huddle-q huddle-q-' + esc(t.quality) + '" title="' + esc(qTitle) + '"></span>';
    }
    badgesEl.innerHTML = html;
  }
}

function renderHuddleUI(snap) {
  syncHuddleAudioElements(snap);

  var bar = $("huddle-bar");
  var stage = $("huddle-stage");
  if (!snap || !snap.active) {
    if (huddleClockTimer) { clearInterval(huddleClockTimer); huddleClockTimer = null; }
    exitHuddleFullscreen();
    huddleTheater = false;
    if (bar) bar.hidden = true;
    if (stage) stage.hidden = true;
    huddleLastLayoutKey = "";
    updateHuddleViewButtons();
    return;
  }

  if (!huddleClockTimer) {
    huddleClockTimer = setInterval(function () {
      if (HUDDLE) updateHuddleClocks(HUDDLE.getSnapshot());
    }, 1000);
  }

  var ch = S.channels.get(snap.channelId);
  var chLabel = ch ? channelLabel(ch) : "Huddle";

  // Sidebar collapsible mini-bar (always visible while in a huddle so you can
  // browse other channels & threads while staying connected).
  if (bar) {
    bar.hidden = false;
    var whereEl = $("huddle-bar-where");
    if (whereEl) whereEl.textContent = chLabel;
    var expBtn = $("huddle-bar-expand");
    if (expBtn) expBtn.hidden = !!snap.expanded;
    var bMute = $("huddle-bar-mute");
    if (bMute) {
      bMute.innerHTML = snap.muted ? MIC_OFF_SVG : MIC_SVG;
      bMute.classList.toggle("huddle-ctl-off", !!snap.muted);
    }
    var bCam = $("huddle-bar-cam");
    if (bCam) {
      bCam.innerHTML = snap.cam ? CAM_SVG : CAM_OFF_SVG;
      bCam.classList.toggle("huddle-ctl-on", !!snap.cam);
    }
    var bScr = $("huddle-bar-screen");
    if (bScr) {
      bScr.innerHTML = SCREEN_SVG;
      bScr.classList.toggle("huddle-ctl-on", !!snap.screen);
    }
  }

  // Main stage panel (collapsible).
  if (stage) {
    if (!snap.expanded) {
      exitHuddleFullscreen();
      huddleTheater = false;
    }
    stage.hidden = !snap.expanded;
    var stTitle = $("huddle-stage-title");
    if (stTitle) stTitle.textContent = chLabel;

    var muteBtn = $("huddle-btn-mute");
    if (muteBtn) {
      var muteLabel = snap.listenOnly ? "Enable mic" : (snap.ptt ? (snap.pttHeld ? "Talking…" : "Hold Space") : (snap.muted ? "Unmute" : "Mute"));
      muteBtn.innerHTML = (snap.muted ? MIC_OFF_SVG : MIC_SVG) + " <span>" + muteLabel + "</span>";
      muteBtn.classList.toggle("huddle-ctl-off", !!snap.muted && !snap.pttHeld);
      muteBtn.classList.toggle("huddle-ctl-on", !!snap.pttHeld);
    }
    var pttBtn = $("huddle-btn-ptt");
    if (pttBtn) {
      pttBtn.classList.toggle("huddle-ctl-on", !!snap.ptt);
      pttBtn.disabled = !!snap.listenOnly;
    }
    var camBtn = $("huddle-btn-cam");
    if (camBtn) {
      camBtn.innerHTML = (snap.cam ? CAM_SVG : CAM_OFF_SVG) + " <span>" + (snap.cam ? "Stop video" : "Camera") + "</span>";
      camBtn.classList.toggle("huddle-ctl-on", !!snap.cam);
    }
    var scrBtn = $("huddle-btn-screen");
    if (scrBtn) {
      scrBtn.innerHTML = SCREEN_SVG + " <span>" + (snap.screen ? "Stop share" : "Share") + "</span>";
      scrBtn.classList.toggle("huddle-ctl-on", !!snap.screen);
    }

    if (snap.expanded) {
      var grid = $("huddle-grid");
      if (grid) {
        var tiles = buildTileModelList(snap);
        var spotId = snap.spotlightPeerId;
        var layoutKey = (spotId || "") + "|" + tiles.map(function (t) { return t.peerId; }).join(",");

        var existingByPeer = new Map();
        grid.querySelectorAll(".huddle-tile").forEach(function (el) {
          existingByPeer.set(el.dataset.peer, el);
        });

        if (layoutKey !== huddleLastLayoutKey) {
          huddleLastLayoutKey = layoutKey;
          grid.innerHTML = "";
          grid.className = "huddle-grid";
          if (spotId) {
            grid.classList.add("huddle-spotlight");
            var spotWrap = document.createElement("div");
            spotWrap.className = "huddle-spot-main";
            var stripWrap = document.createElement("div");
            stripWrap.className = "huddle-spot-strip";
            tiles.forEach(function (t) {
              var el = existingByPeer.get(t.peerId) || createHuddleTileElement(t);
              if (t.peerId === spotId) spotWrap.appendChild(el);
              else stripWrap.appendChild(el);
            });
            grid.appendChild(spotWrap);
            if (stripWrap.children.length) grid.appendChild(stripWrap);
          } else {
            var cols = HytteHuddle.computeGridCols(tiles.length);
            grid.classList.add("huddle-cols-" + cols);
            tiles.forEach(function (t) {
              var el = existingByPeer.get(t.peerId) || createHuddleTileElement(t);
              grid.appendChild(el);
            });
          }
        }

        tiles.forEach(function (t) {
          var el = grid.querySelector('.huddle-tile[data-peer="' + CSS.escape(t.peerId) + '"]');
          if (el) updateHuddleTileElement(el, t, t.peerId === spotId);
        });
      }
    }
  }

  updateHuddleViewButtons();
  updateHuddleClocks(snap);
}

// ══════════════════════════════════════════════════════════════════════════════
// ACTIONS (one delegated click handler for every data-act)
// ══════════════════════════════════════════════════════════════════════════════

var ACTIONS = {
  "toggle-nav": function () { document.body.classList.toggle("nav-open"); },
  "close-drawers": function () {
    document.body.classList.remove("nav-open");
    if (searchOpen()) closeSearchPanel();
    if (S.activeDrawer) closeRightPanels(null);
    if (S.thread && window.innerWidth < 1100) { var ch = currentChannel(); if (ch) go(ch); }
  },
  "open-switcher": openSwitcher,
  "new-poll": function (el) { openPollModal(composerOf(el)); },
  "poll-add-opt": function () {
    var list = $("poll-opt-list");
    if (!list) return;
    var n = list.querySelectorAll(".poll-opt-row").length;
    if (n >= 10) return toast("At most 10 options", "warn");
    var row = el("div", "poll-opt-row");
    row.innerHTML = '<input class="auth-input" type="text" name="opt" maxlength="100" placeholder="Option ' + (n + 1) + '" autocomplete="off">' +
      '<button type="button" class="btn btn-sm btn-ghost poll-opt-rm" data-act="poll-rm-opt" title="Remove option">&times;</button>';
    list.appendChild(row);
    row.querySelector("input").focus();
  },
  "poll-rm-opt": function (el) {
    var list = $("poll-opt-list");
    if (!list || list.querySelectorAll(".poll-opt-row").length <= 2) return;
    var row = el.closest(".poll-opt-row");
    if (row) row.remove();
  },
  "vote-poll": function (el) {
    wsSend("votePoll", { id: Number(el.dataset.id), tag: el.dataset.tag });
  },
  "close-poll": function (el) {
    var id = Number(el.dataset.id);
    confirmDialog("Close this poll?", "No more votes will be accepted.", "Close poll").then(function (ok) {
      if (ok) wsSend("closePoll", { id: id });
    });
  },
  "set-status": openStatusModal,
  "status-emoji-pick": function (el) {
    toggleEmojiPicker(el, function (chosen) {
      var f = $("dialog-form");
      if (f && f.emoji) f.emoji.value = chosen;
      var btn = $("status-emoji-btn");
      if (btn) btn.innerHTML = chosen ? statusEmojiHTML(chosen) : "😊";
    });
  },
  "status-preset": function (el) {
    var f = $("dialog-form");
    if (!f) return;
    if (f.emoji) f.emoji.value = el.dataset.emoji || "";
    var btn = $("status-emoji-btn");
    if (btn) btn.innerHTML = el.dataset.emoji ? statusEmojiHTML(el.dataset.emoji) : "😊";
    if (f.text) f.text.value = el.dataset.text || "";
    if (f.clearAfter && el.dataset.sec) {
      f.clearAfter.value = el.dataset.sec;
      f.clearAfter.dispatchEvent(new Event("change"));
    }
  },
  "status-clear": function () {
    wsSend("setStatus", { emoji: "", text: "", expiresAt: 0 });
    closeModals();
  },
  "dnd-preset": function (el) {
    var f = $("dialog-form");
    if (!f || !f.dndUntil) return;
    var v = el.dataset.mins;
    var until = 0;
    if (v === "tomorrow") {
      var d = new Date();
      d.setDate(d.getDate() + 1);
      d.setHours(9, 0, 0, 0);
      until = d.getTime();
    } else if (Number(v) > 0) {
      until = Date.now() + Number(v) * 60 * 1000;
    }
    f.dndUntil.value = String(until);
    var lbl = $("dnd-status-text");
    if (lbl) lbl.textContent = until > 0 ? "Will pause until " + fmtFull(until) + " (click Save)" : "Not paused (click Save)";
  },
  "custom-emoji": openCustomEmojiModal,
  "emoji-pick": function () { var f = $("ce-file"); if (f) f.click(); },
  "emoji-upload": uploadCustomEmoji,
  "emoji-delete": function (el) {
    var name = el.dataset.name;
    if (!name) return;
    deleteCustomEmoji(name);
  },
  "open-pins": function () {
    if (S.activeDrawer === "pins") closeRightPanels(null);
    else openPinsDrawer();
  },
  "open-saved": function () {
    if (S.activeDrawer === "saved") closeRightPanels(null);
    else openSavedDrawer();
  },
  "open-activity": function () {
    if (S.activeDrawer === "activity") closeRightPanels(null);
    else openActivityDrawer();
  },
  "refresh-activity": function () { wsSend("listActivity", {}); },
  "close-drawer": function () { closeRightPanels(null); },
  schedule: function (el) { var c = composerOf(el); if (c) scheduleFromComposer(c); },
  "open-scheduled": function () {
    if (S.activeDrawer === "scheduled") closeRightPanels(null);
    else openScheduledDrawer();
  },
  "sched-send-now": function (el) { wsSend("rescheduleMessage", { id: Number(el.dataset.id), sendAt: Date.now() }); },
  "sched-reschedule": function (el) { rescheduleItem(Number(el.dataset.id)); },
  "sched-edit": function (el) { editScheduledItem(Number(el.dataset.id)); },
  "sched-cancel": function (el) { cancelScheduledItem(Number(el.dataset.id)); },
  "jump-ref": function (el) {
    jumpToMessage(Number(el.dataset.id), Number(el.dataset.channel), Number(el.dataset.parent));
  },
  "unpin-item": function (el) { wsSend("unpinMessage", { id: Number(el.dataset.id) }); },
  "remove-bookmark-item": function (el) { wsSend("removeBookmark", { id: Number(el.dataset.id) }); },
  "activity-open-channel": function (el) {
    var ch = S.channels.get(Number(el.dataset.channel));
    if (!ch) return;
    if (window.innerWidth < 1100) closeRightPanels(null);
    go(ch);
  },
  "activity-open-thread": function (el) {
    var ch = S.channels.get(Number(el.dataset.channel));
    if (!ch) return;
    closeRightPanels("thread");
    go(ch, Number(el.dataset.root));
  },
  "activity-mark-read": function (el) {
    var ch = S.channels.get(Number(el.dataset.channel));
    if (!ch) return;
    ch.unread = 0;
    ch.mentions = 0;
    if (ch.lastId) wsSend("markRead", { channel: ch.id, id: ch.lastId });
    renderSidebar();
    if (S.activeDrawer === "activity") renderActivityDrawer();
  },
  "user-menu": function () { toggleMenu("user-menu"); },
  "conv-menu": openConvMenu,
  "notify-level": openNotifySettings,
  "notify-preview": previewSound,
  "push-enable": function (el) { togglePush(true, el); },
  "push-disable": function (el) { togglePush(false, el); },
  "desktop-allow": askDesktopPermission,
  "channel-notify": openChannelNotify,
  "install-app": installApp,
  density: toggleDensity,
  theme: toggleTheme,
  "change-password": function () { $("pw-form").reset(); showModal("pw-modal"); },
  mfa: openMFA,
  admin: function () { openAdmin(); },
  "search-open": function (el) { revealMessage(Number(el.dataset.channel), Number(el.dataset.id), Number(el.dataset.parent)); },
  "search-suggest": function (el) { pickSuggest(el.dataset.value); },
  "close-search": function () { closeSearchPanel(); },
  "focus-search": function () { $("search-input").focus(); },
  "admin-tab": function (el) { openAdmin(el.dataset.tab); },
  "admin-user": adminUser,
  "admin-user-email": adminUserEmail,
  "admin-create-user": adminCreateUser,
  "admin-smtp-save": adminSmtpSave,
  "admin-smtp-test": adminSmtpTest,
  "admin-oidc-save": adminOIDCSave,
  "admin-oidc-test": adminOIDCTest,
  "admin-brand-save": adminBrandSave,
  "admin-brand-logo-pick": adminBrandLogoPick,
  "admin-brand-logo-del": adminBrandLogoDel,
  "admin-invite-create": adminInviteCreate,
  "admin-invite-revoke": function (el) { adminInviteRevoke(Number(el.dataset.id)); },
  "admin-bot-create": adminBotCreate,
  "admin-bot-channels": adminBotChannels,
  "admin-bot-token-new": adminBotTokenNew,
  "admin-bot-token-revoke": adminBotTokenRevoke,
  "admin-storage-clean": function (el) { adminStorageClean(el.dataset.mode); },
  "admin-backup-download": adminBackupDownload,
  "admin-backup-create": adminBackupCreate,
  "admin-backup-saved-download": function (el) { adminBackupSavedDownload(el.dataset.name); },
  "admin-backup-saved-delete": function (el) { adminBackupSavedDelete(el.dataset.name); },
  "admin-backup-restore-saved": function (el) { adminBackupRestoreSaved(el.dataset.name); },
  "admin-backup-restore-upload": adminBackupRestoreUpload,
  "open-disposable-room": function () { window.open("/room", "_blank", "noopener"); },
  sessions: openSessionsModal,
  "session-revoke": function (el) {
    apiPost("/auth/sessions/revoke", { id: el.dataset.id }).then(function () {
      toast("Device signed out", "success");
      openSessionsModal();
    }).catch(function (err) { toast(err.message, "error"); });
  },
  "session-revoke-others": function () {
    confirmDialog("Sign out all other devices?", "Every other browser and phone signed into this account will be logged out.", "Sign out others")
      .then(function (ok) {
        if (!ok) return;
        return apiPost("/auth/sessions/revoke-others", {}).then(function () {
          toast("Other devices signed out", "success");
          openSessionsModal();
        });
      }).catch(function (err) { toast(err.message, "error"); });
  },
  "sso-manage": openSSOManageModal,
  // L-1: linking and unlinking SSO need the password, and linking signs out
  // every other device.
  "sso-link": function () {
    askPassword("Link single sign-on", "Confirm with your password. Your other devices will be signed out once the link is done.", "Continue")
      .then(function (u) {
        if (!u) return;
        return apiPost("/auth/oidc/link", { auth: u.auth }).then(function (res) {
          location.assign(res.redirectUrl);
        });
      }).catch(function (err) { toast(err.message, "error"); });
  },
  "sso-unlink": function (el) {
    askPassword("Unlink SSO account?", "You can still sign in with your password or link SSO again later.", "Unlink")
      .then(function (u) {
        if (!u) return;
        return apiPost("/auth/oidc/unlink", { issuer: el.dataset.issuer, subject: el.dataset.subject, auth: u.auth }).then(function () {
          toast("SSO account unlinked", "success");
          openSSOManageModal();
        });
      }).catch(function (err) { toast(err.message, "error"); });
  },
  "set-retention": openRetentionModal,
  "admin-channel": adminChannel,
  "admin-report": adminReport,
  report: function (el, card) { reportMessage(card); },
  "mfa-totp-add": totpAdd,
  "mfa-totp-remove": totpRemove,
  "mfa-key-add": keyAdd,
  "mfa-key-remove": function (el) { keyRemove(el.dataset.id, el.dataset.name); },
  "mfa-codes": newBackupCodes,
  "close-modal": closeModals,
  "new-channel": function () { openCreate("channel"); },
  "new-dm": function () { openCreate("dm"); },
  "dm-user": function (el) { closeModals(); dmUser(el.dataset.user); },
  "user-card": function (el) { showUserCard(el.dataset.user); },
  "open-groups": openGroupsDialog,
  "group-card": function (el) { showGroupCard(Number(el.dataset.id)); },
  "new-group": function () { editGroup(0); },
  "edit-group": function (el) { editGroup(Number(el.dataset.id)); },
  "mention-group": function (el) { mentionGroup(el.dataset.handle); },
  "bot-ui": function (el) { clickBotButton(el); },
  "dismiss-ephemeral": function (el) { dismissEphemeral(Number(el.dataset.id)); },
  "leave-group": function (el) {
    var g = groupByID(Number(el.dataset.id));
    if (!g) return;
    confirmDialog("Leave @" + g.handle + "?", "Mentions of @" + g.handle + " won't notify you any more.", "Leave")
      .then(function (ok) { if (ok) wsSend("groupMembers", { id: g.id, remove: [S.me] }); });
  },
  "delete-group": function (el) {
    var g = groupByID(Number(el.dataset.id));
    if (!g) return;
    confirmDialog("Delete @" + g.handle + "?", "Mentions of @" + g.handle + " stop notifying anyone. Messages stay as they are.", "Delete")
      .then(function (ok) { if (ok) wsSend("deleteGroup", { id: g.id }); });
  },
  "recovery-key": newRecoveryKey,
  profile: openProfile,
  "verify-dm": function () { var p = dmPeer(currentChannel()); if (p) verifyUser(p); },
  "verify-user": function (el) { closeModals(); verifyUser(el.dataset.user); },
  "approve-key-new": function (el) {
    var chId = Number(el.dataset.channel), name = el.dataset.user;
    var ch = S.channels.get(chId);
    if (!ch) return;
    confirmDialog("Share new messages with @" + name + "?",
      "This accepts @" + name + "'s new security key and starts a fresh key epoch so they can read new messages only (past history stays unread for this new key).",
      "Share new messages").then(function (ok) {
      if (!ok) return;
      acceptChangedPin(name);
      if (isBotUser(name)) approvedBots.add(chId + ":" + name);
      renderHeader();
      renderSidebar();
      return rotate(ch).then(function () { toast("New epoch shared with @" + name, "success"); });
    }).catch(function (err) { toast(err.message || "Could not rotate key", "error"); });
  },
  "approve-key-history": function (el) {
    var chId = Number(el.dataset.channel), keyId = Number(el.dataset.key), name = el.dataset.user;
    var owner = S.keyOwner.get(keyId);
    if (!owner) return;
    confirmDialog("Share full history with @" + name + "?",
      "This accepts @" + name + "'s new security key and shares all historical keys for this conversation. Only do this after verifying their safety number.",
      "Share full history").then(function (ok) {
      if (!ok) return;
      acceptChangedPin(name);
      renderHeader();
      renderSidebar();
      return shareHistoryFor(chId, keyId, owner, true).then(function () { toast("History keys shared with @" + name, "success"); });
    }).catch(function (err) { toast(err.message || "Could not share keys", "error"); });
  },
  "dismiss-setup-notice": function () {
    apiPost("/auth/dismiss-setup-notice", {}).then(function () {
      S.setupNoticeAt = 0;
      S.setupNoticeBy = "";
      renderSetupNotice();
    }).catch(function (err) { toast(err.message || "Could not dismiss notice", "error"); });
  },
  "toggle-verify": function (el) {
    var u = el.dataset.user;
    if (u) {
      toggleVerifyPin(u);
      showUserCard(u);
    }
  },
  members: function () { var ch = currentChannel(); if (ch) showMembers(ch); },
  "set-topic": function () { var ch = currentChannel(); if (ch) setTopic(ch); },
  invite: function () { var ch = currentChannel(); if (ch) inviteTo(ch); },
  leave: function () { var ch = currentChannel(); if (ch) leave(ch); },
  export: function () { var ch = currentChannel(); if (ch) exportChannel(ch); },
  "jump-bottom": function () {
    var ch = currentChannel();
    if (!ch) return;
    if (ch.moreAfter) {
      ch.moreAfter = false;
      ch.loaded = false;
      loadHistory(ch, false);
    } else if (ch.pane) {
      ch.pane.scrollTop = ch.pane.scrollHeight;
    }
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
  "toggle-fav": function () { var ch = currentChannel(); if (ch) toggleFav(ch.id); },
  "move-to-section": function () { var ch = currentChannel(); if (ch) pickSection(ch.id); },
  "side-collapse": function (el) {
    var key = el.dataset.key;
    var v = HyttePrefs.layout(prefsView(), []);
    var on = key === "channels" || key === "dms" ? !v.c[key]
      : !(v.sections.filter(function (s) { return s.id === key; })[0] || {}).c;
    changePrefs({ op: "collapse", key: key, on: on });
  },
  "section-menu": function (el) { openSectionMenu(el.dataset.id, el); },
  "side-ctx": function (el) {
    var m = $("side-ctx-menu");
    var id = Number(m.dataset.ch);
    var what = el.dataset.what;
    closeMenus();
    // Section items carry a section id, not a conversation.
    if (what === "sec-new") newSection();
    else if (what === "sec-rename") renameSection(m.dataset.sec);
    else if (what === "sec-delete") deleteSection(m.dataset.sec);
    else if (what === "sec-up" || what === "sec-down") moveSectionBy(m.dataset.sec, what === "sec-up" ? -1 : 1);
    else if (what.indexOf("sec-sort-") === 0) changePrefs({ op: "sort", id: m.dataset.sec, sort: what.slice(9) });
    if (what.indexOf("sec-") === 0 || !id) return;
    if (what === "fav") toggleFav(id);
    else if (what === "move") pickSection(id);
    else if (what === "unplace") changePrefs({ op: "place", ch: id, to: "" });
  },
  "voice-record": function (el) { var c = composerOf(el); if (c) startVoice(c); },
  "voice-stop": function (el) { var c = composerOf(el); if (c) stopVoice(c); },
  "voice-discard": function (el) { var c = composerOf(el); if (c) { discardVoice(c); c.input.focus(); } },
  "voice-preview": function (el) { var c = composerOf(el); if (c) toggleVoicePreview(c); },
  "voice-send": function (el) { var c = composerOf(el); if (c) sendVoice(c); },
  "cancel-quote": function (el) { var c = composerOf(el); if (c) { clearQuote(c); c.input.focus(); } },
  quote: function (el, card) { startQuote(card); },
  forward: function (el, card) { startForward(card); },
  // Message actions
  react: function (el, card) { toggleReactionPicker(Number(card.dataset.id), el); },
  reply: function (el, card) { var ch = S.channels.get(Number(card.dataset.channel)); if (ch) go(ch, Number(card.dataset.id)); },
  "open-thread": function (el, card) { var ch = S.channels.get(Number(card.dataset.channel)); if (ch) go(ch, Number(card.dataset.id)); },
  copy: function (el, card) {
    var text = plainOf(Number(card.dataset.id));
    if (text === null) return toast("This message can't be read on this device yet", "error");
    if (window.HytteQuotes) text = HytteQuotes.restoreMentions(text);
    copyText(text).then(function () { toast("Copied!", "success"); }, function () { toast("Copy failed", "error"); });
  },
  "copy-link": function (el, card) {
    if (!window.HytteRefs) return;
    var chId = Number(card.dataset.channel);
    var msgId = Number(card.dataset.id);
    var parentId = (card._msg && card._msg.parent) || 0;
    var url = HytteRefs.buildPermalink(location.origin, chId, msgId, parentId);
    if (!url) return;
    copyText(url).then(function () { toast("Message link copied!", "success"); }, function () { toast("Copy failed", "error"); });
  },
  pin: function (el, card) {
    var id = Number(card.dataset.id);
    var isPinned = !!(card._msg && card._msg.pinned);
    wsSend(isPinned ? "unpinMessage" : "pinMessage", { id: id });
  },
  bookmark: function (el, card) {
    var id = Number(card.dataset.id);
    var saved = S.bookmarks && S.bookmarks.has(id);
    wsSend(saved ? "removeBookmark" : "addBookmark", { id: id });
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
  "outbox-retry": function (el, card) {
    var qid = (card && card.dataset.qid) || el.dataset.qid;
    retryOutboxItem(qid);
  },
  "outbox-cancel": function (el, card) {
    var qid = (card && card.dataset.qid) || el.dataset.qid;
    cancelOutboxItem(qid);
  },
  // Phase 6: Huddles
  "huddle-header": function () { onHuddleHeaderClick(); },
  "huddle-focus": function () { focusActiveHuddle(); },
  "huddle-expand": function () { if (HUDDLE) HUDDLE.setExpanded(true); },
  "huddle-collapse": function () { if (HUDDLE) HUDDLE.setExpanded(false); },
  "huddle-theater": function () { toggleHuddleTheater(); },
  "huddle-fullscreen": function () { toggleHuddleFullscreen(); },
  "huddle-mute": function () { if (HUDDLE) HUDDLE.toggleMute(); },
  "huddle-ptt": function () { if (HUDDLE) HUDDLE.setPTT(!HUDDLE.getSnapshot().ptt); },
  "huddle-cam": function () { if (HUDDLE) HUDDLE.toggleCam(); },
  "huddle-screen": function () { if (HUDDLE) HUDDLE.toggleScreen(); },
  "huddle-devices": function () { openHuddleDeviceModal("settings", null); },
  "huddle-test-speaker": function () {
    if (!window.HytteHuddle || !HytteHuddle.playTestTone) return;
    var sinkId = ($("huddle-dev-spk") && $("huddle-dev-spk").value) || "";
    HytteHuddle.playTestTone(sinkId).catch(function (err) {
      toast("Speaker test failed: " + ((err && err.message) || "check OS audio output settings"), "error");
    });
  },
  "huddle-leave": function () { if (HUDDLE) HUDDLE.leave(true); },
  "huddle-pin": function (el) { if (HUDDLE && el.dataset.peer) HUDDLE.togglePin(el.dataset.peer); },
};

document.addEventListener("click", function (e) {
  var el = e.target.closest("[data-act]");
  if (!el || el.closest(".msg-body")) {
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
  var ep = $("chat-emoji-picker");
  if (ep && !ep.hidden) return closeReactionPicker();
  if (document.querySelector(".modal-backdrop:not([hidden])")) return closeModals();
  if (huddleFallbackFS) return exitHuddleFullscreen();
  if (huddleTheater) { huddleTheater = false; return updateHuddleViewButtons(); }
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
  $("create-form").addEventListener("submit", submitCreate);
  initProfileModal();
  $("file-input").addEventListener("change", handleChatFile);
  // Logging out also wipes this device's keys.
  $("logout-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var form = e.target;
    var done = function () { form.submit(); };
    if (S.index) S.index.close();
    if (S.drafts) S.drafts.close();
    if (S.outbox) S.outbox.close();
    if (HUDDLE && HUDDLE.getSnapshot().active) HUDDLE.leave(true);
    clearCachedAppShell();
    stopPush().catch(function () {})
      .then(function () { return Keystore.forget(S.me); })
      .then(function () { return SearchStore.wipe(S.me); })
      .then(function () { return window.DraftStore ? DraftStore.wipe(S.me) : null; })
      .then(function () { return window.OutboxStore ? OutboxStore.wipe(S.me) : null; })
      .then(done, done);
  });
  if (!E2E.supported || !window.isSecureContext) {
    $("insecure-modal").hidden = false;
    return;
  }
  if (S.mfaRequired) return mfaGate();
  // Show one-shot OIDC feedback notices if redirected back from SSO linking.
  (function () {
    var sp = new URLSearchParams(location.search);
    if (sp.get("oidc") === "linked") toast("Single sign-on account linked!", "success");
    else if (sp.get("oidc_error")) toast(sp.get("oidc_error"), "error");
    if (sp.has("oidc") || sp.has("oidc_error")) history.replaceState(null, "", location.pathname + location.hash);
  })();
  renderSetupNotice();
  loadEmojiData().then(function () {
    S.channels.forEach(function (ch) { if (ch.loaded) rerenderChannel(ch); });
  });
  var readyP = metaFlag("needs-e2e-setup") ? setupOIDCKeys() : Promise.resolve();
  readyP.then(unlockIdentity).then(function () {
    startOutbox(null);
    connectWS();
  });
  // Phones suspend background tabs and drop sockets without a close event:
  // reconnect as soon as the app is back or the network returns.
  window.addEventListener("online", function () { if (S.ident) connectWS(); });
  document.addEventListener("visibilitychange", function () { if (!document.hidden && S.ident) connectWS(); });
  initTouch();
  initInstall();
  initSearch();
  initSwitcher();
  initHuddle();
  // Refresh DND/quiet-hours indicator and clear expired custom statuses every minute.
  setInterval(function () {
    updateMenuLabels();
    if (S.helloSeen) { renderSidebar(); renderHeader(); }
  }, 60000);
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js").catch(function (err) { console.warn("service worker:", err); });
    navigator.serviceWorker.addEventListener("message", function (e) {
      if (e.data && e.data.type === "open" && typeof e.data.url === "string") {
        var h = new URL(e.data.url, location.href).hash;
        if (h) location.hash = h;
      }
    });
  }
});

})();

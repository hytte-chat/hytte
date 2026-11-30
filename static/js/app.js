(function () {
"use strict";

// ══════════════════════════════════════════════════════════════════════════════
// UTILITIES (from state.js)
// ══════════════════════════════════════════════════════════════════════════════

// "?v=<hash>" from our own script URL, reused for assets we fetch at runtime.
var ASSET_QUERY = (function () {
  var src = document.currentScript && document.currentScript.src;
  var i = src ? src.indexOf("?") : -1;
  return i >= 0 ? src.slice(i) : "";
})();

function esc(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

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

// ══════════════════════════════════════════════════════════════════════════════
// TOAST (from modals.js)
// ══════════════════════════════════════════════════════════════════════════════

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
  var container = document.getElementById("toast-container");
  container.appendChild(el);
  setTimeout(function () {
    el.style.opacity = "0";
    el.style.transition = "opacity .3s";
    setTimeout(function () { el.remove(); }, 300);
  }, 3500);
}

// ══════════════════════════════════════════════════════════════════════════════
// THEME
// ══════════════════════════════════════════════════════════════════════════════

function toggleTheme() {
  var html = document.documentElement;
  var next = html.dataset.theme === "light" ? "dark" : "light";
  html.dataset.theme = next;
  localStorage.setItem("hytte-theme", next);
  var iconDark = document.getElementById("theme-icon-dark");
  var iconLight = document.getElementById("theme-icon-light");
  if (iconDark) iconDark.style.display = next === "dark" ? "" : "none";
  if (iconLight) iconLight.style.display = next === "light" ? "" : "none";
}

function initTheme() {
  var saved = localStorage.getItem("hytte-theme") || "dark";
  document.documentElement.dataset.theme = saved;
  var iconDark = document.getElementById("theme-icon-dark");
  var iconLight = document.getElementById("theme-icon-light");
  if (iconDark) iconDark.style.display = saved === "dark" ? "" : "none";
  if (iconLight) iconLight.style.display = saved === "light" ? "" : "none";
}

// ══════════════════════════════════════════════════════════════════════════════
// LIGHTBOX (from collab.js openLightbox)
// ══════════════════════════════════════════════════════════════════════════════

function closeLightbox() {
  var lb = document.getElementById("hytte-lightbox");
  if (lb) lb.classList.remove("open");
}

function openLightbox(src) {
  var lb = document.getElementById("hytte-lightbox");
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
  document.getElementById("hytte-lb-img").src = src;
  if (lb._reset) lb._reset();
  lb.classList.add("open");
}

// Global Escape closes lightbox
document.addEventListener("keydown", function (e) {
  if (e.key === "Escape") {
    var lb = document.getElementById("hytte-lightbox");
    if (lb && lb.classList.contains("open")) closeLightbox();
  }
});

// ══════════════════════════════════════════════════════════════════════════════
// WEBSOCKET (adapted from ws.js)
// ══════════════════════════════════════════════════════════════════════════════

var ws = null;

function connectWS() {
  var proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(proto + "://" + window.location.host + "/ws");
  ws.onopen = function () {
    var el = document.getElementById("ws-status");
    if (el) el.style.color = "var(--green)";
    console.log("WebSocket connected");
  };
  ws.onclose = function () {
    var el = document.getElementById("ws-status");
    if (el) el.style.color = "var(--danger)";
    setTimeout(connectWS, 2500);
    console.log("WebSocket closed — reconnecting…");
  };
  ws.onmessage = function (e) {
    var msg;
    try { msg = JSON.parse(e.data); } catch (_) { return; }
    if (msg.type === "chatMessage") onChatMessage(msg);
    else if (msg.type === "chatEdit") onChatEdit(msg);
    else if (msg.type === "chatReaction") onChatReaction(msg);
    else if (msg.type === "chatDelete") onChatDelete(msg);
    else if (msg.type === "chatClear") onChatClear(msg);
    else if (msg.type === "chatError") onChatError(msg);
    else if (msg.type === "giphyResult") onGiphyResult(msg);
  };
}

// ══════════════════════════════════════════════════════════════════════════════
// CHAT (from chat.js — full feature set)
// ══════════════════════════════════════════════════════════════════════════════

var REACTION_PALETTE = ["👍", "🎉", "😄", "🚀", "🔥", "👀", "✅", "❤️", "😢", "🙏"];

var editingId = null;

// ── Identity (set by the server from the session) ─────────────────────────────

function metaContent(name) {
  var el = document.querySelector('meta[name="' + name + '"]');
  return el ? el.content : "";
}

var ME = metaContent("chat-username");

function isOwnAuthor(author) {
  return !!ME && author === ME;
}

function refreshOwnHighlight() {
  document.querySelectorAll("#chat-messages .chat-msg").forEach(function (card) {
    var a = card.querySelector(".chat-msg-author");
    card.classList.toggle("own", !!a && isOwnAuthor(a.textContent));
  });
}

// ── Emoji shortcodes ────────────────────────────────────────────────────────

var EMOJI = {
  smile: "😄", smiley: "😃", grin: "😁", joy: "😂", wink: "😉",
  thumbsup: "👍", "+1": "👍", thumbsdown: "👎", "-1": "👎", eyes: "👀",
  tada: "🎉", fire: "🔥", rocket: "🚀", heart: "❤️", clap: "👏",
  check: "✅", white_check_mark: "✅", x: "❌", eggplant: "🍆",
  pray: "🙏", sob: "😭", "100": "💯", warning: "⚠️", sunglasses: "😎",
};
var EMOJI_NAMES = Object.keys(EMOJI);
var EMOJI_ORDER = Object.keys(EMOJI);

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

// ── Emoji autosuggest ───────────────────────────────────────────────────────

var suggestMatches = [];
var suggestIndex = 0;
var suggestStart = -1;

function suggestBox() {
  return document.getElementById("chat-suggest");
}

function suggestOpen() {
  var box = suggestBox();
  return !!box && !box.hidden;
}

function closeSuggest() {
  var box = suggestBox();
  if (box) {
    box.hidden = true;
    box.innerHTML = "";
  }
  suggestMatches = [];
  suggestStart = -1;
}

function currentToken(input) {
  var pos = input.selectionStart;
  if (pos !== input.selectionEnd) return null;
  var upto = input.value.slice(0, pos);
  var m = /(^|\s):([a-z0-9+_-]*)$/i.exec(upto);
  if (!m) return null;
  return { query: m[2].toLowerCase(), start: pos - m[2].length - 1 };
}

function updateSuggest(input) {
  var tok = currentToken(input);
  if (!tok || tok.query.length < 1) {
    closeSuggest();
    return;
  }
  var q = tok.query;
  var matches = EMOJI_NAMES
    .filter(function (name) { return name.includes(q); })
    .sort(function (a, b) {
      var ap = a.startsWith(q) ? 0 : 1;
      var bp = b.startsWith(q) ? 0 : 1;
      return ap - bp || a.localeCompare(b);
    })
    .slice(0, 8)
    .map(function (name) { return { name: name, emoji: EMOJI[name] }; });

  if (!matches.length) {
    closeSuggest();
    return;
  }
  suggestMatches = matches;
  suggestStart = tok.start;
  suggestIndex = 0;
  renderSuggest();
}

function renderSuggest() {
  var box = suggestBox();
  if (!box) return;
  box.innerHTML = "";
  suggestMatches.forEach(function (m, i) {
    var row = document.createElement("button");
    row.type = "button";
    row.className = "chat-suggest-item" + (i === suggestIndex ? " active" : "");
    row.innerHTML =
      '<span class="chat-suggest-emoji">' + m.emoji + "</span>" +
      '<span class="chat-suggest-code">' + esc(":" + m.name + ":") + "</span>";
    row.addEventListener("mousedown", function (e) {
      e.preventDefault();
      acceptSuggest(i);
    });
    box.appendChild(row);
  });
  box.hidden = false;
}

function moveSuggest(delta) {
  if (!suggestMatches.length) return;
  suggestIndex = (suggestIndex + delta + suggestMatches.length) % suggestMatches.length;
  renderSuggest();
}

function acceptSuggest(i) {
  var input = document.getElementById("chat-input");
  if (!input || !suggestMatches.length) return;
  var choice = suggestMatches[i == null ? suggestIndex : i];
  var pos = input.selectionStart;
  var before = input.value.slice(0, suggestStart);
  var after = input.value.slice(pos);
  var insert = choice.emoji + " ";
  input.value = before + insert + after;
  var caret = before.length + insert.length;
  input.setSelectionRange(caret, caret);
  closeSuggest();
  input.focus();
}

// ── Server flags (from <meta>) ──────────────────────────────────────────────

function metaFlag(name) {
  var el = document.querySelector('meta[name="' + name + '"]');
  return !!el && el.content === "true";
}

var chatUploadEnabled = function () { return metaFlag("chat-upload"); };
var chatPersistImages = function () { return metaFlag("persist-chat-images"); };

var INLINE_IMAGE_MAX = 10 * 1024 * 1024;

// ── Pasted images & file attachments ────────────────────────────────────────

var pendingImages = [];

function handleComposerPaste(e) {
  var items = (e.clipboardData && e.clipboardData.items) || [];
  var handled = false;
  for (var idx = 0; idx < items.length; idx++) {
    var item = items[idx];
    if (item.kind === "file" && item.type.startsWith("image/")) {
      var file = item.getAsFile();
      if (!file) continue;
      handled = true;
      addPastedImage(file);
    }
  }
  if (handled) e.preventDefault();
}

function addPastedImage(file) {
  if (chatPersistImages() && chatUploadEnabled()) {
    uploadChatFile(file)
      .then(function (res) {
        pendingImages.push({
          preview: res.url,
          markdown: "![" + res.name + "](" + res.url + ")",
        });
        renderAttachments();
      })
      .catch(function (err) { toast("Upload failed: " + err.message, "error"); });
    return;
  }
  var reader = new FileReader();
  reader.onload = function () {
    var url = reader.result;
    if (url.length > INLINE_IMAGE_MAX) {
      toast("Image too large to inline — use 📎 Attach instead", "error");
      return;
    }
    pendingImages.push({ preview: url, markdown: "![pasted image](" + url + ")" });
    renderAttachments();
  };
  reader.readAsDataURL(file);
}

function uploadChatFile(file) {
  var csrf = (document.querySelector('meta[name="csrf-token"]') || {}).content || "";
  var fd = new FormData();
  fd.append("file", file);
  return fetch("/chat/upload", {
    method: "POST",
    headers: { "X-CSRF-Token": csrf },
    body: fd,
  }).then(function (r) {
    if (!r.ok) throw new Error("HTTP " + r.status);
    return r.json();
  });
}

function openChatUpload() {
  var input = document.getElementById("chat-file-input");
  if (input) input.click();
}

function handleChatFile(e) {
  var files = Array.from(e.target.files || []);
  e.target.value = "";
  files.forEach(function (file) {
    uploadChatFile(file)
      .then(function (res) {
        var md = (res.isImage ? "!" : "") + "[" + res.name + "](" + res.url + ")";
        insertAtCaret(md);
        toast("Uploaded " + res.name, "success");
      })
      .catch(function (err) { toast("Upload failed: " + err.message, "error"); });
  });
}

function insertAtCaret(text) {
  var input = document.getElementById("chat-input");
  if (!input) return;
  var start = input.selectionStart != null ? input.selectionStart : input.value.length;
  var end = input.selectionEnd != null ? input.selectionEnd : input.value.length;
  var before = input.value.slice(0, start);
  var after = input.value.slice(end);
  var sep = before && !before.endsWith("\n") ? "\n" : "";
  input.value = before + sep + text + after;
  var caret = (before + sep + text).length;
  input.setSelectionRange(caret, caret);
  input.focus();
}

function renderAttachments() {
  var bar = document.getElementById("chat-attachments");
  if (!bar) return;
  bar.innerHTML = "";
  pendingImages.forEach(function (att, i) {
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
    rm.onclick = function () { pendingImages.splice(i, 1); renderAttachments(); };
    chip.appendChild(img);
    chip.appendChild(rm);
    bar.appendChild(chip);
  });
  bar.classList.toggle("has-attachments", pendingImages.length > 0);
}

function clearAttachments() {
  pendingImages = [];
  renderAttachments();
}

function composeBody(text) {
  var body = text;
  if (pendingImages.length) {
    var imgs = pendingImages.map(function (a) { return a.markdown; }).join("\n\n");
    body = body ? body + "\n\n" + imgs : imgs;
  }
  return body;
}

// ── Message rendering ───────────────────────────────────────────────────────

// plaintextOf resolves a stored message body to readable text. In E2E mode
// encrypted bodies are decrypted; the result is null when there is no key or
// the key is wrong. Plain (legacy/unencrypted) bodies pass through.
function plaintextOf(raw) {
  raw = raw || "";
  if (!e2eEnabled() || !window.E2E || !E2E.isEncrypted(raw)) return Promise.resolve(raw);
  if (!E2E.hasKey()) return Promise.resolve(null);
  return E2E.decryptMessage(E2E.getKey(), raw);
}

function renderLocked(bodyEl, text) {
  bodyEl.innerHTML = "";
  var span = document.createElement("span");
  span.className = "chat-locked";
  span.textContent = text;
  bodyEl.appendChild(span);
}

// renderBody renders the message in bodyEl.dataset.raw, decrypting first when
// needed. The readable text is cached in bodyEl.dataset.plain (absent when the
// body can't be read). Returns a promise resolving to that text (or null).
function renderBody(bodyEl) {
  var raw = bodyEl.dataset.raw || "";
  var seq = (bodyEl._renderSeq || 0) + 1;
  bodyEl._renderSeq = seq;
  return plaintextOf(raw).then(function (plain) {
    if (bodyEl._renderSeq !== seq) return plain; // superseded by a newer render
    if (plain === null) {
      delete bodyEl.dataset.plain;
      renderLocked(bodyEl, E2E.hasKey()
        ? "\uD83D\uDD12 [encrypted \u2014 wrong key?]"
        : "\uD83D\uDD12 encrypted \u2014 unlock with the room passphrase to read");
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
  bodyEl.querySelectorAll("img").forEach(function (img) {
    img.classList.add("chat-img");
    img.addEventListener("click", function () { openLightbox(img.src); });
  });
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

// ── Action icons ────────────────────────────────────────────────────────────

var REACT_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="13" height="13">' +
  '<circle cx="12" cy="12" r="9"/><path d="M8 14s1.5 2 4 2 4-2 4-2"/>' +
  '<line x1="9" y1="9" x2="9.01" y2="9"/><line x1="15" y1="9" x2="15.01" y2="9"/></svg>';
var COPY_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="13" height="13">' +
  '<rect x="9" y="9" width="13" height="13" rx="2" ry="2"/>' +
  '<path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
var DEL_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="13" height="13">' +
  '<polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14H6L5 6"/></svg>';

function buildMessageCard(msg) {
  var card = document.createElement("div");
  card.className = "chat-msg" + (isOwnAuthor(msg.author) ? " own" : "");
  card.id = "msg-" + msg.id;
  card.innerHTML =
    '<div class="chat-msg-header">' +
    '<span class="chat-msg-author">' + esc(msg.author || "anon") + "</span>" +
    '<span class="chat-msg-ts">' + esc(msg.time || "") + "</span>" +
    (msg.edited ? '<span class="chat-msg-edited">(edited)</span>' : "") +
    '<div class="chat-msg-actions">' +
    '<button class="btn btn-sm btn-ghost" onclick="toggleReactionPicker(' + msg.id + ')" title="Add reaction">' + REACT_SVG + "</button>" +
    '<button class="btn btn-sm btn-ghost" onclick="copyMessage(' + msg.id + ')" title="Copy">' + COPY_SVG + "</button>" +
    (isOwnAuthor(msg.author)
      ? '<button class="btn btn-sm btn-danger" onclick="deleteMessage(' + msg.id + ')" title="Delete">' + DEL_SVG + "</button>"
      : "") +
    "</div></div>" +
    '<div class="chat-msg-body"></div>' +
    '<div class="chat-msg-reactions"></div>';
  var body = card.querySelector(".chat-msg-body");
  body.dataset.raw = msg.content;
  card._rendered = renderBody(body);
  renderReactions(card, msg.reactions || {});
  return card;
}

function chatContainer() {
  return document.getElementById("chat-messages");
}

function messageId(card) {
  return parseInt(card.id.slice(4), 10);
}

// plainOf returns the readable text of a message, or null if it can't be read
// (e.g. encrypted and locked).
function plainOf(id) {
  var body = document.querySelector("#msg-" + id + " .chat-msg-body");
  if (!body || body.dataset.plain == null) return null;
  return body.dataset.plain;
}

// ── Reactions ───────────────────────────────────────────────────────────────

function reactionTip() {
  var tip = document.getElementById("chat-reaction-tip");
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
  var tip = document.getElementById("chat-reaction-tip");
  if (tip) tip.hidden = true;
}

function renderReactions(card, reactions) {
  var bar = card.querySelector(".chat-msg-reactions");
  if (!bar) return;
  var id = messageId(card);
  bar.innerHTML = "";

  var hasChips = false;
  Object.keys(reactions || {}).forEach(function (emoji) {
    var authors = reactions[emoji] || [];
    if (!authors.length) return;
    hasChips = true;
    var chip = document.createElement("button");
    chip.type = "button";
    chip.className = "chat-reaction" + (ME && authors.includes(ME) ? " active" : "");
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

// ── Reaction emoji picker ───────────────────────────────────────────────────

var reactionTargetId = null;
var MAX_PICKER_RESULTS = 180;
var _emojiCatalog = null;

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
  var pick = document.getElementById("chat-emoji-picker");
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
  var picker = document.getElementById("chat-emoji-picker");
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
  var pick = document.getElementById("chat-emoji-picker");
  if (pick) pick.hidden = true;
  reactionTargetId = null;
}

function toggleReactionPicker(id) {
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

  var btn = document.querySelector('#msg-' + id + ' .chat-msg-actions button[title="Add reaction"]');
  var r = (btn || document.getElementById("msg-" + id)).getBoundingClientRect();
  var pr = pick.getBoundingClientRect();
  var left = Math.min(r.left, window.innerWidth - pr.width - 8);
  left = Math.max(8, left);
  var top = r.bottom + 6;
  if (top + pr.height > window.innerHeight - 8) top = r.top - pr.height - 6;
  pick.style.left = left + "px";
  pick.style.top = Math.max(8, top) + "px";
  search.focus();
}

function reactMessage(id, emoji) {
  ws.send(JSON.stringify({
    type: "react",
    content: { id: Number(id), emoji: emoji },
  }));
}

function onChatReaction(msg) {
  var card = document.getElementById("msg-" + msg.id);
  if (card) renderReactions(card, msg.reactions || {});
}

// ── Edit ────────────────────────────────────────────────────────────────────

function ownMessageIds() {
  var out = [];
  document.querySelectorAll("#chat-messages .chat-msg").forEach(function (card) {
    var a = card.querySelector(".chat-msg-author");
    // Skip messages we can't read (locked E2E) — there's nothing to edit.
    if (a && isOwnAuthor(a.textContent) && plainOf(messageId(card)) !== null) {
      out.push(messageId(card));
    }
  });
  return out;
}

function clearEditingHighlight() {
  document
    .querySelectorAll("#chat-messages .chat-msg.editing")
    .forEach(function (c) { c.classList.remove("editing"); });
}

function showEditingBar(on) {
  var bar = document.getElementById("chat-editing");
  if (bar) bar.hidden = !on;
  if (!on) clearEditingHighlight();
}

function loadEdit(id) {
  var raw = plainOf(id);
  if (raw == null) return;
  clearAttachments();
  closeSuggest();
  clearEditingHighlight();
  editingId = id;
  var input = document.getElementById("chat-input");
  input.value = raw;
  input.focus();
  var len = input.value.length;
  input.setSelectionRange(len, len);
  showEditingBar(true);
  var card = document.getElementById("msg-" + id);
  if (card) card.classList.add("editing");
}

function exitEdit() {
  editingId = null;
  var input = document.getElementById("chat-input");
  if (input) input.value = "";
  clearAttachments();
  closeSuggest();
  showEditingBar(false);
}

function cancelEdit() {
  exitEdit();
  var input = document.getElementById("chat-input");
  if (input) input.focus();
}

function handleComposerKey(e) {
  var input = e.target;

  if (suggestOpen()) {
    if (e.key === "ArrowDown") { e.preventDefault(); moveSuggest(1); return; }
    if (e.key === "ArrowUp") { e.preventDefault(); moveSuggest(-1); return; }
    if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); acceptSuggest(); return; }
    if (e.key === "Escape") { e.preventDefault(); closeSuggest(); return; }
  }

  if (e.key === "Enter" && !e.shiftKey) {
    e.preventDefault();
    sendChat();
    return;
  }
  if (e.key === "Escape" && editingId !== null) {
    e.preventDefault();
    cancelEdit();
    return;
  }
  if (e.key === "ArrowUp") {
    var own = ownMessageIds();
    if (!own.length) return;
    if (editingId === null) {
      if (input.value.trim() !== "") return;
      loadEdit(own[own.length - 1]);
      e.preventDefault();
    } else if (input.selectionStart === 0 && input.selectionEnd === 0) {
      var pos = own.indexOf(editingId);
      if (pos > 0) loadEdit(own[pos - 1]);
      e.preventDefault();
    }
    return;
  }
  if (e.key === "ArrowDown" && editingId !== null) {
    var atEnd =
      input.selectionStart === input.value.length &&
      input.selectionEnd === input.value.length;
    if (!atEnd) return;
    var ownIds = ownMessageIds();
    var idx = ownIds.indexOf(editingId);
    if (idx >= 0 && idx < ownIds.length - 1) loadEdit(ownIds[idx + 1]);
    else exitEdit();
    e.preventDefault();
  }
}

function onChatEdit(msg) {
  var card = document.getElementById("msg-" + msg.id);
  if (!card) return;
  var body = card.querySelector(".chat-msg-body");
  if (body) {
    body.dataset.raw = msg.content;
    renderBody(body);
  }
  if (!card.querySelector(".chat-msg-edited")) {
    var mark = document.createElement("span");
    mark.className = "chat-msg-edited";
    mark.textContent = "(edited)";
    var ts = card.querySelector(".chat-msg-ts");
    if (ts) ts.insertAdjacentElement("afterend", mark);
  }
}

// ── Outbound actions ────────────────────────────────────────────────────────

// sealBody encrypts a message body in E2E mode; otherwise passes it through.
function sealBody(body) {
  if (!e2eEnabled()) return Promise.resolve(body);
  if (!window.E2E || !E2E.hasKey()) {
    openPassphrase();
    return Promise.reject(new Error("Unlock the room passphrase before sending"));
  }
  return E2E.encryptMessage(E2E.getKey(), body);
}

function wsReady() {
  if (ws && ws.readyState === WebSocket.OPEN) return true;
  toast("Not connected — try again in a moment", "error");
  return false;
}

var sending = false;

function sendChat() {
  if (sending) return;
  var input = document.getElementById("chat-input");
  var txt = input.value.trim();
  var body = composeBody(txt);
  if (!body) return;
  if (!wsReady()) return;

  closeSuggest();

  if (editingId !== null) {
    var id = editingId;
    sending = true;
    sealBody(body)
      .then(function (content) {
        ws.send(JSON.stringify({ type: "editMessage", content: { id: id, content: content } }));
        exitEdit();
        input.focus();
      })
      .catch(function (err) { toast(err.message, "error"); })
      .then(function () { sending = false; });
    return;
  }

  // In E2E mode the server can't see "/giphy …", so resolve the GIF first
  // and encrypt the resulting markdown like any other message.
  var giphyQuery = e2eEnabled() && !pendingImages.length ? giphyCommand(txt) : null;
  if (giphyQuery !== null && !(window.E2E && E2E.hasKey())) {
    openPassphrase();
    toast("Unlock the room passphrase before sending", "error");
    return;
  }

  sending = true;
  var ready = giphyQuery !== null ? resolveGiphy(giphyQuery) : Promise.resolve(body);
  ready
    .then(sealBody)
    .then(function (content) {
      ws.send(JSON.stringify({ type: "newMessage", content: { content: content } }));
      input.value = "";
      clearAttachments();
      input.focus();
    })
    .catch(function (err) { if (err && err.message) toast(err.message, "error"); })
    .then(function () { sending = false; });
}

// ── Giphy (E2E path) ────────────────────────────────────────────────────────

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
    ws.send(JSON.stringify({ type: "giphySearch", content: { query: query } }));
  });
}

function onGiphyResult(msg) {
  if (!pendingGiphy || pendingGiphy.query !== msg.query) return;
  var p = pendingGiphy;
  pendingGiphy = null;
  clearTimeout(p.timer);
  p.resolve(msg.markdown);
}

function onChatError(msg) {
  if (pendingGiphy && /^Giphy/.test(msg.message || "")) {
    var p = pendingGiphy;
    pendingGiphy = null;
    clearTimeout(p.timer);
    p.reject(new Error("")); // toast below already reports it
  }
  toast(msg.message || "Error", "error");
}

function copyMessage(id) {
  var text = plainOf(id);
  if (text === null) {
    toast("Message is encrypted — unlock first", "error");
    return;
  }
  copyText(text)
    .then(function () { toast("Copied!", "success"); })
    .catch(function () { toast("Copy failed", "error"); });
}

function deleteMessage(id) {
  ws.send(JSON.stringify({ type: "delMessage", content: Number(id) }));
}

function downloadChat() {
  window.open("/chat/download", "_blank");
}

// ── Inbound ws events ───────────────────────────────────────────────────────

function onChatMessage(msg) {
  var c = chatContainer();
  if (!c) return;
  removeEmptyState();
  var atBottom = c.scrollHeight - c.clientHeight - c.scrollTop < 40;
  var card = buildMessageCard(msg);
  c.appendChild(card);
  if (atBottom) c.scrollTop = c.scrollHeight;
  bumpBadge();
  card._rendered.then(function (plain) {
    if (atBottom) c.scrollTop = c.scrollHeight;
    maybeNotify(msg, plain);
  });
}

function onChatDelete(msg) {
  if (msg.id === editingId) exitEdit();
  var node = document.getElementById("msg-" + msg.id);
  if (node) node.remove();
}

function onChatClear() {
  exitEdit();
  var c = chatContainer();
  if (c) c.innerHTML = "";
}

function removeEmptyState() {
  var empty = document.getElementById("chat-empty");
  if (empty) empty.remove();
}

function isChatActive() {
  return !document.hidden;
}

var unread = 0;
function bumpBadge() {
  var badge = document.getElementById("chat-badge");
  if (!badge) return;
  if (isChatActive()) {
    unread = 0;
    badge.classList.remove("show");
    badge.textContent = "";
    return;
  }
  unread++;
  badge.textContent = unread;
  badge.classList.add("show");
}

function clearBadge() {
  unread = 0;
  var badge = document.getElementById("chat-badge");
  if (badge) {
    badge.classList.remove("show");
    badge.textContent = "";
  }
}

// ── Desktop notifications ───────────────────────────────────────────────────

var NOTIFY_KEY = "hytte-notify";

function notifySupported() {
  return "Notification" in window;
}

function notifyEnabled() {
  return (
    notifySupported() &&
    localStorage.getItem(NOTIFY_KEY) === "1" &&
    Notification.permission === "granted"
  );
}

function updateNotifyButton() {
  var btn = document.getElementById("chat-notify-btn");
  if (!btn) return;
  if (!notifySupported()) {
    btn.hidden = true;
    return;
  }
  var on = notifyEnabled();
  btn.textContent = on ? "🔔" : "🔕";
  btn.classList.toggle("active", on);
  btn.title = on
    ? "Desktop notifications on — click to disable"
    : "Enable desktop notifications for new messages";
}

function toggleNotifications() {
  if (!notifySupported()) {
    toast("Notifications aren't supported in this browser", "error");
    return;
  }
  if (notifyEnabled()) {
    localStorage.setItem(NOTIFY_KEY, "0");
    updateNotifyButton();
    toast("Desktop notifications disabled", "success");
    return;
  }
  var enable = function () {
    if (Notification.permission === "granted") {
      localStorage.setItem(NOTIFY_KEY, "1");
      updateNotifyButton();
      toast("Desktop notifications enabled", "success");
    } else {
      toast("Notification permission denied", "error");
      updateNotifyButton();
    }
  };
  if (Notification.permission === "default") {
    Notification.requestPermission().then(enable);
  } else {
    enable();
  }
}

function plainPreview(raw) {
  return applyEmoji(raw || "")
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "[image]")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[`*_>#~]/g, "")
    .replace(/\s+/g, " ")
    .trim()
    .slice(0, 140);
}

var liveNotifications = [];

function chatFocused() {
  return document.hasFocus() && !document.hidden;
}

function maybeNotify(msg, plain) {
  if (!notifyEnabled()) return;
  if (isOwnAuthor(msg.author)) return;
  if (chatFocused()) return;
  try {
    var n = new Notification(msg.author || "New message", {
      body: plain === null ? "\uD83D\uDD12 encrypted message" : plainPreview(plain) || "(no text)",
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
      n.close();
      drop();
    };
    setTimeout(drop, 30000);
  } catch (_) { /* ignore */ }
}

// ── Init ────────────────────────────────────────────────────────────────────

function rerenderAllBodies() {
  var cc = chatContainer();
  if (!cc) return Promise.resolve();
  var all = [];
  cc.querySelectorAll(".chat-msg-body").forEach(function (b) { all.push(renderBody(b)); });
  return Promise.all(all);
}

function initChat() {
  updateNotifyButton();

  loadEmojiData().then(rerenderAllBodies);

  var c = chatContainer();
  if (c) {
    c.querySelectorAll(".chat-msg").forEach(function (card) {
      var rbar = card.querySelector(".chat-msg-reactions");
      var reactions = {};
      if (rbar && rbar.dataset.reactions) {
        try { reactions = JSON.parse(rbar.dataset.reactions); } catch (_) { /* ignore */ }
      }
      renderReactions(card, reactions);
    });
    refreshOwnHighlight();
    rerenderAllBodies().then(function () { c.scrollTop = c.scrollHeight; });
    c.scrollTop = c.scrollHeight;
  }

  var input = document.getElementById("chat-input");
  if (input) {
    input.addEventListener("keydown", handleComposerKey);
    input.addEventListener("paste", handleComposerPaste);
    input.addEventListener("input", function () { updateSuggest(input); });
    input.addEventListener("keyup", function (e) {
      if (e.key.startsWith("Arrow") || e.key === "Home" || e.key === "End") {
        if (!suggestOpen()) updateSuggest(input);
      }
    });
    input.addEventListener("blur", function () { setTimeout(closeSuggest, 150); });
  }

  // Clear badge when page becomes visible
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) clearBadge();
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// MODALS: change password, E2E passphrase
// ══════════════════════════════════════════════════════════════════════════════

function showModal(id, on) {
  var m = document.getElementById(id);
  if (!m) return null;
  m.hidden = !on;
  if (on) {
    var first = m.querySelector("input:not([type=checkbox])");
    if (first) setTimeout(function () { first.focus(); }, 0);
  }
  return m;
}

document.addEventListener("keydown", function (e) {
  if (e.key !== "Escape") return;
  ["pw-modal", "e2e-modal"].forEach(function (id) {
    var m = document.getElementById(id);
    if (m && !m.hidden) m.hidden = true;
  });
});

function openChangePassword() {
  var f = document.getElementById("pw-form");
  if (f) f.reset();
  showModal("pw-modal", true);
}

function closeChangePassword() {
  showModal("pw-modal", false);
}

function submitChangePassword(e) {
  e.preventDefault();
  var form = e.target;
  var fd = new FormData(form);
  if (fd.get("new") !== fd.get("new2")) {
    toast("New passwords do not match", "error");
    return;
  }
  fetch("/auth/change-password", {
    method: "POST",
    headers: { "X-CSRF-Token": metaContent("csrf-token") },
    body: new URLSearchParams(fd),
  })
    .then(function (r) {
      if (r.ok) {
        closeChangePassword();
        toast("Password changed", "success");
        return;
      }
      return r.text().then(function (t) { throw new Error(t.trim() || "HTTP " + r.status); });
    })
    .catch(function (err) { toast(err.message, "error"); });
}

// ── E2E ─────────────────────────────────────────────────────────────────────

function e2eEnabled() { return metaFlag("e2e-enabled"); }

var LOCKED_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">' +
  '<rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0110 0v4"/></svg>';
var UNLOCKED_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">' +
  '<rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 019.9-1"/></svg>';

function updateLockButton() {
  var btn = document.getElementById("e2e-lock");
  if (!btn) return;
  var on = !!(window.E2E && E2E.hasKey());
  btn.innerHTML = on ? UNLOCKED_SVG : LOCKED_SVG;
  btn.classList.toggle("unlocked", on);
  btn.title = on
    ? "End-to-end encryption: unlocked — click to forget the key"
    : "End-to-end encryption: locked — click to enter the room passphrase";
}

function openPassphrase() {
  if (!window.E2E || !E2E.supported) {
    toast("E2E needs a secure context (HTTPS or localhost) — WebCrypto is unavailable", "error");
    return;
  }
  var f = document.getElementById("e2e-form");
  if (f) f.reset();
  showModal("e2e-modal", true);
}

function closePassphrase() {
  showModal("e2e-modal", false);
}

function storedCiphertexts() {
  var out = [];
  document.querySelectorAll("#chat-messages .chat-msg-body").forEach(function (b) {
    if (E2E.isEncrypted(b.dataset.raw)) out.push(b.dataset.raw);
  });
  return out;
}

function submitPassphrase(e) {
  e.preventDefault();
  var pass = document.getElementById("e2e-passphrase").value;
  var remember = document.getElementById("e2e-remember").checked;
  var btn = document.getElementById("e2e-submit");
  if (!pass) return;
  btn.disabled = true;
  btn.textContent = "Deriving key…";
  E2E.unlock(pass, remember, storedCiphertexts())
    .then(function () {
      closePassphrase();
      updateLockButton();
      toast("Unlocked", "success");
      return rerenderAllBodies();
    })
    .catch(function (err) { toast(err.message, "error"); })
    .then(function () {
      btn.disabled = false;
      btn.textContent = "Unlock";
    });
}

function toggleE2ELock() {
  if (window.E2E && E2E.hasKey()) {
    E2E.lock();
    if (editingId !== null) exitEdit();
    updateLockButton();
    rerenderAllBodies();
    toast("Locked — key forgotten in this tab", "success");
  } else {
    openPassphrase();
  }
}

function initE2E() {
  if (!e2eEnabled()) return;
  if (!window.E2E || !E2E.supported) {
    updateLockButton();
    toast("E2E needs a secure context (HTTPS or localhost) — messages can't be decrypted here", "error");
    return;
  }
  E2E.restore().then(function (ok) {
    updateLockButton();
    if (ok) rerenderAllBodies();
    else openPassphrase();
  });
}

// ══════════════════════════════════════════════════════════════════════════════
// WINDOW EXPORTS
// ══════════════════════════════════════════════════════════════════════════════

window.sendChat = sendChat;
window.copyMessage = copyMessage;
window.deleteMessage = deleteMessage;
window.downloadChat = downloadChat;
window.openChangePassword = openChangePassword;
window.closeChangePassword = closeChangePassword;
window.submitChangePassword = submitChangePassword;
window.toggleE2ELock = toggleE2ELock;
window.submitPassphrase = submitPassphrase;
window.closePassphrase = closePassphrase;
window.reactMessage = reactMessage;
window.toggleReactionPicker = toggleReactionPicker;
window.cancelEdit = cancelEdit;
window.openChatUpload = openChatUpload;
window.handleChatFile = handleChatFile;
window.toggleNotifications = toggleNotifications;
window.toggleTheme = toggleTheme;

// ══════════════════════════════════════════════════════════════════════════════
// BOOTSTRAP
// ══════════════════════════════════════════════════════════════════════════════

document.addEventListener("DOMContentLoaded", function () {
  initTheme();
  initChat();
  initE2E();
  connectWS();
});

})();

// Ephemeral password-based Disposable Rooms (zero-storage blind relay).
// Zero-build, strict-CSP UMD module: pure crypto helpers run identically in
// Node tests (`node --test internal/server/jstest/room.test.mjs`) and browser.
(function (root, factory) {
  var api = factory(root);
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteRoom = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (root) {
  "use strict";

  var te = new TextEncoder();
  var td = new TextDecoder();
  // L-10: the Argon2id salt is bound to this server's origin, so a password
  // table precomputed for one hytte server is useless on any other.
  var ROOM_SALT_PREFIX = "hytte/disposable-room/v2|";
  var ROOM_KDF = { m: 65536, t: 3, p: 1 };
  var MAX_IMAGE_BYTES = 5 * 1024 * 1024;
  var MAX_MESSAGES_IN_DOM = 200;
  var MAX_IMAGES_IN_DOM = 20;
  var ALLOWED_IMAGE_MIMES = {
    "image/png": true,
    "image/jpeg": true,
    "image/gif": true,
    "image/webp": true,
  };
  var BIDI_RE = /[\u0000-\u001f\u007f-\u009f\u200e\u200f\u202a-\u202e\u2066-\u2069]/g;

  function getSubtle() {
    var s = root.crypto && root.crypto.subtle;
    if (!s) throw new Error("WebCrypto requires a secure HTTPS (or localhost) connection.");
    return s;
  }

  function b64(bytes) {
    bytes = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
    var s = "";
    for (var i = 0; i < bytes.length; i += 0x8000) {
      s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
    }
    return btoa(s);
  }

  function unb64(str) {
    var bin = atob(str);
    var out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  function toHex(bytes) {
    var out = "";
    for (var i = 0; i < bytes.length; i++) {
      var h = bytes[i].toString(16);
      out += h.length < 2 ? "0" + h : h;
    }
    return out;
  }

  function generateSecret() {
    var bytes = new Uint8Array(24); // 192 bits of entropy
    root.crypto.getRandomValues(bytes);
    return b64(bytes).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function sanitizeAlias(raw) {
    var s = String(raw || "").replace(BIDI_RE, "").trim().slice(0, 32);
    return s || "Guest";
  }

  function validateImageAttachment(mime, sizeBytes) {
    if (!ALLOWED_IMAGE_MIMES[String(mime || "").toLowerCase()]) {
      return "Only PNG, JPEG, GIF, or WebP images are supported.";
    }
    if (sizeBytes <= 0 || sizeBytes > MAX_IMAGE_BYTES) {
      return "Disposable room images must be 5 MiB or smaller.";
    }
    return "";
  }

  async function hkdfBytes(masterBytes, info, byteLen) {
    var subtle = getSubtle();
    var base = await subtle.importKey("raw", masterBytes, "HKDF", false, ["deriveBits"]);
    var bits = await subtle.deriveBits(
      { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(32), info: te.encode(info) },
      base,
      byteLen * 8
    );
    return new Uint8Array(bits);
  }

  // deriveRoomKeys derives three independent domain-separated outputs from secret:
  //   - roomId: 32-char lowercase hex sent to the blind-relay server (reveals nothing about secret/encKey)
  //   - encKey: 256-bit AES-GCM CryptoKey that never leaves the browser
  //   - fingerprint: XXXX-XXXX verification code so participants confirm identical key derivation
  async function roomSalt(origin) {
    var digest = await getSubtle().digest("SHA-256", te.encode(ROOM_SALT_PREFIX + String(origin || "")));
    return new Uint8Array(digest);
  }

  async function deriveRoomKeys(secret, origin) {
    var clean = String(secret || "");
    if (!clean) throw new Error("A room password is required.");
    if (origin === undefined) origin = root.location && root.location.origin;
    if (!origin) throw new Error("The room needs the server's address.");
    var subtle = getSubtle();
    var master;
    if (root.hashwasm && typeof root.hashwasm.argon2id === "function") {
      master = await root.hashwasm.argon2id({
        password: clean,
        salt: await roomSalt(origin),
        parallelism: ROOM_KDF.p,
        iterations: ROOM_KDF.t,
        memorySize: ROOM_KDF.m,
        hashLength: 32,
        outputType: "binary",
      });
    } else {
      throw new Error("Argon2id WASM module failed to load.");
    }
    var parts = await Promise.all([
      hkdfBytes(master, "hytte/room/id/v2", 16),
      hkdfBytes(master, "hytte/room/enc/v2", 32),
      hkdfBytes(master, "hytte/room/fp/v2", 4),
    ]);
    var encKey = await subtle.importKey("raw", parts[1], { name: "AES-GCM" }, false, ["encrypt", "decrypt"]);
    var fpHex = toHex(parts[2]).toUpperCase();
    return {
      roomId: toHex(parts[0]),
      encKey: encKey,
      fingerprint: fpHex.slice(0, 4) + "-" + fpHex.slice(4, 8),
    };
  }

  async function encryptPayload(encKey, roomId, obj) {
    var subtle = getSubtle();
    var iv = new Uint8Array(12);
    root.crypto.getRandomValues(iv);
    var plain = te.encode(JSON.stringify(obj));
    var ct = await subtle.encrypt(
      { name: "AES-GCM", iv: iv, additionalData: te.encode("hytte/room/v1|" + roomId) },
      encKey,
      plain
    );
    return { iv: b64(iv), ct: b64(new Uint8Array(ct)) };
  }

  async function decryptPayload(encKey, roomId, ivB64, ctB64) {
    var subtle = getSubtle();
    var iv = unb64(ivB64);
    var ct = unb64(ctB64);
    var plain = await subtle.decrypt(
      { name: "AES-GCM", iv: iv, additionalData: te.encode("hytte/room/v1|" + roomId) },
      encKey,
      ct
    );
    return JSON.parse(td.decode(plain));
  }

  // ── Browser UI controller ───────────────────────────────────────────────

  function initBrowserUI() {
    if (typeof document === "undefined") return;
    var app = document.getElementById("room-app");
    if (!app) return;
    var lobby = document.getElementById("room-lobby");
    var stage = document.getElementById("room-stage");
    if (!lobby || !stage) return;

    var aliasInput = document.getElementById("room-alias");
    var secretInput = document.getElementById("room-secret");
    var joinForm = document.getElementById("room-join-form");
    var joinBtn = document.getElementById("room-join-btn");
    var createBtn = document.getElementById("room-create-btn");
    var errBox = document.getElementById("room-error");
    var noticeBox = document.getElementById("room-notice");

    var countEl = document.getElementById("room-count");
    var fpEl = document.getElementById("room-fp");
    var copyBtn = document.getElementById("room-copy-btn");
    var leaveBtn = document.getElementById("room-leave-btn");
    var burnBtn = document.getElementById("room-burn-btn");
    var msgList = document.getElementById("room-messages");
    var typingEl = document.getElementById("room-typing");
    var composer = document.getElementById("room-composer");
    var msgInput = document.getElementById("room-input");
    var imgBtn = document.getElementById("room-img-btn");
    var imgInput = document.getElementById("room-img-input");

    var active = null; // { secret, alias, roomId, encKey, fingerprint, peerId, ws, objectUrls, typingPeers }
    var lastTypingSent = 0;

    function showErr(msg) {
      if (!errBox) return;
      errBox.textContent = msg || "";
      errBox.hidden = !msg;
    }

    function showNotice(msg) {
      if (!noticeBox) return;
      noticeBox.textContent = msg || "";
      noticeBox.hidden = !msg;
    }

    function renderMarkdown(text) {
      if (root.marked && root.DOMPurify) {
        var raw = root.marked.parse(String(text || ""), { breaks: true, gfm: true });
        return root.DOMPurify.sanitize(raw, {
          ALLOWED_TAGS: ["p", "br", "strong", "em", "del", "code", "pre", "blockquote", "ul", "ol", "li", "a", "h1", "h2", "h3", "hr"],
          ALLOWED_ATTR: ["href", "target", "rel"],
          ALLOW_DATA_ATTR: false,
        });
      }
      var d = document.createElement("div");
      d.textContent = String(text || "");
      return d.innerHTML;
    }

    function appendSystem(text) {
      var row = document.createElement("div");
      row.className = "room-sys";
      row.textContent = text;
      msgList.appendChild(row);
      msgList.scrollTop = msgList.scrollHeight;
    }

    function appendMessage(msg, ts, isSelf) {
      var wrap = document.createElement("article");
      wrap.className = "room-msg" + (isSelf ? " room-msg-self" : "");

      var meta = document.createElement("div");
      meta.className = "room-msg-meta";
      var author = document.createElement("strong");
      author.textContent = sanitizeAlias(msg.name);
      var timeEl = document.createElement("time");
      timeEl.textContent = new Date(ts || Date.now()).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
      meta.appendChild(author);
      meta.appendChild(timeEl);
      wrap.appendChild(meta);

      if (msg.text) {
        var body = document.createElement("div");
        body.className = "room-msg-body";
        body.innerHTML = renderMarkdown(msg.text);
        body.querySelectorAll("a").forEach(function (a) {
          a.target = "_blank";
          a.rel = "noopener noreferrer";
        });
        if (root.hljs) {
          body.querySelectorAll("pre code").forEach(function (c) {
            try { root.hljs.highlightElement(c); } catch (_) {}
          });
        }
        wrap.appendChild(body);
      }

      if (msg.img && msg.img.d && msg.img.m && ALLOWED_IMAGE_MIMES[msg.img.m]) {
        try {
          var bytes = unb64(msg.img.d);
          var blob = new Blob([bytes], { type: msg.img.m });
          var url = URL.createObjectURL(blob);
          var im = document.createElement("img");
          im.className = "room-msg-img";
          im.src = url;
          im.alt = msg.img.n ? String(msg.img.n).slice(0, 80) : "Encrypted image";
          wrap.appendChild(im);
          if (active) {
            active.imageEntries.push({ url: url, el: im });
            while (active.imageEntries.length > MAX_IMAGES_IN_DOM) {
              var oldImg = active.imageEntries.shift();
              try { URL.revokeObjectURL(oldImg.url); } catch (_) {}
              if (oldImg.el && oldImg.el.parentNode) {
                var note = document.createElement("div");
                note.className = "room-sys";
                note.textContent = "(older image cleared from memory)";
                oldImg.el.replaceWith(note);
              }
            }
          }
        } catch (_) {}
      }

      msgList.appendChild(wrap);
      while (msgList.children.length > MAX_MESSAGES_IN_DOM) {
        msgList.firstChild.remove();
      }
      msgList.scrollTop = msgList.scrollHeight;
    }

    function updateTypingBar() {
      if (!active || !typingEl) return;
      var now = Date.now();
      var names = [];
      active.typingPeers.forEach(function (info, pid) {
        if (info.until > now) names.push(info.name);
        else active.typingPeers.delete(pid);
      });
      if (!names.length) {
        typingEl.hidden = true;
        typingEl.textContent = "";
      } else {
        typingEl.hidden = false;
        typingEl.textContent = names.join(", ") + (names.length === 1 ? " is typing…" : " are typing…");
      }
    }

    function teardown(noticeText) {
      if (active) {
        var st = active;
        active = null;
        if (st.typingTimer) clearInterval(st.typingTimer);
        if (st.ws) {
          try { st.ws.onclose = null; st.ws.close(); } catch (_) {}
        }
        st.imageEntries.forEach(function (entry) {
          try { URL.revokeObjectURL(entry.url); } catch (_) {}
        });
      }
      msgList.innerHTML = "";
      msgInput.value = "";
      typingEl.hidden = true;
      stage.hidden = true;
      lobby.hidden = false;
      secretInput.value = "";
      try { history.replaceState(null, "", "/room"); } catch (_) {}
      showErr("");
      showNotice(noticeText || "");
    }

    async function sendEncrypted(type, payload) {
      if (!active || !active.ws || active.ws.readyState !== WebSocket.OPEN) return;
      var enc = await encryptPayload(active.encKey, active.roomId, payload);
      active.ws.send(JSON.stringify({ type: type, iv: enc.iv, ct: enc.ct }));
    }

    async function enterRoom(secret, alias) {
      showErr("");
      showNotice("");
      var cleanAlias = sanitizeAlias(alias);
      var cleanSecret = String(secret || "").trim();
      if (!cleanSecret) {
        cleanSecret = generateSecret();
      }
      joinBtn.disabled = true;
      createBtn.disabled = true;
      joinBtn.textContent = "Deriving key…";
      try {
        var keys = await deriveRoomKeys(cleanSecret);
        try { history.replaceState(null, "", "/room#" + encodeURIComponent(cleanSecret)); } catch (_) {}

        var proto = location.protocol === "https:" ? "wss:" : "ws:";
        // The room id goes in the first frame, never in the URL (L-10).
        var ws = new WebSocket(proto + "//" + location.host + "/room/ws");

        active = {
          secret: cleanSecret,
          alias: cleanAlias,
          roomId: keys.roomId,
          encKey: keys.encKey,
          fingerprint: keys.fingerprint,
          peerId: "",
          ws: ws,
          imageEntries: [],
          typingPeers: new Map(),
          typingTimer: setInterval(updateTypingBar, 1000),
        };

        fpEl.textContent = "Key: " + keys.fingerprint;
        countEl.textContent = "Connecting…";
        msgList.innerHTML = "";
        lobby.hidden = true;
        stage.hidden = false;
        msgInput.focus();

        ws.onopen = function () {
          ws.send(JSON.stringify({ type: "join", roomId: keys.roomId }));
          sendEncrypted("relay", { k: "join", name: cleanAlias }).catch(function () {});
        };

        ws.onmessage = function (ev) {
          var pkt;
          try { pkt = JSON.parse(ev.data); } catch (_) { return; }
          if (!active) return;

          if (pkt.type === "joined") {
            active.peerId = pkt.peerId || "";
            countEl.textContent = pkt.count + (pkt.count === 1 ? " in room" : " in room");
            appendSystem("Connected. Messages are end-to-end encrypted and never stored.");
            return;
          }
          if (pkt.type === "peers") {
            countEl.textContent = pkt.count + " in room";
            return;
          }
          if (pkt.type === "error") {
            appendSystem("Notice: " + (pkt.error || "relay error"));
            return;
          }
          if (pkt.type === "burned") {
            if (pkt.iv && pkt.ct) {
              decryptPayload(active.encKey, active.roomId, pkt.iv, pkt.ct)
                .then(function (p) {
                  teardown("Room burned by " + sanitizeAlias(p.name) + " — all messages wiped.");
                })
                .catch(function () {
                  teardown("Room burned — all messages wiped.");
                });
            } else {
              teardown("Room burned — all messages wiped.");
            }
            return;
          }
          if (pkt.type === "relay" && pkt.iv && pkt.ct) {
            decryptPayload(active.encKey, active.roomId, pkt.iv, pkt.ct).then(function (payload) {
              if (!active || !payload || typeof payload !== "object") return;
              if (payload.k === "join") {
                if (pkt.from !== active.peerId) {
                  appendSystem(sanitizeAlias(payload.name) + " joined the room");
                }
              } else if (payload.k === "typing") {
                if (pkt.from !== active.peerId) {
                  active.typingPeers.set(pkt.from, { name: sanitizeAlias(payload.name), until: Date.now() + 3000 });
                  updateTypingBar();
                }
              } else if (payload.k === "msg") {
                active.typingPeers.delete(pkt.from);
                updateTypingBar();
                appendMessage(payload, pkt.ts, pkt.from === active.peerId);
              }
            }).catch(function () {
              // Ciphertext from someone using a different password (collision impossible) or corrupted frame.
            });
          }
        };

        ws.onclose = function () {
          if (active) {
            teardown("Disconnected from disposable room — all local messages wiped.");
          }
        };
      } catch (err) {
        teardown("");
        showErr((err && err.message) || "Could not join disposable room.");
      } finally {
        joinBtn.disabled = false;
        createBtn.disabled = false;
        joinBtn.textContent = "Join room";
      }
    }

    joinForm.addEventListener("submit", function (e) {
      e.preventDefault();
      enterRoom(secretInput.value, aliasInput.value);
    });

    createBtn.addEventListener("click", function () {
      enterRoom(generateSecret(), aliasInput.value);
    });

    copyBtn.addEventListener("click", function () {
      if (!active) return;
      var url = location.origin + "/room#" + encodeURIComponent(active.secret);
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(url).then(function () {
          copyBtn.textContent = "Copied!";
          setTimeout(function () { copyBtn.textContent = "Copy link"; }, 1500);
        }).catch(function () {});
      }
    });

    leaveBtn.addEventListener("click", function () {
      teardown("Left the disposable room. If you were the last person, the room has been burned automatically.");
    });

    burnBtn.addEventListener("click", function () {
      if (!active) return;
      if (!root.confirm("Burn this room now? Every participant's screen will be wiped and the room destroyed immediately.")) return;
      sendEncrypted("burn", { k: "burn", name: active.alias }).catch(function () {
        teardown("Room burned — all messages wiped.");
      });
    });

    function sendText() {
      if (!active) return;
      var text = msgInput.value.trim();
      if (!text) return;
      msgInput.value = "";
      sendEncrypted("relay", { k: "msg", name: active.alias, text: text }).catch(function () {});
    }

    composer.addEventListener("submit", function (e) {
      e.preventDefault();
      sendText();
    });

    msgInput.addEventListener("keydown", function (e) {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        sendText();
        return;
      }
      if (active && Date.now() - lastTypingSent > 2000) {
        lastTypingSent = Date.now();
        sendEncrypted("relay", { k: "typing", name: active.alias }).catch(function () {});
      }
    });

    function sendImageFile(file) {
      if (!active || !file) return;
      var err = validateImageAttachment(file.type, file.size);
      if (err) {
        appendSystem("Notice: " + err);
        return;
      }
      var reader = new FileReader();
      reader.onload = function () {
        var bytes = new Uint8Array(reader.result);
        sendEncrypted("relay", {
          k: "msg",
          name: active.alias,
          text: "",
          img: { n: file.name || "image", m: file.type, d: b64(bytes) },
        }).catch(function () {});
      };
      reader.readAsArrayBuffer(file);
    }

    imgBtn.addEventListener("click", function () { imgInput.click(); });
    imgInput.addEventListener("change", function () {
      if (imgInput.files && imgInput.files[0]) sendImageFile(imgInput.files[0]);
      imgInput.value = "";
    });
    msgInput.addEventListener("paste", function (e) {
      var items = e.clipboardData && e.clipboardData.items;
      if (!items) return;
      for (var i = 0; i < items.length; i++) {
        if (items[i].kind === "file" && items[i].type.indexOf("image/") === 0) {
          e.preventDefault();
          sendImageFile(items[i].getAsFile());
          return;
        }
      }
    });

    // If opened with a #<secret> invite link, pre-fill secret (and auto-enter if
    // the user is already signed in so opening a room link is one click).
    var rawHash = (location.hash || "").replace(/^#/, "");
    if (rawHash) {
      var decoded = rawHash;
      try { decoded = decodeURIComponent(rawHash); } catch (_) {}
      secretInput.value = decoded;
      var presetUser = (app.dataset.username || "").trim();
      if (presetUser) {
        enterRoom(decoded, presetUser);
      } else {
        showNotice("Invite link detected — enter a display name and click Join room.");
        aliasInput.focus();
      }
    }
  }

  if (typeof document !== "undefined") {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", initBrowserUI);
    } else {
      initBrowserUI();
    }
  }

  return {
    MAX_IMAGE_BYTES: MAX_IMAGE_BYTES,
    generateSecret: generateSecret,
    sanitizeAlias: sanitizeAlias,
    validateImageAttachment: validateImageAttachment,
    deriveRoomKeys: deriveRoomKeys,
    encryptPayload: encryptPayload,
    decryptPayload: decryptPayload,
  };
});

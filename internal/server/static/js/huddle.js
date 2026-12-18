// Phase 6: End-to-end encrypted (DTLS-SRTP) WebRTC Audio & Video Huddles.
// Zero-build, strict-CSP UMD module: pure helpers run identically in Node tests
// (`node --test internal/server/jstest/huddle.test.mjs`) and in the browser.
(function (root, factory) {
  var api = factory(root);
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteHuddle = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (root) {
  "use strict";

  var DEVICES_STORAGE_KEY = "hytte_huddle_devices";

  // ── Pure helpers (unit-tested in Node) ──────────────────────────────────

  function normalizeIceServers(raw) {
    if (!Array.isArray(raw)) return [];
    var out = [];
    for (var i = 0; i < raw.length; i++) {
      var item = raw[i];
      if (!item || typeof item !== "object") continue;
      var urls = Array.isArray(item.urls) ? item.urls : (typeof item.urls === "string" ? [item.urls] : []);
      var clean = [];
      for (var j = 0; j < urls.length; j++) {
        var u = String(urls[j] || "").trim();
        if (/^(stuns?|turns?):/i.test(u)) clean.push(u);
      }
      if (!clean.length) continue;
      var entry = { urls: clean };
      if (item.username) entry.username = String(item.username);
      if (item.credential) entry.credential = String(item.credential);
      out.push(entry);
    }
    return out;
  }

  function computeGridCols(count) {
    var n = Math.max(0, Number(count) || 0);
    if (n <= 1) return 1;
    if (n <= 4) return 2;
    if (n <= 9) return 3;
    return 4;
  }

  // Deterministic Perfect Negotiation tie-breaker so simultaneous renegotiations
  // (e.g. both peers toggling camera at once) never deadlock on SDP glare.
  function isPolitePeer(localPeerId, remotePeerId) {
    return String(localPeerId || "") < String(remotePeerId || "");
  }

  function pickSpotlightPeer(peers, pinnedPeerId) {
    if (!Array.isArray(peers) || !peers.length) return null;
    if (pinnedPeerId) {
      for (var i = 0; i < peers.length; i++) {
        if (peers[i] && peers[i].peerId === pinnedPeerId) return pinnedPeerId;
      }
    }
    for (var j = 0; j < peers.length; j++) {
      if (peers[j] && peers[j].screen) return peers[j].peerId;
    }
    return null;
  }

  function qualityFromStats(stats) {
    if (!stats || typeof stats !== "object") return "connecting";
    var st = String(stats.state || "").toLowerCase();
    if (st === "failed" || st === "closed") return "disconnected";
    if (st === "disconnected") return "poor";
    if (st && st !== "connected" && st !== "completed") return "connecting";
    var rtt = typeof stats.rttMs === "number" && isFinite(stats.rttMs) ? stats.rttMs : -1;
    var loss = typeof stats.lossPct === "number" && isFinite(stats.lossPct) ? stats.lossPct : 0;
    if (rtt >= 300 || loss >= 5) return "poor";
    if (rtt >= 150 || loss >= 1.5) return "fair";
    return "good";
  }

  function formatDuration(ms) {
    var totalSec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
    var h = Math.floor(totalSec / 3600);
    var m = Math.floor((totalSec % 3600) / 60);
    var s = totalSec % 60;
    var pad = function (n) { return n < 10 ? "0" + n : String(n); };
    if (h > 0) return h + ":" + pad(m) + ":" + pad(s);
    return pad(m) + ":" + pad(s);
  }

  function mediaErrorMessage(err) {
    if (!err) return "Could not access microphone or camera.";
    var name = err.name || "";
    if (name === "NotAllowedError" || name === "PermissionDeniedError") {
      return "Permission denied — allow microphone/camera access in your browser site settings.";
    }
    if (name === "NotFoundError" || name === "DevicesNotFoundError") {
      return "No matching microphone or camera was found on this device.";
    }
    if (name === "NotReadableError" || name === "TrackStartError") {
      return "Your microphone or camera is busy in another application.";
    }
    if (name === "OverconstrainedError") {
      return "The selected media device is no longer available.";
    }
    if (name === "AbortError") {
      return "Screen sharing was cancelled.";
    }
    return err.message || "Could not start huddle media.";
  }

  function loadSavedDevices() {
    var fallback = { audioInId: "", audioOutId: "", videoInId: "" };
    try {
      if (!root.localStorage) return fallback;
      var raw = root.localStorage.getItem(DEVICES_STORAGE_KEY);
      if (!raw) return fallback;
      var parsed = JSON.parse(raw);
      return {
        audioInId: typeof parsed.audioInId === "string" ? parsed.audioInId : "",
        audioOutId: typeof parsed.audioOutId === "string" ? parsed.audioOutId : "",
        videoInId: typeof parsed.videoInId === "string" ? parsed.videoInId : "",
      };
    } catch (_) {
      return fallback;
    }
  }

  function saveDevices(devs) {
    try {
      if (!root.localStorage) return;
      root.localStorage.setItem(DEVICES_STORAGE_KEY, JSON.stringify({
        audioInId: devs.audioInId || "",
        audioOutId: devs.audioOutId || "",
        videoInId: devs.videoInId || "",
      }));
    } catch (_) {}
  }

  // ── Device enumeration & live mic meter (for pre-join / settings modal) ─

  async function probeDevices() {
    var canSetSinkId = typeof HTMLMediaElement !== "undefined" &&
      typeof HTMLMediaElement.prototype.setSinkId === "function";
    if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.enumerateDevices) {
      return { audioInputs: [], audioOutputs: [], videoInputs: [], canSetSinkId: canSetSinkId };
    }
    var list = await root.navigator.mediaDevices.enumerateDevices();
    var audioInputs = [];
    var audioOutputs = [];
    var videoInputs = [];
    for (var i = 0; i < list.length; i++) {
      var d = list[i];
      var item = { deviceId: d.deviceId, label: d.label || "" };
      if (d.kind === "audioinput") {
        if (!item.label) item.label = "Microphone " + (audioInputs.length + 1);
        audioInputs.push(item);
      } else if (d.kind === "audiooutput") {
        if (!item.label) item.label = "Speaker " + (audioOutputs.length + 1);
        audioOutputs.push(item);
      } else if (d.kind === "videoinput") {
        if (!item.label) item.label = "Camera " + (videoInputs.length + 1);
        videoInputs.push(item);
      }
    }
    return {
      audioInputs: audioInputs,
      audioOutputs: audioOutputs,
      videoInputs: videoInputs,
      canSetSinkId: canSetSinkId,
    };
  }

  async function openMicStream(deviceId) {
    if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.getUserMedia) {
      throw new Error("Microphone access is unavailable in this browser.");
    }
    var gum = root.navigator.mediaDevices.getUserMedia.bind(root.navigator.mediaDevices);
    var attempts = deviceId
      ? [
          { audio: { deviceId: { exact: deviceId }, echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false },
          { audio: { deviceId: { exact: deviceId } }, video: false },
          { audio: { deviceId: { ideal: deviceId } }, video: false },
        ]
      : [
          { audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false },
          { audio: true, video: false },
        ];
    var lastErr = null;
    for (var i = 0; i < attempts.length; i++) {
      try {
        return await gum(attempts[i]);
      } catch (err) {
        lastErr = err;
        if (err && (err.name === "NotAllowedError" || err.name === "PermissionDeniedError")) {
          throw err;
        }
      }
    }
    throw lastErr || new Error("Could not open microphone.");
  }

  // Builds a tiny 320ms 523Hz chime WAV blob and plays it through sinkId so
  // users can verify speaker routing (especially USB headsets on Linux/Qubes).
  async function playTestTone(sinkId) {
    var sampleRate = 22050;
    var numSamples = Math.floor(sampleRate * 0.32);
    var buf = new ArrayBuffer(44 + numSamples * 2);
    var v = new DataView(buf);
    var str = function (off, s) {
      for (var i = 0; i < s.length; i++) v.setUint8(off + i, s.charCodeAt(i));
    };
    str(0, "RIFF");
    v.setUint32(4, 36 + numSamples * 2, true);
    str(8, "WAVE");
    str(12, "fmt ");
    v.setUint32(16, 16, true);
    v.setUint16(20, 1, true);
    v.setUint16(22, 1, true);
    v.setUint32(24, sampleRate, true);
    v.setUint32(28, sampleRate * 2, true);
    v.setUint16(32, 2, true);
    v.setUint16(34, 16, true);
    str(36, "data");
    v.setUint32(40, numSamples * 2, true);
    for (var i = 0; i < numSamples; i++) {
      var t = i / sampleRate;
      var env = Math.min(1, i / 400) * Math.max(0, 1 - t / 0.32);
      var freq = t < 0.14 ? 523.25 : 659.25;
      var s = Math.sin(2 * Math.PI * freq * t) * 0.35 * env;
      v.setInt16(44 + i * 2, Math.max(-1, Math.min(1, s)) * 32767, true);
    }
    var blob = new Blob([buf], { type: "audio/wav" });
    var url = URL.createObjectURL(blob);
    var el = document.createElement("audio");
    el.src = url;
    var cleanup = function () {
      try { URL.revokeObjectURL(url); } catch (_) {}
    };
    el.onended = cleanup;
    el.onerror = cleanup;
    if (typeof el.setSinkId === "function") {
      try { await el.setSinkId(sinkId || ""); } catch (err) {
        cleanup();
        throw err;
      }
    }
    try {
      await el.play();
    } catch (err) {
      cleanup();
      throw err;
    }
  }

  async function startMicMeter(deviceId, onLevel) {
    if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.getUserMedia) {
      return { stop: function () {} };
    }
    var stream = await openMicStream(deviceId);
    var AudioCtx = root.AudioContext || root.webkitAudioContext;
    var ctx = AudioCtx ? new AudioCtx() : null;
    var timer = null;
    if (ctx) {
      try {
        if (ctx.state === "suspended") ctx.resume().catch(function () {});
        var src = ctx.createMediaStreamSource(stream);
        var analyser = ctx.createAnalyser();
        analyser.fftSize = 256;
        src.connect(analyser);
        var buf = new Uint8Array(analyser.frequencyBinCount);
        timer = setInterval(function () {
          analyser.getByteTimeDomainData(buf);
          var sum = 0;
          for (var i = 0; i < buf.length; i++) {
            var v = (buf[i] - 128) / 128;
            sum += v * v;
          }
          var rms = Math.sqrt(sum / buf.length);
          var level = Math.min(1, rms * 4.5);
          if (typeof onLevel === "function") onLevel(level);
        }, 60);
      } catch (_) {}
    }
    return {
      stop: function () {
        if (timer) clearInterval(timer);
        if (ctx) { try { ctx.close(); } catch (_) {} }
        stream.getTracks().forEach(function (t) { try { t.stop(); } catch (_) {} });
      },
    };
  }

  // ── Full-mesh WebRTC Huddle Controller ──────────────────────────────────

  function createController(hooks) {
    hooks = hooks || {};
    var sendFn = hooks.send || function () {};
    var fetchIceFn = hooks.fetchIce || function () { return Promise.resolve({ iceServers: [] }); };
    var onChangeFn = hooks.onChange || function () {};
    var onErrorFn = hooks.onError || function () {};
    var onKickedFn = hooks.onKicked || function () {};

    var state = {
      active: false,
      joining: false,
      channelId: null,
      peerId: null,
      joinedAt: 0,
      muted: false,
      listenOnly: false,
      companion: false,
      deafened: false,
      cam: false,
      screen: false,
      ptt: false,
      pttHeld: false,
      speaking: false,
      expanded: true,
      pinnedPeerId: null,
      iceServers: [],
      maxParticipants: 12,
      devices: loadSavedDevices(),
    };

    var localAudioStream = null;
    var localCamStream = null;
    var localScreenStream = null;

    var peers = new Map(); // peerId -> peerEntry
    var speakingCtx = null;
    var speakingTimer = null;
    var speakingHoldUntil = 0;
    var statsTimer = null;

    function stopStream(stream) {
      if (!stream) return;
      try {
        stream.getTracks().forEach(function (t) {
          try { t.stop(); } catch (_) {}
        });
      } catch (_) {}
    }

    function effectiveMuted() {
      if (state.listenOnly) return true;
      if (state.ptt) return !state.pttHeld;
      return state.muted;
    }

    function applyMicMuteState() {
      var m = effectiveMuted();
      if (localAudioStream) {
        localAudioStream.getAudioTracks().forEach(function (t) {
          t.enabled = !m;
        });
      }
      if (m && state.speaking) {
        state.speaking = false;
      }
    }

    function broadcastMediaState() {
      if (!state.active || !state.channelId) return;
      sendFn({
        type: "huddleMediaState",
        channel: state.channelId,
        muted: effectiveMuted(),
        cam: state.cam,
        screen: state.screen,
        speaking: state.speaking && !effectiveMuted(),
      });
    }

    function emitChange() {
      onChangeFn(getSnapshot());
    }

    function getLocalVideoTrack() {
      if (localScreenStream) {
        var st = localScreenStream.getVideoTracks()[0];
        if (st && st.readyState === "live") return st;
      }
      if (localCamStream) {
        var ct = localCamStream.getVideoTracks()[0];
        if (ct && ct.readyState === "live") return ct;
      }
      return null;
    }

    function getLocalPreviewStream() {
      if (localScreenStream && localScreenStream.getVideoTracks().length) return localScreenStream;
      if (localCamStream && localCamStream.getVideoTracks().length) return localCamStream;
      return null;
    }

    function rebuildPeerStreams(p) {
      var liveAudio = [];
      for (var i = 0; i < p.audioTracks.length; i++) {
        if (p.audioTracks[i] && p.audioTracks[i].readyState === "live") {
          liveAudio.push(p.audioTracks[i]);
        }
      }
      p.audioTracks = liveAudio;

      var liveVideo = [];
      for (var j = 0; j < p.videoTracks.length; j++) {
        if (p.videoTracks[j] && p.videoTracks[j].readyState === "live") {
          liveVideo.push(p.videoTracks[j]);
        }
      }
      p.videoTracks = liveVideo;

      // Pick the most recently added live video track (prefers screen share
      // when started alongside a webcam, and switches back when sharing stops).
      var activeVideo = null;
      for (var k = liveVideo.length - 1; k >= 0; k--) {
        var vt = liveVideo[k];
        if (!vt.muted || p.cam || p.screen) {
          activeVideo = vt;
          break;
        }
      }

      if (typeof root.MediaStream === "function") {
        p.audioStream = liveAudio.length ? new root.MediaStream(liveAudio) : null;
        p.videoStream = activeVideo ? new root.MediaStream([activeVideo]) : null;
      } else {
        p.audioStream = liveAudio.length ? { tracks: liveAudio } : null;
        p.videoStream = activeVideo ? { tracks: [activeVideo] } : null;
      }
      p.stream = p.videoStream || p.audioStream;
      p.streamVersion = (p.streamVersion || 0) + 1;
    }

    function getSnapshot() {
      var list = [];
      peers.forEach(function (p) {
        list.push({
          peerId: p.peerId,
          user: p.user,
          muted: !!p.muted,
          cam: !!p.cam,
          screen: !!p.screen,
          speaking: !!p.speaking,
          companion: !!p.companion,
          joinedAt: p.joinedAt || 0,
          stream: p.stream,
          audioStream: p.audioStream,
          videoStream: p.videoStream,
          streamVersion: p.streamVersion || 0,
          hasVideo: !!p.videoStream,
          quality: p.quality || "connecting",
          rttMs: p.rttMs,
          lossPct: p.lossPct,
          connState: p.connState || "new",
        });
      });
      list.sort(function (a, b) {
        if (a.joinedAt !== b.joinedAt) return a.joinedAt - b.joinedAt;
        return String(a.peerId).localeCompare(String(b.peerId));
      });
      var allForSpotlight = [{
        peerId: state.peerId || "self",
        screen: state.screen,
      }].concat(list);
      return {
        active: state.active,
        joining: state.joining,
        channelId: state.channelId,
        peerId: state.peerId,
        joinedAt: state.joinedAt,
        muted: effectiveMuted(),
        listenOnly: state.listenOnly,
        companion: state.companion,
        deafened: state.deafened,
        cam: state.cam,
        screen: state.screen,
        ptt: state.ptt,
        pttHeld: state.pttHeld,
        speaking: state.speaking && !effectiveMuted(),
        expanded: state.expanded,
        pinnedPeerId: state.pinnedPeerId,
        spotlightPeerId: pickSpotlightPeer(allForSpotlight, state.pinnedPeerId),
        localPreviewStream: getLocalPreviewStream(),
        devices: Object.assign({}, state.devices),
        peers: list,
      };
    }

    function startSpeakingDetector() {
      stopSpeakingDetector();
      if (!localAudioStream) return;
      var AudioCtx = root.AudioContext || root.webkitAudioContext;
      if (!AudioCtx) return;
      try {
        speakingCtx = new AudioCtx();
        if (speakingCtx.state === "suspended") speakingCtx.resume().catch(function () {});
        var src = speakingCtx.createMediaStreamSource(localAudioStream);
        var analyser = speakingCtx.createAnalyser();
        analyser.fftSize = 256;
        src.connect(analyser);
        var buf = new Uint8Array(analyser.frequencyBinCount);
        speakingTimer = setInterval(function () {
          if (!state.active) return;
          if (effectiveMuted()) {
            if (state.speaking) {
              state.speaking = false;
              broadcastMediaState();
              emitChange();
            }
            return;
          }
          analyser.getByteTimeDomainData(buf);
          var sum = 0;
          for (var i = 0; i < buf.length; i++) {
            var v = (buf[i] - 128) / 128;
            sum += v * v;
          }
          var rms = Math.sqrt(sum / buf.length);
          var now = Date.now();
          if (rms > 0.032) {
            speakingHoldUntil = now + 450;
          }
          var nextSpeaking = now < speakingHoldUntil;
          if (nextSpeaking !== state.speaking) {
            state.speaking = nextSpeaking;
            broadcastMediaState();
            emitChange();
          }
        }, 150);
      } catch (_) {}
    }

    function stopSpeakingDetector() {
      if (speakingTimer) {
        clearInterval(speakingTimer);
        speakingTimer = null;
      }
      if (speakingCtx) {
        try { speakingCtx.close(); } catch (_) {}
        speakingCtx = null;
      }
      state.speaking = false;
      speakingHoldUntil = 0;
    }

    function startStatsPolling() {
      stopStatsPolling();
      statsTimer = setInterval(function () {
        if (!state.active || !peers.size) return;
        peers.forEach(function (p) {
          if (!p.pc || typeof p.pc.getStats !== "function") return;
          p.pc.getStats().then(function (report) {
            var rttMs = null;
            var lost = 0;
            var recv = 0;
            report.forEach(function (stat) {
              if (stat.type === "candidate-pair" && stat.state === "succeeded" &&
                  (stat.nominated || typeof stat.currentRoundTripTime === "number")) {
                if (typeof stat.currentRoundTripTime === "number") {
                  rttMs = Math.round(stat.currentRoundTripTime * 1000);
                }
              }
              if (stat.type === "inbound-rtp" && !stat.isRemote) {
                lost += Number(stat.packetsLost) || 0;
                recv += Number(stat.packetsReceived) || 0;
              }
            });
            var deltaLost = Math.max(0, lost - (p.prevLost || 0));
            var deltaRecv = Math.max(0, recv - (p.prevRecv || 0));
            p.prevLost = lost;
            p.prevRecv = recv;
            var total = deltaLost + deltaRecv;
            var lossPct = total > 0 ? Math.round((deltaLost / total) * 1000) / 10 : 0;
            var nextQ = qualityFromStats({
              state: p.pc.connectionState || p.pc.iceConnectionState || p.connState,
              rttMs: rttMs,
              lossPct: lossPct,
            });
            if (nextQ !== p.quality || rttMs !== p.rttMs || lossPct !== p.lossPct) {
              p.quality = nextQ;
              p.rttMs = rttMs;
              p.lossPct = lossPct;
              emitChange();
            }
          }).catch(function () {});
        });
      }, 4000);
    }

    function stopStatsPolling() {
      if (statsTimer) {
        clearInterval(statsTimer);
        statsTimer = null;
      }
    }

    function attachLocalTracksToPeer(p) {
      if (!p || !p.pc || p.tracksAttached) return;
      p.tracksAttached = true;
      if (localAudioStream) {
        localAudioStream.getAudioTracks().forEach(function (t) {
          p.audioSender = p.pc.addTrack(t, localAudioStream);
        });
      }
      if (localCamStream) {
        localCamStream.getVideoTracks().forEach(function (t) {
          p.camSender = p.pc.addTrack(t, localCamStream);
        });
      }
      if (localScreenStream) {
        localScreenStream.getVideoTracks().forEach(function (t) {
          p.screenSender = p.pc.addTrack(t, localScreenStream);
        });
        localScreenStream.getAudioTracks().forEach(function (t) {
          p.screenAudioSender = p.pc.addTrack(t, localScreenStream);
        });
      }
    }

    function queuePeerOp(p, fn) {
      p.sigChain = (p.sigChain || Promise.resolve()).then(fn, fn);
      return p.sigChain;
    }

    async function sendOfferForPeer(entry) {
      if (!state.active || !state.channelId || !entry || !entry.pc) return;
      if (entry.waitingForInitialOffer) {
        entry.needsRenegotiate = true;
        return;
      }
      if (entry.makingOffer) {
        entry.needsRenegotiate = true;
        return;
      }
      var pc = entry.pc;
      try {
        entry.makingOffer = true;
        entry.needsRenegotiate = false;
        var offer = await pc.createOffer();
        if (!state.active || pc.signalingState !== "stable") return;
        await pc.setLocalDescription(offer);
        sendFn({
          type: "huddleOffer",
          channel: state.channelId,
          to: entry.peerId,
          sdp: pc.localDescription.sdp,
        });
      } catch (err) {
        if (root.console && root.console.warn) root.console.warn("[huddle] offer error:", err);
      } finally {
        entry.makingOffer = false;
      }
    }

    function ensurePeer(info, initiateOffer) {
      var pid = info.peerId;
      if (!pid || pid === state.peerId) return null;
      var existing = peers.get(pid);
      if (existing) {
        existing.user = info.user || existing.user;
        existing.muted = !!info.muted;
        existing.cam = !!info.cam;
        existing.screen = !!info.screen;
        existing.speaking = !!info.speaking;
        if (typeof info.companion === "boolean") existing.companion = info.companion;
        if (info.joinedAt) existing.joinedAt = info.joinedAt;
        return existing;
      }

      var RTCPC = root.RTCPeerConnection;
      var pc = RTCPC ? new RTCPC({ iceServers: state.iceServers }) : null;

      var entry = {
        peerId: pid,
        user: info.user || "",
        muted: !!info.muted,
        cam: !!info.cam,
        screen: !!info.screen,
        speaking: !!info.speaking,
        companion: !!info.companion,
        joinedAt: info.joinedAt || Date.now(),
        pc: pc,
        stream: null,
        audioStream: null,
        videoStream: null,
        audioTracks: [],
        videoTracks: [],
        streamVersion: 0,
        audioSender: null,
        camSender: null,
        screenSender: null,
        screenAudioSender: null,
        tracksAttached: false,
        waitingForInitialOffer: !initiateOffer,
        needsRenegotiate: false,
        makingOffer: false,
        ignoreOffer: false,
        pendingIce: [],
        sigChain: Promise.resolve(),
        connState: "new",
        quality: "connecting",
        rttMs: null,
        lossPct: 0,
        prevLost: 0,
        prevRecv: 0,
        iceRestarted: false,
        failedNotified: false,
      };
      peers.set(pid, entry);

      if (!pc) return entry;

      pc.onicecandidate = function (ev) {
        if (!ev.candidate || !state.active || !state.channelId) return;
        sendFn({
          type: "huddleICE",
          channel: state.channelId,
          to: pid,
          candidate: ev.candidate.toJSON ? ev.candidate.toJSON() : ev.candidate,
        });
      };

      pc.ontrack = function (ev) {
        var track = ev.track;
        if (!track) return;
        var bucket = track.kind === "video" ? entry.videoTracks : entry.audioTracks;
        if (!bucket.some(function (t) { return t.id === track.id; })) {
          bucket.push(track);
        }
        track.onended = function () {
          rebuildPeerStreams(entry);
          emitChange();
        };
        track.onmute = function () {
          rebuildPeerStreams(entry);
          emitChange();
        };
        track.onunmute = function () {
          rebuildPeerStreams(entry);
          emitChange();
        };
        rebuildPeerStreams(entry);
        emitChange();
      };

      function handleConnState(nextState) {
        entry.connState = nextState || "new";
        entry.quality = qualityFromStats({
          state: entry.connState,
          rttMs: entry.rttMs,
          lossPct: entry.lossPct,
        });
        if (entry.connState === "failed") {
          if (!entry.iceRestarted && typeof pc.restartIce === "function") {
            entry.iceRestarted = true;
            try { pc.restartIce(); } catch (_) {}
          } else if (!entry.failedNotified) {
            entry.failedNotified = true;
            onErrorFn("Could not connect media to " + (entry.user || "peer") + " (strict NAT/firewall — configure TURN or --turn-enable on the server).");
          }
        } else if (entry.connState === "connected" || entry.connState === "completed") {
          entry.iceRestarted = false;
          entry.failedNotified = false;
        }
        emitChange();
      }

      pc.onconnectionstatechange = function () {
        handleConnState(pc.connectionState || pc.iceConnectionState);
      };

      pc.oniceconnectionstatechange = function () {
        if (!pc.connectionState || pc.iceConnectionState === "failed") {
          handleConnState(pc.iceConnectionState);
        }
      };

      pc.onnegotiationneeded = function () {
        queuePeerOp(entry, function () { return sendOfferForPeer(entry); });
      };

      if (initiateOffer) {
        attachLocalTracksToPeer(entry);
        // If this peer joined listen-only (no local audio/video tracks attached),
        // add recvonly transceivers so the initial SDP negotiates receiving
        // remote participants' audio & video.
        if (!localAudioStream && !localCamStream && !localScreenStream && typeof pc.addTransceiver === "function") {
          try {
            pc.addTransceiver("audio", { direction: "recvonly" });
            pc.addTransceiver("video", { direction: "recvonly" });
          } catch (_) {}
        }
      }

      return entry;
    }

    function removePeer(pid) {
      var p = peers.get(pid);
      if (!p) return;
      peers.delete(pid);
      if (p.pc) {
        try { p.pc.onicecandidate = null; } catch (_) {}
        try { p.pc.ontrack = null; } catch (_) {}
        try { p.pc.onnegotiationneeded = null; } catch (_) {}
        try { p.pc.onconnectionstatechange = null; } catch (_) {}
        try { p.pc.close(); } catch (_) {}
      }
      if (state.pinnedPeerId === pid) state.pinnedPeerId = null;
    }

    async function flushPendingIce(p) {
      if (!p || !p.pc || !p.pendingIce.length) return;
      var q = p.pendingIce.splice(0, p.pendingIce.length);
      for (var i = 0; i < q.length; i++) {
        try { await p.pc.addIceCandidate(q[i]); } catch (_) {}
      }
    }

    // ── Public actions ────────────────────────────────────────────────────

    async function join(channelId, opts) {
      opts = opts || {};
      if (!channelId) return false;
      if (state.active && state.channelId === channelId) {
        state.expanded = true;
        emitChange();
        return true;
      }
      if (state.active) {
        leave(false);
      }
      if (!root.RTCPeerConnection) {
        onErrorFn("This browser does not support WebRTC audio/video huddles.");
        return false;
      }

      state.joining = true;
      state.channelId = channelId;
      state.companion = !!opts.companion;
      state.deafened = !!(opts.deafened || opts.companion);
      state.ptt = !state.companion && !!opts.ptt;
      state.pttHeld = false;
      state.muted = !!opts.muted || state.ptt || state.companion;
      state.cam = false; // audio-first join
      state.screen = false;
      state.listenOnly = state.companion || !!opts.listenOnly;
      state.expanded = true;
      state.pinnedPeerId = null;
      if (opts.devices) {
        state.devices = Object.assign({}, state.devices, opts.devices);
        saveDevices(state.devices);
      }
      emitChange();

      try {
        var iceResp = await fetchIceFn();
        state.iceServers = normalizeIceServers(iceResp && iceResp.iceServers);
        if (iceResp && iceResp.maxParticipants) state.maxParticipants = iceResp.maxParticipants;
      } catch (err) {
        state.joining = false;
        state.channelId = null;
        onErrorFn("Could not load huddle connection settings.");
        emitChange();
        return false;
      }

      // Acquire microphone unless user explicitly requested listen-only; if mic
      // fails (missing mic / denied), degrade gracefully to listen-only and warn.
      if (!opts.listenOnly && !state.companion && root.navigator && root.navigator.mediaDevices && root.navigator.mediaDevices.getUserMedia) {
        try {
          localAudioStream = await openMicStream(state.devices.audioInId);
        } catch (err) {
          state.listenOnly = true;
          state.muted = true;
          onErrorFn(mediaErrorMessage(err) + " Joined in listen-only mode.");
        }
      } else {
        state.listenOnly = true;
        state.muted = true;
      }

      applyMicMuteState();
      state.active = true;
      state.joining = false;
      state.joinedAt = Date.now();
      startSpeakingDetector();
      startStatsPolling();

      sendFn({
        type: "huddleJoin",
        channel: channelId,
        muted: effectiveMuted(),
        cam: false,
        replaceOther: !!opts.replaceOther,
        companion: state.companion,
      });

      emitChange();
      return true;
    }

    function leave(notifyServer) {
      var wasActive = state.active || state.joining;
      var oldCh = state.channelId;
      if (notifyServer !== false && state.active && oldCh) {
        sendFn({ type: "huddleLeave", channel: oldCh });
      }
      stopSpeakingDetector();
      stopStatsPolling();
      peers.forEach(function (_, pid) { removePeer(pid); });
      peers.clear();
      stopStream(localAudioStream); localAudioStream = null;
      stopStream(localCamStream); localCamStream = null;
      stopStream(localScreenStream); localScreenStream = null;

      state.active = false;
      state.joining = false;
      state.channelId = null;
      state.peerId = null;
      state.joinedAt = 0;
      state.muted = false;
      state.listenOnly = false;
      state.companion = false;
      state.deafened = false;
      state.cam = false;
      state.screen = false;
      state.pttHeld = false;
      state.speaking = false;
      state.pinnedPeerId = null;
      if (wasActive) emitChange();
    }

    async function toggleMute() {
      if (!state.active) return;
      // If user joined listen-only, clicking Unmute retries microphone access.
      if (state.listenOnly) {
        if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.getUserMedia) {
          onErrorFn("Microphone access is unavailable in this browser.");
          return;
        }
        try {
          localAudioStream = await openMicStream(state.devices.audioInId);
          state.listenOnly = false;
          state.muted = false;
          var track = localAudioStream.getAudioTracks()[0];
          if (track) {
            peers.forEach(function (p) {
              if (!p.pc || !p.tracksAttached) return;
              if (p.audioSender) {
                p.audioSender.replaceTrack(track).catch(function () {});
              } else {
                p.audioSender = p.pc.addTrack(track, localAudioStream);
              }
            });
          }
          startSpeakingDetector();
          applyMicMuteState();
          broadcastMediaState();
          emitChange();
        } catch (err) {
          onErrorFn(mediaErrorMessage(err));
        }
        return;
      }
      if (state.ptt) {
        // Clicking mute exits PTT mode into normal toggle.
        state.ptt = false;
        state.pttHeld = false;
        state.muted = !state.muted;
      } else {
        state.muted = !state.muted;
      }
      applyMicMuteState();
      broadcastMediaState();
      emitChange();
    }

    function setPTT(enabled) {
      if (!state.active) return;
      state.ptt = !!enabled;
      state.pttHeld = false;
      if (state.ptt) state.muted = true;
      applyMicMuteState();
      broadcastMediaState();
      emitChange();
    }

    function setPTTHeld(held) {
      if (!state.active || !state.ptt || state.listenOnly) return;
      var next = !!held;
      if (next === state.pttHeld) return;
      state.pttHeld = next;
      applyMicMuteState();
      broadcastMediaState();
      emitChange();
    }

    async function toggleCam() {
      if (!state.active) return;
      if (state.cam) {
        // Stop camera completely so hardware LED turns off.
        peers.forEach(function (p) {
          if (p.pc && p.camSender) {
            try { p.pc.removeTrack(p.camSender); } catch (_) {}
            p.camSender = null;
          }
        });
        stopStream(localCamStream);
        localCamStream = null;
        state.cam = false;
        broadcastMediaState();
        emitChange();
        return;
      }

      if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.getUserMedia) {
        onErrorFn("Camera access is unavailable in this browser.");
        return;
      }
      try {
        var videoConstraint = state.devices.videoInId
          ? { deviceId: { ideal: state.devices.videoInId }, width: { ideal: 1280 }, height: { ideal: 720 }, frameRate: { ideal: 30, max: 30 } }
          : { width: { ideal: 1280 }, height: { ideal: 720 }, frameRate: { ideal: 30, max: 30 } };
        localCamStream = await root.navigator.mediaDevices.getUserMedia({ video: videoConstraint, audio: false });
        var vtrack = localCamStream.getVideoTracks()[0];
        if (vtrack) {
          vtrack.onended = function () {
            if (state.cam) toggleCam();
          };
          peers.forEach(function (p) {
            if (p.pc && p.tracksAttached) p.camSender = p.pc.addTrack(vtrack, localCamStream);
          });
        }
        state.cam = true;
        broadcastMediaState();
        emitChange();
      } catch (err) {
        onErrorFn(mediaErrorMessage(err));
      }
    }

    async function toggleScreen() {
      if (!state.active) return;
      if (state.screen) {
        peers.forEach(function (p) {
          if (p.pc && p.screenSender) {
            try { p.pc.removeTrack(p.screenSender); } catch (_) {}
            p.screenSender = null;
          }
          if (p.pc && p.screenAudioSender) {
            try { p.pc.removeTrack(p.screenAudioSender); } catch (_) {}
            p.screenAudioSender = null;
          }
        });
        stopStream(localScreenStream);
        localScreenStream = null;
        state.screen = false;
        if (state.pinnedPeerId === state.peerId) state.pinnedPeerId = null;
        broadcastMediaState();
        emitChange();
        return;
      }

      if (!root.navigator || !root.navigator.mediaDevices || !root.navigator.mediaDevices.getDisplayMedia) {
        onErrorFn("Screen sharing is not supported in this browser.");
        return;
      }
      try {
        try {
          localScreenStream = await root.navigator.mediaDevices.getDisplayMedia({ video: true, audio: true });
        } catch (err) {
          if (err && (err.name === "NotAllowedError" || err.name === "AbortError")) throw err;
          localScreenStream = await root.navigator.mediaDevices.getDisplayMedia({ video: true, audio: false });
        }
        var sv = localScreenStream.getVideoTracks()[0];
        var sa = localScreenStream.getAudioTracks()[0];
        if (sv) {
          sv.onended = function () {
            if (state.screen) toggleScreen();
          };
        }
        peers.forEach(function (p) {
          if (!p.pc || !p.tracksAttached) return;
          if (sv) p.screenSender = p.pc.addTrack(sv, localScreenStream);
          if (sa) p.screenAudioSender = p.pc.addTrack(sa, localScreenStream);
        });
        state.screen = true;
        broadcastMediaState();
        emitChange();
      } catch (err) {
        if (err && err.name !== "NotAllowedError" && err.name !== "AbortError") {
          onErrorFn(mediaErrorMessage(err));
        }
      }
    }

    async function setDevices(next) {
      next = next || {};
      var prev = Object.assign({}, state.devices);
      state.devices = {
        audioInId: typeof next.audioInId === "string" ? next.audioInId : prev.audioInId,
        audioOutId: typeof next.audioOutId === "string" ? next.audioOutId : prev.audioOutId,
        videoInId: typeof next.videoInId === "string" ? next.videoInId : prev.videoInId,
      };
      saveDevices(state.devices);

      if (state.active && prev.audioInId !== state.devices.audioInId && !state.listenOnly &&
          root.navigator && root.navigator.mediaDevices && root.navigator.mediaDevices.getUserMedia) {
        try {
          var newAudio = await openMicStream(state.devices.audioInId);
          var newTrack = newAudio.getAudioTracks()[0];
          if (newTrack) {
            newTrack.enabled = !effectiveMuted();
            peers.forEach(function (p) {
              if (p.audioSender) p.audioSender.replaceTrack(newTrack).catch(function () {});
              else if (p.pc) p.audioSender = p.pc.addTrack(newTrack, newAudio);
            });
          }
          stopStream(localAudioStream);
          localAudioStream = newAudio;
          startSpeakingDetector();
        } catch (err) {
          onErrorFn(mediaErrorMessage(err));
        }
      }

      if (state.active && state.cam && prev.videoInId !== state.devices.videoInId &&
          root.navigator && root.navigator.mediaDevices && root.navigator.mediaDevices.getUserMedia) {
        try {
          var newCam = await root.navigator.mediaDevices.getUserMedia({
            video: state.devices.videoInId
              ? { deviceId: { ideal: state.devices.videoInId }, width: { ideal: 1280 }, height: { ideal: 720 } }
              : { width: { ideal: 1280 }, height: { ideal: 720 } },
            audio: false,
          });
          var vtrack = newCam.getVideoTracks()[0];
          if (vtrack) {
            peers.forEach(function (p) {
              if (p.camSender) p.camSender.replaceTrack(vtrack).catch(function () {});
              else if (p.pc) p.camSender = p.pc.addTrack(vtrack, newCam);
            });
          }
          stopStream(localCamStream);
          localCamStream = newCam;
        } catch (err) {
          onErrorFn(mediaErrorMessage(err));
        }
      }

      emitChange();
    }

    function setExpanded(val) {
      state.expanded = !!val;
      emitChange();
    }

    function togglePin(peerId) {
      if (!peerId || state.pinnedPeerId === peerId) {
        state.pinnedPeerId = null;
      } else {
        state.pinnedPeerId = peerId;
      }
      emitChange();
    }

    // ── Incoming WebSocket signaling handler ──────────────────────────────

    async function handleEvent(msg) {
      if (!msg || typeof msg !== "object") return;

      switch (msg.type) {
        case "huddleJoined": {
          if (!state.active || msg.channel !== state.channelId) return;
          state.peerId = msg.peerId;
          var list = Array.isArray(msg.peers) ? msg.peers : [];
          for (var i = 0; i < list.length; i++) {
            ensurePeer(list[i], true);
          }
          emitChange();
          return;
        }

        case "huddleParticipants": {
          if (!state.active || msg.channel !== state.channelId) return;
          var present = {};
          var arr = Array.isArray(msg.peers) ? msg.peers : [];
          for (var j = 0; j < arr.length; j++) {
            var item = arr[j];
            if (!item || !item.peerId) continue;
            present[item.peerId] = true;
            if (item.peerId === state.peerId) continue;
            var p = peers.get(item.peerId);
            if (p) {
              var mediaChanged = p.cam !== !!item.cam || p.screen !== !!item.screen;
              p.user = item.user || p.user;
              p.muted = !!item.muted;
              p.cam = !!item.cam;
              p.screen = !!item.screen;
              p.speaking = !!item.speaking;
              p.companion = !!item.companion;
              if (item.joinedAt) p.joinedAt = item.joinedAt;
              if (mediaChanged) rebuildPeerStreams(p);
            } else {
              // New peer joined after us — create entry and wait for their offer
              // (joiner initiates to existing peers).
              ensurePeer(item, false);
            }
          }
          peers.forEach(function (_, pid) {
            if (!present[pid]) removePeer(pid);
          });
          emitChange();
          return;
        }

        case "huddleOffer": {
          if (!state.active || msg.channel !== state.channelId || !msg.from || !msg.sdp) return;
          var pOffer = ensurePeer({ peerId: msg.from, user: msg.fromUser || "" }, false);
          if (!pOffer || !pOffer.pc) return;
          await queuePeerOp(pOffer, async function () {
            if (!state.active || !peers.has(pOffer.peerId)) return;
            var pc = pOffer.pc;
            var polite = isPolitePeer(state.peerId, msg.from);
            var offerCollision = pOffer.makingOffer || pc.signalingState !== "stable";
            pOffer.ignoreOffer = !polite && offerCollision;
            if (pOffer.ignoreOffer) return;
            try {
              if (offerCollision) {
                try {
                  await pc.setLocalDescription({ type: "rollback" });
                } catch (_) {}
              }
              await pc.setRemoteDescription({ type: "offer", sdp: msg.sdp });
              var hadTracksBefore = pOffer.tracksAttached;
              if (!hadTracksBefore) {
                attachLocalTracksToPeer(pOffer);
              }
              await flushPendingIce(pOffer);
              var answer = await pc.createAnswer();
              pOffer.waitingForInitialOffer = false;
              await pc.setLocalDescription(answer);
              sendFn({
                type: "huddleAnswer",
                channel: state.channelId,
                to: msg.from,
                sdp: pc.localDescription.sdp,
              });
              // If we already had local camera/screen tracks when answering an
              // audio-only initial offer, follow up with a renegotiation offer
              // so the new joiner receives our video immediately.
              var hasLocalVideo = !!(localCamStream || localScreenStream);
              var answerHasVideo = pc.localDescription && pc.localDescription.sdp &&
                pc.localDescription.sdp.indexOf("m=video") >= 0;
              if (pOffer.needsRenegotiate || (!hadTracksBefore && hasLocalVideo && !answerHasVideo)) {
                pOffer.needsRenegotiate = false;
                await sendOfferForPeer(pOffer);
              }
            } catch (err) {
              if (root.console && root.console.warn) root.console.warn("[huddle] handleOffer error:", err);
            }
          });
          return;
        }

        case "huddleAnswer": {
          if (!state.active || msg.channel !== state.channelId || !msg.from || !msg.sdp) return;
          var pAns = peers.get(msg.from);
          if (!pAns || !pAns.pc) return;
          await queuePeerOp(pAns, async function () {
            if (!state.active || !peers.has(pAns.peerId)) return;
            pAns.ignoreOffer = false;
            try {
              if (pAns.pc.signalingState === "have-local-offer") {
                await pAns.pc.setRemoteDescription({ type: "answer", sdp: msg.sdp });
                await flushPendingIce(pAns);
                if (pAns.needsRenegotiate) {
                  pAns.needsRenegotiate = false;
                  await sendOfferForPeer(pAns);
                }
              }
            } catch (err) {
              if (root.console && root.console.warn) root.console.warn("[huddle] handleAnswer error:", err);
            }
          });
          return;
        }

        case "huddleICE": {
          if (!state.active || msg.channel !== state.channelId || !msg.from || !msg.candidate) return;
          var pIce = ensurePeer({ peerId: msg.from, user: msg.fromUser || "" }, false);
          if (!pIce || !pIce.pc) return;
          await queuePeerOp(pIce, async function () {
            if (!state.active || !peers.has(pIce.peerId)) return;
            if (!pIce.pc.remoteDescription) {
              pIce.pendingIce.push(msg.candidate);
              return;
            }
            try {
              await pIce.pc.addIceCandidate(msg.candidate);
            } catch (err) {
              if (!pIce.ignoreOffer && root.console && root.console.warn) {
                root.console.warn("[huddle] addIceCandidate error:", err);
              }
            }
          });
          return;
        }

        case "huddleKicked": {
          if (!state.active || msg.channel !== state.channelId) return;
          var reason = msg.reason || "You were removed from this huddle.";
          var chId = state.channelId;
          leave(false);
          onKickedFn(chId, reason);
          return;
        }
      }
    }

    return {
      join: join,
      leave: leave,
      toggleMute: toggleMute,
      setPTT: setPTT,
      setPTTHeld: setPTTHeld,
      toggleCam: toggleCam,
      toggleScreen: toggleScreen,
      setDevices: setDevices,
      setExpanded: setExpanded,
      togglePin: togglePin,
      handleEvent: handleEvent,
      getSnapshot: getSnapshot,
      getLocalVideoTrack: getLocalVideoTrack,
    };
  }

  return {
    normalizeIceServers: normalizeIceServers,
    computeGridCols: computeGridCols,
    isPolitePeer: isPolitePeer,
    pickSpotlightPeer: pickSpotlightPeer,
    qualityFromStats: qualityFromStats,
    formatDuration: formatDuration,
    mediaErrorMessage: mediaErrorMessage,
    loadSavedDevices: loadSavedDevices,
    saveDevices: saveDevices,
    probeDevices: probeDevices,
    startMicMeter: startMicMeter,
    playTestTone: playTestTone,
    createController: createController,
  };
});

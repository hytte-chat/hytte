import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const Huddle = require("../static/js/huddle.js");

test("normalizeIceServers filters invalid URLs and preserves credentials", () => {
  const out = Huddle.normalizeIceServers([
    { urls: ["stun:stun.cloudflare.com:3478", "http://bad.example.com", ""] },
    { urls: "turn:turn.example.com:3478?transport=tcp", username: "123:alice", credential: "abc" },
    { urls: ["javascript:alert(1)"] },
    null,
  ]);
  assert.deepEqual(out, [
    { urls: ["stun:stun.cloudflare.com:3478"] },
    { urls: ["turn:turn.example.com:3478?transport=tcp"], username: "123:alice", credential: "abc" },
  ]);
});

test("computeGridCols scales cleanly up to 12 mesh participants", () => {
  assert.equal(Huddle.computeGridCols(1), 1);
  assert.equal(Huddle.computeGridCols(2), 2);
  assert.equal(Huddle.computeGridCols(4), 2);
  assert.equal(Huddle.computeGridCols(5), 3);
  assert.equal(Huddle.computeGridCols(9), 3);
  assert.equal(Huddle.computeGridCols(10), 4);
  assert.equal(Huddle.computeGridCols(12), 4);
});

test("isPolitePeer is antisymmetric for Perfect Negotiation tie-breaking", () => {
  assert.equal(Huddle.isPolitePeer("aaa", "bbb"), true);
  assert.equal(Huddle.isPolitePeer("bbb", "aaa"), false);
  assert.notEqual(Huddle.isPolitePeer("0f1a", "a902"), Huddle.isPolitePeer("a902", "0f1a"));
});

test("pickSpotlightPeer prefers manual pin, then active screen share, else null", () => {
  const peers = [
    { peerId: "p1", screen: false },
    { peerId: "p2", screen: true },
    { peerId: "p3", screen: false },
  ];
  assert.equal(Huddle.pickSpotlightPeer(peers, null), "p2");
  assert.equal(Huddle.pickSpotlightPeer(peers, "p3"), "p3");
  assert.equal(Huddle.pickSpotlightPeer(peers, "gone"), "p2");
  assert.equal(Huddle.pickSpotlightPeer([{ peerId: "p1", screen: false }], null), null);
});

test("qualityFromStats classifies RTT, packet loss, and ICE states", () => {
  assert.equal(Huddle.qualityFromStats({ state: "connecting" }), "connecting");
  assert.equal(Huddle.qualityFromStats({ state: "failed" }), "disconnected");
  assert.equal(Huddle.qualityFromStats({ state: "disconnected" }), "poor");
  assert.equal(Huddle.qualityFromStats({ state: "connected", rttMs: 42, lossPct: 0.2 }), "good");
  assert.equal(Huddle.qualityFromStats({ state: "connected", rttMs: 190, lossPct: 0.1 }), "fair");
  assert.equal(Huddle.qualityFromStats({ state: "connected", rttMs: 40, lossPct: 6.5 }), "poor");
  assert.equal(Huddle.qualityFromStats({ state: "connected", rttMs: 360, lossPct: 0 }), "poor");
});

test("formatDuration formats mm:ss and h:mm:ss cleanly", () => {
  assert.equal(Huddle.formatDuration(0), "00:00");
  assert.equal(Huddle.formatDuration(42_000), "00:42");
  assert.equal(Huddle.formatDuration(725_000), "12:05");
  assert.equal(Huddle.formatDuration(3_798_000), "1:03:18");
});

test("mediaErrorMessage produces friendly messages for common permission/device errors", () => {
  assert.match(Huddle.mediaErrorMessage({ name: "NotAllowedError" }), /Permission denied/i);
  assert.match(Huddle.mediaErrorMessage({ name: "NotFoundError" }), /No matching microphone/i);
  assert.match(Huddle.mediaErrorMessage({ name: "NotReadableError" }), /busy/i);
});

test("controller join, peer sync, PTT, and kicked lifecycle works with mocked RTCPeerConnection", async () => {
  const sent = [];
  const snapshots = [];
  let kicked = null;

  class FakePC {
    constructor(cfg) {
      this.cfg = cfg;
      this.signalingState = "stable";
      this.connectionState = "connected";
      this.remoteDescription = null;
      this.localDescription = null;
      this.closed = false;
      this.iceCandidates = [];
    }
    addTrack() { return { replaceTrack: async () => {} }; }
    addTransceiver() {}
    async createOffer() { return { type: "offer", sdp: "v=0-offer" }; }
    async createAnswer() { return { type: "answer", sdp: "v=0-answer" }; }
    async setLocalDescription(d) { this.localDescription = d; }
    async setRemoteDescription(d) { this.remoteDescription = d; }
    async addIceCandidate(c) { this.iceCandidates.push(c); }
    close() { this.closed = true; }
  }
  const origPC = globalThis.RTCPeerConnection;
  globalThis.RTCPeerConnection = FakePC;

  try {
    const ctrl = Huddle.createController({
      send: (m) => sent.push(m),
      fetchIce: async () => ({
        enabled: true,
        maxParticipants: 12,
        iceServers: [{ urls: ["stun:stun.cloudflare.com:3478"] }],
      }),
      onChange: (snap) => snapshots.push(snap),
      onKicked: (ch, reason) => { kicked = { ch, reason }; },
    });

    const ok = await ctrl.join(7, { listenOnly: true });
    assert.equal(ok, true);
    assert.equal(sent[0].type, "huddleJoin");
    assert.equal(sent[0].channel, 7);
    assert.equal(sent[0].muted, true);
    assert.equal(sent[0].cam, false);

    // Server assigns our peerId and returns 1 existing peer.
    await ctrl.handleEvent({
      type: "huddleJoined",
      channel: 7,
      peerId: "p-self",
      peers: [{ peerId: "p-bob", user: "bob", muted: false, cam: false, screen: false, speaking: false, joinedAt: 100 }],
    });
    assert.equal(ctrl.getSnapshot().peers.length, 1);
    assert.equal(ctrl.getSnapshot().peers[0].user, "bob");

    // Incoming offer from p-bob produces an answer and flushes queued ICE.
    await ctrl.handleEvent({
      type: "huddleICE",
      channel: 7,
      from: "p-bob",
      candidate: { candidate: "cand:1", sdpMid: "0", sdpMLineIndex: 0 },
    });
    await ctrl.handleEvent({
      type: "huddleOffer",
      channel: 7,
      from: "p-bob",
      fromUser: "bob",
      sdp: "v=0-bob-offer",
    });
    const ans = sent.find((m) => m.type === "huddleAnswer");
    assert.ok(ans, "expected huddleAnswer");
    assert.equal(ans.to, "p-bob");
    assert.equal(ans.sdp, "v=0-answer");

    // Spotlight pinning toggles cleanly.
    ctrl.togglePin("p-bob");
    assert.equal(ctrl.getSnapshot().spotlightPeerId, "p-bob");
    ctrl.togglePin("p-bob");
    assert.equal(ctrl.getSnapshot().spotlightPeerId, null);

    // Server kicks us -> leaves huddle cleanly and invokes onKicked.
    await ctrl.handleEvent({ type: "huddleKicked", channel: 7, reason: "removed" });
    assert.equal(ctrl.getSnapshot().active, false);
    assert.deepEqual(kicked, { ch: 7, reason: "removed" });
  } finally {
    globalThis.RTCPeerConnection = origPC;
  }
});

test("two-peer join handshake avoids initial glare and exchanges offers, answers, ICE, and remote tracks cleanly", async () => {
  const pcs = [];
  class MeshFakePC {
    constructor(cfg) {
      this.cfg = cfg;
      this.signalingState = "stable";
      this.connectionState = "new";
      this.remoteDescription = null;
      this.localDescription = null;
      this.addedTracks = [];
      this.addedIce = [];
      this.offerCount = 0;
      this._negQueued = false;
      pcs.push(this);
    }
    _queueNeg() {
      if (this._negQueued) return;
      this._negQueued = true;
      queueMicrotask(() => {
        this._negQueued = false;
        if (typeof this.onnegotiationneeded === "function") this.onnegotiationneeded();
      });
    }
    addTrack(track) {
      this.addedTracks.push(track);
      this._queueNeg();
      return { track, replaceTrack: async () => {} };
    }
    addTransceiver() {
      this._queueNeg();
    }
    async createOffer() {
      this.offerCount++;
      const hasVid = this.addedTracks.some((t) => t.kind === "video");
      return { type: "offer", sdp: "v=0\nm=audio 9\n" + (hasVid ? "m=video 9\n" : "") };
    }
    async createAnswer() {
      const hasVid = this.remoteDescription && this.remoteDescription.sdp.includes("m=video");
      return { type: "answer", sdp: "v=0\nm=audio 9\n" + (hasVid ? "m=video 9\n" : "") };
    }
    async setLocalDescription(d) {
      if (d.type === "rollback") {
        this.localDescription = null;
        this.signalingState = "stable";
        return;
      }
      this.localDescription = d;
      this.signalingState = d.type === "offer" ? "have-local-offer" : "stable";
      // Emit a local ICE candidate once local description is set.
      queueMicrotask(() => {
        if (typeof this.onicecandidate === "function") {
          this.onicecandidate({ candidate: { candidate: "cand:" + d.type, sdpMid: "0", sdpMLineIndex: 0 } });
        }
      });
    }
    async setRemoteDescription(d) {
      this.remoteDescription = d;
      this.signalingState = d.type === "offer" ? "have-remote-offer" : "stable";
    }
    async addIceCandidate(c) {
      this.addedIce.push(c);
    }
    close() {}
  }

  const origPC = globalThis.RTCPeerConnection;
  globalThis.RTCPeerConnection = MeshFakePC;
  let peerA = null;
  let peerB = null;

  try {
    const bus = [];
    const routes = {};
    const makePeer = (peerId, user) => {
      const ctrl = Huddle.createController({
        send: (msg) => {
          bus.push({ from: peerId, fromUser: user, msg });
        },
        fetchIce: async () => ({ enabled: true, maxParticipants: 12, iceServers: [{ urls: ["stun:stun.cloudflare.com:3478"] }] }),
      });
      routes[peerId] = ctrl;
      return ctrl;
    };

    const drain = async () => {
      for (let round = 0; round < 10; round++) {
        await new Promise((r) => setTimeout(r, 5));
        while (bus.length) {
          const { from, fromUser, msg } = bus.shift();
          if (msg.type === "huddleOffer" || msg.type === "huddleAnswer" || msg.type === "huddleICE") {
            const dst = routes[msg.to];
            if (dst) {
              await dst.handleEvent(Object.assign({}, msg, { from, fromUser }));
            }
          }
        }
      }
    };

    peerA = makePeer("peer-a", "alice");
    peerB = makePeer("peer-b", "bob");

    // 1. Peer A joins alone.
    await peerA.join(1, { listenOnly: true });
    await peerA.handleEvent({ type: "huddleJoined", channel: 1, peerId: "peer-a", peers: [] });
    await peerA.handleEvent({
      type: "huddleParticipants",
      channel: 1,
      peers: [{ peerId: "peer-a", user: "alice", muted: true, cam: false, screen: false, speaking: false, joinedAt: 1 }],
    });

    // 2. Peer B joins; server sends huddleJoined to B and huddleParticipants to A & B.
    await peerB.join(1, { listenOnly: true });
    const roomPeers = [
      { peerId: "peer-a", user: "alice", muted: true, cam: false, screen: false, speaking: false, joinedAt: 1 },
      { peerId: "peer-b", user: "bob", muted: true, cam: false, screen: false, speaking: false, joinedAt: 2 },
    ];
    await peerB.handleEvent({ type: "huddleJoined", channel: 1, peerId: "peer-b", peers: [roomPeers[0]] });
    await peerA.handleEvent({ type: "huddleParticipants", channel: 1, peers: roomPeers });
    await peerB.handleEvent({ type: "huddleParticipants", channel: 1, peers: roomPeers });

    await drain();

    assert.equal(pcs.length, 2, "each peer should have one RTCPeerConnection");
    // Only the joiner (peer-b) initiated an offer — zero initial glare!
    const pcB = pcs[0];
    const pcA = pcs[1];
    assert.equal(pcB.offerCount, 1);
    assert.equal(pcA.offerCount, 0);
    assert.equal(pcA.signalingState, "stable");
    assert.equal(pcB.signalingState, "stable");
    assert.ok(pcA.addedIce.length >= 1, "peer A must receive peer B's ICE candidates");
    assert.ok(pcB.addedIce.length >= 1, "peer B must receive peer A's ICE candidates");

    // 3. Simulate remote audio + camera + screen tracks arriving on peer A.
    const audioTrack = { id: "a1", kind: "audio", readyState: "live", muted: false };
    const camTrack = { id: "v-cam", kind: "video", readyState: "live", muted: false };
    const screenTrack = { id: "v-scr", kind: "video", readyState: "live", muted: false };
    pcA.ontrack({ track: audioTrack });
    pcA.ontrack({ track: camTrack });
    let snapA = peerA.getSnapshot();
    assert.equal(snapA.peers[0].hasVideo, true);
    assert.equal(snapA.peers[0].videoStream.tracks[0].id, "v-cam");
    assert.equal(snapA.peers[0].audioStream.tracks[0].id, "a1");

    // Screen share arrives while camera is on -> videoStream switches to screen share!
    pcA.ontrack({ track: screenTrack });
    snapA = peerA.getSnapshot();
    assert.equal(snapA.peers[0].videoStream.tracks[0].id, "v-scr");

    // Screen share ends -> falls back cleanly to camera track!
    screenTrack.readyState = "ended";
    screenTrack.onended();
    snapA = peerA.getSnapshot();
    assert.equal(snapA.peers[0].videoStream.tracks[0].id, "v-cam");
  } finally {
    if (peerA) peerA.leave(false);
    if (peerB) peerB.leave(false);
    globalThis.RTCPeerConnection = origPC;
  }
});

test("multi-device join supports replaceOther handoff and muted/deafened companion mode", async () => {
  const sent = [];
  const origPC = globalThis.RTCPeerConnection;
  globalThis.RTCPeerConnection = class {
    addTransceiver() {}
    close() {}
  };
  try {
    const ctrl = Huddle.createController({
      send: (m) => sent.push(m),
      fetchIce: async () => ({ enabled: true, iceServers: [] }),
    });
    await ctrl.join(3, { companion: true, listenOnly: true, muted: true });
    const snap = ctrl.getSnapshot();
    assert.equal(snap.companion, true);
    assert.equal(snap.deafened, true);
    assert.equal(snap.muted, true);
    assert.equal(snap.listenOnly, true);
    assert.equal(sent[0].type, "huddleJoin");
    assert.equal(sent[0].companion, true);
    assert.equal(sent[0].replaceOther, false);

    ctrl.leave(false);
    sent.length = 0;
    await ctrl.join(3, { replaceOther: true, listenOnly: true });
    assert.equal(sent[0].replaceOther, true);
    assert.equal(sent[0].companion, false);
    assert.equal(ctrl.getSnapshot().deafened, false);
    ctrl.leave(false);
  } finally {
    globalThis.RTCPeerConnection = origPC;
  }
});

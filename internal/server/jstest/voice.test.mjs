import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const V = require("../static/js/voice.js");
const Media = require("../static/js/media.js");

test("pickMime prefers Opus and falls back to MP4 (Safari)", () => {
  assert.equal(V.pickMime(() => true), "audio/webm;codecs=opus");
  assert.equal(V.pickMime((m) => m === "audio/mp4"), "audio/mp4");
  assert.equal(V.pickMime(() => false), "");
  assert.equal(V.pickMime(() => { throw new Error("x"); }), "");
});

test("recorded types play inline as audio", () => {
  for (const m of ["audio/webm;codecs=opus", "audio/ogg;codecs=opus", "audio/mp4"]) {
    assert.equal(Media.attachmentKind(V.baseMime(m)), "audio", m);
  }
});

test("fileName and fmtDuration", () => {
  const d = new Date(2026, 11, 21, 9, 5, 7);
  assert.equal(V.fileName(d, "audio/webm;codecs=opus"), "voice-message-20261221-090507.webm");
  assert.equal(V.fileName(d, "audio/mp4"), "voice-message-20261221-090507.m4a");
  assert.equal(V.fmtDuration(0), "0:00");
  assert.equal(V.fmtDuration(42.9), "0:42");
  assert.equal(V.fmtDuration(125), "2:05");
  assert.equal(V.fmtDuration(-3), "0:00");
});

test("bucket makes BARS bars scaled to the loudest", () => {
  const levels = Array.from({ length: 640 }, (_, i) => (i < 320 ? 0.1 : 0.4));
  const bars = V.bucket(levels, V.BARS);
  assert.equal(bars.length, V.BARS);
  assert.equal(bars[0], 64);
  assert.equal(bars[63], 255);
  // Fewer levels than bars, silence, nothing at all.
  assert.equal(V.bucket([0.5], 8).length, 8);
  assert.deepEqual(V.bucket(new Array(100).fill(0), 4), [0, 0, 0, 0]);
  assert.deepEqual(V.bucket([], 3), [0, 0, 0]);
});

test("meta round-trips through parse", () => {
  const m = V.meta(12.345, Array.from({ length: 300 }, (_, i) => Math.sin(i / 10) ** 2));
  assert.equal(m.d, 12.3);
  const p = V.parse(m);
  assert.equal(p.d, 12.3);
  assert.equal(p.bars.length, V.BARS);
  assert.ok(p.bars.every((b) => b >= 0 && b <= 255));
  assert.equal(V.meta(9999, []).d, V.MAX_SECONDS);
});

test("parse rejects bad voice fields and repairs bad waveforms", () => {
  assert.equal(V.parse(null), null);
  assert.equal(V.parse([]), null);
  assert.equal(V.parse({ d: "5" }), null);
  assert.equal(V.parse({ d: 0 }), null);
  assert.equal(V.parse({ d: Infinity }), null);
  assert.equal(V.parse({ d: 100000 }), null);
  for (const w of [undefined, "", "!!!", "AAAA", "A".repeat(1000), 5]) {
    const p = V.parse({ d: 3, w });
    assert.equal(p.bars.length, V.BARS, String(w));
  }
});

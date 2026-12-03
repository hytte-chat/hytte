// Notification sounds synthesized with WebAudio (D8.1): no audio files.
// Browsers only allow sound after the user has interacted with the page, so
// the context is created (or resumed) on the first click or key press.
(function (root) {
"use strict";

var ctx = null;

function context() {
  var AC = root.AudioContext || root.webkitAudioContext;
  if (!AC) return null;
  if (!ctx) ctx = new AC();
  if (ctx.state === "suspended") ctx.resume().catch(function () {});
  return ctx;
}

// tone schedules one note: frequency, start offset and length (seconds),
// waveform, and peak gain.
function tone(ac, out, f, at, len, type, peak) {
  var o = ac.createOscillator();
  var g = ac.createGain();
  var t = ac.currentTime + at;
  o.type = type || "sine";
  o.frequency.setValueAtTime(f, t);
  g.gain.setValueAtTime(0.0001, t);
  g.gain.exponentialRampToValueAtTime(peak || 1, t + 0.012);
  g.gain.exponentialRampToValueAtTime(0.0001, t + len);
  o.connect(g).connect(out);
  o.start(t);
  o.stop(t + len + 0.02);
}

var SOUNDS = {
  chime: { label: "Chime", play: function (ac, out) {
    tone(ac, out, 880, 0, 0.35, "sine", 0.8);
    tone(ac, out, 1318.5, 0.11, 0.5, "sine", 0.6);
  } },
  pop: { label: "Pop", play: function (ac, out) {
    var o = ac.createOscillator(), g = ac.createGain(), t = ac.currentTime;
    o.type = "sine";
    o.frequency.setValueAtTime(420, t);
    o.frequency.exponentialRampToValueAtTime(1100, t + 0.07);
    g.gain.setValueAtTime(0.0001, t);
    g.gain.exponentialRampToValueAtTime(1, t + 0.01);
    g.gain.exponentialRampToValueAtTime(0.0001, t + 0.14);
    o.connect(g).connect(out);
    o.start(t);
    o.stop(t + 0.16);
  } },
  knock: { label: "Knock", play: function (ac, out) {
    tone(ac, out, 190, 0, 0.09, "triangle", 1);
    tone(ac, out, 170, 0.14, 0.1, "triangle", 0.9);
  } },
  bell: { label: "Bell", play: function (ac, out) {
    tone(ac, out, 660, 0, 1.1, "sine", 0.7);
    tone(ac, out, 1650, 0, 0.6, "sine", 0.25);
    tone(ac, out, 2640, 0, 0.3, "sine", 0.1);
  } },
};

// play sounds name at volume (0–100); unknown names play the chime.
function play(name, volume) {
  var ac = context();
  if (!ac || !(volume > 0)) return;
  var out = ac.createGain();
  out.gain.value = Math.min(1, volume / 100) * 0.5;
  out.connect(ac.destination);
  (SOUNDS[name] || SOUNDS.chime).play(ac, out);
}

function unlock() {
  context();
  root.removeEventListener("pointerdown", unlock);
  root.removeEventListener("keydown", unlock);
}
if (root.addEventListener) {
  root.addEventListener("pointerdown", unlock);
  root.addEventListener("keydown", unlock);
}

root.Sounds = {
  play: play,
  names: Object.keys(SOUNDS),
  label: function (n) { return (SOUNDS[n] || SOUNDS.chime).label; },
};
})(typeof globalThis !== "undefined" ? globalThis : this);

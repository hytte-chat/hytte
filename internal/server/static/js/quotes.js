// Quote-replies and forwarded messages (1.3, Phase 1). Pure JS (no DOM, no
// network), so the same file runs in the browser and under `node --test`.
//
// Both live inside the encrypted message payload; the server sees nothing new.
//
//   Quote:   q: { id, a, ts, x }
//            id = quoted message (same conversation), a = its author,
//            ts = its time (unix ms), x = excerpt ("" in conversations with
//            disappearing messages, so the excerpt can't outlive the original).
//            Readers show the real message when they can load it; a, ts and x
//            are only a fallback and are the quoter's claim.
//
//   Forward: f: { a, ts, from?, c?, t }
//            a = original author (the forwarder's claim: the original
//            signature can't travel to another conversation), ts = original
//            time, from = source conversation label (optional), c = the
//            forwarder's comment, t = the forwarded text. The payload's "t"
//            stays a readable fallback for older clients, with mentions
//            neutralised so a forward never notifies anyone again.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.HytteQuotes = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MAX_EXCERPT = 300;
  var MAX_FROM = 80;
  var MAX_COMMENT = 4000;
  var MAX_BODY = 200000;
  var NAME_RE = /^[A-Za-z0-9_-]{1,32}$/;
  var ZWSP = "\u200B";

  function str(v, max) {
    return typeof v === "string" ? v.slice(0, max) : "";
  }

  function validTS(ts) {
    return typeof ts === "number" && isFinite(ts) && ts > 0 && ts < 1e14;
  }

  // excerpt makes a one-paragraph preview of text: whitespace collapsed,
  // cut at MAX_EXCERPT characters (on a code point boundary).
  function excerpt(text, max) {
    max = max || MAX_EXCERPT;
    var s = String(text || "").replace(/\s+/g, " ").trim();
    var cps = Array.from(s);
    if (cps.length <= max) return s;
    return cps.slice(0, max - 1).join("").replace(/\s+\S*$/, "") + "…";
  }

  // buildQuote makes the "q" field for a reply to msg ({ id, author, ts })
  // whose decrypted content is dec ({ text, att }). keepExcerpt is false in
  // conversations with disappearing messages.
  function buildQuote(msg, dec, keepExcerpt) {
    if (!msg || !(Number(msg.id) > 0) || !NAME_RE.test(String(msg.author || ""))) return null;
    var x = "";
    if (keepExcerpt !== false && dec) {
      x = excerpt(dec.text);
      if (!x && Array.isArray(dec.att) && dec.att.length) {
        x = "📎 " + str(dec.att[0] && dec.att[0].n, 200);
      }
    }
    var q = { id: Number(msg.id), a: String(msg.author), x: x };
    if (validTS(msg.ts)) q.ts = msg.ts;
    return q;
  }

  // parseQuote validates a decrypted "q" field; null if it isn't one.
  function parseQuote(q) {
    if (!q || typeof q !== "object" || Array.isArray(q)) return null;
    var id = q.id;
    if (typeof id !== "number" || !Number.isInteger(id) || id <= 0) return null;
    if (typeof q.a !== "string" || !NAME_RE.test(q.a)) return null;
    return {
      id: id,
      a: q.a,
      ts: validTS(q.ts) ? q.ts : 0,
      x: excerpt(str(q.x, MAX_EXCERPT * 4)),
    };
  }

  // quoteVerdict compares a quote with the real message, as loaded from the
  // server ({ channel, author } or null if unavailable), for a quote shown
  // in conversation channelId:
  //   "real"    show the real message (same conversation);
  //   "gone"    the original can't be loaded: show the embedded excerpt as
  //             the quoter's claim;
  //   "foreign" the id points into another conversation: show neither text.
  function quoteVerdict(q, real, channelId) {
    if (!real) return "gone";
    if (Number(real.channel) !== Number(channelId)) return "foreign";
    return "real";
  }

  // neutralizeMentions stops @name, @channel, @all and @here from matching
  // the mention pattern by putting a zero-width space after the "@".
  function neutralizeMentions(text) {
    return String(text || "").replace(/(^|[^\w@])@(?=[A-Za-z0-9_-])/g, "$1@" + ZWSP);
  }

  function restoreMentions(text) {
    return String(text || "").split("@" + ZWSP).join("@");
  }

  // forwardFallback is the payload "t" for a forward: readable on clients
  // that don't know "f", with mentions neutralised.
  function forwardFallback(f) {
    var head = "↪ Forwarded message from @" + f.a + (f.from ? " (" + f.from + ")" : "");
    var body = String(f.t || "").split("\n").map(function (l) { return "> " + l; }).join("\n");
    var out = (f.c ? f.c + "\n\n" : "") + head + "\n" + (f.t ? body : "");
    return neutralizeMentions(out.replace(/\s+$/, ""));
  }

  // buildForward makes the payload for forwarding a message. src is
  // { author, ts, text, att, imgs, prev, fwd } as decrypted from the source
  // (fwd: the source's own parsed "f", when forwarding a forward). opts:
  // { comment, from } where from is the source conversation's label or "".
  // Attachments (att) must already be re-uploaded for the target.
  function buildForward(src, att, opts) {
    opts = opts || {};
    var inner = src.fwd || null;
    var f = {
      a: inner ? inner.a : String(src.author || ""),
      t: str(inner ? inner.t : src.text, MAX_BODY),
    };
    if (!NAME_RE.test(f.a)) throw new Error("can't forward: unknown author");
    var ts = inner ? inner.ts : src.ts;
    if (validTS(ts)) f.ts = ts;
    var from = inner ? inner.from : str(opts.from, MAX_FROM);
    if (from) f.from = str(from, MAX_FROM);
    var c = str(opts.comment, MAX_COMMENT).trim();
    if (c) f.c = c;
    var p = { t: forwardFallback(f), a: Array.isArray(att) ? att : [], f: f };
    if (src.imgs && typeof src.imgs === "object" && Object.keys(src.imgs).length) p.i = src.imgs;
    if (Array.isArray(src.prev) && src.prev.length) p.p = src.prev;
    return p;
  }

  // parseForward validates a decrypted "f" field; null if it isn't one.
  function parseForward(f) {
    if (!f || typeof f !== "object" || Array.isArray(f)) return null;
    if (typeof f.a !== "string" || !NAME_RE.test(f.a)) return null;
    if (typeof f.t !== "string") return null;
    return {
      a: f.a,
      t: f.t.slice(0, MAX_BODY),
      ts: validTS(f.ts) ? f.ts : 0,
      from: str(f.from, MAX_FROM),
      c: str(f.c, MAX_COMMENT),
    };
  }

  // editForward rebuilds a forward's payload with a new comment.
  function editForward(f, comment) {
    var nf = { a: f.a, t: f.t };
    if (f.ts) nf.ts = f.ts;
    if (f.from) nf.from = f.from;
    var c = str(comment, MAX_COMMENT).trim();
    if (c) nf.c = c;
    return { t: forwardFallback(nf), f: nf };
  }

  // forwardBlock says why a message can't be forwarded, or "" if it can.
  // ch: { retentionSeconds }, dec: decrypted message ({ error, verified, poll }).
  function forwardBlock(ch, dec) {
    if (!dec || dec.error) return "This message can't be read on this device yet";
    if (ch && Number(ch.retentionSeconds) > 0) return "Messages in conversations with disappearing messages can't be forwarded";
    if (dec.poll) return "Polls can't be forwarded";
    if (!dec.verified) return "Messages whose sender couldn't be verified can't be forwarded";
    return "";
  }

  return {
    MAX_EXCERPT: MAX_EXCERPT,
    excerpt: excerpt,
    buildQuote: buildQuote,
    parseQuote: parseQuote,
    quoteVerdict: quoteVerdict,
    neutralizeMentions: neutralizeMentions,
    restoreMentions: restoreMentions,
    forwardFallback: forwardFallback,
    buildForward: buildForward,
    parseForward: parseForward,
    editForward: editForward,
    forwardBlock: forwardBlock,
  };
});

// Link and media helpers for previews (no DOM, no network): which links a
// message has, and YouTube links. The YouTube rules match
// internal/unfurl/sites.go.
(function (root, factory) {
  var api = factory();
  if (typeof module === "object" && module.exports) module.exports = api;
  root.Media = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var MAX_PREVIEWS = 3;
  var YT_ID = /^[A-Za-z0-9_-]{11}$/;
  var YT_LIST = /^[A-Za-z0-9_-]{2,64}$/;
  var YT_TIME = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s?)?$/;

  function parseURL(s) {
    try {
      var u = new URL(s);
      return u.protocol === "http:" || u.protocol === "https:" ? u : null;
    } catch (e) {
      return null;
    }
  }

  // normalize gives a URL's canonical form (for matching), null if invalid.
  function normalize(s) {
    var u = parseURL(s);
    return u ? u.href : null;
  }

  function ytTime(s) {
    var m = s ? YT_TIME.exec(s) : null;
    if (!m) return 0;
    var t = (Number(m[1]) || 0) * 3600 + (Number(m[2]) || 0) * 60 + (Number(m[3]) || 0);
    return t > 86400 ? 0 : t;
  }

  // youtube parses a YouTube link: { id, list, start } or null.
  function youtube(s) {
    var u = parseURL(s);
    if (!u) return null;
    var host = u.hostname.toLowerCase().replace(/^www\./, "").replace(/^m\./, "");
    var q = u.searchParams;
    var id = "";
    if (host === "youtu.be") {
      id = u.pathname.replace(/^\/+|\/+$/g, "");
    } else if (host === "youtube.com" || host === "music.youtube.com" || host === "youtube-nocookie.com") {
      var parts = u.pathname.replace(/^\/+|\/+$/g, "").split("/");
      if (parts[0] === "watch") id = q.get("v") || "";
      else if (parts.length === 2 && ["shorts", "live", "embed", "v"].indexOf(parts[0]) >= 0) id = parts[1];
      else if (parts[0] !== "playlist") return null;
    } else {
      return null;
    }
    var list = q.get("list") || "";
    if (!YT_LIST.test(list)) list = "";
    if (id && !YT_ID.test(id)) return null;
    if (!id && !list) return null;
    return { id: id, list: list, start: ytTime(q.get("t") || q.get("start") || "") };
  }

  // embedURL is the privacy-enhanced player for a parsed YouTube link.
  function embedURL(yt) {
    var q = "autoplay=1&rel=0" + (yt.start ? "&start=" + yt.start : "");
    if (yt.id) return "https://www.youtube-nocookie.com/embed/" + yt.id + "?" + q + (yt.list ? "&list=" + yt.list : "");
    return "https://www.youtube-nocookie.com/embed/videoseries?list=" + yt.list + "&" + q;
  }

  // stripCode removes fenced and inline code: links there aren't previewed.
  function stripCode(text) {
    return String(text || "")
      .replace(/^ {0,3}(`{3,}|~{3,})[^\n]*\n[\s\S]*?(?:\n {0,3}\1[^\n]*(?:\n|$)|$)/gm, "\n")
      .replace(/(`+)[\s\S]*?\1/g, " ");
  }

  // trimURL drops punctuation that ends a sentence rather than the link.
  function trimURL(u) {
    for (;;) {
      var t = u.replace(/[.,;:!?'"*_~]+$/, "");
      if (/\)$/.test(t) && (t.match(/\(/g) || []).length < (t.match(/\)/g) || []).length) t = t.slice(0, -1);
      if (t === u) return u;
      u = t;
    }
  }

  // extractLinks finds a message's links outside code: images it embeds
  // (![alt](url)) and links to preview (bare, <url> or [text](url)), in order,
  // without duplicates, at most MAX_PREVIEWS links.
  function extractLinks(text) {
    var src = stripCode(text);
    var images = [], links = [], seen = {};
    var md = /(!?)\[[^\]\n]*\]\(\s*<?(https?:\/\/[^\s)>]+)>?(?:\s+"[^"]*")?\s*\)/g;
    var m;
    while ((m = md.exec(src))) {
      var u = normalize(m[2]);
      if (!u) continue;
      if (m[1]) {
        if (images.indexOf(u) < 0) images.push(u);
      } else if (!seen[u]) {
        seen[u] = true;
        links.push({ at: m.index, url: u });
      }
    }
    var rest = src.replace(md, function (all) { return " ".repeat(all.length); });
    var bare = /https?:\/\/[^\s<>"'`\]]+/g;
    while ((m = bare.exec(rest))) {
      var b = normalize(trimURL(m[0]));
      if (b && !seen[b]) {
        seen[b] = true;
        links.push({ at: m.index, url: b });
      }
    }
    links.sort(function (a, b) { return a.at - b.at; });
    return {
      images: images,
      links: links.map(function (l) { return l.url; }).filter(function (u) { return images.indexOf(u) < 0; }).slice(0, MAX_PREVIEWS),
    };
  }

  // Attachment types shown inline. The type is the sender's claim, so only
  // formats a browser renders as pixels or sound are listed: SVG, HTML and
  // anything else stay a download and can never run script here.
  var INLINE_TYPES = {
    image: /^image\/(png|jpeg|gif|webp|avif|bmp)$/,
    video: /^video\/(mp4|webm|ogg|quicktime)$/,
    audio: /^audio\/(mpeg|mp3|mp4|x-m4a|aac|ogg|opus|wav|x-wav|wave|webm|flac|x-flac)$/,
  };

  // attachmentKind says how an attachment of type mime is shown: "image",
  // "video", "audio", or "" for a plain download.
  function attachmentKind(mime) {
    var m = String(mime || "").toLowerCase().split(";")[0].trim();
    for (var k in INLINE_TYPES) if (INLINE_TYPES[k].test(m)) return k;
    return "";
  }

  return {
    MAX_PREVIEWS: MAX_PREVIEWS,
    attachmentKind: attachmentKind,
    normalize: normalize,
    youtube: youtube,
    embedURL: embedURL,
    extractLinks: extractLinks,
  };
});

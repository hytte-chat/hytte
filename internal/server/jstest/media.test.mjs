import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const Media = require("../static/js/media.js");

test("youtube links", () => {
  const cases = [
    ["https://www.youtube.com/watch?v=dQw4w9WgXcQ", { id: "dQw4w9WgXcQ", list: "", start: 0 }],
    ["https://youtu.be/dQw4w9WgXcQ?t=1h2m3s", { id: "dQw4w9WgXcQ", list: "", start: 3723 }],
    ["https://m.youtube.com/watch?v=dQw4w9WgXcQ&start=42", { id: "dQw4w9WgXcQ", list: "", start: 42 }],
    ["https://www.youtube.com/shorts/dQw4w9WgXcQ", { id: "dQw4w9WgXcQ", list: "", start: 0 }],
    ["https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=PL123abc", { id: "dQw4w9WgXcQ", list: "PL123abc", start: 0 }],
    ["https://www.youtube.com/playlist?list=PLabc123", { id: "", list: "PLabc123", start: 0 }],
    ["https://www.youtube.com/watch?v=tooShort", null],
    ["https://youtube.evil.com/watch?v=dQw4w9WgXcQ", null],
    ["javascript:alert(1)", null],
  ];
  for (const [url, want] of cases) assert.deepEqual(Media.youtube(url), want, url);
  assert.equal(Media.embedURL({ id: "dQw4w9WgXcQ", list: "", start: 90 }),
    "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?autoplay=1&rel=0&start=90");
  assert.equal(Media.embedURL({ id: "", list: "PLabc", start: 0 }),
    "https://www.youtube-nocookie.com/embed/videoseries?list=PLabc&autoplay=1&rel=0");
});

test("links outside code, images separately", () => {
  const text = [
    "look https://example.com/a, and (see https://en.wikipedia.org/wiki/Go_(game)).",
    "[docs](https://go.dev/doc/) and <https://bsky.app/profile/x/post/1>",
    "![cat](https://cdn.example/cat.png) again https://example.com/a",
    "`https://inline.code/` and",
    "```",
    "https://fenced.code/",
    "```",
    "https://example.com/fourth",
  ].join("\n");
  const r = Media.extractLinks(text);
  assert.deepEqual(r.images, ["https://cdn.example/cat.png"]);
  assert.deepEqual(r.links, [
    "https://example.com/a",
    "https://en.wikipedia.org/wiki/Go_(game)",
    "https://go.dev/doc/",
  ]);
  assert.deepEqual(Media.extractLinks("no links here").links, []);
  assert.deepEqual(Media.extractLinks("ftp://x.example/ javascript:alert(1)").links, []);
});

test("attachmentKind: only playable/raster types render inline", () => {
  const k = Media.attachmentKind;
  assert.equal(k("image/png"), "image");
  assert.equal(k("video/mp4"), "video");
  assert.equal(k("VIDEO/WebM; codecs=vp9"), "video");
  assert.equal(k("audio/mpeg"), "audio");
  assert.equal(k("audio/x-m4a"), "audio");
  for (const bad of ["image/svg+xml", "text/html", "video/x-evil", "application/pdf", "", undefined, "audio/mpeg\nx", "javascript:alert(1)"]) {
    assert.equal(k(bad), "", String(bad));
  }
});

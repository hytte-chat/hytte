import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const Refs = require("../static/js/refs.js");

test("buildPermalink creates canonical fragment URLs", () => {
  assert.equal(Refs.buildPermalink("https://chat.example.com", 3, 42, 0), "https://chat.example.com/#c/3/m/42");
  assert.equal(Refs.buildPermalink("https://chat.example.com/", 3, 99, 42), "https://chat.example.com/#c/3/t/42/m/99");
  assert.equal(Refs.buildPermalink("https://chat.example.com", 0, 42, 0), "");
});

test("parsePermalink enforces same-origin and valid structure", () => {
  const origin = "https://chat.example.com";
  assert.deepEqual(Refs.parsePermalink("https://chat.example.com/#c/1/m/123", origin), {
    channel: 1, parent: 0, id: 123, url: "https://chat.example.com/#c/1/m/123",
  });
  assert.deepEqual(Refs.parsePermalink("https://chat.example.com/#/c/2/t/10/m/55", origin), {
    channel: 2, parent: 10, id: 55, url: "https://chat.example.com/#/c/2/t/10/m/55",
  });
  assert.deepEqual(Refs.parsePermalink("#c/4/m/8", origin), {
    channel: 4, parent: 0, id: 8, url: "#c/4/m/8",
  });
  // Foreign origin, wrong path, or invalid IDs are rejected.
  assert.equal(Refs.parsePermalink("https://evil.example.com/#c/1/m/123", origin), null);
  assert.equal(Refs.parsePermalink("https://chat.example.com/other/#c/1/m/123", origin), null);
  assert.equal(Refs.parsePermalink("https://chat.example.com/#c/0/m/123", origin), null);
  assert.equal(Refs.parsePermalink("javascript:alert(1)", origin), null);
});

test("extractPermalinks ignores code blocks, deduplicates, and caps at MAX_REFS", () => {
  const origin = "https://chat.example.com";
  const text = [
    "See https://chat.example.com/#c/1/m/10, and [this reply](https://chat.example.com/#c/1/t/10/m/11).",
    "Duplicate https://chat.example.com/#c/1/m/10 and foreign https://other.test/#c/1/m/12.",
    "`https://chat.example.com/#c/1/m/99`",
    "```",
    "https://chat.example.com/#c/1/m/100",
    "```",
    "https://chat.example.com/#c/2/m/20 https://chat.example.com/#c/2/m/21 https://chat.example.com/#c/2/m/22",
  ].join("\n");
  const refs = Refs.extractPermalinks(text, origin);
  assert.deepEqual(refs.map((r) => ({ c: r.channel, p: r.parent, id: r.id })), [
    { c: 1, p: 10, id: 11 },
    { c: 1, p: 0, id: 10 },
    { c: 2, p: 0, id: 20 },
    { c: 2, p: 0, id: 21 },
  ]);
  assert.equal(refs.length, Refs.MAX_REFS);
});

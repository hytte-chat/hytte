import test from "node:test";
import assert from "node:assert/strict";
import sessions from "../static/js/sessions.js";

test("parseUA identifies common desktop and mobile browsers", () => {
  assert.equal(
    sessions.parseUA("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"),
    "Chrome on macOS",
  );
  assert.equal(
    sessions.parseUA("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36 Edg/126.0.0.0"),
    "Edge on Windows",
  );
  assert.equal(
    sessions.parseUA("Mozilla/5.0 (X11; Linux x86_64; rv:127.0) Gecko/20100101 Firefox/127.0"),
    "Firefox on Linux",
  );
  assert.equal(
    sessions.parseUA("Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1"),
    "Safari on iOS",
  );
  assert.equal(
    sessions.parseUA("Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/126.0.0.0 Mobile Safari/537.36"),
    "Chrome on Android",
  );
  assert.equal(sessions.parseUA(""), "Unknown device");
});

test("fmtRetention formats retention presets cleanly", () => {
  assert.equal(sessions.fmtRetention(0), "");
  assert.equal(sessions.fmtRetention(3600), "1h");
  assert.equal(sessions.fmtRetention(86400), "24h");
  assert.equal(sessions.fmtRetention(7 * 86400), "7d");
  assert.equal(sessions.fmtRetention(30 * 86400), "30d");
  assert.equal(sessions.fmtRetention(90 * 86400), "90d");
});

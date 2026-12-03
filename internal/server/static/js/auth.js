// Login, registration and account setup. The password stays in this page:
// it derives the auth key the server checks and the key that unlocks the
// user's private keys (see e2e.js).
(function () {
"use strict";

var MIN_PASSWORD = 10;

function $(id) { return document.getElementById(id); }

function showError(msg) {
  var el = $("auth-error");
  el.textContent = msg;
  el.hidden = !msg;
}

function busy(form, on, label) {
  var btn = form.querySelector('button[type="submit"]');
  if (!btn) return;
  if (on) {
    btn.dataset.label = btn.textContent;
    btn.textContent = label || "Working…";
  } else if (btn.dataset.label) {
    btn.textContent = btn.dataset.label;
  }
  btn.disabled = on;
  Array.prototype.forEach.call(form.elements, function (el) { if (el !== btn) el.disabled = on; });
}

function post(url, body, csrf) {
  var headers = { "Content-Type": "application/json" };
  if (csrf) headers["X-CSRF-Token"] = csrf;
  return fetch(url, { method: "POST", headers: headers, body: JSON.stringify(body), credentials: "same-origin" })
    .then(function (r) {
      if (r.status === 204) return null;
      return r.json().catch(function () { return {}; }).then(function (data) {
        if (!r.ok) throw new Error(data.error || "HTTP " + r.status);
        return data;
      });
    });
}

function checkPasswords(form) {
  var pw = form.password.value;
  if (pw.length < MIN_PASSWORD) throw new Error("Use a password of at least " + MIN_PASSWORD + " characters");
  if (form.password2 && pw !== form.password2.value) throw new Error("The passwords don't match");
  return pw;
}

// keep stores the unlocked identity on this device (or in memory only).
function keep(username, keys, priv, form) {
  return E2E.importIdentity(priv).then(function (k) {
    return Keystore.save(username, keys.keyId, k, !form.public.checked);
  });
}

function enter() { location.replace("/"); }

// ── Login ───────────────────────────────────────────────────────────────────

function login(form) {
  var username = form.username.value.trim();
  var password = form.password.value;
  var acc;
  return post("/auth/prelogin", { username: username })
    .then(function (p) { return E2E.deriveAccount(password, p.salt, p.kdf); })
    .then(function (a) {
      acc = a;
      return post("/auth/login", { username: username, auth: a.auth });
    })
    .then(function (keys) {
      return E2E.unwrapBundle(acc.wrapKey, keys.bundle, username).then(function (priv) {
        return keep(username, keys, priv, form);
      });
    })
    .then(enter);
}

// ── Registration ────────────────────────────────────────────────────────────

function register(form) {
  var username = form.username.value.trim();
  var password = checkPasswords(form);
  var identity;
  return E2E.generateIdentity()
    .then(function (id) {
      identity = id;
      return E2E.accountFor(username, password, id);
    })
    .then(function (acc) { return post("/auth/register", Object.assign({ username: username }, acc)); })
    .then(function (keys) {
      return keep(username, keys, identity.priv, form).then(function () {
        return offerRecovery(username, identity.priv, keys.csrf);
      });
    });
}

// ── Setup link (new account from --create-user, or a password reset) ───────

function setupToken() { return decodeURIComponent(location.hash.replace(/^#/, "")); }

function initSetup(form) {
  var token = setupToken();
  if (!token) {
    showError("This setup link is incomplete: open the full link you were given.");
    return;
  }
  post("/auth/setup/info", { token: token }).then(function (info) {
    form.dataset.username = info.username;
    $("setup-user").textContent = info.username;
    if (info.hasKeys) {
      $("setup-intro").textContent = "Choose a new password. It never leaves this browser: it unlocks your encryption keys.";
    }
    if (info.recovery) {
      form.dataset.recovery = info.recovery;
      $("setup-recovery-field").hidden = false;
    }
    form.hidden = false;
    form.password.focus();
  }).catch(function (err) { showError(err.message); });
}

function setup(form) {
  var token = setupToken();
  var username = form.dataset.username;
  var password = checkPasswords(form);
  var rk = form.recovery ? form.recovery.value.trim() : "";
  var restored = !!(rk && form.dataset.recovery);
  var identity;
  var ready = restored
    ? E2E.recoveryWrapKey(rk)
        .then(function (wk) { return E2E.unwrapBundle(wk, form.dataset.recovery, username); })
        .catch(function () { throw new Error("That recovery key doesn't fit this account"); })
        .then(function (priv) {
          return E2E.publicOf(priv).then(function (pub) {
            return { priv: priv, pubDH: pub.pubDH, pubSign: pub.pubSign };
          });
        })
    : E2E.generateIdentity();
  return ready
    .then(function (id) {
      identity = id;
      return E2E.accountFor(username, password, id);
    })
    .then(function (acc) { return post("/auth/setup", Object.assign({ token: token }, acc)); })
    .then(function (keys) {
      return keep(username, keys, identity.priv, form).then(function () {
        // Restored keys keep their recovery key; new keys need a new one.
        return restored ? enter() : offerRecovery(username, identity.priv, keys.csrf);
      });
    });
}

// ── Recovery key ────────────────────────────────────────────────────────────

function offerRecovery(username, priv, csrf) {
  var rk = E2E.newRecoveryKey();
  return E2E.recoveryWrapKey(rk)
    .then(function (wk) { return E2E.wrapBundle(wk, priv, username); })
    .then(function (bundle) {
      document.querySelectorAll(".auth-form").forEach(function (f) { f.hidden = true; });
      showError("");
      var step = $("recovery-step");
      step.hidden = false;
      $("recovery-key").textContent = rk;
      $("recovery-copy").onclick = function () {
        navigator.clipboard.writeText(rk).then(function () { $("recovery-copy").textContent = "Copied"; });
      };
      $("recovery-download").onclick = function () {
        var text = "hytte recovery key for " + username + " on " + location.host + "\n\n" + rk +
          "\n\nKeep it secret. With it and a setup link from your admin you can get back into your encrypted conversations.\n";
        var a = document.createElement("a");
        a.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
        a.download = "hytte-recovery-key-" + username + ".txt";
        a.click();
        setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
      };
      $("recovery-saved").onchange = function (e) { $("recovery-done").disabled = !e.target.checked; };
      $("recovery-done").onclick = function () {
        $("recovery-done").disabled = true;
        post("/auth/recovery", { bundle: bundle }, csrf).then(enter, function (err) {
          showError("Saving the recovery key failed: " + err.message);
          $("recovery-done").disabled = false;
        });
      };
      $("recovery-skip").onclick = function (e) {
        e.preventDefault();
        if (confirm("Without a recovery key, a forgotten password means losing access to your encrypted messages. " +
                    "You can create one later in the menu under \"Recovery key\". Skip for now?")) enter();
      };
    });
}

// ── Wiring ──────────────────────────────────────────────────────────────────

function bind(id, fn, label) {
  var form = $(id);
  if (!form) return null;
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    showError("");
    var p;
    try { p = fn(form); } catch (err) { showError(err.message); return; }
    busy(form, true, label);
    p.catch(function (err) {
      showError(err.message || "Something went wrong");
      busy(form, false);
    });
  });
  return form;
}

if (!E2E.supported || !window.isSecureContext) {
  showError("hytte encrypts everything in your browser, which needs a secure connection: open it via https:// or on localhost.");
  document.querySelectorAll(".auth-form").forEach(function (f) { f.hidden = true; });
  return;
}

bind("login-form", login, "Unlocking…");
bind("register-form", register, "Creating your keys…");
var setupForm = bind("setup-form", setup, "Setting up…");
if (setupForm) initSetup(setupForm);
})();

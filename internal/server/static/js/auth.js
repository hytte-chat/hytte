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
    .then(function (res) {
      // With two-factor authentication on, the wrapped keys come only after
      // the second step; the password-derived key stays in this page.
      if (res && res.mfaRequired) return secondFactor(res).then(function (keys) { return finish(keys); });
      return finish(res);
    });

  function finish(keys) {
    return E2E.unwrapBundle(acc.wrapKey, keys.bundle, username).then(function (priv) {
      return keep(username, keys, priv, form);
    }).then(enter);
  }
}

// secondFactor shows the code / security key step and resolves with the
// login answer (wrapped keys) once one of them succeeds.
function secondFactor(ticket) {
  var step = $("mfa-step");
  document.querySelectorAll(".auth-form").forEach(function (f) { f.hidden = true; });
  step.hidden = false;
  showError("");
  var useKey = $("mfa-webauthn");
  useKey.hidden = !(ticket.webauthn && window.WA && WA.supported());
  if (!ticket.totp) {
    $("mfa-hint").textContent = ticket.webauthn
      ? "Use your security key or passkey. Lost it? Enter one of your backup codes instead."
      : "Enter one of your backup codes.";
    $("mfa-code-label").textContent = "Backup code";
  } else if (ticket.recovery) {
    $("mfa-hint").textContent = "Enter the 6-digit code from your authenticator app, or one of your backup codes.";
  }
  if (!ticket.totp && !ticket.recovery) $("mfa-code-field").hidden = $("mfa-submit").hidden = true;
  step.code.focus();

  return new Promise(function (resolve) {
    var running = false;
    var attempt = function (p, btn, label) {
      if (running) return;
      running = true;
      showError("");
      busy(step, true, label);
      p.then(resolve, function (err) {
        showError(err.message || "Verification failed");
        busy(step, false);
        if (btn) btn.disabled = false;
        running = false;
        step.code.value = "";
        if (/expired|enter your password again/.test(err.message || "")) setTimeout(function () { location.reload(); }, 1500);
      });
    };
    step.onsubmit = function (e) {
      e.preventDefault();
      var code = step.code.value.trim();
      if (!code) return;
      attempt(post("/auth/login/totp", { mfaToken: ticket.mfaToken, code: code }), null, "Verifying…");
    };
    useKey.onclick = function () {
      attempt(post("/auth/login/webauthn/begin", { mfaToken: ticket.mfaToken }).then(function (b) {
        return WA.get(b.options).catch(function (err) { throw WA.friendly(err); }).then(function (r) {
          return post("/auth/login/webauthn/finish?cid=" + encodeURIComponent(b.challengeId), r.json);
        });
      }), useKey, "Waiting for your key…");
    };
    if (!ticket.totp && !ticket.recovery && !useKey.hidden) useKey.click();
  });
}

// ── Passkey sign-in (no password) ──────────────────────────────────────────

// passkeyLogin signs in with a discoverable passkey. Its PRF output unlocks
// the copy of the private keys wrapped for it; without PRF the keys must
// already be on this device, or the app asks for the password once.
function passkeyLogin(form) {
  return post("/auth/passkey/begin", {}).then(function (b) {
    return WA.get(b.options).catch(function (err) { throw WA.friendly(err); }).then(function (r) {
      return post("/auth/passkey/finish?cid=" + encodeURIComponent(b.challengeId), r.json).then(function (res) {
        if (!r.prf || !res.prfBundle) return enter();
        return E2E.prfWrapKey(r.prf)
          .then(function (wk) { return E2E.unwrapBundle(wk, res.prfBundle, res.username); })
          .then(function (priv) { return keep(res.username, res, priv, form); })
          .catch(function () { /* the app asks for the password */ })
          .then(enter);
      });
    });
  });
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

var setupTok = "";
function setupToken() { return setupTok; }

function initSetup(form) {
  setupTok = decodeURIComponent(location.hash.replace(/^#/, ""));
  if (location.hash) {
    // I-5: remove the one-time setup token from the address bar and history.
    history.replaceState(null, "", location.pathname + location.search);
  }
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
      var accP = E2E.accountFor(username, password, id);
      if (!restored) return accP;
      return Promise.all([accP, E2E.signSetupPoP(id.priv.sign, token)]).then(function (r) {
        r[0].setupPop = r[1];
        return r[0];
      });
    })
    .then(function (acc) { return post("/auth/setup", Object.assign({ token: token }, acc)); })
    .then(function (res) {
      if (res && res.mfaRequired) return secondFactor(res);
      return res;
    })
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

// ── Email verification (/auth/verify-email#<token>) ────────────────────────

function initVerifyEmail(step) {
  var tok = decodeURIComponent(location.hash.replace(/^#/, ""));
  if (location.hash) {
    history.replaceState(null, "", location.pathname + location.search);
  }
  var title = $("verify-email-title");
  var text = $("verify-email-text");
  var openBtn = $("verify-email-open");
  if (!tok) {
    title.textContent = "Verification link incomplete";
    text.textContent = "";
    showError("Open the full verification link from your email.");
    openBtn.hidden = false;
    return;
  }
  post("/auth/verify-email", { token: tok }).then(function (res) {
    showError("");
    title.textContent = "Email verified";
    text.textContent = res.email + " is now verified for @" + res.username + ".";
    openBtn.hidden = false;
  }).catch(function (err) {
    title.textContent = "Verification failed";
    text.textContent = "";
    showError(err.message || "This verification link is invalid or has expired.");
    openBtn.hidden = false;
  });
}

var verifyStep = $("verify-email-step");
if (verifyStep) {
  initVerifyEmail(verifyStep);
  return;
}

if (!E2E.supported || !window.isSecureContext) {
  showError("hytte encrypts everything in your browser, which needs a secure connection: open it via https:// or on localhost.");
  document.querySelectorAll(".auth-form").forEach(function (f) { f.hidden = true; });
  return;
}

// M-1: single sign-on passed, but this account has its own 2FA. The SSO
// callback left the MFA challenge in an HttpOnly cookie; fetch it and ask for
// the second factor like after a password. The app unlocks the keys after.
if (/(?:^|[?&])sso_mfa=1(?:&|$)/.test(location.search)) {
  history.replaceState(null, "", location.pathname);
  post("/auth/oidc/mfa", {})
    .then(function (res) { return secondFactor(res); })
    .then(enter)
    .catch(function (err) { showError(err.message || "Single sign-on failed"); });
}

var loginForm = bind("login-form", login, "Unlocking…");
var pk = $("passkey-login");
if (pk && loginForm) {
  if (!window.WA || !WA.supported()) {
    pk.hidden = true;
  } else {
    pk.addEventListener("click", function () {
      showError("");
      busy(loginForm, true, "Unlocking…");
      pk.disabled = true;
      passkeyLogin(loginForm).catch(function (err) {
        showError(err.message || "Passkey sign-in failed");
        busy(loginForm, false);
        pk.disabled = false;
      });
    });
  }
}
bind("register-form", register, "Creating your keys…");
var inviteForm = bind("invite-form", registerInvite, "Creating your keys…");
if (inviteForm) initInvite(inviteForm);
var setupForm = bind("setup-form", setup, "Setting up…");
if (setupForm) initSetup(setupForm);

var inviteToken = "";
function initInvite(form) {
  inviteToken = decodeURIComponent(location.hash.replace(/^#/, ""));
  if (location.hash) history.replaceState(null, "", location.pathname + location.search);
  if (!inviteToken) {
    showError("This invite link is incomplete.");
    return;
  }
  post("/auth/invite/info", { token: inviteToken }).then(function (info) {
    if (info && info.label) {
      $("invite-intro").textContent = "Invited via \"" + info.label + "\". Your password never leaves this browser: it unlocks your encryption keys.";
    }
    form.hidden = false;
    form.username.focus();
  }).catch(function (err) {
    showError(err.message || "This invite link is invalid or has expired.");
  });
}

function registerInvite(form) {
  var username = form.username.value.trim();
  var password = checkPasswords(form);
  var made;
  return E2E.generateIdentity()
    .then(function (id) { return E2E.accountFor(username, password, id); })
    .then(function (m) {
      made = m;
      return post("/auth/invite/register", Object.assign({ token: inviteToken, username: username }, m.account));
    })
    .then(function (keys) {
      return keep(username, keys, made.priv, form).then(function () {
        return offerRecovery(username, made.priv, keys.csrf);
      });
    });
}

// The installable app's service worker (app shell, offline page, push).
if ("serviceWorker" in navigator && window.isSecureContext) {
  navigator.serviceWorker.register("/sw.js").catch(function () {});
}
})();

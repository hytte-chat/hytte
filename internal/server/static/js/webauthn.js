// WebAuthn glue between the server (go-webauthn, base64url JSON) and the
// browser API. The PRF output a passkey returns is a secret that unlocks the
// user's encryption keys: it is handed to the caller and never sent to the
// server (clientExtensionResults are stripped of it).
(function (root) {
"use strict";

function b64u(buf) {
  var b = new Uint8Array(buf), s = "";
  for (var i = 0; i < b.length; i++) s += String.fromCharCode(b[i]);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function unb64u(str) {
  var s = String(str).replace(/-/g, "+").replace(/_/g, "/");
  while (s.length % 4) s += "=";
  var bin = atob(s), out = new Uint8Array(bin.length);
  for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function creds(list) {
  return (list || []).map(function (c) {
    var d = { type: c.type || "public-key", id: unb64u(c.id) };
    if (c.transports) d.transports = c.transports;
    return d;
  });
}

function prfInput(ext) {
  if (!ext || !ext.prf || !ext.prf.eval) return null;
  var e = { first: unb64u(ext.prf.eval.first) };
  if (ext.prf.eval.second) e.second = unb64u(ext.prf.eval.second);
  return { eval: e };
}

// extensions decodes the server's extension inputs (PRF salts are base64url).
function extensions(ext) {
  if (!ext) return undefined;
  var out = {};
  Object.keys(ext).forEach(function (k) { if (k !== "prf") out[k] = ext[k]; });
  var prf = prfInput(ext);
  if (prf) out.prf = prf;
  return out;
}

function creationOptions(o) {
  var pk = o.publicKey || o;
  var opts = Object.assign({}, pk, {
    challenge: unb64u(pk.challenge),
    user: Object.assign({}, pk.user, { id: unb64u(pk.user.id) }),
    excludeCredentials: creds(pk.excludeCredentials),
    extensions: extensions(pk.extensions),
  });
  return { publicKey: opts };
}

function requestOptions(o) {
  var pk = o.publicKey || o;
  var opts = Object.assign({}, pk, {
    challenge: unb64u(pk.challenge),
    allowCredentials: creds(pk.allowCredentials),
    extensions: extensions(pk.extensions),
  });
  if (!opts.allowCredentials.length) delete opts.allowCredentials;
  return { publicKey: opts };
}

// splitExtensions returns the extension results without PRF (for the
// server) and the PRF output (for this browser only).
function splitExtensions(cred) {
  var r = cred.getClientExtensionResults ? cred.getClientExtensionResults() : {};
  var pub = {};
  Object.keys(r || {}).forEach(function (k) { if (k !== "prf") pub[k] = r[k]; });
  var prf = r && r.prf;
  return {
    pub: pub,
    prfEnabled: !!(prf && (prf.enabled || prf.results)),
    prf: prf && prf.results && prf.results.first ? new Uint8Array(prf.results.first) : null,
  };
}

function supported() {
  return !!(root.PublicKeyCredential && root.navigator && root.navigator.credentials);
}

// create registers a credential: { json, prf, prfEnabled, id }.
function create(options) {
  return navigator.credentials.create(creationOptions(options)).then(function (c) {
    if (!c) throw new Error("No credential was created");
    var ext = splitExtensions(c);
    var resp = c.response;
    var json = {
      id: c.id,
      rawId: b64u(c.rawId),
      type: c.type,
      authenticatorAttachment: c.authenticatorAttachment || undefined,
      response: {
        clientDataJSON: b64u(resp.clientDataJSON),
        attestationObject: b64u(resp.attestationObject),
        transports: resp.getTransports ? resp.getTransports() : undefined,
      },
      clientExtensionResults: ext.pub,
    };
    return { json: json, prf: ext.prf, prfEnabled: ext.prfEnabled, id: c.id };
  });
}

// get runs an assertion: { json, prf, id }.
function get(options) {
  return navigator.credentials.get(requestOptions(options)).then(function (c) {
    if (!c) throw new Error("No credential was used");
    var ext = splitExtensions(c);
    var resp = c.response;
    var json = {
      id: c.id,
      rawId: b64u(c.rawId),
      type: c.type,
      authenticatorAttachment: c.authenticatorAttachment || undefined,
      response: {
        clientDataJSON: b64u(resp.clientDataJSON),
        authenticatorData: b64u(resp.authenticatorData),
        signature: b64u(resp.signature),
        userHandle: resp.userHandle ? b64u(resp.userHandle) : undefined,
      },
      clientExtensionResults: ext.pub,
    };
    return { json: json, prf: ext.prf, id: c.id };
  });
}

// prfFor asks a just-registered credential for its PRF output with a local
// challenge (some security keys only evaluate PRF during an assertion).
function prfFor(credentialId, salt) {
  return navigator.credentials.get({
    publicKey: {
      challenge: root.crypto.getRandomValues(new Uint8Array(32)),
      allowCredentials: [{ type: "public-key", id: unb64u(credentialId) }],
      userVerification: "preferred",
      extensions: { prf: { eval: { first: unb64u(salt) } } },
    },
  }).then(function (c) { return c ? splitExtensions(c).prf : null; });
}

// friendly turns WebAuthn exceptions into something a person can act on.
function friendly(err) {
  var n = err && err.name;
  if (n === "NotAllowedError") return new Error("Cancelled or timed out");
  if (n === "InvalidStateError") return new Error("This key is already registered");
  if (n === "SecurityError") return new Error("Passkeys need the server's stable address (https:// on its domain, or localhost)");
  return err instanceof Error ? err : new Error(String(err));
}

root.WA = { supported: supported, create: create, get: get, prfFor: prfFor, friendly: friendly, b64u: b64u, unb64u: unb64u };
})(typeof globalThis !== "undefined" ? globalThis : this);

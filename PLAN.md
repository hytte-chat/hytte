# hytte Roadmap & Implementation Plan

This document outlines the next major evolution of **hytte** beyond v1.0.6. Every addition is designed to preserve hytte's core principles:

- **Always-on end-to-end encryption** — the server never sees message plaintext, reactions, poll questions, search queries, or file contents.
- **Single static Go binary (`CGO_ENABLED=0`)** — pure-Go SQLite, embedded web UI, zero mandatory external services.
- **Strict security posture** — strict CSP (no inline scripts/styles), DOMPurify allowlist, CSRF protection, step-up auth for sensitive admin actions, and audit logging.
- **Small-team craft ("a warm little cabin")** — fast, calm, low-friction UX over enterprise bloat.

## Current Progress

| Phase | Target | Scope | Status |
|---|---|---|---|
| **Phase 1** | `v1.1` | Permalinks & jump marks, pins, bookmarks, Activity inbox, Quick Switcher, encrypted drafts | ✅ Completed |
| **Phase 2** | `v1.2` | Encrypted polls (+ custom expiry picker), custom statuses (+ custom emoji & custom expiry picker), DND / quiet hours, custom server emoji | ✅ Completed |
| **Phase 3** | `v1.3` | Active sessions & revocation, OIDC/SSO (verified live with Keycloak), per-channel retention, branding, reusable invite links, admin storage dashboard | ✅ Completed |
| **Phase 4** | `v1.4` | Hot SQLite backups & restore, `/healthz` & optional `/metrics`, offline PWA cache & send queue | ✅ Completed |
| **Phase 5** | `v1.5` | Shared Go E2E SDK (`pkg/e2e`, `pkg/client`), bot accounts, `hytte-bot` & `hytte-tui` (separate repos) | ✅ Completed |
| **Phase 6** | `v1.1` | Audio & Video Huddles (WebRTC P2P + optional single-binary TURN) | ✅ Completed |
| **Phase 7** | `v1.1` | Admin UI Backup & Restore, shared `pkg/update` (`--update` for `hytte-tui` & `hytte-bot`), multi-device & huddle session hardening, Disposable Rooms | ✅ Completed |

---

## Architecture Notes & Key Decisions

### 1. Frontend Modularization (Zero Build Step)
New features live in focused, self-contained vanilla JS modules loaded via `<script>` (preserving the zero-build, strict-CSP architecture):
- `refs.js` ✅ — message permalinks, jump marks & inline reference cards
- `drafts.js` ✅ — device-local encrypted draft persistence in IndexedDB
- `switcher.js` ✅ — unified `Cmd/Ctrl+K` quick switcher
- `polls.js` ✅ — encrypted poll composer, renderer & live tallies
- `sessions.js` ✅ — User-Agent parser & retention formatting helpers
- `outbox.js` ✅ — offline IndexedDB cache & send queue (Phase 4)
- `huddle.js` ✅ — WebRTC audio/video/screen-share manager & UI (Phase 6)
- `room.js` ✅ — Disposable zero-storage blind-relay E2E rooms (`/room`, Phase 7)

### 2. Separate Client Repositories with Shared `pkg/e2e` & `pkg/client`
**Finalized structure:**
1. **Shared Go E2E & Client SDK (`pkg/e2e` and `pkg/client`) inside `hyttechat.com/hytte`:**
   - Implements hytte's exact crypto primitives in pure Go (`Argon2id`, `HKDF-SHA256`, `X25519`, `Ed25519`, `AES-256-GCM`, `E2:` v3 envelopes, HMAC tags, encrypted file upload/download) plus the HTTP/WebSocket protocol.
   - Tested against golden JSON fixtures shared with `internal/server/static/js/e2e.js` so Go and browser clients are guaranteed byte-for-byte compatible on every PR.
2. **`hytte-bot` → Separate repository (`hytte-chat/hytte-bot`):**
   - Imports `hyttechat.com/hytte/pkg/client` and `hyttechat.com/hytte/pkg/e2e`.
   - Keeps webhook bridge adapters, templates, and bot CLI tooling isolated from core server releases while staying 100% E2E-compatible via the SDK.
3. **`hytte-tui` → Separate repository (`hytte-chat/hytte-tui`):**
   - Imports `hyttechat.com/hytte/pkg/client` and `hyttechat.com/hytte/pkg/e2e`.
   - Keeps heavy terminal UI dependencies (Bubble Tea, Lip Gloss, Bubbles, Glamour, clipboard, desktop notifications) out of `hytte`'s root `go.mod`, Docker builds, and `go run hyttechat.com/hytte@latest`.

### 3. Database Migrations
Schema is currently at migration `23` (`internal/db/db.go`):
- `16`: `channel_pins`, `bookmarks` (Phase 1)
- `17`–`19`: `polls` & `poll_votes`, user status fields, `custom_emoji` (Phase 2)
- `20`–`23`: session metadata, `oidc_identities`, `channels.retention_seconds`, `invite_links` (Phase 3)
- Next planned migration: `24` (Phase 5 bot accounts & scoped tokens).

---

## Phase 1 — Core Chat UX & Message Ergonomics (`v1.1`) ✅ Completed

High-impact daily workflow upgrades that build directly on existing channels, threads, and `E2:` v3 envelopes.

### 1.1 Message Permalinks & Mattermost-Style Reference / Jump Mark
- **Copy Link action:** Add a "Copy link" button to the message hover toolbar and context menu. Copies a canonical fragment URL:
  - Channel message: `https://<host>/#c/<channelId>/m/<msgId>`
  - Thread reply: `https://<host>/#c/<channelId>/t/<rootId>/m/<msgId>`
  - Using URL fragments (`#...`) ensures the target channel/message ID isn't unnecessarily logged in proxy access logs when shared externally.
- **Deep-link navigation ("Jump to message"):**
  - Server adds a `messageContext` WS handler (`internal/ws/client.go`, `internal/chat/chat.go`) returning a window of messages around `msgId` (e.g. 25 before + target + 25 after, plus thread root if it's a reply), enforcing `ch.HasMember(userID)`.
  - Client switches to the channel (and opens the thread drawer if `parent_id > 0`), scrolls `msgId` into view, and applies a brief highlight animation. Works both on initial page load and in-app clicks.
- **Inline Reference Card (Jump Mark) on paste:**
  - When a user pastes a same-origin hytte permalink into a message (or uses a "Quote / Reference" action), the composer detects the permalink and embeds a compact metadata hint inside the encrypted `E2:` payload (e.g. `refs: [{ c, t, m }]`) alongside the link text.
  - When rendering a message containing a hytte permalink, the viewer's browser fetches the referenced encrypted message via a lightweight `getMessage` WS call (subject to `ch.HasMember(userID)` and rate-limited) and **decrypts it locally** using the viewer's channel key for that message's epoch.
  - Renders a Mattermost-style quoted reference card below the message body:
    - Author avatar + display name, `#channel` (or DM) badge, timestamp, decrypted text preview (truncated, sanitized via DOMPurify) / attachment indicator, and a **"Jump →"** button.
  - **Privacy & failure states:**
    - If the viewer is not a member of the referenced private channel/DM (or the message was deleted), the server returns a uniform `ErrForbidden` / unavailable response and the UI renders a neutral "Referenced message unavailable" card — leaking neither channel existence nor plaintext.
    - If the referenced message is from an older key epoch the viewer doesn't hold, display "Encrypted message (key unavailable)".

### 1.2 Pinned Messages & Personal Bookmarks ("Saved")
- **Schema (migration 16):**
  - `channel_pins (channel_id, message_id, pinned_by, pinned_at, PRIMARY KEY (channel_id, message_id))`
  - `bookmarks (user_id, message_id, created_at, PRIMARY KEY (user_id, message_id))`
- **Backend (`internal/db`, `internal/chat`, `internal/ws`):**
  - WS actions: `pinMessage`, `unpinMessage`, `listPins`, `addBookmark`, `removeBookmark`, `listBookmarks`.
  - Broadcast `channelPins` count/event to channel members on pin/unpin.
  - Optional server setting: who may pin in public channels (everyone vs. admins).
- **Frontend:**
  - Pin & Bookmark buttons in message action bar.
  - Pin count pill in channel header opening a slide-over drawer of decrypted pinned messages with "Jump" and "Unpin" actions.
  - "Saved" item in the left sidebar opening the user's bookmarked messages across all channels (decrypted on device).

### 1.3 Activity / Unreads Inbox
- **Frontend + lightweight backend helper:**
  - Add an **Activity** view at the top of the sidebar showing:
    1. Unread DMs & group DMs
    2. Unread followed threads
    3. Recent `@mentions` and keyword hits (leveraging the client-side encrypted search index / decrypted live events so the server never needs to know mention contents!)
  - Quick "Jump" and "Mark read" / "Mark all read" actions.

### 1.4 Unified Quick Switcher (`Cmd/Ctrl+K`) & Local Encrypted Drafts
- **Quick Switcher (`switcher.js`):**
  - Upgrade `Cmd/Ctrl+K` from focusing the search bar into a keyboard-first command/switcher modal:
    - Fuzzy filter across channels, private channels, DMs, people (to start a DM), and views (Activity, Saved).
    - Prioritizes unread conversations at the top.
    - Pressing `Tab` or typing `? ` transitions seamlessly into full-text on-device message search (`Cmd/Ctrl+F` continues to open message search directly).
- **Local Encrypted Drafts:**
  - Persist unsent composer text (per channel and per thread) in IndexedDB encrypted with the user's device-local storage key (`keystore.js` / `searchstore.js` pattern).
  - Show a subtle pencil/draft indicator next to channels/DMs with unsent text; cleared automatically on send or logout.

---

## Phase 2 — Interactive & Expressive Team Features (`v1.2`) ✅ Completed

*(Includes post-phase polish: custom date/time expiry picker alongside presets for both polls and user statuses, custom server emoji support in statuses via shared floating emoji picker, and native hytte-styled file picker with preview tile for custom emoji uploads.)*

### 2.1 Encrypted Polls
Zero-knowledge polls that reuse hytte's reaction cryptography (`internal/server/static/js/e2e.js` + `internal/db/db.go`).
- **Crypto & Wire Format:**
  - Poll creation sends a standard `E2:` v3 message whose decrypted JSON payload contains:
    ```json
    {
      "text": "Fallback markdown summary",
      "poll": {
        "question": "Lunch spot?",
        "options": [{ "id": "a", "label": "Ramen" }, { "id": "b", "label": "Tacos" }],
        "multi": false,
        "anonymous": false,
        "closesAt": 0
      }
    }
    ```
  - Voting computes `tag = HMAC-SHA256(channelKey[epoch], "hytte/poll/v1|" + messageId + "|" + optionId)` and sends `{ messageId, tag, multi }` to the server.
  - The server groups equal `tag` values and enforces single-choice vs. multi-choice and closed state without learning the question or option labels.
  - For `anonymous: true` polls, the server returns counts per `tag` + whether the requesting user voted for each `tag`, omitting other voters' usernames.
- **Schema (migration 17):**
  - `polls (message_id PRIMARY KEY, channel_id, multi INTEGER, anonymous INTEGER, closes_at INTEGER, closed_at INTEGER)`
  - `poll_votes (message_id, tag, user_id, voted_at, PRIMARY KEY (message_id, tag, user_id))`
- **UX:**
  - `/poll` slash command and "+" composer button opening a clean poll modal.
  - Interactive poll card with click-to-vote, live percentage bars via `pollUpdate` WS events, voter tooltips (for non-anonymous polls), and "Close poll" action for the creator/admin.

### 2.2 Custom Statuses & Do Not Disturb / Quiet Hours
- **Custom Statuses:**
  - Schema (migration 18): `status_emoji`, `status_text` (max 100 chars, bidi-stripped), `status_expires_at` on `users`.
  - WS action `setStatus` broadcasts `userStatus` to connected clients; background cleanup clears expired statuses.
  - Quick presets in user menu ("In a meeting — 1h", "Focusing — 2h", "Out of office", custom emoji + expiry). Displayed subtly beside names in sidebar, DM headers, and profile popovers.
- **DND / Snooze & Quiet Hours:**
  - Extend `notify_settings` JSON (`internal/db/notify.go`) with:
    - `dnd_until` (unix timestamp for temporary snooze: 30m, 1h, 4h, until tomorrow 09:00)
    - `quiet_hours` (`{ enabled, start: "22:00", end: "08:00", tz: "Europe/Berlin" }`)
  - Enforced in both `notify-rules.js` (suppressing desktop notifications & sounds) and `internal/push` (suppressing Web Push wakeups while DND/quiet hours are active).
  - Show a subtle moon/DND indicator on the user's presence dot.

### 2.3 Custom Server Emoji
- **Schema (migration 19):**
  - `custom_emoji (name PRIMARY KEY, content_type, file_name, created_by, created_at)`
- **Backend (`internal/server/emoji.go`):**
  - Admin panel (and optionally all members, controlled by a server setting) can upload PNG, WebP, or animated GIF (max e.g. 256 KiB; static images resized to max 128×128 via `golang.org/x/image`; strict magic-byte MIME verification).
  - Served at `GET /emoji/{name}` behind `requireAuth` with immutable cache headers and `X-Content-Type-Options: nosniff`.
  - Audited in `audit_log`.
- **Frontend:**
  - Merged into `:shortcode:` autocomplete and reaction picker.
  - Rendered safely in messages and reactions as `<img class="custom-emoji" src="/emoji/..." alt=":name:">` with a strict DOMPurify hook allowing only same-origin `/emoji/` URLs.

---

## Phase 3 — Security, Privacy & Admin Control (`v1.3`) ✅ Completed

*(Verified end-to-end against a live Docker Keycloak instance: PKCE `S256` auth flow, JWKS ID token verification, JIT account provisioning, client-side E2E key generation modal, and clean re-provisioning after soft-deleting an account.)*

### 3.1 Active Sessions & Device Management
- **Schema (migration 20):**
  - Extend `sessions` with `id TEXT UNIQUE`, `user_agent TEXT`, `created_at INTEGER`, `last_seen_at INTEGER` (throttled updates e.g. every 5 minutes to avoid SQLite write churn).
- **Backend (`internal/server/auth.go`, `internal/ws/hub.go`):**
  - Tag each `ws.Client` with its `sessionHash` so revoking a single session closes only that device's WebSocket(s) and cascades to its `push_subscriptions`.
  - Endpoints: `GET /auth/sessions`, `POST /auth/sessions/revoke` (single session by `id`), `POST /auth/sessions/revoke-others`.
- **Frontend (`sessions.js`):**
  - Profile → Security → **Active Sessions**: parsed browser/OS label, "This device" badge, created / last seen timestamps, push-enabled badge, individual "Sign out", and "Sign out all other devices".

### 3.2 OIDC / SSO Login (Keycloak, Authentik, Authelia, Pocket ID, etc.)
Standard OpenID Connect **Authorization Code Flow + PKCE (`S256`)** with OIDC Discovery (`/.well-known/openid-configuration`), supporting **Keycloak**, Authentik, Authelia, Pocket ID, Zitadel, Okta, Microsoft Entra ID, and Google Workspace out of the box.

- **Schema (migration 21):**
  - `oidc_identities (issuer TEXT NOT NULL, subject TEXT NOT NULL, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, email TEXT NOT NULL DEFAULT '', linked_at INTEGER NOT NULL, PRIMARY KEY (issuer, subject))`
  - `CREATE INDEX oidc_identities_user ON oidc_identities(user_id);`
- **Configuration (mirrors v1.0.6 SMTP pattern):**
  - Owner-only **Admin → Settings → Single Sign-On (OIDC)** with password step-up, write-only `client_secret` storage in `config`, audit logging, and a built-in **"Test Discovery"** button.
  - Startup defaults via CLI flags & `HYTTE_OIDC_*` env vars (`--oidc-enabled`, `--oidc-issuer`, `--oidc-client-id`, `HYTTE_OIDC_CLIENT_SECRET`, `--oidc-scopes`, `--oidc-button-label`, `--oidc-auto-register`, `--oidc-admin-claim` / `--oidc-admin-value`, `--oidc-trust-idp-mfa`).
- **Auth & Security Flow (`internal/server/oidc.go`):**
  - `GET /auth/oidc/login`: generates cryptographic `state`, `nonce`, and PKCE `code_verifier`, stores a signed/bound short-lived `HttpOnly; SameSite=Lax` cookie (host-only `__Host-` on HTTPS), and redirects to the IdP's `authorization_endpoint`.
  - `GET /auth/oidc/callback`: validates `state`, exchanges code with PKCE verifier, verifies ID token signature against cached/refreshed JWKS (`iss`, `aud`, `exp`, `nonce`, `sub`), enforces `email_verified` if email matching is enabled, and establishes a normal hytte session.
  - Optional role mapping (e.g. Keycloak realm/client roles or `groups` claim → `is_admin`, never touching `is_owner`) and optional "Disable local password login" toggle (gated behind verified owner OIDC login + CLI escape hatch `--allow-local-login`).
  - Existing password users can link/unlink their OIDC account in **Profile → Security** (with password step-up) to preserve their identity keys and history.
- **Zero-Knowledge E2E Key Unlock (preserves "E2E always"):**
  - Because OIDC only proves identity to the server and neither the server nor Keycloak must ever see a user's encryption keys, post-OIDC login unlocks `key_bundle` client-side via:
    1. **Passkey PRF (recommended, one-tap):** User registers a PRF-capable passkey once; subsequent OIDC logins unwrap `key_bundle` in a single biometric/security-key tap with no passphrase to remember.
    2. **Dedicated E2E Unlock Passphrase:** Set on first OIDC login (`Argon2id` → `wrapKey`, never sent to the server; optionally cached in device-local IndexedDB on trusted devices) with standard **Recovery Key** fallback for lost passphrases/devices.

### 3.3 Disappearing Messages / Per-Channel Retention
- **Schema (migration 22):**
  - `ALTER TABLE channels ADD COLUMN retention_seconds INTEGER NOT NULL DEFAULT 0;`
- **Backend:**
  - Channel creator (for private channels/DMs) or admin (for public channels) can set retention (`Off`, `24h`, `7d`, `30d`, `90d`). Broadcasts `channelRetention` event and writes an `audit_log` entry.
  - Background goroutine (runs every 15 minutes) deletes messages older than `now - retention_seconds` (excluding pinned messages if an optional "keep pinned" toggle is enabled), deletes associated `uploads` files from disk, and broadcasts a lightweight `channelPruned` event so open clients purge stale entries from IndexedDB search index too.
- **Frontend:**
  - Clear pill in channel header (e.g. `⏱ 7d retention`) so nobody is surprised when messages expire.

### 3.4 Workspace Branding & Reusable Invite Links
- **Workspace Branding:**
  - Owner-only **Admin → Settings → Branding** (stored in `config` table):
    - Instance name (shown in header, page `<title>`, PWA manifest, and SMTP emails)
    - Custom workspace logo/icon (uploaded & sanitized PNG/SVG-free raster, served at `/brand/logo`)
    - Optional login page welcome message (plain text / safe subset)
- **Reusable Invite Links:**
  - Schema (migration 23): `invite_links (id, token_hash PRIMARY KEY, label, max_uses, use_count, expires_at, created_by, created_at, revoked_at)`.
  - Admin → Users → **Invite Links**: create shareable `/auth/invite#<token>` links with expiry (e.g. 24h / 7d) and optional max-uses cap, view usage count, and revoke at any time.
  - Works seamlessly when `open_registration` is off; each signup atomically increments `use_count` inside a DB transaction.

### 3.5 Admin Storage Dashboard & Maintenance
- **Backend (`internal/server/admin.go`, `internal/db/uploads.go`):**
  - Endpoint `GET /admin/storage` returning:
    - SQLite DB + WAL file sizes
    - Total upload disk usage vs. configurable per-user quota
    - Breakdown by user and by channel (already tracked in `uploads`)
    - Count/size of orphaned files on disk not referenced in `uploads`
  - Action `POST /admin/storage/cleanup` (password step-up + audit log) to remove orphaned files or prune uploads older than N days.
- **Frontend:**
  - New **Storage** tab in the Admin panel with clean usage bars and one-click orphan cleanup.

---

## Phase 4 — Operations, Self-Hosting & Offline Resilience (`v1.4`) ✅ Completed

### 4.1 Built-in Hot Backups & Restore
- **CLI & Runtime (`internal/backup`, `main.go`):**
  - `hytte --backup <output.tar.gz>`: creates a crash-consistent snapshot using SQLite `VACUUM INTO` (safe even while another process is running in WAL mode) + `uploads/` + `avatars/` + `manifest.json` (hytte version, schema version, timestamp, SHA-256 checksums).
  - `hytte --restore <archive.tar.gz>`: verifies manifest & checksums, restores atomically into `--data-dir` with `0700`/`0600` permissions (refusing to overwrite non-empty data dir unless `--force`).
  - Optional automatic scheduled backups via flags/env (`--backup-dir`, `--backup-interval 24h`, `--backup-keep 7`).

### 4.2 Observability (`/healthz` & Optional `/metrics`)
- **`GET /healthz`:**
  - Unauthenticated, minimal `200 OK` (`{"status":"ok"}`) after a fast `SELECT 1` DB ping; `503` if DB is unreachable. Ideal for Docker `HEALTHCHECK`, Kubernetes, systemd, and reverse proxies.
- **Opt-in Prometheus `/metrics`:**
  - Disabled by default; enabled via `--metrics-bind 127.0.0.1:9090` (`HYTTE_METRICS_BIND`) on a separate internal listener so metrics are never accidentally exposed on the public chat port.
  - Exposes: `hytte_ws_connections`, `hytte_active_users`, `hytte_messages_total`, `hytte_uploads_bytes`, `hytte_db_bytes`, `hytte_push_sent_total{status}`, `hytte_http_requests_total`, Go runtime stats. Zero external Prometheus client dependency required (simple text exposition format in ~150 lines of stdlib Go).

### 4.3 Offline-First PWA Cache & Send Queue
- **Encrypted Channel Cache (`outbox.js` + `sw.js`):**
  - Store the last ~50 decrypted messages per visited channel in IndexedDB (encrypted with the same device-local key used by `searchstore.js`), so opening the PWA on a train or flaky mobile connection renders recent history instantly instead of a blank screen.
- **Outgoing Message Queue:**
  - When offline (or WebSocket disconnected), new messages are queued in IndexedDB and displayed optimistically with a "Pending…" indicator plus Retry/Cancel buttons.
  - On WebSocket reconnect, the queue flushes in order — re-encrypting transparently if the channel's key epoch rotated while offline.

---

## Phase 5 — Go E2E SDK, Bot Client (`hytte-bot`) & TUI Client (`hytte-tui`) (`v1.5`) ✅ Completed

### Phase 5 decisions (settled 2026-12-17)
- ✅ Module paths: `hyttechat.com/hytte-bot` and `hyttechat.com/hytte-tui` (vanity, like core).
- ✅ Core dependency during development: committed `replace hyttechat.com/hytte => ../hytte` in each go.mod; swapped for a tagged version at release.
- ✅ TUI key persistence: unwrapped key bundle in the OS keyring (`go-keyring`); without a keyring (headless/SSH), ask for the password on every start. Nothing secret on disk.
- ✅ Bridge adapters in the first release: generic JSON + Go templates, GitHub, GitLab, Forgejo/Gitea, Alertmanager, Grafana (with signature/token verification where supported).
- ✅ Done so far: `pkg/e2e` + golden cross-language vectors; 5.2 bot accounts (migration 24, bearer tokens, Admin → Bots UI, `--create-bot`, channel isolation, tests).
- ✅ `pkg/client`: password+TOTP login / resumable session, bot token auth + `/bot/keys`, WS with reconnect, automatic key creation/rotation/unwrap/sharing (TOFU pins, changed keys excluded), send/reply/edit/react/delete/history/polls/files/DMs. Full-server E2E test (`internal/server/client_e2e_test.go`, race-clean).
- ✅ `hytte-bot` (../hytte-bot): `init` / `send` (files, stdin, threads, @dm, `--wait`) / `bridge` (github, gitlab, forgejo+gitea, alertmanager, grafana, generic+templates; HMAC/token auth, retry de-dup, md-escaping) / `whoami` / `channels` / `export-key` (HYTTE_BOT_KEY for CI). Tests + real-binary smoke test; README, example config, Dockerfile (named build context `hytte`), GoReleaser, CI/release/docker workflows (core checked out alongside).
- ✅ `hytte-tui` (../hytte-tui): Bubble Tea + Lip Gloss + Glamour Nord-themed terminal client; Argon2id password+TOTP sign-in with OS keyring session persistence & expired-session fallback (no secrets on disk); TOFU `FileTrust` safety-number modal (`Ctrl+V`) & changed-key banners; 3-pane layout (sidebar, Markdown/poll/reaction/jump-mark stream, collapsible thread pane, multi-line composer with `:emoji:` & `@mention` completion); vim navigation, `Ctrl+K` fuzzy quick switcher, `Ctrl+F` local AES-GCM encrypted search (`e2e.SelfKey`), encrypted file upload/download, OSC 52 copy-link & jump marks, bell + `beeep` desktop notifications. Race-clean tests, static `CGO_ENABLED=0` build, README/CHANGELOG/LICENSE/GoReleaser/CI+release workflows.
- 🐛 Fixed: `e2e.Attachment` JSON keys now match the browser (`{u,k,n,m,s}`), pinned by `TestPayloadWireShape`.

### 5.1 Shared Go E2E & Client SDK (`pkg/e2e`, `pkg/client`)
- **`pkg/e2e`:**
  - Pure-Go implementation of hytte's cryptography matching `internal/server/static/js/e2e.js`:
    - Account KDF (`Argon2id` → `HKDF` auth key + wrap key)
    - Identity keypair generation & bundle wrap/unwrap (`X25519`, `Ed25519`)
    - Channel key wrapping/unwrapping (`X25519` + `HKDF` + `AES-256-GCM`)
    - `E2:` v3 envelope encrypt/decrypt + Ed25519 signature verification + AAD binding
    - Reaction & poll HMAC tags
    - Encrypted file upload/download
  - **Cross-language conformance tests:** A shared test vector suite run by both `go test ./pkg/e2e` and `node --test internal/server/jstest/e2e.test.mjs` proving Go-encrypted messages decrypt in browsers and vice versa.
- **`pkg/client`:**
  - High-level Go client handling login (password or bot token), WebSocket lifecycle + auto-reconnect, automatic channel key unwrap & key-request fulfilment, sending/editing/reacting/uploading, and event callbacks.

### 5.2 Server-Side Bot Accounts & Scoped Tokens
- **Schema (migration 24):**
  - `ALTER TABLE users ADD COLUMN is_bot INTEGER NOT NULL DEFAULT 0;`
  - `bot_tokens (id, user_id, name, token_hash PRIMARY KEY, created_by, created_at, last_used_at, revoked_at)`
- **Security model:**
  - Bots are real E2E identities with their own `X25519`/`Ed25519` keypairs, created by admins in **Admin → Bots** (or `hytte --create-bot <name>`).
  - Bots authenticate via `Authorization: Bearer hytte_bot_<token>` (cannot access admin endpoints, cannot enroll MFA, and display a clear `BOT` badge in chat).
  - A bot only receives wrapped channel keys for channels it is explicitly added to — preserving full E2E isolation across private channels and DMs.

### 5.3 `hytte-bot` Executable (Separate Repo: `hytte-chat/hytte-bot`)
Standalone CLI & webhook bridge built on top of `hyttechat.com/hytte/pkg/client` and `pkg/e2e`, with its own GoReleaser release pipeline and Docker image:
- **Key management:** `hytte-bot init --server https://chat.example.com --token ...` generates the bot's X25519/Ed25519 identity locally, registers its public keys with the server, and stores the private key securely (`0600` file or env var).
- **One-shot CLI (CI/CD & cron):**
  ```sh
  hytte-bot send --channel deploys "Deployed v2.4.1 to prod ✅"
  hytte-bot send --channel alerts --file report.png "Nightly build failed"
  ```
- **Webhook-to-E2E Bridge daemon (`hytte-bot bridge`):**
  - Listens on localhost/LAN for standard HTTP webhooks (GitHub, GitLab, Prometheus Alertmanager, Grafana, Forgejo, or generic JSON + Go templates), formats them into clean Markdown, **encrypts them end-to-end**, and posts them into mapped hytte channels.
  - Gives teams full CI/ops automation without ever introducing plaintext webhooks on the hytte server.

### 5.4 `hytte-tui` Executable (Separate Repo: `hytte-chat/hytte-tui`)
A fast, keyboard-driven terminal chat client built with Bubble Tea + Lip Gloss + Glamour on top of `hyttechat.com/hytte/pkg/client`:
- **Auth & key unlock:** Password + TOTP login (with OS keyring integration via `go-keyring` or encrypted local config for key persistence), safety-number inspection & verification warnings.
- **Layout:** Nord-inspired theme matching hytte's web palette — sidebar (channels, DMs, unreads, presence), main message pane (syntax-highlighted code blocks, markdown, reactions, polls, jump marks), collapsible thread pane, and multi-line composer with `:emoji:` and `@mention` completion.
- **Features:** Local encrypted search, file upload/download, message copy-link & jump, terminal bell / desktop notifications (`beeep`), and vim-style navigation (`j`/`k`, `Ctrl+K` quick switcher).

---

## Phase 6 — Audio & Video Huddles (WebRTC) (`v2.0`) ✅ Completed

- ✅ Implemented: Ephemeral in-memory huddle registry (`internal/ws/huddle.go`) with member-authorized signaling (`huddleJoin`, `huddleLeave`, `huddleOffer`, `huddleAnswer`, `huddleICE`, `huddleMediaState`), rate limits, bot exclusion, disconnect/channel-leave/channel-removal auto-cleanup, `huddles` snapshot in `hello`, and `hytte_huddles_active`/`hytte_huddle_participants` Prometheus metrics.
- ✅ Implemented: Authenticated `GET /chat/huddle/ice` (`internal/server/huddle.go`), configurable STUN/TURN flags & `HYTTE_*` env vars (including RFC time-limited HMAC-SHA1 TURN REST credentials and static fallback), optional embedded pure-Go `pion/turn/v4` UDP+TCP relay (`internal/turn/turn.go`) with SSRF-safe permission filtering, and `Permissions-Policy` (`camera=(self), microphone=(self), display-capture=(self)`).
- ✅ Implemented: Strict-CSP zero-build WebRTC full-mesh engine (`internal/server/static/js/huddle.js` + `internal/server/jstest/huddle.test.mjs`) with Perfect Negotiation, ICE queuing & restart, audio-first join, pre-join/mid-call device picker & live mic meter, speaker `setSinkId`, mute (`M`), Push-to-Talk (`Space`), camera toggle (stops hardware track), screen share (`getDisplayMedia` + audio), grid + spotlight/filmstrip layout, `AnalyserNode` active-speaker ring, `getStats()` connection quality indicators, live sidebar `🔊 N` badges, and collapsible `#huddle-bar` mini-bar.
- ℹ️ Optional future follow-up: Embedded `pion/webrtc` SFU + SFrame for rooms beyond 12 participants if ever needed.

"Pull up a chair by the fire" — real-time voice, camera video, and screen sharing inside any channel, private channel, DM, or group DM.

### 6.1 Signaling & Room State (Server)
- **In-memory huddle registry (`internal/ws/huddle.go`):**
  - No database persistence needed for ephemeral call state; rooms auto-clean when the last participant disconnects.
  - WS events (strictly authorized via `ch.HasMember(userID)`):
    - `huddleJoin` / `huddleLeave`
    - `huddleOffer` / `huddleAnswer` / `huddleICE` (relayed peer-to-peer between specific participants)
    - `huddleMediaState` (mic muted, camera on/off, screen sharing on/off, speaking indicator)
  - Broadcasts lightweight `huddleParticipants` updates to channel members so the sidebar shows who is currently in a huddle (e.g. `#general 🔊 3`).
  - Rate-limited ICE/SDP packets to prevent signaling floods.

### 6.2 Media Topology & NAT Traversal
- **Stage 6a — Full-Mesh P2P WebRTC (default, zero server bandwidth):**
  - Ideal for 1:1 calls and small teams (up to ~6–8 participants for audio, ~4–6 for video).
  - Encrypted end-to-end peer-to-peer via WebRTC DTLS-SRTP automatically.
  - Configurable ICE servers via flags/env (`--stun-urls`, `--turn-url`, `--turn-secret` for time-limited RFC-style coturn HMAC credentials, or static `--turn-user`/`--turn-pass`).
- **Stage 6b — Built-in Single-Binary TURN & Optional SFU (opt-in):**
  - Embed pure-Go `pion/turn` (enabled with `--turn-enable --turn-port 3478`) so self-hosters behind strict corporate/mobile NATs still only deploy **one binary**.
  - Evaluate optional embedded `pion/webrtc` SFU mode for larger video calls (8+ participants), paired with **WebRTC Encoded Transform (SFrame)** derived from the channel's current E2E epoch key so even relayed media stays end-to-end encrypted.

### 6.3 Frontend Huddle Experience (`huddle.js`)
- **Join flow:** Audio-first by default (camera off until explicitly toggled) with a pre-join device check/picker (microphone, speaker, camera).
- **Controls:** Mute/unmute (with Push-to-Talk shortcut option), camera toggle, screen share (`getDisplayMedia` with system audio option), participant grid/spotlight layout, active-speaker ring, connection quality indicator, and leave button.
- **Multitasking:** Collapsible mini-bar at the bottom of the sidebar so you can keep talking/watching while reading other channels or threads.
- **CSP & Permissions:** Update `Permissions-Policy` header to allow `microphone=(self)`, `camera=(self)`, `display-capture=(self)` without weakening script/connect CSP rules.

---

## Phase 7 — Admin Operations, Client Self-Updates & Multi-Device Hardening (`v2.1`) ✅ Completed

### 7.1 Backup & Restore from the Admin UI ✅ Completed
Expose Phase 4's `internal/backup` engine safely inside the Admin panel (**Owner-only**, CSRF + password step-up + audit logging):
- ✅ Implemented: `backup.Verify`, `backup.List`, `backup.SafeBackupName` (`internal/backup/backup.go`), owner-only Admin endpoints (`internal/server/admin_backup.go`: `GET /admin/backups`, `POST /admin/backup/download`, `POST /admin/backups/create`, `POST /admin/backups/download`, `POST /admin/backups/delete`, `POST /admin/backup/restore`), and race-tested in `internal/server/admin_backup_test.go`.
- ✅ Implemented: Clean in-process server reload loop in `internal/server/server.go` (`runServerOnce`) + `ws.Hub.Close()` that validates archives before touching live state, gracefully stops HTTP/WS/TURN/metrics/background workers, closes SQLite cleanly, runs `backup.Restore(..., Force: true)`, and re-initializes in-process while keeping `--tunnel` alive.
- ✅ Implemented: Admin → **Backups** tab (`app.js`, `style.css`) with live hot-backup download, scheduled backup management, `.tar.gz` upload/saved restore with `RESTORE` + password confirmation, and automatic `/healthz` reload redirect.

### 7.2 `--update` for `hytte-tui` and `hytte-bot` (Shared `pkg/update`) ✅ Completed
- ✅ Implemented: Reusable `hyttechat.com/hytte/pkg/update` (`pkg/update/update.go`, `pkg/update/update_test.go`) configurable per binary (`Repo`, `BinaryName`, `AssetPrefix`, `PubKeyHex`), preserving Ed25519 `checksums.txt.sig` verification, SHA-256 verification, GitHub host allowlist, fail-closed semver, atomic replacement, and sanitized multi-release changelogs. `internal/update` wraps `pkg/update` cleanly and `.goreleaser.yml` injects both pubkey symbols.
- ✅ Implemented: Wired `--update` (plus non-blocking background update notice on exit in `hytte-tui`, and `update` / `--update` in `hytte-bot`), Ed25519 `checksums.txt.sig` signing via `go run hyttechat.com/hytte/cmd/signrelease` in both `.goreleaser.yml` files, and `HYTTE_RELEASE_SIGNING_KEY`/`HYTTE_RELEASE_PUBKEY` env forwarding in both release workflows.
- ✅ Updated `hytte-landing` (including Go vanity import redirects for `hyttechat.com/hytte/pkg/update` and `hyttechat.com/hytte/cmd/signrelease`) and `hytte-docs` (new `/use/huddles/` page + updated backups, updates, options, admin panel, TUI, and bots docs).

### 7.3 Multi-Device & Huddle Session Hardening ✅ Completed
- ✅ Verified & regression-tested (`internal/ws/multidevice_test.go`): single-choice polls, multi-choice polls, and reactions are strictly deduplicated per `user_id` across simultaneous connections and stay synced across tabs.
- ✅ Implemented: Per-user huddle cap (`MaxHuddleConnsPerUser = 2`), `replaceOther` device handoff (`"Huddle moved to another device"`), and muted/deafened companion/presenter mode (`Companion` badge, zero audio echo) in `internal/ws/huddle.go`, `huddle.js`, `app.js`, `index.html`, and `huddle_test.go` / `huddle.test.mjs`.
- ✅ Implemented: Optional Admin → Settings **Concurrent sessions** (`single_session`, default `off` = multi-device allowed; `on` = new login/OIDC/passkey revokes & disconnects prior sessions) in `internal/db/admin.go`, `internal/db/sessions.go`, `internal/server/auth.go`, `oidc.go`, `mfa.go`, and `admin_backup_test.go`.

### 7.4 Ephemeral Disposable Rooms (`/room`, blind relay) ✅ Completed
- ✅ Implemented: Purely in-memory blind-relay WebSocket hub (`internal/server/room.go`, `room_test.go`) storing zero messages in RAM or SQLite, auto-burning the room the instant the last participant leaves, plus a manual **Burn room** action that immediately wipes all connected clients and destroys the room.
- ✅ Implemented: Standalone Web-UI-only `/room` page (`room.html`, `room.js`, `room.test.mjs`) deriving domain-separated `roomId` (32-hex), `AES-256-GCM` encryption key, and `XXXX-XXXX` key fingerprint client-side via Argon2id + HKDF-SHA256 from a URL `#fragment` secret or custom password (never sent to the server), supporting Markdown, typing indicators, and in-memory encrypted images (≤5 MiB with OOM-safe bounded send queues & browser blob eviction).
- ✅ Implemented: Admin → Settings **Disposable rooms** policy (`members` default / `anyone` with link / `off`) + live sidebar quick-launch shortcut (`#side-room-btn`).

---

## Deferred / Future Milestones

Intentionally out of scope for now — will be revisited after the phases above:

- **Encrypted Voice Notes:** Deferred (likely superseded by Audio/Video Huddles; can be revisited later if async mobile voice messaging is still wanted).

---

## Testing & Verification Strategy Across All Phases

1. **Go unit & integration tests:** `go test ./...` covering every new DB migration, permission boundary (`ErrForbidden` on non-member message lookups, bot scopes, retention pruning), mock OIDC Discovery/JWKS/PKCE/nonce/state verification, rate limits, and backup/restore round-trips.
2. **JS unit tests:** Expand `internal/server/jstest/` for polls, permalink parsing/refs, DND/quiet hours, OIDC E2E unlock flows, and offline queue logic.
3. **Go ↔ JS E2E interop suite:** Shared test vectors verifying `pkg/e2e` and `static/js/e2e.js` interoperate cleanly across `E2:` v3 envelopes, key wrapping, reactions, polls, and file encryption.
4. **End-to-end browser smoke tests:** Extend `internal/smoke/smoke_test.go` (`chromedp`) for permalink jump marks, pins/bookmarks, polls, OIDC login + E2E unlock, session revocation, and huddle signaling.
5. **Security checklist per phase:** Verify zero plaintext leakage on server, strict DOMPurify allowlist on any new rendered HTML, CSRF + password step-up on sensitive endpoints, and audit log coverage for all admin actions.

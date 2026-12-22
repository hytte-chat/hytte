# Changelog

All notable changes to hytte are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and hytte uses
[Semantic Versioning](https://semver.org/). Until 1.0, minor versions may
change the database or the protocol; upgrades migrate the database
automatically.

## [Unreleased]

## [1.3.0] - 2026-12-22

### Added
- **Quote-replies (web):** **Quote reply** on any message puts it above your reply. Readers see the quoted message itself, loaded from the conversation, so a quote can't misrepresent what someone wrote; the excerpt the sender embedded is only shown, marked as such, when the original was deleted. In conversations with disappearing messages no excerpt is embedded.
- **Forwarding (web):** **Forward** sends a message, with an optional comment, to another conversation. The text is encrypted again and files are decrypted and uploaded again under new keys, so the copy shares nothing with the original. The copy says who wrote it originally, as stated by the forwarder (the original signature can't be checked in another conversation). Mentions in a forward don't notify anyone again. Messages in conversations with disappearing messages, polls and messages whose sender couldn't be verified can't be forwarded.
- **Voice messages (web):** The microphone button in the composer records up to 5 minutes (Opus, or AAC in Safari), lets you listen before sending, and sends the recording as an encrypted attachment. Readers get a compact player with waveform, seeking (also with the arrow keys), 1×/1.5×/2× speed and download; nothing is fetched until play. Push notifications say "🎤 Voice message".
- **Sidebar sections and favourites (web):** Star a conversation (☆ in its header, its ⋯ menu or a right-click in the sidebar) to pin it to **Favourites**, and group conversations into your own sections (rename, sort by your order, A–Z or recent activity, reorder, delete). Drag conversations between sections. Every section, Channels and Direct messages included, can be collapsed. The layout is encrypted to your own key and synced to your other devices; the server sees only its size and when it changes.
- **Scheduled send:** The clock button in the composer schedules a message (in 1 hour, tomorrow 9:00, Monday 9:00 or a custom time, up to a year ahead). It is encrypted in your browser when you schedule it; the server posts it on time. **Scheduled** in the sidebar lists your scheduled messages to send now, reschedule, edit or cancel. If the conversation's key changes first, one of your open apps encrypts it again automatically. Go SDK: `Schedule`, `SchedulePayload`, `CancelScheduled`.
- **User groups:** Mention a team with a handle such as `@backend`. Groups are managed in **User groups** (user menu) and **Admin → Groups**; **Admin → Settings → User groups** decides who may create them (admins only by default). Group mentions reach the group's members who are in the conversation, notify like a personal mention, and ask for confirmation above 10 people. Go SDK: `Groups`, `Group`.
- **Bot slash commands and buttons:** Bots publish slash commands (`PUT /bot/commands`) that people find by typing `/` in conversations the bot is in. A command is encrypted to the bot and signed by the sender, relayed without being stored, so a bot can trust who ran it. Bots can answer with a message carrying buttons or a menu, or with a reply only the sender sees (not stored, gone after reload). Go SDK: `RegisterCommands`, `Handlers.Command`, `Handlers.Interaction`, `Handlers.Ephemeral`, `RunCommand`, `Interact`, `MessagePayload.UI`. Example: `hytte-bot/examples/commandbot`.
- **Go SDK for the new message features:** `Message.Quote` and `Message.Forward` (checked and clipped like in the web app), `QuoteOf` and `SendQuote` for quote-replies, `Attachment.Voice` (duration and waveform), `ListScheduled` (with the decrypted text of your own scheduled messages), `EditScheduled` and `RescheduleMessage`, `SidebarPrefs`, `Handlers.Prefs` and `UpdateSidebar` with `PlaceChannel`, `AddSection`, `RenameSection`, `DeleteSection`, `MoveSection`, `SortSection` and `CollapseSection` (the synced sidebar layout; a save that races another device is merged, as in the web app), plus `Handlers.GroupsChanged` and `Handlers.BotCommandsChanged`.

### Upgrading
- Database migration 27 adds `user_prefs` (sealed per-user sidebar preferences).
- Database migration 28 adds `scheduled_messages`, 29 `user_groups` and `user_group_members` (a group handle can't be taken as a username and vice versa), 30 `bot_commands`.

## [1.2.0] - 2026-12-21

### Added
- **Inline video and audio attachments (web):** Encrypted video (MP4, WebM, MOV) and audio (MP3, M4A, AAC, Ogg/Opus, WAV, FLAC, WebM) attachments get an in-chat player. Nothing is fetched until you press play; the file is then decrypted in the browser and played from a `blob:` URL, with a download button alongside.

### Security
- Fixes for the findings of the December 2026 security audit: end-to-end key pinning and key commitments, admin access to private channels, SSO/MFA enforcement, proxy header trust, TURN relay restrictions, self-update rollback protection, and resource limits. Bot accounts can no longer vote in polls.

### Upgrading
- `--tunnel` now binds to 127.0.0.1 unless `--bind` is set. Verification emails need `--domain` or an active tunnel. Invites created through the API without a lifetime expire after 7 days. Disposable rooms created before this version can't be rejoined. hytte-tui and hytte-bot need the matching new release.

## [1.1.0] - 2026-12-18

### Added
- **Audio & Video Huddles (WebRTC):** Peer-to-peer DTLS-SRTP encrypted voice, camera video, and screen sharing (with optional audio) inside any public channel, private channel, DM, or group DM (up to 12 participants). Includes an audio-first pre-join device picker with live mic meter and speaker test chime (`setSinkId`), Push-to-Talk (`Space`), mute (`M`), spotlight/theater/fullscreen (`F`) views, collapsible sidebar mini-bar, active-speaker rings, live connection quality indicators, and `hytte_huddles_active` / `hytte_huddle_participants` Prometheus metrics.
- **Built-in single-binary STUN/TURN relay:** Optional embedded pure-Go `pion/turn` (UDP + TCP) relay via `--turn-enable` / `HYTTE_TURN_ENABLE=true` (plus external Coturn support via `--turn-url` / `HYTTE_TURN_SECRET` with time-limited RFC HMAC-SHA1 credentials) for clients behind strict NATs, firewalls, or Qubes OS AppVMs.
- **Disposable Rooms (`/room`, zero-storage blind relay):** Ephemeral password-based Web UI rooms identified by a randomly generated secret in the URL `#fragment` (or a shared passphrase) that never reaches the server. Messages, display names, typing indicators, and in-memory images (up to 5 MiB, with bounded per-client send queues and browser blob eviction to prevent OOM) are encrypted client-side with Argon2id + HKDF + AES-256-GCM, blindly relayed in memory with zero database or disk persistence, **automatically burned as soon as the last participant leaves**, and immediately wipeable via a **Burn room** button. Access is controlled in **Admin → Settings → Disposable rooms** (`Members only` by default, `Anyone with link`, or `Disabled`).
- **Admin UI Backup & Restore (`Admin → Backups`):** Owner-only live hot backup downloads (`.tar.gz` via SQLite `VACUUM INTO` + `uploads/`, `avatars/`, `emoji/`, `brand/`, and SHA-256 `manifest.json`), scheduled `--backup-dir` snapshot management, and live restore from uploaded or saved archives with pre-flight manifest, SHA-256, and SQLite `PRAGMA integrity_check` verification followed by a clean in-process server reload (keeping any active `--tunnel` alive).
- **Multi-device huddle handoff & single-session policy:** Per-user huddle cap (max 2 devices per room) with automatic detection when already in a huddle on another device — defaulting to **Move huddle to this device** (disconnecting the previous tab cleanly) with a muted/deafened **Companion / presenter** option. Added an optional **Concurrent sessions** setting in **Admin → Settings** (`Multi-device allowed` by default, or `Single session only` to revoke and disconnect prior sessions on every new password, OIDC, or passkey login).
- **Shared signed self-updater SDK (`pkg/update`):** Exported `hyttechat.com/hytte/pkg/update` with Ed25519 `checksums.txt.sig` + SHA-256 verification so `hytte`, `hytte-tui`, and `hytte-bot` all share the same `--update` implementation.

### Security & Upgrading
- **Unified organization release signing key:** `hytte`, `hytte-tui`, and `hytte-bot` now share a single Ed25519 release signing key (`790aeec464373a158ce257bb90adc5b84c3a2e8c7b56fbdd9f71078ac79a0825`). Because `hytte <= v1.0.7` binaries embed the previous public key, **upgrade once from `v1.0.x` to `v1.1.0`** using `curl -fsSL https://hyttechat.com/install.sh | sh`, the `.deb`/`.rpm` package, Docker, or `go install hyttechat.com/hytte@latest`. From `v1.1.0` onward, `hytte --update` verifies against the unified signing key automatically.

## [1.0.7] - 2026-12-17

### Added
- **Shared Go E2E SDK (`pkg/e2e`, `pkg/client`):** Pure-Go implementation of hytte's cryptography (verified byte-for-byte against `e2e.js` via cross-language golden vectors) and a high-level client SDK with password+TOTP or bot-token auth, reconnecting WebSocket, automatic channel key management, TOFU key pinning, messages, threads, reactions, polls, and encrypted file uploads/downloads.
- **End-to-end encrypted bot accounts:** Server-side bot accounts with scoped `hytte_bot_` bearer tokens, channel isolation, `BOT` badges, **Admin → Bots** management UI, and `--create-bot` / `--bot-channels` CLI flags — powering [`hytte-bot`](https://github.com/hytte-chat/hytte-bot) and [`hytte-tui`](https://github.com/hytte-chat/hytte-tui).
- **Hot SQLite backups, restore & observability:** Online `VACUUM INTO` backups (`--backup`, `--restore`, scheduled `--backup-dir`/`--backup-interval`/`--backup-keep`, owner-only **Admin → Maintenance** UI), unauthenticated `GET /healthz`, and optional internal Prometheus `/metrics` (`--metrics-bind`).
- **Offline-first PWA:** Device-local encrypted IndexedDB channel cache (last 50 messages per channel) and persistent outgoing message queue that auto-flushes and re-encrypts across key rotations on reconnect.
- **Enterprise-lite administration:** Active session management & revocation, optional OIDC/SSO (Keycloak, Authentik, Pocket ID, Okta, etc.) while keeping E2E keys client-side, per-channel message retention, workspace branding, reusable invite links, and an admin storage dashboard.
- **Team productivity & polish:** Message permalinks & jump marks, pinned messages, personal bookmarks, unified Activity inbox, `Cmd/Ctrl+K` quick switcher, encrypted drafts, encrypted polls with live tallies & custom expiry, custom statuses & server emoji, and Do Not Disturb / quiet hours.

### Fixed
- Message hover actions (including the Edit pen icon) now use `@media (any-hover: hover)` so hovering works reliably on touchscreen laptops.

## [1.0.6] - 2026-12-16

### Added
- Optional SMTP email delivery (`STARTTLS`, implicit `TLS`, or plain) for one-time account setup/invite links and profile email verifications, styled in hytte's Nord/cabin HTML design with a plain-text fallback (message content is never emailed).
- Owner-only SMTP configuration in **Admin → Settings** with password step-up, write-only password storage, audit logging, and a built-in test email sender, plus startup defaults via `--smtp-*` flags and `HYTTE_SMTP_*` environment variables (documented in `examples/env.template`).
- Optional per-user email address in **Your menu → Profile** and **Admin → Users** (visible only to the user and server admins): admins can automatically email setup links when creating accounts or re-issuing invites, completing a setup link verifies an assigned address, and changing an address in Profile sends a single-use 24-hour verification link (`/auth/verify-email#<token>`).

## [1.0.5] - 2026-12-16

### Security
- **Session cookie `__Host-` hardening (HYT-18):** On secure connections hytte now honours only the host-only `__Host-hytte-session` cookie. A dead code branch had let the plain `hytte-session` cookie authenticate over HTTPS too, re-opening session fixation from a sibling subdomain or a non-HTTPS origin — the exact vector the `__Host-` prefix exists to close.

### Fixed
- Enrolling two-factor authentication under `require_mfa` no longer deadlocks. The setup flow fetches the wrapped key bundle (`/auth/keys`) to derive the auth key for the password step-up, but that endpoint was blocked by the require-MFA gate for accounts that had not yet enrolled — so setting up an authenticator app or security key failed with "two-factor authentication required". `/auth/keys` is now reachable while enrolment is pending (it returns only the already-login-delivered wrapped bundle, behind a valid session and CSRF token).

## [1.0.4] - 2026-12-04

### Fixed
- `/giphy` picker modal now loads all 12 GIF previews reliably by queuing per-user media proxy slots (up to 8 concurrent, 5s wait) instead of dropping concurrent thumbnail bursts with `503`.
- Selected GIFs from the `/giphy` picker now embed directly as encrypted inline GIFs using a pre-signed `fullProxyUrl` instead of falling back to clickable links.

### Changed
- Updated Docker build base image to `golang:1.27-alpine` (digest-pinned), `sigstore/cosign-installer` to `v4.1.4`, `golang.org/x/net` to `v0.63.0`, and `modernc.org/sqlite` to `v1.64.0`.

## [1.0.3] - 2026-12-04

### Added
- Interactive `/giphy` GIF picker modal showing up to 12 matching GIFs with full arrow-key (`←`/`→`/`↑`/`↓`), `Enter`, and `Esc` support, proxied through the same-origin media proxy so strict CSP stays intact.
- Instance **owner** role (`--make-owner NAME`; first admin auto-promoted) that regular admins cannot demote, disable, delete, reset 2FA for, or issue setup links for.
- `--trust-proxy` (`HYTTE_TRUST_PROXY`) to opt into `CF-Connecting-IP` / `X-Forwarded-For` for per-IP auth rate limiting, and `--allow-insecure-env` to override the Unix `0600` env-file permission check.
- Automatic Dependabot updates for pinned Docker base digests, Go modules, and GitHub Actions.

### Security
- **Setup links & key re-sharing (HYT-01, HYT-07):** Setup links no longer bypass enrolled 2FA; reusing existing identity keys requires an Ed25519 proof-of-possession signature and always revokes existing sessions; issuing a setup link notifies the user via a dismissible banner and Web Push; clients no longer auto-share channel keys when a previously seen contact's key changes (members approve **new messages only** or **full history** explicitly).
- **Message sanitization & UI isolation (HYT-02, HYT-10):** Switched message Markdown sanitization to a strict DOMPurify allowlist (stripping form controls, media tags, `data-*`, `id`, `style`, and arbitrary classes), excluded `.msg-body` from global `[data-act]` and `[data-admin-setting]` dispatchers, and required confirmation (plus password step-up for role changes and admin-on-admin actions) for all admin operations.
- **Signed updates & supply chain (HYT-03, I-3):** `hytte --update` now verifies an embedded Ed25519 signature (`checksums.txt.sig`) over `checksums.txt`, enforces strict semver-only upgrades, restricts downloads/redirects to HTTPS GitHub release hosts, and strips ANSI/OSC escapes from release notes; `install.sh` pins cosign to `release.yml@refs/tags/v.+` and fails closed when `cosign` is missing (`--skip-verify` override); Docker base images are pinned by SHA-256 digest and pushed images are cosign-signed with provenance and SBOM.
- **Brute-force & MFA protection (HYT-04, HYT-09, HYT-12):** Added persistent per-user MFA failure lockout (5 fails → 1m, 10+ → 15m), max 1 active MFA ticket per user, atomic attempt tracking, per-IP/per-username auth rate limiting with exponential backoff, a global bcrypt concurrency cap, and deny-by-default `require_mfa` enforcement across all authenticated endpoints.
- **Channel key integrity (HYT-05, HYT-17):** Restricted `rotateKey` to channels with `epoch == 0`, `rotate_pending`, or an open key request and required keys for all active members; added `rejectKeyShare` so recipients automatically recover from poisoned shares; filtered disabled/deleted users from membership and key distribution and rotated public channels on disable/delete.
- **DoS & media proxy hardening (HYT-08, HYT-10, HYT-13):** Capped message envelopes at 256 KiB and WebSocket frames at 1 MiB; added per-user WebSocket rate limits, connection caps, and upload quotas (250 MiB hard ceiling, 500 MiB per-user quota, channel-delete cleanup); added per-user media proxy stream caps, slow-upstream timeouts, and short-lived user-bound proxy URLs (`POST /media/sign` for click-to-play videos).
- **Permissions, transport, sessions & E2E hardening (HYT-06, HYT-11, HYT-14–19, I-1–I-10):** Enforced Unix `0600`/owner check on env files, `umask 0077`, `0700` data/upload/avatar dirs, `0600` WAL/SHM/uploads, and atomic `0600` TLS key writes; added HSTS, host-only `__Host-hytte-session` cookies, and hardened CSP `connect-src`; added E2E envelope `v:3` binding a client-generated message UUID and edit counter in signed AAD; labeled abuse reports as unverified with automatic ciphertext verification for channel-member admins; closed session/token revocation gaps, WebAuthn `CloneWarning`, header-only CSRF, reaction tag verification, Unicode bidi/zero-width display-name stripping, minimal `cloudflared` env, and SSRF IPv6/IPv4 blocklist gaps.

## [1.0.2] - 2026-12-04

### Added
- Automatic environment file loading from `~/.config/hytte/env` (or `$XDG_CONFIG_HOME/hytte/env`), with `--env-file` / `HYTTE_ENV_FILE` to override or disable it.
- Support for configuring all server, chat, account, and TLS options via `HYTTE_*` environment variables (plus existing `GIPHY_API_KEY`), with precedence CLI flags > environment > env file > defaults.
- Full configuration template in `examples/env.template`.

## [1.0.1] - 2026-12-04

### Changed
- `hytte --update` now displays the full changelog for all intermediate releases between your current version and the latest release.

## [1.0.0] - 2026-12-04

The first stable release.

### Chat
- Public and private channels, direct messages and group DMs, threads with
  follow and unread tracking, mentions (`@name`, `@channel`, `@all`, `@here`),
  reactions, editing and deleting, paging through history, presence and typing.
- Markdown with syntax-highlighted code, `:emoji:` shortcodes, file and image
  uploads, `/giphy` (with your own API key), export of a conversation.
- Link previews for YouTube and web pages (OpenGraph), fetched through the
  server without leaking your IP; embed fixers for X/Twitter and others.
- Profiles with avatar, full name and nickname.

### End-to-end encryption, always on
- Every message, reaction, file and preview is encrypted in the browser:
  X25519 identity keys per account, per-conversation keys that rotate when
  members leave, Ed25519 signatures, AES-GCM. The server stores ciphertext.
- Keys are derived from the password (Argon2id) and never leave the browser
  unwrapped; a recovery key restores them after a forgotten password.
- Safety numbers to verify people, with warnings when a key changes.

### Accounts and security
- Invite-only by default (setup links), or open sign-up.
- Two-factor authentication: authenticator apps (TOTP), security keys and
  passkeys (WebAuthn), backup codes; passkeys with PRF also unlock messages.
- Content Security Policy and CSRF-protected sessions.

### Notifications and mobile
- Desktop notifications with sounds, per-channel levels and keywords.
- Web Push: the service worker decrypts messages on the device; the push
  itself carries no content.
- Installable app (PWA) for phones and desktops, offline page, touch support.

### Admin and moderation
- First account is the admin; `--make-admin NAME`.
- Admin panel: users (disable, delete, setup links, reset 2FA, roles),
  channels (rename, archive, delete), server settings (sign-up, channel
  creation, required 2FA, who may use `@channel`), message reports, audit log.

### Search
- Search on the device: the browser indexes what it decrypts, encrypted at
  rest, with filters `from:` `in:` `has:` `before:` `after:` `during:`
  `is:thread` `mentions:me`.

### Running it
- One binary with everything embedded and SQLite built in (no CGO).
- HTTPS with a self-signed certificate, your own certificate or Let's Encrypt.
- Public URL in one flag (`--tunnel`) via a Cloudflare quick tunnel or
  localhost.run, or a named Cloudflare tunnel with your domain.
- Binaries for Linux, macOS, Windows and FreeBSD; deb/rpm packages with a
  systemd service; a Docker image; an install script (`https://hyttechat.com/install.sh`).
- Automatic startup version check and in-place self-updater (`--update`).

[Unreleased]: https://github.com/hytte-chat/hytte/compare/v1.0.6...HEAD
[1.0.6]: https://github.com/hytte-chat/hytte/compare/v1.0.5...v1.0.6
[1.0.5]: https://github.com/hytte-chat/hytte/compare/v1.0.4...v1.0.5
[1.0.4]: https://github.com/hytte-chat/hytte/compare/v1.0.3...v1.0.4
[1.0.3]: https://github.com/hytte-chat/hytte/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/hytte-chat/hytte/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/hytte-chat/hytte/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/hytte-chat/hytte/releases/tag/v1.0.0

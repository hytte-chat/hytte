# Changelog

All notable changes to hytte are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and hytte uses
[Semantic Versioning](https://semver.org/). Until 1.0, minor versions may
change the database or the protocol; upgrades migrate the database
automatically.

## [Unreleased]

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

[Unreleased]: https://github.com/hytte-chat/hytte/compare/v1.0.2...HEAD
[1.0.2]: https://github.com/hytte-chat/hytte/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/hytte-chat/hytte/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/hytte-chat/hytte/releases/tag/v1.0.0

<p align="center">
  <img src="docs/assets/banner.png" alt="hytte, a warm little cabin for your team" width="100%">
</p>

<p align="center">
  <a href="https://github.com/hytte-chat/hytte/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/hytte-chat/hytte?include_prereleases&style=flat-square&color=a3be8c&labelColor=2e3440"></a>
  <a href="https://docs.hyttechat.com"><img alt="Docs" src="https://img.shields.io/badge/docs-docs.hyttechat.com-88c0d0?style=flat-square&labelColor=2e3440"></a>
  <a href="go.mod"><img alt="Go 1.26+" src="https://img.shields.io/badge/go-1.26%2B-88c0d0?style=flat-square&logo=go&logoColor=white&labelColor=2e3440"></a>
  <a href="LICENSE.md"><img alt="MIT license" src="https://img.shields.io/badge/license-MIT-a3be8c?style=flat-square&labelColor=2e3440"></a>
  <img alt="Single binary" src="https://img.shields.io/badge/deploy-one%20binary-ebcb8b?style=flat-square&labelColor=2e3440">
</p>

**hytte** (Norwegian for *cabin*) is a self-hosted, end-to-end encrypted team chat in a single Go binary. No external database, no runtime dependencies, no account anywhere. Start it, share the link, and your team is chatting.

```sh
go run hyttechat.com/hytte@latest --tunnel
```

That one line builds hytte, starts it and prints a public `https://` URL your team can open right away.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshot-light.png">
    <img src="docs/assets/screenshot-dark.png" alt="hytte chat with channels, DMs, markdown, code and reactions" width="100%">
  </picture>
</p>

## Highlights

- **End-to-end encrypted, always.** Every channel, private channel, DM and group conversation is encrypted and signed in the browser (X25519, Ed25519, AES-256-GCM, Argon2id). No passphrases to share — your login password unlocks your keys, and the server never sees either. Includes recovery keys and safety numbers. ([Security model](https://docs.hyttechat.com/security/model/))
- **Team chat fundamentals.** Public and private channels, DMs and group DMs, threads, mentions, Markdown, syntax-highlighted code, reactions, encrypted file uploads, link previews and `/giphy`.
- **Two-factor authentication.** Authenticator apps (TOTP), security keys, passwordless passkeys (with PRF key unwrap) and backup codes.
- **Notifications and mobile.** Per-channel rules, encrypted keywords, Web Push decrypted in the service worker, and a responsive PWA you can install on your phone.
- **On-device search.** Encrypted local index in IndexedDB with filters (`from:`, `in:`, `has:`, `before:`, `after:`, `is:thread`, `mentions:me`).
- **Admin panel.** Invite-only or open sign-up, one-time setup links (copy or email via SMTP), roles, channel management, moderation reports and an audit log.
- **One static binary.** Embedded web UI, fonts, icons and pure-Go SQLite (no CGO). Built-in self-signed TLS, Let's Encrypt, quick tunnels and named Cloudflare tunnels.

## Quick start

**Install script** (Linux, macOS, FreeBSD — verifies checksums and cosign signatures):

```sh
curl -fsSL https://hyttechat.com/install.sh | sh
hytte --tunnel
```

**Or with Go 1.26+:**

```sh
go install hyttechat.com/hytte@latest
hytte --tunnel
```

**Or Docker:**

```sh
docker run -d --name hytte -p 8000:8000 -v hytte-data:/data ghcr.io/hytte-chat/hytte:latest
```

> **HTTPS note:** WebCrypto requires a secure origin (`https://` or `http://localhost`). Use `--tunnel`, `--tls`, `--lets-encrypt`, or a reverse proxy when serving over a network.

## Configuration

Every CLI option can also be configured via `HYTTE_<FLAG>` environment variables (e.g. `HYTTE_DOMAIN`, `HYTTE_TUNNEL_TOKEN`, `HYTTE_GIPHY_KEY` or `GIPHY_API_KEY`, `HYTTE_PORT`).

hytte automatically reads `~/.config/hytte/env` (or `$XDG_CONFIG_HOME/hytte/env`) on startup if present, so you don't need to repeat flags or tokens every time. Copy [`examples/env.template`](examples/env.template) to get started:

```sh
mkdir -p ~/.config/hytte
cp examples/env.template ~/.config/hytte/env
chmod 600 ~/.config/hytte/env
```

Use `--env-file <path>` (or `HYTTE_ENV_FILE`) to load a different file, or `--env-file ""` to skip loading. Precedence is **CLI flags > environment variables > env file > defaults**.

## Documentation

Full guides and references live at **[docs.hyttechat.com](https://docs.hyttechat.com/)**:

- [Quick start](https://docs.hyttechat.com/start/quick-start/) & [First steps](https://docs.hyttechat.com/start/first-steps/)
- [Install](https://docs.hyttechat.com/install/binary/): binary, [Docker](https://docs.hyttechat.com/install/docker/), [Debian/RPM & systemd](https://docs.hyttechat.com/install/systemd/), [HTTPS](https://docs.hyttechat.com/install/https/), [reverse proxy](https://docs.hyttechat.com/install/reverse-proxy/), [Cloudflare tunnel](https://docs.hyttechat.com/install/cloudflare-tunnel/)
- [Security model](https://docs.hyttechat.com/security/model/) & [How the encryption works](https://docs.hyttechat.com/security/encryption/)
- [Admin panel](https://docs.hyttechat.com/admin/panel/) & [Operations](https://docs.hyttechat.com/operations/backups/)
- [Development & testing](https://docs.hyttechat.com/project/development/)

## Security & license

Please report security issues privately — see [`SECURITY.md`](SECURITY.md).

[MIT](LICENSE.md) © 2026 Patrick Hener

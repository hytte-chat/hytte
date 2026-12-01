<p align="center">
  <img src="docs/assets/banner.png" alt="hytte, a warm little cabin for your team" width="100%">
</p>

<p align="center">
  <a href="go.mod"><img alt="Go 1.26+" src="https://img.shields.io/badge/go-1.26%2B-88c0d0?style=flat-square&logo=go&logoColor=white&labelColor=2e3440"></a>
  <a href="LICENSE.md"><img alt="MIT license" src="https://img.shields.io/badge/license-MIT-a3be8c?style=flat-square&labelColor=2e3440"></a>
  <img alt="Single binary" src="https://img.shields.io/badge/deploy-one%20binary-ebcb8b?style=flat-square&labelColor=2e3440">
</p>

**hytte** (Norwegian for *cabin*) is a self-hosted team chat that fits in a single Go binary. No external database, no Docker setup, no account anywhere. Start it, share the link, and your team is chatting. 🏕️

```sh
go run github.com/patrickhener/hytte@latest --tunnel
```

That one line builds hytte, starts it and prints a public `https://` URL your team can open right away.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshot-light.png">
    <img src="docs/assets/screenshot-dark.png" alt="hytte chat with markdown, code, emoji and reactions" width="100%">
  </picture>
</p>

## ✨ Features

- 💬 **Real-time chat** over WebSockets, with Markdown, syntax-highlighted code, `:emoji:` shortcodes, reactions, and editing your last message with <kbd>↑</kbd>
- 📎 **Files and images.** Paste images straight into the chat or attach files. Images open in a lightbox
- 🔒 **End-to-end encryption** (`--e2e`). Messages are encrypted in the browser with a shared room passphrase (AES-GCM, PBKDF2), so the server only stores ciphertext
- 🌍 **Public URL in one flag** (`--tunnel`), via a Cloudflare quick tunnel or localhost.run. No port forwarding, no account
- 🔐 **HTTPS your way:** an automatic self-signed certificate, your own certificate, or Let's Encrypt with auto-renewal
- 👥 **Accounts** with bcrypt passwords, CSRF-protected sessions, and open sign-up or invite-only
- 🎞️ **`/giphy`** GIF search with your own API key
- 🔔 **Desktop notifications**, 🌗 **dark and light theme**, 📤 **chat export** as JSON
- 📦 **One binary** with all assets embedded and SQLite built in (pure Go, no CGO)

## 🚀 Quickstart

You need [Go 1.26+](https://go.dev/dl/).

```sh
# Try it locally: http://localhost:8000, then create an account on the login page
go run github.com/patrickhener/hytte@latest

# Share it with the world: a public HTTPS URL plus end-to-end encryption
go run github.com/patrickhener/hytte@latest -t --e2e
```

Or install it:

```sh
go install github.com/patrickhener/hytte@latest
hytte -h
```

## 🛠️ How it works

```mermaid
flowchart LR
  B1["🧑‍💻 Browser"] <-- "HTTPS + WebSocket" --> T["🌍 Tunnel<br/>(optional)"]
  B2["🧑‍💻 Browser"] <-- "HTTP(S) + WebSocket" --> H
  T <--> H["🏕️ hytte<br/>single Go binary"]
  H <--> D[("🗄️ SQLite<br/>.hytte/")]
```

hytte serves the web UI and a WebSocket hub from one process. Messages, users and sessions live in a SQLite database, and uploads are stored next to it in `.hytte/` (change it with `-d`). With `--e2e`, the browser encrypts each message before sending it, so neither the database nor the tunnel ever sees plaintext.

With `--tunnel`, hytte uses [`cloudflared`](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) if it is installed (fast) and falls back to the built-in localhost.run client otherwise (no install needed, but slower).

## ⚙️ Common setups

| Goal | Command |
|---|---|
| 🏠 Local network chat | `hytte` |
| 🌍 Public URL, encrypted | `hytte -t --e2e` |
| 🔐 HTTPS, self-signed | `hytte --tls` |
| 🔐 HTTPS, your certificate | `hytte --cert server.crt --key server.key` |
| 🔐 HTTPS, Let's Encrypt | `hytte -p 443 --lets-encrypt --le-domains chat.example.com` |
| 🚪 Invite-only | `hytte --open-registration=false`, then `hytte --create-user alice` |
| 🎞️ GIFs | `GIPHY_API_KEY=… hytte` ([free key](https://developers.giphy.com)) |

Run `hytte -h` for every option.

### 🔐 HTTPS options

- **`--tls`** creates a self-signed certificate once and keeps it in `<data-dir>/tls`, so browsers only ask you to trust it once. The SHA-256 fingerprint is printed at startup so you can check it against your browser.
- **`--cert` / `--key`** use your own certificate.
- **`--lets-encrypt`** gets a trusted certificate and renews it in the background. Ports 80 and 443 must reach `--le-http` / `--le-tls` (default 80/443) for the challenge. Use `--le-staging` to test first.

`--tunnel` works with all of them. It connects to hytte over HTTPS and skips certificate checks, which is safe because that connection never leaves the machine.

## 🧱 Building from source

```sh
git clone https://github.com/patrickhener/hytte && cd hytte
go build -ldflags "-X main.version=v1.0.0"
```

`main.go` holds the CLI; everything else lives in `internal/`. The README banner is rendered from [`docs/assets/banner.svg`](docs/assets/banner.svg) by `docs/assets/render.sh`, and the screenshots come from `docs/assets/screenshots.mjs`.

## 📄 License

[MIT](LICENSE.md) © Patrick Hener

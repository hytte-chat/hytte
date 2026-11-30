# hytte

*A warm little cabin for your team.* A self-hosted team chat in a single Go binary.

- Accounts with SQLite storage, no external database
- Optional end-to-end encryption with a shared room passphrase (`--e2e`)
- Markdown, code highlighting, emoji, reactions, edits, pasted images, file uploads
- `/giphy` GIFs (`--giphy-key`)
- Public HTTPS URL in one flag (`--tunnel`)

## Quick start

```sh
go build
./hytte                 # http://localhost:8000, register on the login page
./hytte --tunnel --e2e  # public HTTPS URL, encrypted messages
```

| Flag | Description |
|---|---|
| `-p`, `-b` | Port (default 8000) and bind address |
| `--data-dir` | Database and uploads (default `.hytte`) |
| `--open-registration=false` | Disable sign-up, then add accounts with `--create-user <name>` |
| `--e2e` | Encrypt messages in the browser. Needs HTTPS or localhost |
| `--giphy-key` | Enable `/giphy` (or set `GIPHY_API_KEY`). Free key at [developers.giphy.com](https://developers.giphy.com) |
| `--tunnel`, `-t` | Public URL via [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) if installed (fast), else localhost.run (slow) |
| `--tls --cert --key` | Serve HTTPS directly |

## License

[MIT](LICENSE.md)

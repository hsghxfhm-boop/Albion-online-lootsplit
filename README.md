# AEGIS Lootsplit

Passive, zero-dependency **Albion Online Protocol18** chest reader & balanced loot splitter for Windows.

- **Website**: https://albion-online-bot.com.tr
- **Live Hub**: https://albion-online-bot.com.tr/lootsplit
- **Discord**: https://discord.gg/FSGQNdFz9N

---

## Features / Özellikler

- **Zero Third-Party Dependencies**: Built purely with the Go standard library (`go.mod` has zero external `require` packages) + an embedded item catalog (`items_index.tsv.gz`).
- **Passive & TOS-Safe**: Reads UDP `5055/5056` Photon Protocol18 packets via **Npcap (`wpcap.dll`)** without touching game memory or client files.
- **Instant Admin & Viewer Links (24h TTL)**:
  - **Admin Link** (`?admin=...`): Full split controls (player count/weights, repair cost, guild tax, outlier separation, stack splitting, manual price override, item lock/exclude, multi-chest merge).
  - **Viewer Link**: Read-only live updates via SSE — party members can highlight their own assigned slots.
  - **Exclusive Ingest Token**: Only the Go process that created the session holds the in-memory `ingest_token` to push chest items.
- **Automatic Offline Fallback**: If the website is unreachable on startup (or `--offline` is passed), the client automatically starts a 100% local web UI at `http://127.0.0.1:17777`.
- **Single-Instance Lock**: Re-launching the binary reopens the active session in your browser instead of creating a duplicate session.
- **Auto System Language (TR / EN)**: Automatically matches Windows UI language or accepts `--lang tr` / `--lang en`.

---

## Quick Start

1. **Install Npcap** from https://npcap.com/#download (if missing, the app opens this page automatically and lets you retry with `Enter`).
   - During setup, keep default options — **do not** check *"Restrict Npcap driver's access to Administrators only"*.
2. **Download** the latest `aegis-lootsplit.exe` from [Releases](../../releases) or https://albion-online-bot.com.tr/lootsplit.
3. **Run `aegis-lootsplit.exe`** and open any chest in Albion Online.

### CLI Flags

| Flag | Default | Description |
|---|---|---|
| `--offline` | `false` | Force 100% local mode (`127.0.0.1`) without contacting the website |
| `--demo` | `false` | Preload a 22-item sample ZvZ/Ava chest |
| `--lang` | auto | Console language (`tr` or `en`) |
| `--port` | `17777` | Local HTTP UI port for offline mode |
| `--no-browser` | `false` | Do not auto-open the browser on startup |
| `--no-npcap` | `false` | Skip the interactive Npcap check prompt |
| `--iface` | `""` | Capture only a specific network adapter name/description |
| `--opcodes` | `opcodes.json` | Optional Photon EventCode override file |
| `--api-url` | `https://albion-online-bot.com.tr` | Custom live backend base URL |

---

## Build From Source

Requires **Go 1.24+**.

```powershell
# Run all tests
go test -v ./...

# Build binary (Windows)
go build -trimpath -o aegis-lootsplit.exe ./cmd/lootsplit-client
```

To embed the Windows application icon, version metadata, and `asInvoker` manifest:

```powershell
go install github.com/tc-hib/go-winres@latest
.\scripts\build-windows.ps1
```

---

## Privacy Policy

- When running in **Online Mode**, only decoded chest/container item snapshots and packet counter statistics are sent over HTTPS to `https://albion-online-bot.com.tr` for your temporary 24-hour split session. No personal files, credentials, Discord tokens, or unrelated network packets are ever collected or transmitted.
- When running with **`--offline`**, zero external network requests are made.

---

## Code Signing Policy

Free code signing is provided by [SignPath.io](https://about.signpath.io/), using a certificate from the [SignPath Foundation](https://signpath.org/).

- **Committers / Reviewers**: Project maintainers (`AEGIS` team, `support@albion-online-bot.com.tr`).
- **Build & Signing Pipeline**: Release binaries are built exclusively in GitHub Actions (`.github/workflows/release.yml`) from tagged commits on the public repository, tested via `go test ./...`, and submitted to SignPath for Authenticode signing before publishing to GitHub Releases.

---

## License

[MIT](LICENSE)

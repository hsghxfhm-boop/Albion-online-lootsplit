# AEGIS Lootsplit — Albion Online Loot Split Tool & Live Chest Splitter

Free, passive, zero-dependency **Albion Online Protocol18** chest reader & balanced loot splitter for **Windows, macOS, and Linux**.

- **Try Live Demo & Download Center**: https://albion-online-bot.com.tr/lootsplit
- **AEGIS Guild Platform**: https://albion-online-bot.com.tr
- **Multi-OS Releases (Win / Mac / Linux)**: https://github.com/hsghxfhm-boop/Albion-online-lootsplit/releases/latest
- **Discord**: https://discord.gg/FSGQNdFz9N

---

## Features / Özellikler

- **Zero Third-Party Dependencies**: Built purely with the Go standard library (`go.mod` has zero external `require` packages) + an embedded item catalog (`items_index.tsv.gz`).
- **Cross-Platform Native Capture (No `libpcap` / CGO required)**:
  - **Windows** (`amd64`, `arm64`): Passive UDP `5055/5056` capture via Npcap (`wpcap.dll`).
  - **Linux** (`amd64`, `arm64` — incl. Steam Deck): Native `AF_PACKET` raw socket capture.
  - **macOS** (`arm64` Apple Silicon, `amd64` Intel): Native `/dev/bpf*` capture.
- **5-Column Albion Grid + Row-Col Coordinates**: Mirrors Albion Online's 5-column chest layout (`1-1`, `2-3`, etc.), with an interactive **Stack Split Guide** (`x48/240`) and scanned chest switcher right above the item grid.
- **Instant Admin & Viewer Links (24h TTL)**:
  - **Admin Link** (`?admin=...`): Full split controls (player count/weights, repair cost, guild tax, outlier separation, stack splitting, manual price override, item lock/exclude, multi-chest merge).
  - **Viewer Link**: Read-only live updates via SSE — party members can highlight their own assigned slots.
  - **Exclusive Ingest Token**: Only the Go process that created the session holds the in-memory `ingest_token` to push chest items.
- **Automatic Offline Fallback**: If the website is unreachable on startup (or `--offline` is passed), the client automatically starts a 100% local web UI at `http://127.0.0.1:17777`.
- **Single-Instance Lock**: Re-launching the binary reopens the active session in your browser instead of creating a duplicate session.
- **Startup Update Notifier**: Performs a read-only release check on startup and prompts `[U] + Enter` to open the download page when a newer version is available (`--no-update-check` to disable).
- **Auto System Language (TR / EN)**: Automatically matches system language or accepts `--lang tr` / `--lang en`.

---

## Quick Start

### Windows
1. **Install Npcap** from https://npcap.com/#download (if missing, the app opens this page automatically and lets you retry with `Enter`).
   - During setup, keep default options — **do not** check *"Restrict Npcap driver's access to Administrators only"*.
2. **Download** `aegis-lootsplit-windows-amd64.exe` (or `aegis-lootsplit.exe`) from [Releases](../../releases).
3. **Run it** and open any chest in Albion Online.

### Linux (Ubuntu / Arch / Steam Deck)
```bash
chmod +x aegis-lootsplit-linux-amd64
# Grant one-time raw packet capture capability (or run with sudo):
sudo setcap cap_net_raw+ep ./aegis-lootsplit-linux-amd64
./aegis-lootsplit-linux-amd64
```

### macOS (Apple Silicon & Intel)
```bash
chmod +x aegis-lootsplit-macos-arm64
# Run with sudo (or install Wireshark's ChmodBPF):
sudo ./aegis-lootsplit-macos-arm64
```

### CLI Flags

| Flag | Default | Description |
|---|---|---|
| `--offline` | `false` | Force 100% local mode (`127.0.0.1`) without contacting the website |
| `--demo` | `false` | Preload a 22-item sample ZvZ/Ava chest |
| `--lang` | auto | Console language (`tr` or `en`) |
| `--port` | `17777` | Local HTTP UI port for offline mode |
| `--no-browser` | `false` | Do not auto-open the browser on startup |
| `--no-npcap` | `false` | Skip the interactive Npcap check prompt |
| `--no-update-check` | `false` | Disable background update check on startup |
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

# Security Policy

## Albion Online Terms of Service Compliance
AEGIS Lootsplit is a **strictly passive, read-only** network packet reader for Albion Online UDP ports `5055` and `5056` via Npcap (`wpcap.dll`), using the same passive approach as the Albion Data Project.

- It **never** reads, hooks, injects into, or modifies Albion Online process memory or game files.
- It has **zero** third-party Go module dependencies (`go.mod` uses the Go standard library only).
- When running in online mode, only the process that created the session holds the in-memory `ingest_token` needed to push chest updates to `https://albion-online-bot.com.tr`.
- With `--offline`, no external network requests are made at all; everything runs on `127.0.0.1`.

## Reporting a Vulnerability
If you discover a security issue in this repository, please report it privately to:
- **Email**: `support@albion-online-bot.com.tr`
- **Discord**: `https://discord.gg/FSGQNdFz9N`

Please include steps to reproduce and the affected version/commit.

# Changelog

All notable changes to AirSend are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases use [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- MIT `LICENSE`, `NOTICE`, bilingual `README.md` and `README.zh-CN.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, GitHub issue and PR templates, Dependabot configuration, and CI workflow.
- Uploaded `install.sh` and `install.ps1` to the `v0.4.0` release.
- GitHub repository links on the static website (`site/index.html` and `site/privacy.html`).

### Changed
- `ios-install.sh` reads `IOS_PROFILE`, `IOS_IDENTITY`, `IOS_DEVICE`, and optional `IOS_TEAM_ID` from environment variables instead of hardcoded values.
- `writeAgentKit` accepts an explicit `binDir` parameter so `TestWriteAgentKit` writes only inside `t.TempDir()`.

### Fixed
- Fixed the broken `tools/airsend-ctl` symlink to point to `../resources/airsend-skill/scripts/airsend-ctl`.
- Updated `site/index.html` installer sizes and SHA-256 digests to match `v0.4.0`.

## [0.4.0] - 2026-12-23

### Added
- AirPipe publish draft protocol (`FramePublishDraft`, `FramePublishAck`, `StreamPublishMedia`) to send title, body, tags, URL, and staged media files together.
- Android host APK build (`android/build.sh`) with an optional accessibility service that opens supported editors (such as Xiaohongshu and Jike), fills title and body, hands off local media, and stops before the publish button.
- Official web intent prefill for Threads and X.
- Local Unix domain socket IPC server (`ctl.sock`, mode `0600`), `airsend-ctl` CLI, and bundled Agent Skill (`resources/airsend-skill/`), with installation from Settings into `~/.agents/skills/airsend/` and `~/.local/bin/`.
- `airsend-ctl publish` command supporting `--target`, `--title`, `--body`, `--tag`, `--url`, `--media`, `--mode`, `--copy-field`, `--user-id`, and `--adb`.
- Static website agent instruction block and `/airsend-skill/` download files.

### Changed
- Recent transfers collapse by default and support swipe-to-delete, single-item delete, and Clear.

## [0.3.0] - 2026-12-20

### Added
- Custom AirPipe v1 binary full-duplex frame multiplexing protocol over TCP and mutual TLS 1.3 on port `53319` (`Ed25519` node identity, 14-byte header, priority control queue, SHA-256 verified `.part` atomic file writes).
- Four-layer peer discovery (UDP beacons on subnet broadcast and `239.255.77.77:53319`, Bonjour/NSD `_airpipe._tcp`, cached endpoints, and concurrent `/24` TCP scan).
- Bidirectional clipboard sync for text, images, and files with anti-echo guards.
- Android `data_sync` foreground service with wake and multicast locks, and iOS Share Extension, `BGTaskScheduler` refresh, `KeepAwake`, and background execution lease.

### Removed
- Replaced the initial `internal/drop` LocalSend v2.2 and embedded web server implementation with `internal/airpipe`.

## [0.1.0] - 2026-12-20

### Added
- Initial release implementing LocalSend v2.2 compatibility and a browser-based local transfer mode with English and Simplified Chinese catalogs.

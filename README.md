<p align="center">
  <img src="assets/Icon.png" alt="AirSend" width="96" height="96">
</p>

<h1 align="center">AirSend</h1>

<p align="center">
  <strong>English</strong> | <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  Direct file transfer and clipboard sync across devices on the same Wi-Fi or personal hotspot, with no QR codes and no accounts.
</p>

<p align="center">
  <a href="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/EvilIrving/nsgo-airsend/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/EvilIrving/nsgo-airsend"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <a href="https://airsend.onecat.work/"><img alt="Website" src="https://img.shields.io/badge/website-airsend.onecat.work-f25c33"></a>
</p>

<p align="center">
  <img src=".github/screenshots/app-connected.png" alt="AirSend connected panel" width="320">
  &nbsp;&nbsp;
  <img src=".github/screenshots/app-multipeer.png" alt="AirSend multi-peer switcher" width="320">
</p>

AirSend runs on macOS, Windows, Linux, Android, iOS, and Web. It is written in Go with [NSGo](https://github.com/nsgo-dev/nsgo) and uses a custom binary multiplexing protocol called AirPipe v1 over mutual TLS 1.3.

## Features

- Automatic peer discovery over the same Wi-Fi or personal hotspot with no QR codes, pairing prompts, or cloud relay.
- Bidirectional clipboard sync for text, screenshots, and files. Copy on one device and paste on another.
- Zero-round-trip file transfer with SHA-256 verification before moving `.part` files into Downloads.
- Desktop menu bar residency with `Alt+Space` to toggle the panel, plus drag-and-drop and paste-to-send.
- Background receiving on Android using a `data_sync` foreground service, `PARTIAL_WAKE_LOCK`, and `MulticastLock`.
- iOS Share Extension (`mobile.OnShared`), `BGTaskScheduler` refresh, `KeepAwake`, and a background task lease that closes the socket cleanly before suspension and reconnects on return.
- Local Unix domain socket (`ctl.sock`, mode `0600`) with the `airsend-ctl` CLI and an Agent Skill (`SKILL.md`) for pushing text, files, ordered gallery photos, and structured post drafts.
- Structured publish drafts (`FramePublishDraft`, `FramePublishAck`, `StreamPublishMedia`). Threads and X open official web intents with text filled in. On Android, the optional host accessibility service opens supported editors such as Xiaohongshu and Jike, fills title and body, hands off media, and stops before the publish button.

## Install

Install from a terminal on macOS, Linux (Debian/Ubuntu or Arch), or Windows:

```sh
curl -fsSL https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.sh | sh
```

```powershell
irm https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.ps1 | iex
```

Both scripts verify SHA-256 checksums before installing. You can also download installers directly from the [latest release](https://github.com/EvilIrving/nsgo-airsend/releases/latest) or from [airsend.onecat.work](https://airsend.onecat.work/).

Available builds in `v0.4.0`:

- macOS Apple Silicon (`airsend-0.4.0-macos-arm64.dmg`) and Intel (`airsend-0.4.0-macos-x64.dmg`)
- Windows x64 (`airsend-0.4.0-windows-x64-setup.exe`)
- Linux x64 (`airsend-0.4.0-linux-x64.deb`, `airsend-0.4.0-linux-x64.AppImage`, `airsend-0.4.0-linux-x64.pkg.tar.gz`)
- Android arm64 (`airsend-0.4.0-android-arm64.apk`)
- iOS (`airsend-0.4.0-ios.ipa`, unsigned, sideload with your own signing identity)
- Web (`airsend-0.4.0-web.zip`)

## How AirPipe v1 works

Each device generates and stores an Ed25519 key pair on first launch (`NodeID = SHA256(pubKey)[:16]`). Connections run over a persistent TCP + mutual TLS 1.3 socket on port `53319` with `TCP_NODELAY`, and each peer verifies the other's `NodeID` directly from the certificate public key.

Frames use a fixed 14-byte header (`"AP" | Ver(1) | Type(1) | Flags(2) | StreamID(4) | Len(4)`). The writer schedules control frames (`PING`/`PONG`, clipboard text, `STREAM_ACK`/`ABORT`) ahead of 64 KiB file and image chunks, so clipboard text still arrives in milliseconds while a large file transfers at full speed.

Discovery combines four layers:

1. Compact UDP beacons sent to subnet directed broadcasts, `255.255.255.255:53319`, and multicast `239.255.77.77:53319`.
2. Bonjour/NSD advertisement and browsing for `_airpipe._tcp`.
3. Cached historical peer endpoints for fast reconnect.
4. A `/24` subnet TCP scan across non-virtual interfaces (128 concurrent workers, 180 ms timeout).

When both sides dial at once, connections deduplicate deterministically by `NodeID` order into a single full-duplex socket. If a hotspot firewall blocks one direction, the reachable peer opens the connection and both sides share it.

## CLI and Agent Skill

On desktop, AirSend opens `<DataDir>/ctl.sock` with mode `0600` (on macOS, `~/Library/Application Support/work.onecat.airsend/ctl.sock`). Settings includes a CLI & Agent section that installs `SKILL.md` to `~/.agents/skills/airsend/` and `airsend-ctl` to `~/.local/bin/airsend-ctl`. You can also invoke `tools/airsend-ctl` from the repository.

```sh
airsend-ctl peers
airsend-ctl text "hello" --peer android
airsend-ctl files /abs/path/video.mp4 --peer android
airsend-ctl photos /abs/path/01.jpg /abs/path/02.jpg --peer android
airsend-ctl publish --peer android --target threads \
  --title "Title" --body "Body" --tag "topic"
```

See [resources/airsend-skill/SKILL.md](resources/airsend-skill/SKILL.md) for draft options, Android cloned-app handling (`--user-id 999` and `--adb`), and raw JSON messages over `ctl.sock`. AirSend never clicks the publish button.

## Build from source

Requires Go (`1.27.5` in `go.mod`). Run commands from the repository root:

```sh
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web
go tool nsgo build -target macos_arm64,android_arm64,ios,web -installers=false
```

To build the Android host APK with the optional accessibility service (requires Android SDK, build-tools, and JDK):

```sh
./android/build.sh
```

Output lands at `dist/releases/airsend-<version>-android-arm64.apk`.

To build and sideload onto a connected iPhone with your own Apple development profile and certificate:

```sh
IOS_PROFILE=/path/to/profile.mobileprovision \
IOS_IDENTITY="Apple Development: You (TEAMID)" \
./ios-install.sh <device-udid>
```

Set `IOS_DEVICE` instead of passing `<device-udid>` if preferred. `IOS_TEAM_ID` is optional and defaults to the team identifier inside `IOS_PROFILE`.

## Project layout

- `internal/airpipe/`: identity, wire framing, session multiplexing, discovery radar, peer bus, file store, Unix-socket IPC, and publish draft types.
- `app.go`, `view.go`, `clipboard_sync.go`, `keepalive.go`, `bglease_ios.go`: app state, UI, anti-echo clipboard sync, background keepalive, and iOS background lease.
- `publish_route.go`, `publish_rules.go`, `agent_kit.go`: draft routing, editable editor rules (`publish-rules.json`), and Agent Skill installer.
- `android/`: Android host manifest, Java bridge, and accessibility service for filling publish editors.
- `resources/airsend-skill/`: bundled `SKILL.md` and `airsend-ctl`.
- `locales/`: English and Simplified Chinese string catalogs.
- `site/`: static website sources for [airsend.onecat.work](https://airsend.onecat.work/).

## Privacy

Transfers stay on the local network or personal hotspot between peers. There is no cloud server, no account system, and no analytics in the app or static website. See [site/privacy.html](site/privacy.html).

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md) for local checks and localization steps, [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community expectations, [CHANGELOG.md](CHANGELOG.md) for release history, and [SECURITY.md](SECURITY.md) for vulnerability reporting.

## Third-party software

AirSend uses [NSGo](https://github.com/nsgo-dev/nsgo) (`v0.7.0`, Copyright 2026 ONEO), licensed under the Apache License 2.0. See [NOTICE](NOTICE).

## License

[MIT](LICENSE), Copyright (c) 2026 EvilIrving.

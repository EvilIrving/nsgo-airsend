<p align="center">
  <img src="assets/Icon.png" alt="AirSend" width="96" height="96">
</p>

<h1 align="center">AirSend</h1>

<p align="center">
  <strong>English</strong> | <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  Direct photo, file, and clipboard transfer across iPhone, iPad, macOS, Windows, Linux, and Android over Wi-Fi, personal hotspot, USB, or Tailscale, with no QR codes, no accounts, and no cloud.
</p>

<p align="center">
  <a href="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/EvilIrving/nsgo-airsend/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/EvilIrving/nsgo-airsend"></a>
  <a href="https://apps.apple.com/app/id6852307996"><img alt="App Store" src="https://img.shields.io/badge/App_Store-iOS_%26_iPadOS-0D96F6"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <a href="https://airsend.onecat.work/"><img alt="Website" src="https://img.shields.io/badge/website-airsend.onecat.work-ff3b00"></a>
</p>

<p align="center">
  <img src=".github/screenshots/app-connected.png" alt="AirSend connected panel" width="320">
  &nbsp;&nbsp;
  <img src=".github/screenshots/app-multipeer.png" alt="AirSend multi-peer switcher" width="320">
</p>

AirSend runs on macOS, Windows, Linux, Android, iOS, and Web. It is written in Go with [NSGo](https://github.com/nsgo-dev/nsgo) and uses a custom binary multiplexing protocol called AirPipe v3 over mutual TLS 1.3.

## Features

- Automatic peer discovery over Wi-Fi, personal hotspot, Apple AWDL peer-to-peer Wi-Fi, desktop USB ADB wired tunneling, and same-account Tailscale, with no QR codes, accounts, or cloud relay.
- Zero-ceremony "My Devices" continuity with restrained nearby safety: USB ADB wired tunnels and same-account Tailscale peers pair automatically with zero clicks. On shared Wi-Fi, nearby devices appear immediately in the peer bar without nag banners; incoming transfers show a single inline card (`Accept`, `Always Accept`, `Decline`) with zero disk or clipboard writes before acceptance, where tapping `Always Accept` once pairs both devices bidirectionally (and declining twice mutes repeat offers for the session). Paired devices enjoy 0-RTT zero-confirm receiving, automatic bidirectional clipboard sync, direct `⌘V` / `Ctrl+V` file-paste on desktop upon arrival, and a durable local outbox for sleeping devices that delivers automatically on wake. An optional `My devices only` toggle provides complete isolation on public networks.
- Bidirectional clipboard sync for text, screenshots, and files between trusted devices, with a 15-minute pause toggle, macOS Handoff echo filtering, and a one-tap edge prompt when copying files over 25 MiB.
- Resilient transfers: 2.5-second reconnect grace window that preserves peer selection across brief network hops, per-target isolated concurrent queues so large video uploads to one device never block sends to another, inline one-tap retry pills on failure, and a full-text sheet for long messages.
- Built for mixed camera-roll transfers of hundreds of items: `<= 8 MiB` HEIC/JPEG/RAW photos, Live Photo pairs, Android Motion Photos, and camera bursts coalesce into `12 MiB` `FrameMediaBatch` packets with 4-wide pipelining while preserving flat filenames and folder hierarchy as selected (and keeping `fastCh` preemptible for small files and clipboard text). Mobile apps feature an anti-misfire multi-select Recent Photos strip (filtering out recently received inbound photos) and automatically save incoming photos and videos to the system library (`Pictures/AirSend` and `Movies/AirSend` on Android, configurable in Settings). Multi-vendor Android Motion Photos (Pixel, Samsung, Xiaomi, OPPO/OnePlus, vivo) sent to iOS extract their embedded MP4 and pair via `ContentIdentifier` UUID injection into native Live Photos (with a standalone photo + video fallback); JPEG Live Photo pairs sent to Android sanitize QuickTime `.mov` boxes into standard MP4 and mux losslessly into single-file Google Motion Photos.
- Desktop menu bar residency with `Alt+Space`, a compact single-bar composer with full-window drag-and-drop and `⌘V`/`Ctrl+V` paste-to-send, and a screen-edge drop island (`NSPasteboard` drag-content verification on macOS prevents accidental triggers when moving regular windows).
- Background receiving on Android using a `data_sync` foreground service, `PARTIAL_WAKE_LOCK`, `MulticastLock`, Direct Share targets, `PROCESS_TEXT` selection sending, and a translucent Quick Settings clipboard tile.
- iOS Share Extension (`mobile.OnShared`), `BGTaskScheduler` refresh, `KeepAwake`, and a background task lease that closes the socket cleanly before suspension and reconnects on return.
- Localized in 8 languages (Simplified Chinese, Traditional Chinese, English, Japanese, Korean, German, French, and Spanish) across the app UI, Android system integrations, desktop right-click menus, App Store listings, and website, following the system language by default with an in-app override in Settings.
- Local control endpoint (`ctl.sock` mode `0600` on macOS/Linux, `ctl.endpoint.json` authenticated loopback TCP on Windows) with the `airsend-ctl` CLI and an Agent Skill (`SKILL.md`) for inspecting node status and recent incoming transfers (`feed`), pairing devices, queuing to the sleeping-device outbox, and pushing text, clipboard images, files, recursive folders, ordered Live/Motion Photos, and structured post drafts.
- Structured publish drafts (`FramePublishDraft`, `FramePublishAck`, `StreamPublishMedia`). Threads and X open official web intents with text filled in. On Android, the optional host accessibility service opens supported editors such as Xiaohongshu and Jike, fills title and body, hands off media, and stops before the publish button.

## Install

On macOS, install with Homebrew Cask:

```sh
brew trust evilirving/tap && brew install --cask evilirving/tap/airsend
```

Or install from a terminal on macOS, Linux (Debian/Ubuntu or Arch), or Windows:

```sh
curl -fsSL https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.sh | sh
```

```powershell
irm https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.ps1 | iex
```

Both scripts verify SHA-256 checksums before installing. You can also download installers directly from the [latest release](https://github.com/EvilIrving/nsgo-airsend/releases/latest) or from [airsend.onecat.work](https://airsend.onecat.work/).

Available builds in `v1.1.0`:

- iOS and iPadOS on the [Apple App Store](https://apps.apple.com/app/id6852307996) (plus unsigned `airsend-1.1.0-ios.ipa` for custom developer signing)
- macOS Apple Silicon (`airsend-1.1.0-macos-arm64.dmg`) and Intel (`airsend-1.1.0-macos-x64.dmg`)
- Windows x64 (`airsend-1.1.0-windows-x64-setup.exe`)
- Linux x64 (`airsend-1.1.0-linux-x64.deb`, `airsend-1.1.0-linux-x64.AppImage`, `airsend-1.1.0-linux-x64.pkg.tar.gz`)
- Android arm64 (`airsend-1.1.0-android-arm64.apk`)

## How AirPipe v3 works

Each device generates and stores an Ed25519 key pair on first launch (`NodeID = SHA256(pubKey)[:16]`). Connections run over a persistent TCP + mutual TLS 1.3 socket on port `53319` with `TCP_NODELAY`, 4 MiB socket buffers, and TLS 1.3 session resumption across network roams. Certificates carry an empty Subject so no device name or static identifier appears outside encrypted handshake records, and ALPN (`airpipe/3`) enforces protocol version parity.

Frames use a fixed 14-byte header (`"AP" | Ver(1) | Type(1) | Flags(2) | StreamID(4) | Len(4)`) with three-tier priority scheduling: control frames (`PING`/`PONG` evidence-of-life heartbeats, `FrameHelloUpdate` zero-drop live alias/trust/interface updates, `FramePeerMesh` cross-subnet peer gossip, `FrameTransferOffer`/`FrameTransferReply` one-tap acceptance and trust upgrade for untrusted peers, 64-byte padded clipboard text, `STREAM_ACK`/`RESUME`/`ABORT`) preempt quick small-file frames (`FrameSmallFile` for single `<= 256 KiB` files, and zero-JSON binary `FrameSmallBatch` archives coalescing up to 128 small files / `768 KiB` per frame with 16-worker parallel disk prefetching and directory-indexed `O_EXCL` parallel writes), which in turn preempt `512 KiB` pooled bulk video chunks. Large video transfers checkpoint `.part.<tid>` progress every `4 MiB` and automatically resume from the verified prefix SHA-256 offset if Wi-Fi or a mobile hotspot drops mid-stream.

Discovery combines six zero-config layers:

1. Opaque 22-byte UDP beacons (`AP03`) over IPv4 broadcast/multicast (`239.255.77.77`) and IPv6 link-local multicast (`ff02::4150`), carrying only the listen port, an 8-byte random salt, and a blinded token, exposing zero cleartext device aliases or static `NodeID`s on shared Wi-Fi.
2. Bonjour/NSD advertisement and browsing for `_airpipe._tcp`, plus Apple `Network.framework` peer-to-peer `awdl0`/`llw0` bridging on macOS and iOS.
3. Passive desktop USB ADB (`127.0.0.1:5037`) wired port-forwarding and automatic session upgrade for connected Android devices.
4. Encrypted multi-homing endpoint exchange (`Endpoints` in `HELLO` / `FrameHelloUpdate` plus passive local Tailnet peer lookup), remembering both physical LAN and overlay addresses (Tailscale, ZeroTier, WireGuard) inside the TLS 1.3 tunnel so paired devices reconnect off-LAN and automatically upgrade back to direct Wi-Fi or USB when nearby.
5. Transitive `FramePeerMesh` gossip across connected peers to bridge routed office/campus VLANs without manual IP entry.
6. A `/24` subnet TCP scan across non-virtual interfaces (128 concurrent workers, 180 ms timeout), plus Personal Hotspot default-gateway fast probing.

When both sides dial at once, connections deduplicate deterministically by `NodeID` order into a single full-duplex socket. If a hotspot firewall blocks one direction, the reachable peer opens the connection and both sides share it.

## CLI and Agent Skill

On desktop, AirSend opens `<DataDir>/ctl.sock` with mode `0600` on macOS and Linux (`~/Library/Application Support/work.onecat.airsend/ctl.sock` on macOS), and writes an authenticated loopback endpoint `<DataDir>/ctl.endpoint.json` on Windows. Settings includes a CLI & Agent section that installs `SKILL.md` to `~/.agents/skills/airsend/` and `airsend-ctl` to `~/.local/bin/airsend-ctl`. You can also invoke `tools/airsend-ctl` from the repository.

```sh
airsend-ctl status
airsend-ctl peers --wait 5
airsend-ctl pair --peer android
airsend-ctl text "hello" --peer android --queue
airsend-ctl image /abs/path/shot.png --peer ios
airsend-ctl files /abs/path/video.mp4 /abs/path/folder --peer android
airsend-ctl photos /abs/path/01.jpg /abs/path/02.jpg --peer ios
airsend-ctl feed --direction in --limit 5
airsend-ctl publish --peer android --target threads \
  --title "Title" --body "Body" --tag "topic"
```

See [resources/airsend-skill/SKILL.md](resources/airsend-skill/SKILL.md) for draft options, Android cloned-app handling (`--user-id 999` and `--adb`), and raw JSON messages over `ctl.sock`. AirSend never clicks the publish button.

## Build from source

Requires Go (`1.27.5` in `go.mod`). Run commands from the repository root:

```sh
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64
go tool nsgo build -target macos_arm64,android_arm64,ios -installers=false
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

- `internal/airpipe/`: identity, wire framing, session multiplexing, discovery radar, Apple AWDL bridge, USB ADB bridge, peer bus, file store, Unix-socket IPC, and publish draft types.
- `app.go`, `view.go`, `view_v5.go`, `trust.go`, `outbox.go`, `transfer_queue.go`, `platform_matrix.go`, `desktop_drop_card.go`, `portal_drag_darwin.go`, `recent_photos.go`, `clipboard_sync.go`, `keepalive.go`, `bglease_ios.go`: app state, cross-platform UI, untrusted offer confirmation and trusted privileges, sleeping outbox, per-target parallel queues, edge drop island, recent photos strip, anti-echo clipboard sync, background keepalive, and iOS background lease.
- `publish_route.go`, `publish_rules.go`, `agent_kit.go`: draft routing, editable editor rules (`publish-rules.json`), and Agent Skill installer.
- `android/`: Android host manifest, Java bridge, and accessibility service for filling publish editors.
- `resources/airsend-skill/`: bundled `SKILL.md` and `airsend-ctl`.
- `locales/`: 8-language string catalogs (Simplified Chinese, Traditional Chinese, English, Japanese, Korean, German, French, and Spanish).
- `store/`: App Store Connect listings, screenshots, and review metadata across 10 storefronts.
- `site/`: static website sources for [airsend.onecat.work](https://airsend.onecat.work/).

## Privacy

Transfers run directly peer-to-peer over your local network, personal hotspot, Apple peer-to-peer Wi-Fi, USB cable, or own Tailscale network over mutual TLS 1.3 (`AirPipe v3`) with 22-byte blinded LAN beacons. There is no cloud server, no account system, and zero analytics or ads in the app or static website (optional one-time Supporter badges in iOS Settings are processed natively via Apple StoreKit 2). See [site/privacy.html](site/privacy.html).

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md) for local checks and localization steps, [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community expectations, [CHANGELOG.md](CHANGELOG.md) for release history, and [SECURITY.md](SECURITY.md) for vulnerability reporting.

## Third-party software

AirSend uses [NSGo](https://github.com/nsgo-dev/nsgo) (`v0.7.0`, Copyright 2026 ONEO), licensed under the Apache License 2.0. See [NOTICE](NOTICE).

## License

[MIT](LICENSE), Copyright (c) 2026-2027 EvilIrving.

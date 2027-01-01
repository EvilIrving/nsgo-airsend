# Changelog

All notable changes to AirSend are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases use [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.1.0] - 2027-01-01

### Added
- Zero-ceremony "My Devices" pairing (`FrameTransferOffer` `0x32` / `FrameTransferReply` `0x33`): USB ADB wired tunnels and same-account Tailscale peers pair automatically with zero clicks; nearby shared-Wi-Fi peers prompt a single inline confirmation card (`Accept`, `Always Accept`, `Decline`) with zero disk or clipboard writes prior to acceptance, where tapping `Always Accept` once binds both devices bidirectionally.
- 2.5-second peer reconnect grace window and persistent sleeping-device local outbox (`outbox.go`) that automatically delivers queued text and files as soon as a locked or backgrounded device wakes.
- Per-target isolated concurrent transfer queues (`transfer_queue.go`), zero-copy streaming direct transfers for Android Recent Photos with incremental `MediaStore` refresh (`MediaHost.java`), and cross-OS shared-element fluid transitions across top peer chips, bottom composer dock, search bar, and desktop floating island.
- Localized in 8 languages (`en`, `zh-Hans`, `zh-Hant`, `ja`, `ko`, `de`, `fr`, `es`) across the app UI, desktop right-click integration, App Store metadata/screenshots, and website, with an in-app language override in Settings.
- Expanded local control IPC (`ctl.sock` on macOS/Linux, authenticated loopback `ctl.endpoint.json` on Windows) and `airsend-ctl` commands (`status`, `peers --wait`, `pair`, `untrust`, `image`, `feed`, `outbox`, recursive folder `files`, and ordered Live/Motion `photos`).
- macOS `NSPasteboard` drag-content verification (`portal_drag_darwin.go`) preventing notch drop-island misfires when dragging regular windows, plus a one-tap edge prompt when copying files over 25 MiB.
- Optional one-time StoreKit 2 non-consumable Supporter badge tiers (`Coffee`, `Lunch`, `Patron`) with `Restore Purchases` in iOS Settings while keeping 100% of features free and open source.

### Changed
- Replaced the tall desktop dashed `drop-hero` box with a compact 44px unified composer bar and always-visible recent transfer stream; aligned mobile touch targets to `>= 44pt` (iOS) and `46–48dp` (Android) and docked mobile live progress below top peer chips so switching devices mid-transfer remains accessible.
- Simplified Settings transfer and trust rules (`Allow receiving`, `Only receive from trusted devices` defaulting to off, and `Confirm target before sending`).
- Extended `airsend-ctl text` IPC timeout to 70s to accommodate one-tap acceptance on untrusted receivers.

## [1.0.0] - 2026-12-28

### Added
- Updated brand identity to the `#FF3B00` organic pebble badge with a solid white swift glyph across macOS, iOS (`AppIcon.icon`), Android adaptive and monochrome launcher icons, Windows, Linux, desktop menu bar tray icons, and static website assets.
- AirPipe zero-server protocol hardening: hybrid post-quantum `X25519MLKEM768` mutual TLS 1.3 key exchange, passive desktop `127.0.0.1:5037` USB ADB wired port-forwarding and automatic Tier-5 session upgrade, Personal Hotspot default-gateway fast probing, rate-limited unicast `AP03` beacon echo across asymmetric host firewalls, transport tier classification (`PeerLinkKind`), and mobile background idle `SetLowPowerMode` heartbeat relaxation.
- Platform-differentiated capabilities and UX (`platform_matrix.go`): OS-native surface controls across macOS, Windows, Linux, iOS, and Android, trusted-circle isolation with 10-minute temporary open window, desktop frosted-glass screen-edge drop/drag-out portal, Finder/Explorer right-click integration, mobile Recent Photos strip, 15-minute timed clipboard pause, macOS Handoff `com.apple.is-remote-clipboard` echo filtering, async incoming clipboard `ChangeCount` race protection, Android zero-interruption translucent `QuickClipActivity` Quick Settings tile, Android system-wide `PROCESS_TEXT` selection sending, and Android Direct Share targets.
- Continuous squircle geometry (`BorderCurveContinuous`), tabular numerals (`FontTabularNums`), tactile micro-transitions, breathing direct-link indicators, and bilingual App Store metadata (`store/`) for the `1.0.0` (`build 100`) release.

## [0.6.0] - 2026-12-28

### Added
- AirPipe v3 protocol (`ALPN airpipe/3`): single persistent TCP + mutual TLS 1.3 multiplexed connection with three-tier priority scheduling, zero-drop `FrameHelloUpdate` live alias/interface updates, `FramePeerMesh` cross-subnet peer gossip, `FrameSmallBatch` (up to 128 files / `768 KiB`) and `FrameMediaBatch` pooled zero-copy frames, `512 KiB` pooled bulk chunks with `4 MiB` checkpoints and prefix SHA-256 `FrameStreamResume`, and 22-byte blinded `AP03` UDP beacons over IPv4 broadcast/multicast and IPv6 link-local multicast with 15-minute salt rotation.
- Apple AWDL/LLW peer-to-peer Wi-Fi bridge (`Network.framework`, `awdl0`/`llw0`), concurrent 3-way large-video pipeline, desktop 4+ loose files auto-batched into per-transfer folders, iOS received-folder auto `.zip`, APFS `clonefile` staging, and mobile sandbox original auto-cleanup after gallery/SAF import.
- Passive local Tailscale LocalAPI same-account peer discovery on macOS (standalone client proof files plus App Store `IPNExtension`), Linux unix socket, and Windows `tailscale` CLI fallback.

### Fixed
- Replaced the `100.100.100.100/localapi/v0/status` Quad100 lookup, which redirects to an unbound port on current macOS Tailscale clients, with direct local LocalAPI access so online Tailnet peers are discovered and dialed automatically.

## [0.5.0] - 2026-12-25

### Added
- AirPipe v2 protocol (`ALPN airpipe/2`, backward-compatible with `v1`): 22-byte blinded `AP02` UDP privacy beacons without cleartext aliases or static `NodeID`, empty X.509 certificate subjects, 64-byte padded control/clipboard frames, three-tier priority scheduler (`ctrlCh` / `fastCh` / `dataCh`), `FrameSmallFile` (`<= 256 KiB`) and `FrameSmallBatch` (up to 128 small files / `768 KiB` zero-JSON binary archives), `FrameMediaBatch` (`12 MiB` 4-wide camera-roll pipelining), `512 KiB` pooled bulk chunks with `4 MiB` socket buffers, and `FrameStreamResume` SHA-256 verified auto-resume for multi-gigabyte videos.
- Native iOS `PHPickerViewController` and Android `MediaStore` multi-select media pickers supporting original-quality photos, RAW/ProRAW, GIFs, videos, and Live Photos / multi-vendor Motion Photos (`FrameSmallBatch` and `FrameMediaBatch` pipelining, Android `Pictures/AirSend` & `Movies/AirSend` albums, default mobile auto-save-to-gallery toggle, iOS `ContentIdentifier` UUID pairing with standalone fallback, and QuickTime `.mov` box cleaning for Android Motion Photo muxing).
- Automatic link-tier routing (`EndpointTier`) that upgrades active sessions from link-local USB NCM (`169.254.0.0/16`) or overlay paths to direct physical Wi-Fi / Ethernet LAN without interrupting in-flight file streams.
- MIT `LICENSE`, `NOTICE`, bilingual `README.md` and `README.zh-CN.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, GitHub issue and PR templates, Dependabot configuration, and CI workflow.
- Uploaded `install.sh` and `install.ps1` to the `v0.4.0` release.
- GitHub repository links on the static website (`site/index.html` and `site/privacy.html`).

### Changed
- `ios-install.sh` reads `IOS_PROFILE`, `IOS_SHARE_PROFILE`, `IOS_IDENTITY`, `IOS_DEVICE`, and optional `IOS_TEAM_ID` from environment variables, propagates App Group entitlements when present, and generates DER entitlements on codesign.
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

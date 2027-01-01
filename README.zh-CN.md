<p align="center">
  <img src="assets/Icon.png" alt="AirSend 快传" width="96" height="96">
</p>

<h1 align="center">AirSend 快传</h1>

<p align="center">
  <a href="README.md">English</a> | <strong>简体中文</strong>
</p>

<p align="center">
  同一 Wi-Fi、个人热点、USB 数据线或同账号 Tailscale 下，跨设备直传原图、实况与动态照片、4K 视频、文件夹与剪贴板，免扫码、免登录、无云端。
</p>

<p align="center">
  <a href="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/EvilIrving/nsgo-airsend/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/EvilIrving/nsgo-airsend/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/EvilIrving/nsgo-airsend"></a>
  <a href="https://apps.apple.com/app/id6852307996"><img alt="App Store" src="https://img.shields.io/badge/App_Store-iOS_%26_iPadOS-0D96F6"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <a href="https://airsend.onecat.work/"><img alt="官网" src="https://img.shields.io/badge/website-airsend.onecat.work-ff3b00"></a>
</p>

<p align="center">
  <img src=".github/screenshots/app-connected.png" alt="AirSend 已连接面板" width="320">
  &nbsp;&nbsp;
  <img src=".github/screenshots/app-multipeer.png" alt="AirSend 多设备切换" width="320">
</p>

AirSend 支持 macOS、Windows、Linux、Android、iOS 和 Web。它使用 Go 和 [NSGo](https://github.com/nsgo-dev/nsgo) 编写，底层是自研二进制多路复用协议 AirPipe v3，全程走双向 TLS 1.3 加密。

## 功能

- 同一 Wi-Fi、个人热点、Apple 点对点无线直连（AWDL）、桌面 USB ADB 数据线或本机同账号 Tailscale 下自动发现设备，不扫码、不登录、无云端中转。
- 「我的设备」无感互通与附近设备克制隔离：通过 USB ADB 数据线或本机同账号 Tailscale 连接的个人设备零点击自动识别为「我的设备」；同一 Wi-Fi 下的附近设备连上后直接出现在顶栏且不弹打扰提示，来件经顶部单卡确认（「接收」「始终自动接收」「拒绝」），未确认前零写盘、零改写剪贴板，点一次「始终自动接收」即可同时完成双端双向绑定，连续拒绝两次自动在当前会话静默屏蔽骚扰。成为「我的设备」后自动开启免确认 0-RTT 直收直发、后台双向剪贴板同步、桌面端收到照片或文件自动写入系统文件剪贴板以供 `⌘V` / `Ctrl+V` 直接粘贴、以及锁屏休眠本地待发信箱（对端唤醒即自动送达）；公共网络下可开启「仅连接我的设备」隐藏并隔离陌生节点。
- 信任设备间双向同步剪贴板文字、截图与文件，支持 15 分钟暂停同步、macOS 通用剪贴板回环过滤，以及复制超过 25 MiB 大文件时的边缘轻提示发送。
- 2.5 秒重连宽限期避免切网时设备闪跳掉选，按目标设备隔离的并行发送队列让多设备传输互不阻塞，发送失败原位显示重试胶囊，长文本点开全文抽屉查看与复制。
- 针对几百张混合相册（普通照片、实况照片 Live Photo、Android 动态照片 Motion Photo、ProRAW/DNG 相机原片、连拍与长视频混选）专门优化：`<= 8 MiB` 的照片与实况短视频自动拼入 `12 MiB` 媒体归档帧 `FrameMediaBatch` 并发流水线直推，保持原始平铺文件名或所选目录结构不变；移动端提供防误触多选最近照片条（自动过滤刚收到的入站照片防误回传），收到照片和视频默认自动存入系统相册（Android 自动归入 `Pictures/AirSend` 与 `Movies/AirSend` 子相册，可在设置开关）；Pixel、三星、小米、OPPO/一加、vivo 等 Android 动态照片发往 iPhone 自动拆出内嵌视频并补齐 `ContentIdentifier` 配对为原生实况照片（配对失败自动保底分别存入照片与视频），JPEG 实况照片对发往 Android 自动清洗 QuickTime 容器轨道并无损封装为单文件动态照片。
- 桌面端常驻菜单栏，按 `Alt+Space` 呼出面板，顶部紧凑输入条支持全窗拖放与 `⌘V`/`Ctrl+V` 直传，屏幕顶边/侧边浮岛支持拖放投递（macOS 通过 `NSPasteboard` 识别真实文件/图片拖拽，移动普通窗口不误触）。
- Android 端通过 `data_sync` 前台服务、`PARTIAL_WAKE_LOCK`、`MulticastLock` 保持后台与锁屏接收，并支持系统直接分享目标、划词发送与无打断快捷剪贴板磁贴。
- iOS 端接入系统分享扩展（`mobile.OnShared`）、`BGTaskScheduler` 后台刷新、`KeepAwake` 以及切后台租约，挂起前主动断开连接，回到前台后迅速重连。
- 客户端界面、Android 快捷磁贴与划词入口、三端桌面右键菜单、商店页面与官网均提供简体中文、繁体中文、英语、日语、韩语、德语、法语和西班牙语 8 种语言，默认跟随系统语言并可在设置页手动切换。
- 桌面端提供本机控制接口（macOS/Linux 为 `<DataDir>/ctl.sock` 权限 `0600`，Windows 为带 256 位随机令牌的 `<DataDir>/ctl.endpoint.json` 本机回环端口），附带 `airsend-ctl` 命令行工具和 Agent Skill（`SKILL.md`），支持查询状态与刚收到的跨端记录（`feed`）、双向绑定设备、休眠待发信箱排队（`--queue` / `outbox`），以及直推文字、剪贴板图片、文件、递归文件夹、按顺序入库的实况与动态照片和结构化发布草稿。
- 结构化发布草稿（`FramePublishDraft`、`FramePublishAck`、`StreamPublishMedia`）。Threads 与 X 通过官方网页 Intent 填入文案。Android 宿主包内的无障碍服务可打开小红书、即刻等编辑页，填入标题和正文并交接本地媒体，最后停在发布按钮前等待本人确认。

## 安装

macOS 可直接使用 Homebrew Cask 安装：

```sh
brew trust evilirving/tap && brew install --cask evilirving/tap/airsend
```

macOS、Linux（Debian/Ubuntu 与 Arch）或 Windows 也可以在终端直接运行脚本安装：

```sh
curl -fsSL https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.sh | sh
```

```powershell
irm https://github.com/EvilIrving/nsgo-airsend/releases/latest/download/install.ps1 | iex
```

脚本会在安装前校验 SHA-256。也可以直接从 [GitHub Releases](https://github.com/EvilIrving/nsgo-airsend/releases/latest) 或 [airsend.onecat.work](https://airsend.onecat.work/) 下载安装包和校验文件。

`v1.1.0` 提供以下构建产物：

- iOS 与 iPadOS：[App Store 官方免费下载](https://apps.apple.com/app/id6852307996)（Release 同时附带未签名 `airsend-1.1.0-ios.ipa` 供开发者自签侧载）
- macOS Apple 芯片（`airsend-1.1.0-macos-arm64.dmg`）和 Intel（`airsend-1.1.0-macos-x64.dmg`）
- Windows x64（`airsend-1.1.0-windows-x64-setup.exe`）
- Linux x64（`airsend-1.1.0-linux-x64.deb`、`airsend-1.1.0-linux-x64.AppImage`、`airsend-1.1.0-linux-x64.pkg.tar.gz`）
- Android arm64（`airsend-1.1.0-android-arm64.apk`）

## AirPipe v3 协议

每台设备首次打开时生成并保存 Ed25519 密钥对（`NodeID = SHA256(pubKey)[:16]`）。设备间在 `:53319` 端口维持一条 TCP 加双向 TLS 1.3 长连接（开启 `TCP_NODELAY`、4 MiB 套接字缓冲与漫游会话票据复连），证书主体不携带任何主机名或别名，直接从加密握手后的对端证书公钥派生并核验 `NodeID`，ALPN 固定为 `airpipe/3`。

数据帧采用 14 字节定长头（`"AP" | Ver(1) | Type(1) | Flags(2) | StreamID(4) | Len(4)`），发送协程按三层队列抢占调度：控制队列（流量证据静默心跳 `PING`/`PONG`、零断连热同步 `FrameHelloUpdate`、跨子网节点引荐 `FramePeerMesh`、未信任单次来件确认与升级信任 `FrameTransferOffer`/`FrameTransferReply`、64 字节边界填充的剪贴板文字、`STREAM_ACK`/`RESUME`/`ABORT`）优先于短小文件快传队列（单个 `<= 256 KiB` 文件走 `FrameSmallFile`，连续大量小文件自动拼入零 JSON 二进制归档帧 `FrameSmallBatch`，单帧打包最多 128 个文件 / `768 KiB`，发送端 16 并发预读与接收端目录快照加 16 并发直落盘流水线并行），短小文件又优先于 `512 KiB` 大文件数据队列。长视频传输每 `4 MiB` 记录落盘检查点，网络瞬断重连后通过 `FrameStreamResume` 校验已收前缀 SHA-256 并从断点继续传输。

设备发现结合六层零配置机制：

1. 22 字节无明文盲化 UDP 信标（`AP03`），同时覆盖 IPv4 广播/组播（`239.255.77.77`）与 IPv6 link-local 组播（`ff02::4150`），不在局域网广播中暴露设备名称或静态 `NodeID`，切网及定时自动轮换盐值。
2. `_airpipe._tcp` 原生 Bonjour/NSD 广播与发现，结合 macOS/iOS 双端基于 `Network.framework` 的 `awdl0`/`llw0` 点对点直连桥接。
3. 桌面端被动发现本机 `:5037` USB ADB 连接的 Android 设备并自动建隧道升级为有线直连。
4. TLS 1.3 加密隧道内自动交换多网卡端点（物理局域网与 Tailscale、ZeroTier、WireGuard 等虚拟组网地址）并静默探测本机在线 Tailnet 节点，异地自动直连，回到同一 Wi-Fi 或插上 USB 后后台竞速切回更高优先级通道。
5. 已连节点间经 `FramePeerMesh` 加密引荐，跨办公室/校园网隔离 VLAN 自动成网，免手动填 IP。
6. 过滤虚拟网卡后对 `/24` 子网发起 TCP 扫描（128 并发，180 ms 超时），并优先探测个人热点默认网关。

两端同时互拨时按 `NodeID` 字典序收敛为一条全双工连接。热点防火墙阻断单向连接时，由可达一侧建连后双向复用。

## 命令行与 Agent Skill

桌面端运行时会在 `<DataDir>/ctl.sock` 监听 Unix domain socket（macOS 默认路径为 `~/Library/Application Support/work.onecat.airsend/ctl.sock`，权限 `0600`；Windows 自动回退为带随机令牌的 `<DataDir>/ctl.endpoint.json` 本机回环连接）。设置页的“命令行与 Agent”会把 `SKILL.md` 安装到 `~/.agents/skills/airsend/`，并把 `airsend-ctl` 安装到 `~/.local/bin/airsend-ctl`。也可以在仓库内直接运行 `tools/airsend-ctl`。

```sh
airsend-ctl status
airsend-ctl peers --wait 5
airsend-ctl pair --peer android
airsend-ctl text "hello" --peer android --queue
airsend-ctl image /abs/path/shot.png --peer ios
airsend-ctl files /abs/path/video.mp4 /abs/path/folder --peer android
airsend-ctl photos /abs/path/01.jpg /abs/path/02.jpg --peer ios
airsend-ctl feed --direction in --limit 5
airsend-ctl publish --peer android --target xhs \
  --title "标题" --body "正文" --tag "话题1" \
  --media /abs/path/01.jpg
```

草稿字段、Android 分身应用处理（`--user-id 999` 与 `--adb`）以及直接向 `ctl.sock` 发送 JSON 的格式见 [resources/airsend-skill/SKILL.md](resources/airsend-skill/SKILL.md)。AirSend 不会自动点击发布按钮。

## 从源码构建

需要 Go（`go.mod` 为 `1.27.5`）。在仓库根目录执行：

```sh
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64
go tool nsgo build -target macos_arm64,android_arm64,ios -installers=false
```

构建含无障碍服务的 Android 宿主 APK（需要 Android SDK、build-tools 和 JDK）：

```sh
./android/build.sh
```

产物输出在 `dist/releases/airsend-<version>-android-arm64.apk`。

使用你自己的 Apple 开发证书和描述文件编译并侧载到已连接的 iPhone：

```sh
IOS_PROFILE=/path/to/profile.mobileprovision \
IOS_IDENTITY="Apple Development: You (TEAMID)" \
./ios-install.sh <device-udid>
```

也可以设置 `IOS_DEVICE` 环境变量替代位置参数。`IOS_TEAM_ID` 可省略，脚本会从 `IOS_PROFILE` 读取团队 ID。

## 目录结构

- `internal/airpipe/`：身份密钥、二进制帧协议、多路复用会话、发现雷达、AWDL 点对点桥接、USB ADB 隧道、节点总线、文件存储、Unix socket 控制服务以及发布草稿结构。
- `app.go`、`view.go`、`view_v5.go`、`trust.go`、`outbox.go`、`transfer_queue.go`、`platform_matrix.go`、`desktop_drop_card.go`、`portal_drag_darwin.go`、`recent_photos.go`、`clipboard_sync.go`、`keepalive.go`、`bglease_ios.go`：应用状态、全端界面、未信任来件确认与信任特权、休眠待发信箱、分目标并发队列、桌面边缘浮岛、最近照片多选条、防回环剪贴板同步、后台保活与 iOS 后台租约。
- `publish_route.go`、`publish_rules.go`、`agent_kit.go`：发布草稿路由、可编辑的填框规则文件（`publish-rules.json`）以及 Agent Skill 安装器。
- `android/`：Android 宿主清单、Java 桥接与发布页无障碍服务。
- `resources/airsend-skill/`：内置的 `SKILL.md` 与 `airsend-ctl`。
- `locales/`：8 种语言（简中、繁中、英、日、韩、德、法、西）文案目录。
- `store/`：10 个语种与地区的 App Store Connect 元数据、预览截图与审核说明。
- `site/`：[airsend.onecat.work](https://airsend.onecat.work/) 8 语种静态站点源码。

## 隐私

所有数据只在连接同一局域网、个人热点、Apple 点对点无线、USB 数据线或本人同账号 Tailscale 的设备间通过双向 TLS 1.3（`AirPipe v3`）与 22 字节盲化信标直接点对点传输，没有云端服务器，不设账号，应用与静态站点均无广告且零统计埋点（iOS 设置页内的自愿一次性支持者徽章由 Apple StoreKit 2 原生处理）。详见 [site/privacy.html](site/privacy.html)。

## 参与贡献与安全反馈

本地验证步骤与文案更新方式见 [CONTRIBUTING.md](CONTRIBUTING.md)，社区行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)，变更记录见 [CHANGELOG.md](CHANGELOG.md)，安全问题报告方式见 [SECURITY.md](SECURITY.md)。

## 第三方组件

AirSend 基于 [NSGo](https://github.com/nsgo-dev/nsgo)（`v0.7.0`，Copyright 2026 ONEO），遵循 Apache License 2.0，详见 [NOTICE](NOTICE)。

## 许可协议

[MIT](LICENSE)，Copyright (c) 2026-2027 EvilIrving。

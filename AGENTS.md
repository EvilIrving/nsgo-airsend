# AirSend (快传 · AirPipe v3)

基于 NSGo v0.7.0 与自研二进制全双工帧多路复用协议 `AirPipe v3` 构建的零扫码跨端直传与通用剪贴板同步工具。

## 协议与架构 (`internal/airpipe`)

- `identity.go`：生成并持久化 Ed25519 密钥对（`NodeID = SHA256(pubKey)[:16]`，密钥权限自动收敛 `0600`），强制双向 TLS 1.3（`tls.VersionTLS13` + `RequireAnyClientCert`，优先抗量子混合密钥交换 `X25519MLKEM768` 并向下兼容 `X25519`，开启 `ClientSessionCache` 支持漫游 `1-RTT` PSK 复连并每次复验对端证书公钥），证书 `Subject` 留空不暴露设备名或 `NodeID`，ALPN 固定 `airpipe/3`。
- `wire.go`、`session.go`、`media_bundle.go` & `filestore.go`：单条持久 TCP+TLS 1.3 长连接（`:53319`，`TCP_NODELAY`，4 MiB 收发内核缓冲）上的 14 字节定长二进制帧多路复用器（`"AP" | Ver(1) | Type(1) | Flags(2) | StreamID(4) | Len(4)`）。写协程采用三层优先级抢占调度：`ctrlCh`（`PING/PONG` 流量证据静默心跳、`HELLO_UPDATE (0x04)` 零重连热更新设备名/接收状态/网卡端点、`PEER_MESH (0x05)` 跨子网节点八卦引荐、`CLIP_TEXT` 剪贴板文本、`STREAM_ACK/RESUME/ABORT`）最高优先；`fastCh` 承载 `<= 256 KiB` 单文件 `FrameSmallFile (0x26)` 与海量小文件零 JSON 二进制归档帧 `FrameSmallBatch (0x27)`（单包合并最多 128 个小文件 / `768 KiB`）；`dataCh` 同时承载几百张混合相册媒体归档帧 `FrameMediaBatch (0x28)`（`<= 8 MiB` 的 HEIC/JPEG/ProRAW/DNG 照片、Live Photo 照片+短视频对、Android 动态照片与连拍序列，单帧合并最多 64 项 / `12 MiB`，发送端零二次拼接流式写出 + 双端分级缓冲池复用、4 路并发流水线 + 合成单调 `DATE_TAKEN` 时序消除逐张 `1.1s` 入库等待，保持原始平铺或目录相对路径不变，并让短文本与小文件 `fastCh` 随时抢占）以及长视频的 `512 KiB` 池化分片（首次发送 `0-RTT` 背靠背 3 路大视频流水线直推 + 接收端异步 `commitCh` 刷盘不阻塞网络收包，每 `4 MiB` 刷盘检查点并在重连时经 `FrameStreamResume (0x25)` 前缀 SHA-256 自动断点续传）。跨端动态图双向无损互通：Google Pixel、三星、小米、OPPO/一加、vivo 等 Android 动态照片（XMP `MicroVideoOffset`、Android 14+ UltraHDR `Container:Directory`、SEF `MotionPhoto_Data` 或同名双文件）发往 iOS 自动拆出内嵌视频，经 `ImageIO` + `AVFoundation` 直通注入 `ContentIdentifier` UUID 合成原生实况照片（配对异常时自动降级为独立照片+视频双入库保底）；JPEG+MOV 实况照片对发往 Android 自动在 ISO BMFF 层清洗 QuickTime `ftyp` 与 `mett`/`tmcd` 辅助轨并无损注入 XMP 封装为单文件 Google Motion Photo。
- `radar.go`、`gateway_*.go`、`adb.go`、`p2p_darwin.go`、`link_kind.go` & `bus.go`：跨网段/异地零配置自动组网、桌面端 `:5037` USB ADB 零配置有线直连映射、Apple `awdl0` 点对点高频 Wi-Fi 直连、手机热点默认网关优先直探、非对称防火墙 `AP03` 限频单播回声穿透、连接方式识别（`PeerLinkKind` 区分 USB ADB 回环、AWDL/LLW 点对点直连、局域网/热点与 Overlay 组网）、移动端空闲低功耗心跳（`SetLowPowerMode`）、多路径择优与隐私信标。UDP 发现广播为 22 字节无明文盲化信标 `AP03`（`8B` 随机盐 + `SHA256("ap3-beacon:" || salt || NodeID)[:8]`，零设备别名、零静态 `NodeID` 明文暴露，漫游切网及每 15 分钟自动轮换盐值），同时覆盖 IPv4 子网广播/组播（`239.255.77.77`）与 IPv6 link-local 组播（`ff02::4150`），结合 `_airpipe._tcp` 原生 Bonjour/NSD、macOS/iOS 双端基于 `Network.framework`（`nw_parameters_set_include_peer_to_peer`）的 `awdl0`/`llw0` 点对点直连桥接、本机 Tailscale LocalAPI 静默同账号节点探测、TLS 隧道内加密交换物理+Overlay（Tailscale `100.64/10` / `fd7a:115c:a1e0::/48`、ZeroTier、WireGuard）地址并经 `FramePeerMesh` 自动跨 VLAN 组网、以及物理网段 128 并发 `180 ms` `/24` TCP 雷达。连在慢速 Overlay、USB NCM 或弱信号路由器 Wi-Fi 时一旦更高优先级物理 Wi-Fi、近距离 `awdl0` 或 USB 有线直连可达立即后台竞速升级并通过 `RetireWhenIdle` 平滑退役旧连接。
- `app.go`、`view.go`、`platform_matrix.go`、`desktop_drop_card.go`、`trust.go`、`clipboard_sync.go`、`recent_photos.go`、`archive_ios_folder.go`、`media_ios.go`、`media_other.go`、`keepalive.go` 与 `bglease_ios.go`：无扫码零弹窗交互、信任圈隔离与 10 分钟临时开放、按平台及配对组合差异化呈现原生能力（`surfaceProfile` / `pairCapabilities`）、桌面屏幕边缘毛玻璃拖入/拖出悬浮卡、移动端最近照片横条与相册自动入库、iOS 相册 3 路并发预导出与 APFS `clonefile` 零拷贝暂存、桌面端单次接收 4 个及以上散文件自动归入 `<设备名> YYYY-MM-DD HH.MM.SS` 批次子目录、iOS 接收文件夹自动打包 `.zip`、桌面与 Android SAF 自定义接收目录、桌面菜单栏签名自更新（`updater`）与双端后台保活。桌面端常驻菜单栏（`Alt+Space` 呼出面板）并通过系统剪贴板变更计数自动双向同步复制的文字、截图与文件（支持 15 分钟剪贴板暂停、过滤密码器与 macOS `com.apple.is-remote-clipboard` 通用剪贴板回环、异步大图/文件写前变更计数并发保护）；移动端默认开启“收到照片与视频自动存入相册”（Android 10+ 统一归入 `Pictures/AirSend` 与 `Movies/AirSend` 独立子相册，Live Photo 静图与配套短视频自动合并入库，入库或同步 Android SAF 自定义目录成功后自动回收私有沙盒原件消除双份占用）；同时在 `<DataDir>/ctl.sock`（权限 `0600`）提供本机控制接口并附带 [airsend-ctl](tools/airsend-ctl)，供命令行或发帖脚本直推剪贴板（带对端 UI 队列回执 `FlagWantAck` 与静默标记 `FlagQuiet`）、任意文件及按序入库手机相册的图片（`StreamGalleryPhoto`）。Android 端开启 `data_sync` 前台服务、`PARTIAL_WAKE_LOCK`、`MulticastLock`、Direct Share 动态分享目标、无打断透明聚焦剪贴板磁贴（`QuickClipActivity` + `QuickClipTileService`）与全系统划词 `PROCESS_TEXT` 直发；iOS 端接入系统分享扩展（`mobile.OnShared`）、`BGTaskScheduler` 后台刷新、传输防熄屏唤醒锁（`KeepAwake`）以及 `UIApplication.beginBackgroundTask` 切后台执行租约（冻结前主动发 TCP FIN、回前台毫秒级漫游重连），并在本地网络或通知权限被拒时提供直跳系统设置横幅。

- `publish.go`、`publish_route.go`：结构化发帖通道。`FramePublishDraft (0x30)` 携带标题、正文、话题、链接与目标平台，素材先以 `StreamPublishMedia (5)` 流式落到 `<DataDir>/publish-staging` 并经 `FramePublishAck (0x31)` 回执。接收端统一把文案写入剪贴板；Threads 与 X 走官方网页 Intent 预填；Android 上带媒体的目标由 `cx.Share` 调起系统分享面板交接 FileProvider `content://` 媒体与文案，后台无悬浮窗权限时退化为带按钮的通知；`userId=999` 分身目标返回 `need_adb_user` 与可直接执行的 `adbHint`。桌面端 `airsend-ctl publish` 负责发起并在 `--adb` 时执行该命令。

内置 Agent 资源在 `resources/airsend-skill/`（`SKILL.md` 与 `scripts/airsend-ctl`），由 App 打进包内，设置页“命令行与 Agent”可直接安装到 `~/.agents/skills/airsend/` 与 `~/.local/bin/airsend-ctl`。品牌图标与菜单栏雨燕图标位于 `assets/`、`brand/`、`android/res/mipmap-*/` 与 `site/assets/`，App Store 双语上架元数据位于 `store/`。

开源项目文档入口见 [README.md](README.md)（内含 `README.zh-CN.md`、`CONTRIBUTING.md`、`CODE_OF_CONDUCT.md`、`SECURITY.md`、`CHANGELOG.md`、`NOTICE` 与 `LICENSE`）。

## 常用命令

```bash
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web
go tool nsgo build -target macos_arm64,android_arm64,ios,web -installers=false
./android/build.sh   # 宿主 APK（含无障碍服务），输出 dist/releases/airsend-<version>-android-arm64.apk
./ios-install.sh     # 需传入 IOS_PROFILE、IOS_IDENTITY 与 IOS_DEVICE（或位置参数），签名并侧载到 iPhone
```

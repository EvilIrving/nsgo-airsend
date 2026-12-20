# AirSend (快传 · AirPipe v1)

基于 NSGo v0.7.0 与自研二进制全双工帧多路复用协议 `AirPipe v1` 构建的零扫码跨端直传与通用剪贴板同步工具。

## 协议与架构 (`internal/airpipe`)

- `identity.go`：生成并持久化 Ed25519 密钥对（`NodeID = SHA256(pubKey)[:16]`），强制双向 TLS 1.3（`tls.VersionTLS13` + `RequireAnyClientCert`），由对端证书公钥直接派生真实 `NodeID`。
- `wire.go` & `session.go`：单条持久 TCP+TLS 1.3 长连接（`:53319`，`TCP_NODELAY`）上的 14 字节定长二进制帧多路复用器（`"AP" | Ver(1) | Type(1) | Flags(2) | StreamID(4) | Len(4)`）。写协程采用双队列优先级调度，`ctrlCh`（`PING/PONG` 4 秒 RTT 心跳、`CLIP_TEXT` 剪贴板文本、`STREAM_ACK/ABORT`）始终抢占 `dataCh`（`64 KiB` 文件与剪贴板图片分片），大文件满速传输期间剪贴板同步依然在毫秒级送达；文件传输采用 `0-RTT` 直推（`STREAM_OPEN -> STREAM_DATA -> STREAM_CLOSE(32B SHA-256)`），经 `.part` 临时文件校验 SHA-256 后原子落盘至 `Downloads`。
- `radar.go` & `bus.go`：四层零扫码自动组网与切网自愈。同时使用 23+N 字节紧凑二进制 UDP 信标（每个物理网卡的子网定向广播如 `10.146.178.255:53319`、`255.255.255.255:53319`、`239.255.77.77:53319`）、`_airpipe._tcp` 原生 Bonjour/NSD、历史端点秒连缓存、以及过滤虚拟网卡后的 128 并发 `180 ms` `/24` 子网 TCP 雷达（约 320 ms 扫完整个热点网段）。双端同时互拨时按 `NodeID` 字典序确定性去重收敛为单条全双工连接，单向热点防火墙阻断时由可达方建连后双向复用。
- `app.go`、`view.go`、`keepalive.go` 与 `bglease_ios.go`：无扫码零弹窗交互与双端后台保活。桌面端常驻菜单栏（`Alt+Space` 呼出面板）并通过系统剪贴板变更计数自动双向同步复制的文字、截图与文件；Android 端开启 `data_sync` 前台服务、`PARTIAL_WAKE_LOCK` 与 `MulticastLock` 实现锁屏常驻接收与进度栏同步；iOS 端接入系统分享扩展（`mobile.OnShared`）、`BGTaskScheduler` 后台刷新、传输防熄屏唤醒锁（`KeepAwake`）以及 `UIApplication.beginBackgroundTask` 切后台执行租约（冻结前主动发 TCP FIN、回前台毫秒级漫游重连），并在本地网络或通知权限被拒时提供直跳系统设置横幅。

## 常用命令

```bash
go tool nsgo i18n
go tool nsgo test -v . ./internal/airpipe
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web
go tool nsgo build -target macos_arm64,android_arm64,ios,web -installers=false
```

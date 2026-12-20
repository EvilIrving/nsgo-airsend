# AirSend (快传)

基于 NSGo v0.7.0 与 LocalSend v2.2 协议实现的零确认局域网与手机热点直传工具，同时兼容官方 LocalSend 客户端与免安装的手机网页直连。

## 核心架构

- `internal/drop/mux.go`：单端口 `:53317` 首字节协议分流器（`0x16` 走双向自签名证书固定 TLS 服务 LocalSend 原生节点，明文 HTTP 走内嵌网页直连与 HTTP 节点），彻底消除自签名证书导致的手机浏览器拦截。
- `internal/drop/discovery.go`：四层自动发现与热点保活引擎。过滤 `utun`/`tun` 及 `198.18.0.0/15` 虚拟网卡，每 3 秒检测网卡子网切换并自动重绑 `224.0.0.167:53317` 多播，每 5 秒发送多播心跳，每 7 秒对已知节点做存活探针；在屏蔽多播的手机热点网络下，64 并发 `220 ms` TCP 预检可在 0.9 秒内扫完整个 `/24` 网段并优先探测 `.1` 与邻居网关。
- `internal/drop/server.go` & `internal/drop/web.go`：默认开启免确认接收。收到纯文本（LocalSend `text/plain` `Preview` 或网页直推）直接返回 `204 No Content` 并写入系统剪贴板，不落盘产生垃圾 `.txt`；收到文件经 `.part` 临时文件做 SHA-256 校验后原子重命名至系统 `Downloads` 目录；网页端通过 `/api/web/events` SSE 长连接自动注册为在线投递目标并实时双向推送。
- `main.go`、`app.go`、`view.go`：NSGo 跨端界面。桌面端常驻菜单栏（`Alt+Space` 呼出悬浮面板，关闭主窗口不退出后台接收）并支持文件拖入即发与已收文件拖出（`DragFiles`）；移动端接入系统分享面板（`mobile.OnShared`）与 `_localsend._tcp` Bonjour/NSD 服务发现。

## 常用命令

```bash
go tool nsgo i18n
go tool nsgo test -v . ./internal/drop
go tool nsgo check -target macos_arm64,ios,android_arm64,windows_x64,linux_x64,web
go tool nsgo dev
go tool nsgo build -target macos_arm64,android_arm64,ios,web
```

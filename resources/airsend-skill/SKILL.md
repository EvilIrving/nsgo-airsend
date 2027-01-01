---
name: airsend
description: "通过本机运行的 AirSend 快传与手机或其他电脑直传文字、剪贴板截图、文件、文件夹、实况与动态照片，读取对端刚发到本机的文件与文字记录（feed），管理我的设备配对与锁屏待发信箱（outbox），或把标题、正文、话题与本地媒体推到手机打开小红书、抖音、Threads、X、Instagram、即刻、Reddit、朋友圈编辑页并停在发布按钮前。"
---

# AirSend 快传

桌面端 AirSend 运行时会在本机应用数据目录暴露控制接口，配套命令行客户端 `airsend-ctl`（位于 `~/.local/bin/airsend-ctl` 或技能目录下的 `scripts/airsend-ctl`）。两端在同一 Wi-Fi、个人热点、Apple AWDL 点对点无线直连、桌面 USB ADB 数据线或 Tailscale / WireGuard / ZeroTier 虚拟组网下自动发现并建立双向 TLS 1.3 长连接，无需扫码或账号。

控制端点默认路径如下，可用环境变量 `AIRSEND_SOCK` 或 `--sock` 覆盖：
- macOS：`~/Library/Application Support/work.onecat.airsend/ctl.sock`（权限 `0600`）
- Linux：`${XDG_DATA_HOME:-~/.local/share}/work.onecat.airsend/ctl.sock`（权限 `0600`）
- Windows：`%APPDATA%\work.onecat.airsend\ctl.endpoint.json`（本机回环 TCP 端口加 256 位随机 `token`，`airsend-ctl` 自动读取并鉴权）

通过 USB ADB 数据线或本机同账号 Tailscale 连上的设备会自动识别为「我的设备」。同一 Wi-Fi 下的未配对设备首次收到发送请求时，会在接收端顶部弹出「接收 / 始终自动接收 / 拒绝」单卡，未确认前不写盘也不改剪贴板；点一次「始终自动接收」或执行 `airsend-ctl pair` 即可完成双端双向绑定。成为「我的设备」后支持免确认直收直发、剪贴板双向自动同步，以及对端锁屏休眠时的本机待发信箱（`--queue`，对端唤醒重连后自动送达）。

## 常用命令

```bash
# 节点状态、连接与配对
airsend-ctl status                                   # 查看本机节点、接收目录、隐私开关、在线设备与休眠设备
airsend-ctl peers                                    # 列出在线设备（含 linkKind: usb/direct/lan/overlay）与休眠信任设备
airsend-ctl peers --peer ios --wait 6                # 触发漫游扫描并最多等待 6 秒直到目标上线
airsend-ctl connect 192.168.1.23                     # 手动直连指定 IP、Tailscale 地址或 .local 主机（默认端口 53319）
airsend-ctl roam --wait 2                            # 立即刷新 UDP/AWDL/USB-ADB/Tailnet/子网发现
airsend-ctl pair --peer android                      # 向在线设备发起双向绑定请求（加 --untrust 解除绑定）

# 发送文字、剪贴板图片、文件、目录与相册媒体
airsend-ctl text "发到对端剪贴板的文字" --peer android
airsend-ctl text "锁屏待发内容" --peer ios --queue     # 目标处于休眠时排入本机待发信箱，唤醒即自动送达
airsend-ctl image /abs/shot.png --peer ios           # 把 PNG/JPEG/GIF 直接推入对端系统剪贴板（传 - 从 stdin 读取）
airsend-ctl files /abs/a.mp4 /abs/project-dir --peer android
airsend-ctl files /abs/report.pdf --peer macos --clipboard  # 写入对端电脑系统文件剪贴板，可直接 Cmd+V / Ctrl+V 粘贴
airsend-ctl files /abs/archive.zip --peer ios --queue
airsend-ctl photos /abs/01.jpg /abs/02.jpg --peer ios       # 按顺序导入手机系统相册（支持目录、视频、RAW、实况与动态照片）

# 读取手机刚发到本机的记录与管理待发信箱
airsend-ctl feed --direction in --limit 5            # 查看本机刚收到的文件落盘路径、截图或剪贴板文字
airsend-ctl outbox                                   # 查看待发信箱队列（传 --cancel ob-xxx 取消待发项）

# 推送结构化社交平台草稿（停在发布按钮前）
airsend-ctl publish --peer android --target xhs \
  --title "标题" --body "正文" --tag "话题1" --tag "话题2" \
  --media /abs/01.jpg --media /abs/02.jpg
```

`--peer` 可填设备别名、NodeID 前缀（至少 6 位十六进制）或平台名（`android`、`ios`、`macos`、`windows`、`linux`）。不传 `--peer` 时，若当前仅有一台信任设备（或仅有一台在线设备且未开启手动确认目标），会自动选中。`text`、`files`、`photos` 默认静默投递（`quiet: true`），加 `--notify` 会在接收端写入最近记录并弹出提示。

## 文件、目录与跨端相册细节

- `files` 支持混合传入普通文件与文件夹。文件夹会递归保留 `<目录名>/子路径` 层级（穿透 macOS `.app`、`.rtfd`、`.xcodeproj` 包目录，自动跳过 `.DS_Store`、`._*`、`.git`），海量小文件走二进制归档帧合并直推，大视频每 `4 MiB` 记录落盘检查点并在断网重连后自动断点续传；单次发送 4 个及以上顶层散文件到桌面端时，接收端会自动归入 `<设备名> YYYY-MM-DD HH.MM.SS` 批次子目录。iOS 非相册文件落在系统「文件」可见的 `On My iPhone/AirSend`，Android 默认落在 `Download/AirSend`。
- `photos` 支持图片、相机 RAW/ProRAW、视频与媒体目录。默认反向插入保证 `01` 在手机相册排在最前（加 `--no-reverse` 保持原序）；同目录同文件名的实况照片对（如 `IMG_0001.HEIC` + `IMG_0001.MOV` 或 `.JPG` + `.MP4`）在反转时自动成组保序，iOS 与 Android 之间双向无损互通实况照片（Live Photo）与动态照片（Motion Photo）。
- 用户刚从手机发了截图、照片、日志或链接到电脑时，执行 `airsend-ctl feed --direction in` 即可从返回的 `path`、`batchDir`、`children` 或 `text` 字段拿到准确落盘位置与全文。

## publish 结构化草稿

`publish` 把标题、正文、话题（`--tag` 可重复）、链接（`--url`）与本地图片或视频（`--media` 可重复，先流式落入对端私有 `publish-staging` 目录，不污染个人相册）发往手机，输出 JSON 中的 `publish.status` 与 `publish.via` 表示执行结果：
- `--target`：`xhs`（小红书）、`douyin`（抖音）、`threads`、`x`、`ig`（Instagram）、`jike`（即刻）、`reddit`、`wechat_timeline`（微信朋友圈）。
- `--mode`：`auto`（默认）、`scheme`、`share`、`clipboard`。
- `--copy-field`：`both`（默认）、`title`、`body`，指定写入接收端剪贴板的字段。
- `--user-id` 与 `--adb`：Android 应用分身空间传 `--user-id 999`，手机端会准备媒体 `uriList` 并返回 `status: "need_adb_user"` 与 `adbHint`；加 `--adb` 时由本机 `airsend-ctl` 使用白名单参数调用 `adb shell am start --user <id>` 拉起分身应用。

各平台路由与回执规则：
- Threads、X：纯文字草稿（或 `--mode scheme`、iOS/桌面端）直接打开官方网页 Intent 填入标题、正文与话题，回执 `launched / scheme`。Android 端在 `auto` 模式下若附带 `--media`，会自动改走原生媒体填框或系统分享面板，避免网页链接丢掉图片和视频。
- Android 无障碍自动填框（需在系统设置开启“快传”无障碍服务，填框匹配规则位于 `<DataDir>/publish-rules.json`）：支持 `xhs`、`douyin`（需带媒体）、`jike`、`ig`（需带媒体）、`reddit`、`wechat_timeline`（需带媒体）。填框完成回执 `launched / a11y`；部分填入或超时回执 `pending_tap / a11y`；未开启无障碍时回退系统分享面板并回执 `pending_tap / share_sheet`。
- 小红书的话题标签不会直接塞进正文输入框，`#话题` 会单独写入手机剪贴板，进入编辑页后手动粘贴即可触发小红书原生蓝色话题关联。vivo 等机型开启小红书双开时系统会弹一次应用选择框，主空间点主应用，分身传 `--user-id 999`。
- Android 端 AirSend 处于后台收到草稿时，若有悬浮窗权限会弹出悬浮发帖卡（回执 `pending_tap / overlay`），否则发送带复制按钮的通知（回执 `pending_tap / notification`）。
- 所有平台都在发布按钮前停住，由真人核对后点击发布。

## 直接读写本机 IPC

不经 Python 脚本直接调用时，向 `ctl.sock`（或 `ctl.endpoint.json` 中的回环 TCP 地址，TCP 模式需在请求 JSON 顶层附带 `"token"`）发送单行以 `\n` 结尾的 JSON，服务端返回单行 JSON：

```json
{"op":"status"}
{"op":"peers","waitMs":3000}
{"op":"connect","addr":"192.168.1.23:53319","waitMs":5000}
{"op":"roam","waitMs":1500}
{"op":"pair","peer":"android","waitMs":65000}
{"op":"untrust","peer":"android"}
{"op":"send_text","peer":"android","text":"正文","quiet":true,"queue":false}
{"op":"send_clip_image","peer":"ios","paths":["/abs/shot.png"]}
{"op":"send_files","peer":"android","paths":["/abs/folder","/abs/a.mp4"],"quiet":true,"clipboard":false,"queue":false}
{"op":"send_photos","peer":"ios","paths":["/abs/IMG_01.HEIC","/abs/IMG_01.MOV"],"reverse":true,"quiet":true}
{"op":"feed","direction":"in","limit":10}
{"op":"outbox"}
{"op":"outbox","cancelId":"ob-1a2b3c"}
{"op":"publish","peer":"android","paths":["/abs/01.jpg"],"draft":{"target":"xhs","title":"标题","body":"正文","tags":["话题"],"mode":"auto"}}
```

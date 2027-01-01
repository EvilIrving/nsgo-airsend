---
name: airsend
description: "用 AirSend 快传把标题、正文、话题和本地媒体送到已连接的手机，自动打开发布页并填好内容，停在发布按钮前。需要从电脑推送文字、文件、图片到手机，或让 Agent 代发小红书、Threads、X、即刻等平台草稿时使用。"
---

# AirSend 快传

AirSend 在 Mac 上运行后会在本机开一个控制 socket，附带命令行客户端 `airsend-ctl`。手机端装 AirSend 并和 Mac 连上同一 Wi-Fi 后，两边会自动发现并建立加密直连，不需要扫码或登录。

## 前置

- Mac 端 AirSend 正在运行（菜单栏有图标）。控制 socket 默认在 `~/Library/Application Support/work.onecat.airsend/ctl.sock`，权限 `0600`，可用环境变量 `AIRSEND_SOCK` 覆盖。
- 手机端 AirSend 已安装并在线（同一 Wi-Fi、个人热点或 USB ADB 有线直连均可）。Android 端做自动填框还需要在系统设置里启用无障碍服务“快传”。
- 用 `peers` 确认目标设备在线（返回包含 `trusted` 字段；如果手机尚未将 Mac 设为信任设备，发送时手机顶部会弹出「接收 / 信任并接收 / 拒绝」单卡，点一次「信任并接收」后后续即可免确认直达）。

## 命令行

```bash
airsend-ctl peers                                    # 列出在线设备
airsend-ctl text "要发到手机剪贴板的文字" --peer android
airsend-ctl files /abs/photo.jpg --peer android      # 推文件到手机下载目录
airsend-ctl photos /abs/01.jpg /abs/02.jpg --peer android  # 按顺序存进手机相册
airsend-ctl publish --peer android --target xhs \
  --title "标题" --body "正文" --tag "话题1" --tag "话题2" \
  --media /abs/01.jpg --media /abs/02.jpg
```

`--peer` 可以填设备别名、ID 前缀或平台（`android`、`ios`）。不传时如果只有一台设备会自动选中。

### publish

把一条结构化草稿送到手机：`--title`、`--body`、`--tag`（可重复）、`--url`、`--media`（可重复，本地图片或视频）。

- `--target` 指定目标 App：`xhs`（小红书）、`douyin`（抖音）、`threads`、`x`、`ig`（Instagram）、`jike`（即刻）、`reddit`、`wechat_timeline`。
- `--mode`：`auto`（默认）、`scheme`、`share`、`clipboard`。
- `--copy-field`：`both`（默认）、`title`、`body`，控制写进剪贴板的内容。
- `--user-id`：Android 用户空间，分身 App 传 `999`，回执会返回 `adbHint`；加 `--adb` 会自动执行。
- 命令输出 JSON，关键看 `publish.status` 和 `publish.via`：`launched` 已打开编辑页，`pending_tap` 已填好或等待用户点通知/悬浮卡片，`clipboard_only` 只写了剪贴板，`need_adb_user` 需要处理分身，`failed` 看 `error`。

## 各平台行为

- Threads、X：直接打开官方网页 Intent 预填标题、正文和话题，停在发布按钮前，回执 `launched / scheme`。
- 即刻、小红书：Android 端由无障碍服务打开目标编辑页并填标题、正文，带图时直接交接本地图片，停在发布按钮前，回执 `pending_tap / a11y`。
- 小红书不自动填话题，`#话题` 单独放在手机剪贴板里，进编辑页后手动粘贴，粘贴后小红书会转成蓝色话题链接。
- 小红书在 vivo 双开会弹一次“选择要使用的应用”，需要点主应用；分身目标传 `--user-id 999`。
- 其他目标：Android 上用系统分享面板带文案和本地媒体；无法自动填框时文案始终在剪贴板里。
- AirSend 不会自动点发布，所有平台都停在发布确认页，等真人确认。

## 直接调用 socket

不走命令行时，向 `ctl.sock` 写一行 JSON 即可：

```json
{"op":"peers"}
{"op":"send_text","peer":"android","text":"正文","quiet":true}
{"op":"publish","peer":"android","paths":["/abs/01.jpg"],"draft":{"target":"xhs","title":"标题","body":"正文","tags":["话题"],"mode":"auto"}}
```

返回一行 JSON。`op` 支持 `peers`、`send_text`、`send_files`、`send_photos`、`publish`。

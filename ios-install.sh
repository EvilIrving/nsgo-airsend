#!/bin/bash
# Builds the iOS app and sideloads it to a connected iPhone using your local
# development provisioning profile and signing identity.
#
# Required environment variables:
#   IOS_PROFILE   Path to your .mobileprovision file
#   IOS_IDENTITY  Code signing identity name from Keychain
#   IOS_DEVICE    Target device UDID (or pass as the first argument)
# Optional:
#   IOS_TEAM_ID   Apple Team ID (read from IOS_PROFILE if omitted)
set -euo pipefail
cd "$(dirname "$0")"

DEVICE="${1:-${IOS_DEVICE:-}}"
PROFILE="${IOS_PROFILE:-}"
IDENTITY="${IOS_IDENTITY:-}"
TEAM_ID="${IOS_TEAM_ID:-}"

if [ -z "$DEVICE" ] || [ -z "$PROFILE" ] || [ -z "$IDENTITY" ]; then
  echo "Usage: IOS_PROFILE=/path/to.mobileprovision IOS_IDENTITY='Apple Development: ...' $0 <device-udid>" >&2
  echo "You can also set IOS_DEVICE instead of passing <device-udid>." >&2
  exit 1
fi
if [ ! -f "$PROFILE" ]; then
  echo "Provisioning profile not found: $PROFILE" >&2
  exit 1
fi
if [ -z "$TEAM_ID" ]; then
  TEAM_ID="$(security cms -D -i "$PROFILE" | plutil -extract TeamIdentifier.0 raw -o - -)"
fi

APP_ID="$(awk '/^id:/ {print $2}' nsgo.yaml)"
VER="$(awk '/^version:/ {print $2}' nsgo.yaml)"
WORK=.nsgo/run/ios-sideload
go tool nsgo build -target ios -installers=false >/dev/null
rm -rf "$WORK" && mkdir -p "$WORK"
cp -R "dist/AirSend-$VER-ios/AirSend.app" "$WORK/AirSend.app"
cp "$PROFILE" "$WORK/AirSend.app/embedded.mobileprovision"
cat > "$WORK/App.entitlements" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "https://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>application-identifier</key><string>${TEAM_ID}.${APP_ID}</string>
<key>com.apple.developer.team-identifier</key><string>${TEAM_ID}</string>
<key>get-task-allow</key><true/>
<key>keychain-access-groups</key><array><string>${TEAM_ID}.${APP_ID}</string></array>
</dict></plist>
PLIST
if [ -d "$WORK/AirSend.app/PlugIns/NSGoShare.appex" ]; then
  cp "$PROFILE" "$WORK/AirSend.app/PlugIns/NSGoShare.appex/embedded.mobileprovision"
  cat > "$WORK/Share.entitlements" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "https://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>application-identifier</key><string>${TEAM_ID}.${APP_ID}.share</string>
<key>com.apple.developer.team-identifier</key><string>${TEAM_ID}</string>
<key>get-task-allow</key><true/>
<key>keychain-access-groups</key><array><string>${TEAM_ID}.${APP_ID}.share</string></array>
</dict></plist>
PLIST
  codesign --force --sign "$IDENTITY" --entitlements "$WORK/Share.entitlements" --timestamp=none "$WORK/AirSend.app/PlugIns/NSGoShare.appex" >/dev/null 2>&1
fi
codesign --force --sign "$IDENTITY" --entitlements "$WORK/App.entitlements" --timestamp=none "$WORK/AirSend.app" >/dev/null 2>&1
xcrun devicectl device install app --device "$DEVICE" "$WORK/AirSend.app" 2>&1 | tail -2
xcrun devicectl device process launch --device "$DEVICE" "$APP_ID" 2>&1 | tail -1

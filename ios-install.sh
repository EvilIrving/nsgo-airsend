#!/bin/bash
# Builds the iOS app and sideloads it to a connected iPhone using your local
# development provisioning profile and signing identity.
#
# Required environment variables:
#   IOS_PROFILE   Path to your .mobileprovision file
#   IOS_IDENTITY  Code signing identity name from Keychain
#   IOS_DEVICE    Target device UDID (or pass as the first argument)
# Optional:
#   IOS_SHARE_PROFILE  Path to Share Extension .mobileprovision (defaults to IOS_PROFILE)
#   IOS_TEAM_ID        Apple Team ID (read from IOS_PROFILE if omitted)
set -euo pipefail
cd "$(dirname "$0")"

DEVICE="${1:-${IOS_DEVICE:-}}"
PROFILE="${IOS_PROFILE:-}"
SHARE_PROFILE="${IOS_SHARE_PROFILE:-$PROFILE}"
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
PROF_APP_ID="$(security cms -D -i "$PROFILE" | plutil -extract Entitlements.application-identifier raw -o - - 2>/dev/null || true)"
if [ -n "$PROF_APP_ID" ] && [[ "$PROF_APP_ID" != *"*" ]]; then
  EXTRACTED_ID="${PROF_APP_ID#${TEAM_ID}.}"
  if [ -n "$EXTRACTED_ID" ]; then
    APP_ID="$EXTRACTED_ID"
  fi
fi

VER="$(awk '/^version:/ {print $2}' nsgo.yaml)"
WORK=.nsgo/run/ios-sideload
go tool nsgo build -target ios -installers=false >/dev/null
rm -rf "$WORK" && mkdir -p "$WORK"
cp -R "dist/AirSend-$VER-ios/AirSend.app" "$WORK/AirSend.app"
plutil -replace CFBundleIdentifier -string "$APP_ID" "$WORK/AirSend.app/Info.plist"
cp "$PROFILE" "$WORK/AirSend.app/embedded.mobileprovision"

APP_GROUP="$(security cms -D -i "$PROFILE" | plutil -extract Entitlements.com\.apple\.security\.application-groups.0 raw -o - - 2>/dev/null || true)"
GROUP_XML=""
if [ -n "$APP_GROUP" ]; then
  GROUP_XML="<key>com.apple.security.application-groups</key><array><string>${APP_GROUP}</string></array>"
  plutil -replace NSGoShareAppGroup -string "$APP_GROUP" "$WORK/AirSend.app/Info.plist" 2>/dev/null || true
fi

cat > "$WORK/App.entitlements" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "https://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>application-identifier</key><string>${TEAM_ID}.${APP_ID}</string>
<key>com.apple.developer.team-identifier</key><string>${TEAM_ID}</string>
<key>get-task-allow</key><true/>
<key>keychain-access-groups</key><array><string>${TEAM_ID}.${APP_ID}</string></array>
${GROUP_XML}
</dict></plist>
PLIST
if [ -d "$WORK/AirSend.app/PlugIns/NSGoShare.appex" ]; then
  SHARE_BUNDLE_ID="${APP_ID}.share"
  if [ -f "$SHARE_PROFILE" ]; then
    PROF_SHARE_ID="$(security cms -D -i "$SHARE_PROFILE" | plutil -extract Entitlements.application-identifier raw -o - - 2>/dev/null || true)"
    if [ -n "$PROF_SHARE_ID" ] && [[ "$PROF_SHARE_ID" != *"*" ]]; then
      EXTRACTED_SHARE_ID="${PROF_SHARE_ID#${TEAM_ID}.}"
      if [ -n "$EXTRACTED_SHARE_ID" ]; then
        SHARE_BUNDLE_ID="$EXTRACTED_SHARE_ID"
      fi
    fi
    cp "$SHARE_PROFILE" "$WORK/AirSend.app/PlugIns/NSGoShare.appex/embedded.mobileprovision"
  fi
  plutil -replace CFBundleIdentifier -string "$SHARE_BUNDLE_ID" "$WORK/AirSend.app/PlugIns/NSGoShare.appex/Info.plist"
  SHARE_GROUP="$(security cms -D -i "$SHARE_PROFILE" | plutil -extract Entitlements.com\.apple\.security\.application-groups.0 raw -o - - 2>/dev/null || true)"
  SHARE_GROUP_XML=""
  if [ -n "$SHARE_GROUP" ]; then
    SHARE_GROUP_XML="<key>com.apple.security.application-groups</key><array><string>${SHARE_GROUP}</string></array>"
    plutil -replace NSGoShareAppGroup -string "$SHARE_GROUP" "$WORK/AirSend.app/PlugIns/NSGoShare.appex/Info.plist" 2>/dev/null || true
  fi
  cat > "$WORK/Share.entitlements" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "https://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>application-identifier</key><string>${TEAM_ID}.${SHARE_BUNDLE_ID}</string>
<key>com.apple.developer.team-identifier</key><string>${TEAM_ID}</string>
<key>get-task-allow</key><true/>
<key>keychain-access-groups</key><array><string>${TEAM_ID}.${SHARE_BUNDLE_ID}</string></array>
${SHARE_GROUP_XML}
</dict></plist>
PLIST
  codesign --force --sign "$IDENTITY" --entitlements "$WORK/Share.entitlements" --generate-entitlement-der --timestamp=none "$WORK/AirSend.app/PlugIns/NSGoShare.appex" >/dev/null 2>&1
fi
codesign --force --sign "$IDENTITY" --entitlements "$WORK/App.entitlements" --generate-entitlement-der --timestamp=none "$WORK/AirSend.app" >/dev/null 2>&1
xcrun devicectl device install app --device "$DEVICE" "$WORK/AirSend.app" 2>&1 | tail -2
xcrun devicectl device process launch --device "$DEVICE" "$APP_ID" 2>&1 | tail -1

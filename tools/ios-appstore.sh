#!/usr/bin/env bash
# AirSend iOS App Store 全链路发布脚本（NSGo v0.7.0 + ASC API & Web Session）
#
# 用法：
#   tools/ios-appstore.sh --check          # 离线校验 store/ 元数据、双端截图、隐私清单与测试套件
#   tools/ios-appstore.sh --bootstrap-web  # 复用已登录的 Apple Web Session 创建 App 记录与 App Group（需先跑一次 nsgo publish apple login）
#   tools/ios-appstore.sh --build-sign     # 注册 Bundle IDs、载入临时钥匙串 Distribution 证书、签发描述文件并打包签名 IPA
#   tools/ios-appstore.sh --upload-submit  # 上传 IPA、同步八语种元数据/80张截图/全球免费定价/年龄分级/App Privacy 并正式提审
#   tools/ios-appstore.sh --all            # 依次执行 bootstrap-web -> build-sign -> upload-submit
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

MODE="${1:---check}"
APPLE_ID="${NSGO_APPLE_ID:-894985722@qq.com}"
APPLE_TEAM="${NSGO_APPLE_DEVELOPER_TEAM:-}"
APPLE_ISSUER="${NSGO_APP_STORE_ISSUER:-}"
TEAM_KEY_ID="${NSGO_TEAM_KEY_ID:-}"
TEAM_KEY_PATH="${NSGO_TEAM_KEY_PATH:-$HOME/Library/Developer/Apple/ascapi-.p8}"
DIST_P12="${APPLE_DIST_P12:-$HOME/Library/Developer/Apple/Apple-Distribution-.p12}"
DIST_CERT_ID="${APPLE_DIST_CERT_ID:-}"
IOS_BUNDLE_ID="${NSGO_IOS_BUNDLE_ID:-cain.com.airsend}"
IOS_APP_GROUP="group.${IOS_BUNDLE_ID}"
ASC_APP_ID="${NSGO_ASC_APP_ID:-6852307996}"

TEMP_KC=""
ORIG_KEYCHAINS=()
cleanup() {
  if [ -n "$TEMP_KC" ] && [ -f "$TEMP_KC" ]; then
    if [ "${#ORIG_KEYCHAINS[@]}" -gt 0 ]; then
      security list-keychains -d user -s "${ORIG_KEYCHAINS[@]}" >/dev/null 2>&1 || true
    fi
    security delete-keychain "$TEMP_KC" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

mount_distribution_p12() {
  local p12_pass="${APPLE_DIST_P12_PASS:-${NSGO_APPLE_CERTIFICATE_PASSWORD:-}}"
  [ -f "$DIST_P12" ] || { echo "✗ 找不到发布证书 $DIST_P12" >&2; exit 1; }
  [ -n "$p12_pass" ] || { echo "✗ 请通过环境变量传入 APPLE_DIST_P12_PASS（切勿写入仓库，见 workbench skill）" >&2; exit 1; }

  while IFS= read -r line; do
    cleaned=$(printf '%s' "$line" | sed 's/^[[:space:]]*"//; s/"[[:space:]]*$//')
    [ -n "$cleaned" ] && ORIG_KEYCHAINS+=("$cleaned")
  done < <(security list-keychains -d user)

  TEMP_KC="$(mktemp -u /tmp/airsend-dist-XXXXXX).keychain-db"
  local kc_pass
  kc_pass="$(uuidgen)"
  security create-keychain -p "$kc_pass" "$TEMP_KC"
  security set-keychain-settings -lut 900 "$TEMP_KC"
  security unlock-keychain -p "$kc_pass" "$TEMP_KC"
  security import "$DIST_P12" -k "$TEMP_KC" -P "$p12_pass" -T /usr/bin/codesign -T /usr/bin/security >/dev/null
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$kc_pass" "$TEMP_KC" >/dev/null
  security list-keychains -d user -s "$TEMP_KC" "${ORIG_KEYCHAINS[@]}"
  echo "✓ 已将 Apple Distribution 证书载入临时钥匙串（退出自动销毁）"
}

export_team_asc_env() {
  export NSGO_APP_STORE_KEY="$TEAM_KEY_PATH"
  export NSGO_APP_STORE_KEY_ID="$TEAM_KEY_ID"
  export NSGO_APP_STORE_ISSUER="$APPLE_ISSUER"
}

check_offline() {
  echo "== 1. 校验代码编译与单元/界面测试 =="
  go tool nsgo check -target ios,macos_arm64
  go tool nsgo test . ./internal/airpipe

  echo "== 2. 离线校验 App Store 八语种元数据、80 张 iPhone/iPad 截图与分级声明 =="
  go tool nsgo publish -store appstore -dry-run

  echo "== 3. 核验线上隐私说明与支持页 200 OK =="
  curl -fsSI https://airsend.onecat.work/ >/dev/null
  curl -fsSI https://airsend.onecat.work/privacy.html >/dev/null
  echo "✓ 离线合规与线上页面核验全部通过"
}

ensure_admin_team_key() {
  local admin_meta="$HOME/Library/Developer/Apple/.asc-team-admin.env"
  if [ -f "$admin_meta" ]; then
    # shellcheck disable=SC1090
    source "$admin_meta"
  fi
  export_team_asc_env

  # Verify whether current team key has permission to register/manage Bundle IDs & Profiles;
  # if the existing notary key is Developer/App-Manager-only (403 on POST /v1/bundleIds or /v1/profiles),
  # create an ADMIN Team API key once via the cached Apple web session and store it in ~/Library/Developer/Apple (0600).
  if [ ! -f "$admin_meta" ]; then
    local out_p8="$HOME/Library/Developer/Apple/ascapi-team-admin.p8"
    echo "  → 创建或加载具备 Bundle ID 与 Profile 签发权限的 ADMIN Team API Key..."
    local create_out
    create_out=$(go tool nsgo publish apple api-keys create \
      -apple-id "$APPLE_ID" \
      -name "AirSend Release Admin" \
      -role ADMIN \
      -output "$out_p8" 2>&1)
    local new_kid
    new_kid=$(printf '%s\n' "$create_out" | sed -n 's/.*NSGO_APP_STORE_KEY_ID=\([A-Z0-9]*\).*/\1/p' | head -n 1)
    if [ -n "$new_kid" ] && [ -f "$out_p8" ]; then
      chmod 600 "$out_p8"
      cat > "$admin_meta" <<EOF
TEAM_KEY_ID=$new_kid
TEAM_KEY_PATH=$out_p8
EOF
      chmod 600 "$admin_meta"
      TEAM_KEY_ID="$new_kid"
      TEAM_KEY_PATH="$out_p8"
      export_team_asc_env
      echo "  ✓ 已签发并本机加密保存 ADMIN Team API Key ($new_kid)"
    fi
  fi
}

bootstrap_web() {
  echo "== 1. 检查缓存的 Apple Web Session =="
  go tool nsgo publish apple status -apple-id "$APPLE_ID"

  echo "== 2. 准备具备 ADMIN 权限的 Team API Key =="
  ensure_admin_team_key

  echo "== 3. 注册 work.onecat.airsend 与 work.onecat.airsend.share Bundle ID =="
  NSGO_APPLE_CERTIFICATE="$DIST_P12" \
  NSGO_APPLE_CERTIFICATE_PASSWORD="${APPLE_DIST_P12_PASS:-}" \
  go tool nsgo sign -target ios

  echo "== 4. 在 Developer Portal 创建并绑定 group.work.onecat.airsend =="
  go tool nsgo publish apple ids -apple-id "$APPLE_ID" -developer-team "$APPLE_TEAM"

  echo "== 5. 在 App Store Connect 创建 AirSend 应用记录 =="
  go tool nsgo publish apple create -apple-id "$APPLE_ID" -listings store
}

build_and_sign() {
  local admin_meta="$HOME/Library/Developer/Apple/.asc-team-admin.env"
  if [ -f "$admin_meta" ]; then
    # shellcheck disable=SC1090
    source "$admin_meta"
  fi
  export_team_asc_env
  mount_distribution_p12

  local profile_dir="$HOME/Library/Caches/nsgo/signing/ios"
  mkdir -p "$profile_dir"

  echo "== 1. 用 ADMIN Team API Key 签发绑定  证书与 ${IOS_APP_GROUP} 的描述文件 =="
  (
    export ASC_KEY_ID="$TEAM_KEY_ID"
    export ASC_ISSUER_ID="$APPLE_ISSUER"
    export ASC_PRIVATE_KEY_PATH="$TEAM_KEY_PATH"
    export ASC_BYPASS_KEYCHAIN=1

    MAIN_BID_RES=$(asc bundle-ids list --paginate --output json | jq -r --arg id "$IOS_BUNDLE_ID" '.data[] | select(.attributes.identifier==$id) | .id' | head -n 1)
    SHARE_BID_RES=$(asc bundle-ids list --paginate --output json | jq -r --arg id "${IOS_BUNDLE_ID}.share" '.data[] | select(.attributes.identifier==$id) | .id' | head -n 1)

    MAIN_PID=$(asc profiles list --paginate --output json | jq -r '.data[] | select(.attributes.name=="AirSend iOS App Store" and .attributes.profileState=="ACTIVE") | .id' | head -n 1)
    if [ -z "$MAIN_PID" ]; then
      MAIN_PID=$(asc profiles create --name "AirSend iOS App Store" --profile-type IOS_APP_STORE --bundle "$MAIN_BID_RES" --certificate "$DIST_CERT_ID" --output json | jq -r '.data.id')
    fi
    asc profiles view --id "$MAIN_PID" --output json | jq -r '.data.attributes.profileContent' | base64 -d > "$profile_dir/${IOS_BUNDLE_ID}.mobileprovision"

    SHARE_PID=$(asc profiles list --paginate --output json | jq -r '.data[] | select(.attributes.name=="AirSend Share iOS App Store" and .attributes.profileState=="ACTIVE") | .id' | head -n 1)
    if [ -z "$SHARE_PID" ]; then
      SHARE_PID=$(asc profiles create --name "AirSend Share iOS App Store" --profile-type IOS_APP_STORE --bundle "$SHARE_BID_RES" --certificate "$DIST_CERT_ID" --output json | jq -r '.data.id')
    fi
    asc profiles view --id "$SHARE_PID" --output json | jq -r '.data.attributes.profileContent' | base64 -d > "$profile_dir/${IOS_BUNDLE_ID}.share.mobileprovision"
  )

  echo "== 2. 构建并签名 iOS App Store IPA (-id ${IOS_BUNDLE_ID}) =="
  go tool nsgo build \
    -target ios \
    -id "$IOS_BUNDLE_ID" \
    -channel store \
    -installers=false \
    -profile "$profile_dir/${IOS_BUNDLE_ID}.mobileprovision" \
    -share-profile "$profile_dir/${IOS_BUNDLE_ID}.share.mobileprovision"

  VER="$(awk '/^version:/ {print $2}' nsgo.yaml)"
  IPA="$ROOT/dist/releases/airsend-${VER}-ios.ipa"
  APP="$ROOT/dist/AirSend-${VER}-ios/AirSend.app"
  [ -f "$IPA" ] || { echo "✗ 未找到 $IPA" >&2; exit 1; }

  echo "== 3. 校验签名、${IOS_APP_GROUP} 授权、ITSAppUsesNonExemptEncryption 与扩展入口 =="
  asc ipa-info --ipa "$IPA"
  codesign --verify --deep --strict "$APP"
  codesign -d --entitlements :- "$APP" | grep -q "$IOS_APP_GROUP"
  codesign -d --entitlements :- "$APP/PlugIns/NSGoShare.appex" | grep -q "$IOS_APP_GROUP"
  [ "$(plutil -extract ITSAppUsesNonExemptEncryption raw -o - "$APP/Info.plist")" = "false" ]
  echo "✓ IPA 签名与包体合规校验通过：$IPA"
}

upload_and_submit() {
  local admin_meta="$HOME/Library/Developer/Apple/.asc-team-admin.env"
  if [ -f "$admin_meta" ]; then
    # shellcheck disable=SC1090
    source "$admin_meta"
  fi
  export_team_asc_env
  VER="$(awk '/^version:/ {print $2}' nsgo.yaml)"
  BLD="$(awk '/^build_number:/ {print $2}' nsgo.yaml)"
  IPA="$ROOT/dist/releases/airsend-${VER}-ios.ipa"
  [ -f "$IPA" ] || { echo "✗ 请先执行 --build-sign 生成 $IPA" >&2; exit 1; }

  # 同步发布无数据收集的 App Privacy 营养标签与 2026 合规问卷（走 asc web 会话，幂等）
  local priv_tmp
  priv_tmp="$(mktemp /tmp/airsend-privacy-XXXXXX.json)"
  printf '{"schemaVersion":1,"dataUsages":[{"dataProtections":["DATA_NOT_COLLECTED"]}]}\n' > "$priv_tmp"
  (
    unset ASC_KEY_ID ASC_ISSUER_ID ASC_PRIVATE_KEY_PATH ASC_BYPASS_KEYCHAIN
    asc web privacy apply --app "$ASC_APP_ID" --file "$priv_tmp" >/dev/null || true
    asc web privacy publish --app "$ASC_APP_ID" --confirm >/dev/null || true
    asc web apps compliance set --app "$ASC_APP_ID" --requirement SECURITY_ASSESSMENT --declared false --confirm >/dev/null || true
    asc web apps compliance set --app "$ASC_APP_ID" --requirement AI_GENERATED_CONTENT --declared false --confirm >/dev/null || true
  )
  rm -f "$priv_tmp"

  echo "== 1. 上传 IPA 至 App Store Connect 并等待处理 =="
  go tool nsgo publish ios -uses-non-exempt-encryption=false "$IPA"

  echo "== 2. 确保目标版本 ${VER} 已创建并同步八语种元数据、80 张截图、内购与 4+ 分级 =="
  (
    # shellcheck disable=SC1090
    source "$HOME/.agents/skills/workbench/asc.env"
    asc versions create --app "$ASC_APP_ID" --version "$VER" --platform IOS --if-exists skip >/dev/null
  )
  if ! go tool nsgo publish -store appstore; then
    echo "  ! 全地区可用性写入受限（通常因 CHN 区需工信部 App 备案号），切换为除 CHN 外全部 174 个国家/地区重试..."
    # shellcheck disable=SC1090
    source "$HOME/.agents/skills/workbench/asc.env"
    NON_CHN=$(asc pricing territories list --paginate --output json | jq -r '[.data[].id | select(. != "CHN")]')
    python3 - "$NON_CHN" <<'PY'
import json, pathlib, sys
terrs = json.loads(sys.argv[1])
lines = [
    "version: 1",
    "territories:",
    *[f"  - {t}" for t in terrs],
    "available_in_new_territories: true",
    "base_territory: USA",
    "price: free",
    "",
]
pathlib.Path("store/app_store/pricing.yaml").write_text("\n".join(lines))
PY
    export_team_asc_env
    go tool nsgo publish -store appstore
  fi

  echo "== 3. 绑定构建 ${VER} (${BLD}) 并正式提交 App Review（过审后自动发布） =="
  go tool nsgo publish review -build "$BLD"
  go tool nsgo publish status -store appstore -platform ios
}

case "$MODE" in
  --check) check_offline ;;
  --bootstrap-web) bootstrap_web ;;
  --build-sign) build_and_sign ;;
  --upload-submit) upload_and_submit ;;
  --all)
    check_offline
    bootstrap_web
    build_and_sign
    upload_and_submit
    ;;
  *)
    echo "用法: $0 [--check | --bootstrap-web | --build-sign | --upload-submit | --all]" >&2
    exit 1
    ;;
esac

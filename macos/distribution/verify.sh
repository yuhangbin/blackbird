#!/bin/bash
# Validate the actual bundle after signing, archive export and DMG mounting.
set -euo pipefail
app=$1
mode=$2
info="$app/Contents/Info.plist"
cli="$app/Contents/MacOS/blackbird"
helper="$app/Contents/MacOS/BlackbirdProxyHelper"
daemon=io.blackbirdproxy.Blackbird.ProxyHelper
die() { echo "校验失败 · $*" >&2; exit 1; }
[[ -x "$cli" && -x "$helper" && ! -L "$app" && ! -L "$cli" && ! -L "$helper" ]] || die "应用包不完整"
[[ $(plutil -extract CFBundleIconFile raw "$info") == Blackbird.icns &&
   -s "$app/Contents/Resources/Blackbird.icns" ]] || die "应用图标配置错误或文件缺失"
[[ -s "$app/Contents/Resources/ThirdPartyNotices.txt" ]] || die "缺少许可文件"
[[ $(plutil -extract CFBundleIdentifier raw "$info") == io.blackbirdproxy.Blackbird ]] || die "应用标识不符"
[[ $(plutil -extract LSMinimumSystemVersion raw "$info") == 13.0 ]] || die "最低系统版本不符"
codesign --verify --deep --strict "$app"
for binary in "$cli" "$helper"; do
  [[ $(lipo -archs "$binary") == arm64 ]] || die "需要纯 arm64 架构"
  [[ $(vtool -show-build "$binary" | awk '/minos/{print $2}') == 13.0 ]] || die "可执行文件最低系统版本不符"
  codesign -dvv "$binary" 2>&1 | grep -E 'flags=.*\(.*runtime' >/dev/null || die "未启用 Hardened Runtime"
  if otool -L "$binary" | awk 'NR>1 {print $1}' | grep -Ev '^(/usr/lib/|/System/Library/)' ; then
    die "发现非系统动态库"
  fi
done

case "$mode" in
  beta)
    [[ $(plutil -extract BlackbirdDistribution raw "$info") == beta ]] || die "内测标记不符"
    hash=$(plutil -extract BlackbirdLocalHelperCDHash raw "$info")
    [[ "$hash" =~ ^[0-9a-f]{40}$ ]] || die "本机 Helper 指纹错误"
    codesign --verify --strict -R="identifier \"$daemon\" and cdhash H\"$hash\"" "$helper"
    exit 0 ;;
  archive) cert='Apple Development' ;;
  developer-id|notarized) cert='Developer ID Application' ;;
  *) die "未知分发方式" ;;
esac
[[ $(plutil -extract BlackbirdDistribution raw "$info") != beta ]] || die "禁止使用内测包分发"
job="$app/Contents/Library/LaunchDaemons/$daemon.plist"
[[ $(plutil -extract BundleProgram raw "$job") == Contents/MacOS/BlackbirdProxyHelper ]] || die "后台服务路径错误"
[[ $(plutil -extract Label raw "$job") == "$daemon" ]] || die "后台服务名错误"
team=$(codesign -dv "$app" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
[[ "$team" =~ ^[A-Z0-9]{10}$ ]] || die "无有效签名团队"
if [[ -n ${EXPECTED_TEAM:-} && $team != "$EXPECTED_TEAM" ]]; then die "分发团队与归档不符"; fi
verify_signer() {
  local details requirement
  details=$(codesign -dvvv "$1" 2>&1)
  grep -F "Authority=$cert:" <<<"$details" >/dev/null || die "签名类型不符，要求 $cert"
  requirement="anchor apple generic and identifier \"$2\" and certificate leaf[subject.OU] = \"$team\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)"
  if [[ "$mode" != archive ]]; then
    grep '^Timestamp=' <<<"$details" >/dev/null || die "缺少安全时间戳"
    requirement+=" and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
  fi
  codesign --verify --strict -R="$requirement" "$1"
}
verify_signer "$app" io.blackbirdproxy.Blackbird
verify_signer "$helper" "$daemon"
if [[ "$mode" == notarized ]]; then
  xcrun stapler validate "$app"
  spctl --assess --type execute --verbose=2 "$app"
  if command -v syspolicy_check >/dev/null; then syspolicy_check distribution "$app"; fi
fi

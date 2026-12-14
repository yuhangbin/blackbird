#!/bin/bash
# Assemble and sign inside a private staging directory. Called by build.sh and release.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
stage=$1
identity=$2
mode=$3
app="$stage/Blackbird.app"
[[ -d "$stage" && ! -e "$app" && ! -L "$app" ]] || exit 1
daemon=io.blackbirdproxy.Blackbird.ProxyHelper
helper="$app/Contents/MacOS/BlackbirdProxyHelper"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp macos/Info.plist "$app/Contents/"
swift macos/distribution/artwork.swift "$stage" "${4:-}"
iconutil -c icns "$stage/Blackbird.iconset" -o "$app/Contents/Resources/Blackbird.icns"
build=(go build -trimpath -mod=readonly)
info="$app/Contents/Info.plist"
version=$(plutil -extract CFBundleShortVersionString raw "$info")
number=$(plutil -extract CFBundleVersion raw "$info")
ldflags=""
if [[ "$mode" != development ]]; then
  export GOOS=darwin GOARCH=arm64
  ldflags="-s -w"
  plutil -insert BlackbirdDistribution -string "$mode" "$info"
  plutil -insert CFBundleSupportedPlatforms -json '["MacOSX"]' "$info"
  ./macos/distribution/notices.sh > "$app/Contents/Resources/ThirdPartyNotices.txt"
  build+=(-buildvcs=false)
  if [[ "$mode" == beta ]]; then version="$version-beta.$number"; fi
fi
build+=(-ldflags "$ldflags -X main.version=$version -X main.buildNumber=$number")
if [[ "$identity" == - ]]; then
  build+=(-tags blackbird_local)
else
  mkdir -p "$app/Contents/Library/LaunchDaemons"
  cp "macos/$daemon.plist" "$app/Contents/Library/LaunchDaemons/"
  plutil -lint "$app/Contents/Library/LaunchDaemons/$daemon.plist"
fi
plutil -lint "$app/Contents/Info.plist"
export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
if [[ "$mode" != development ]]; then
  export CGO_CFLAGS="$CGO_CFLAGS -arch arm64" CGO_LDFLAGS="$CGO_LDFLAGS -arch arm64"
fi
"${build[@]}" -o "$app/Contents/MacOS/blackbird" .
"${build[@]}" -o "$helper" ./cmd/blackbird-helper
sign=(codesign --force --options runtime --sign "$identity")
if [[ "$mode" == developer-id ]]; then sign+=(--timestamp); fi
"${sign[@]}" --identifier "$daemon" "$helper"
if [[ "$identity" == - ]]; then
  hash=$(codesign -dvvv "$helper" 2>&1 | awk -F= '/^CDHash=/{print $2}')
  [[ "$hash" =~ ^[a-f0-9]{40}$ ]] || exit 1
  plutil -insert BlackbirdLocalHelperCDHash -string "$hash" "$app/Contents/Info.plist"
fi
"${sign[@]}" "$app"
codesign --verify --deep --strict --verbose=2 "$app"
if [[ "$identity" == - ]]; then
  codesign --verify --strict -R="identifier \"$daemon\" and cdhash H\"$hash\"" "$helper"
else
  team=$(codesign -dv "$app" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
  [[ "$team" =~ ^[A-Z0-9]{10}$ ]] || { echo "需要有效的 Apple 团队签名" >&2; exit 1; }
  verify() {
    codesign --verify --strict -R="anchor apple generic and identifier \"$2\" and certificate leaf[subject.OU] = \"$team\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)" "$1"
  }
  verify "$app" io.blackbirdproxy.Blackbird
  verify "$helper" "$daemon"
fi

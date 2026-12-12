#!/bin/bash
# Build a signed TUI bundle. Registration is a separate, explicit step.
set -euo pipefail
cd "$(dirname "$0")/.."
identity=${SIGN_IDENTITY:-}
if [[ -z "$identity" ]]; then
  identity=$(security find-identity -v -p codesigning | awk '/"Apple Development:/ {print $2}')
  if [[ ! "$identity" =~ ^[A-F0-9]{40}$ ]]; then
    echo "请通过 SIGN_IDENTITY 指定 Apple Development 或 Developer ID Application 签名身份" >&2
    exit 1
  fi
fi
mkdir -p bin
stage=$(mktemp -d "$PWD/bin/.build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/Blackbird.app"
daemon=io.blackbirdproxy.Blackbird.ProxyHelper
mkdir -p "$app/Contents/MacOS" "$app/Contents/Library/LaunchDaemons"
cp macos/Info.plist "$app/Contents/"
cp "macos/$daemon.plist" "$app/Contents/Library/LaunchDaemons/"
plutil -lint "$app/Contents/Info.plist" "$app/Contents/Library/LaunchDaemons/$daemon.plist"
export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
go build -trimpath -o "$app/Contents/MacOS/blackbird" .
go build -trimpath -o "$app/Contents/MacOS/BlackbirdProxyHelper" ./cmd/blackbird-helper
sign=(codesign --force --options runtime --sign "$identity")
"${sign[@]}" --identifier "$daemon" "$app/Contents/MacOS/BlackbirdProxyHelper"
"${sign[@]}" "$app"
codesign --verify --deep --strict --verbose=2 "$app"
team=$(codesign -dv "$app" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
[[ "$team" =~ ^[A-Z0-9]{10}$ ]] || { echo "需要有效的 Apple 团队签名" >&2; exit 1; }
verify() {
  codesign --verify --strict -R="anchor apple generic and identifier \"$2\" and certificate leaf[subject.OU] = \"$team\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)" "$1"
}
verify "$app" io.blackbirdproxy.Blackbird
verify "$app/Contents/MacOS/BlackbirdProxyHelper" "$daemon"
if [[ -e bin/Blackbird.app ]]; then mv bin/Blackbird.app "$stage/previous.app"; fi
mv "$app" bin/Blackbird.app
echo "已构建 bin/Blackbird.app"

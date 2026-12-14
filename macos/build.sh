#!/bin/bash
# Build a signed TUI bundle. Registration is a separate, explicit step.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# -gt 1 || ( $# -eq 1 && ${1:-} != --local ) ]]; then
  echo "用法 ./macos/build.sh [--local]" >&2
  exit 1
fi
if [[ ${1:-} == --local && ( -e bin/blackbird || -L bin/blackbird ) ]]; then
  if [[ -L bin/blackbird || ! -f bin/blackbird ]] ||
     ! grep -Fqx -e 'exec /Applications/Blackbird.app/Contents/MacOS/blackbird "$@"' \
                   -e '# Blackbird local launcher' bin/blackbird; then
    echo "保留已有 bin/blackbird。请先移走自定义启动器。" >&2
    exit 1
  fi
fi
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
if [[ ${1:-} == --local ]]; then
  cat > "$stage/blackbird" <<'SH'
#!/bin/sh
# Blackbird local launcher
dir=$(cd "$(dirname "$0")" && pwd -P) || exit 1
exec "$dir/Blackbird.app/Contents/MacOS/blackbird" "$@"
SH
  chmod 755 "$stage/blackbird"
  mv "$stage/blackbird" bin/blackbird
  echo "项目内 ./bin/blackbird 已指向本地签名包"
fi

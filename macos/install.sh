#!/bin/bash
# Run as the logged-in administrator from Terminal. Only the local helper
# installer needs sudo. Never run the build or the app itself as root.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# -gt 1 || ( $# -eq 1 && ${1:-} != --local ) || $EUID == 0 ]]; then
  echo "用法 ./macos/install.sh [--local]，请在普通用户终端运行" >&2
  exit 1
fi
src="$PWD/bin/Blackbird.app"
dest=/Applications/Blackbird.app
cli="$dest/Contents/MacOS/blackbird"
if [[ ${1:-} == --local ]]; then
  # Build from this checkout. Never accept a supplied ad-hoc bundle as a
  # trusted installer just because it claims the Blackbird identifier.
  SIGN_IDENTITY=- ./macos/build.sh
fi
if [[ ! -x "$src/Contents/MacOS/blackbird" ]]; then
  echo "请先执行 ./macos/build.sh。没有开发者证书可直接运行 ./macos/install.sh --local。" >&2
  exit 1
fi
if [[ ${1:-} == --local ]]; then
  hash=$(codesign -dvvv "$src" 2>&1 | awk -F= '/^CDHash=/{print $2}')
  [[ "$hash" =~ ^[a-f0-9]{40}$ ]] || exit 1
  signer="cdhash H\"$hash\""
else
  team=$(codesign -dv "$src" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
  [[ "$team" =~ ^[A-Z0-9]{10}$ ]] || { echo "没有 Apple 团队签名，请从可信源码运行 ./macos/install.sh --local。" >&2; exit 1; }
  signer="anchor apple generic and certificate leaf[subject.OU] = \"$team\""
fi
verify_app() {
  [[ ! -L "$1" ]] || return 1
  codesign --verify --strict --deep -R="$signer and identifier \"io.blackbirdproxy.Blackbird\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)" "$1"
}
verify_app "$src"
if [[ -e "$dest" || -L "$dest" ]]; then
  if ! verify_app "$dest" || ! diff -qr "$src" "$dest" >/dev/null; then
    echo "保留现有 ${dest}。请先彻底退出旧版，若已注册 Helper 请用旧版执行 helper uninstall，再将旧应用移出 /Applications 后重试。" >&2
    exit 1
  fi
else
  ditto "$src" "$dest"
fi
verify_app "$dest"

# A symlink can cause NSBundle to miss the app. exec the absolute path.
launcher=$(mktemp "$PWD/bin/.blackbird.XXXXXXXX")
trap 'rm -f "$launcher"' EXIT
printf '%s\n' '#!/bin/sh' 'exec /Applications/Blackbird.app/Contents/MacOS/blackbird "$@"' > "$launcher"
chmod 755 "$launcher"
mv -f "$launcher" bin/blackbird
echo "安装后请彻底退出旧版菜单栏与后台服务，再启动 ${dest}。"
exec "$cli" helper install

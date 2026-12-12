#!/bin/bash
# Run from a normal Terminal session. macOS handles the administrator approval.
set -euo pipefail
cd "$(dirname "$0")/.."
src="$PWD/bin/Blackbird.app"
dest=/Applications/Blackbird.app
cli="$dest/Contents/MacOS/blackbird"
if [[ ! -x "$src/Contents/MacOS/blackbird" ]]; then
  echo "请先执行 ./macos/build.sh" >&2
  exit 1
fi
team=$(codesign -dv "$src" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
[[ "$team" =~ ^[A-Z0-9]{10}$ ]] || { echo "无有效的 Apple 签名团队" >&2; exit 1; }
verify_app() {
  [[ ! -L "$1" ]] || return 1
  codesign --verify --strict --deep -R="anchor apple generic and identifier \"io.blackbirdproxy.Blackbird\" and certificate leaf[subject.OU] = \"$team\"" "$1"
}
verify_app "$src"
if [[ -e "$dest" || -L "$dest" ]]; then
  verify_app "$dest" || { echo "已存在其他应用，保留 $dest" >&2; exit 1; }
  if ! diff -qr "$src" "$dest" >/dev/null; then
    echo "请先退出正在运行的 Blackbird 并注销旧版 Helper，再将旧版 Blackbird.app 移出 /Applications。" >&2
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
exec "$cli" helper install

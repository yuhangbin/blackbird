#!/bin/bash
# Build the app and its helper. Registration is a separate, explicit step.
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
  if [[ -z "$identity" ]]; then
    identity=-
    echo "未找到 Apple Development 证书，使用本机临时签名。"
  elif [[ ! "$identity" =~ ^[A-F0-9]{40}$ ]]; then
    echo "找到多个签名身份，请通过 SIGN_IDENTITY 指定其中一个或用 - 选择本机临时签名" >&2
    exit 1
  fi
fi
mkdir -p bin
stage=$(mktemp -d "$PWD/bin/.build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/Blackbird.app"
./macos/bundle.sh "$stage" "$identity" development
if [[ -e bin/Blackbird.app ]]; then mv bin/Blackbird.app "$stage/previous.app"; fi
mv "$app" bin/Blackbird.app
echo "已构建 bin/Blackbird.app"
if [[ "$identity" == - ]]; then
  echo "仅供本机使用。安装应用和本机 Helper 请运行 ./macos/install.sh --local，需管理员授权。"
fi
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

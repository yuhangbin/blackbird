#!/bin/bash
# All output is staged independently of bin/Blackbird.app and /Applications.
set -euo pipefail
cd "$(dirname "$0")/.."
dist="$PWD/bin/distribution"
tools="$PWD/macos/distribution"
version=$(plutil -extract CFBundleShortVersionString raw macos/Info.plist)
build=$(plutil -extract CFBundleVersion raw macos/Info.plist)
name="Blackbird-$version-macOS-arm64"
archive="$dist/$name-$build.xcarchive"
die() { echo "$*" >&2; exit 1; }
[[ $# == 1 ]] || die "用法 ./macos/release.sh --beta | --archive | --submit | --export | --developer-id"
mkdir -p "$dist"
stage=$(mktemp -d "$dist/.build.XXXXXXXX")
mount="$stage/mount"
cleanup() {
  if [[ -d "$mount" ]] && mount | grep -F " on $mount (" >/dev/null; then
    hdiutil detach "$mount" || return
  fi
  rm -rf "$stage"
}
trap cleanup EXIT

select_identity() {
  local matches
  matches=$(security find-identity -v -p codesigning | awk -v kind="\"$1:" -v id="${SIGN_IDENTITY:-}" \
    'index($0,kind) && (id=="" || toupper(id)==$2) {print $2}')
  [[ "$matches" =~ ^[A-F0-9]{40}$ ]] || die "需要唯一有效的 $1 身份和私钥。多个身份时请指定 SIGN_IDENTITY 证书 SHA-1。"
  echo "$matches"
}
publish() {
  local file=$1
  (cd "$stage" && shasum -a 256 "$file" > "$file.sha256")
  mv "$stage/$file" "$stage/$file.sha256" "$dist/"
  (cd "$dist" && shasum -a 256 -c "$file.sha256")
  echo "已生成 $dist/$file"
}
verify_archive() {
  local props="$archive/Info.plist"
  [[ -f "$props" ]] || die "请先运行 ./macos/release.sh --archive"
  EXPECTED_TEAM=$(plutil -extract ApplicationProperties.Team raw "$props")
  export EXPECTED_TEAM
  "$tools/verify.sh" "$archive/Products/Applications/Blackbird.app" archive
}

case "$1" in
  --submit)
    verify_archive
    opts="$stage/export.plist"
    plutil -create xml1 "$opts"
    plutil -insert method -string developer-id "$opts"
    plutil -insert destination -string upload "$opts"
    plutil -insert teamID -string "$EXPECTED_TEAM" "$opts"
    plutil -insert signingStyle -string automatic "$opts"
    xcodebuild -exportArchive -archivePath "$archive" -exportPath "$stage/upload" \
      -exportOptionsPlist "$opts" -allowProvisioningUpdates
    echo "待 Apple 公证通过后，执行 ./macos/release.sh --export"
    exit 0 ;;
  --export)
    verify_archive
    xcodebuild -exportNotarizedApp -archivePath "$archive" -exportPath "$stage/export"
    app="$stage/export/Blackbird.app"
    "$tools/verify.sh" "$app" notarized
    ditto -c -k --keepParent "$app" "$stage/$name.zip"
    ditto -xk "$stage/$name.zip" "$stage/check"
    "$tools/verify.sh" "$stage/check/Blackbird.app" notarized
    publish "$name.zip"
    exit 0 ;;
  --archive)
    mode=archive
    [[ ! -e "$archive" ]] || die "保留已有归档 $archive，请更新构建号或移走旧归档。"
    identity=$(select_identity "Apple Development") ;;
  --developer-id)
    mode=developer-id
    identity=$(select_identity "Developer ID Application")
    [[ -n ${NOTARY_PROFILE:-} ]] || die "需要 NOTARY_PROFILE 钥匙串配置名称" ;;
  --beta)
    mode=beta
    identity=-
    name="Blackbird-$version-beta.$build-macOS-arm64" ;;
  *) die "未知的发布命令 $1" ;;
esac

if [[ "$mode" != archive ]]; then
  command -v dmgbuild >/dev/null || die "请先安装 macos/distribution/requirements.txt 中的打包工具。"
fi
go mod verify
go test ./...
if [[ "$mode" == beta ]]; then go test -tags blackbird_local ./...; fi
label="$version   ·   Apple 芯片   ·   macOS 13+"
if [[ "$mode" == beta ]]; then label="$version 内测版（未公证）   ·   Apple 芯片   ·   macOS 13+"; fi
swift "$tools/artwork.swift" "$stage" "$label"
iconutil -c icns "$stage/Blackbird.iconset" -o "$stage/Blackbird.icns"
./macos/bundle.sh "$stage" "$identity" "$mode"
app="$stage/Blackbird.app"
"$tools/verify.sh" "$app" "$mode"
if [[ "$mode" == archive ]]; then
  "$tools/archive.sh" "$app" "$stage/Blackbird.xcarchive"
  mv "$stage/Blackbird.xcarchive" "$archive"
  echo "开发归档已生成，尚未提交 Apple · $archive"
  exit 0
fi

notarize() {
  local response="$stage/notary.plist" id
  xcrun notarytool submit "$1" --keychain-profile "$NOTARY_PROFILE" --wait \
    --output-format plist --no-progress > "$response"
  id=$(plutil -extract id raw "$response")
  echo "Apple 公证提交 $id"
  if [[ $(plutil -extract status raw "$response") != Accepted ]]; then
    xcrun notarytool log "$id" --keychain-profile "$NOTARY_PROFILE" || true
    die "Apple 未通过公证，终止交付。"
  fi
  xcrun stapler staple "$2"
  xcrun stapler validate "$2"
}
if [[ "$mode" == developer-id ]]; then
  ditto -c -k --keepParent "$app" "$stage/submit.zip"
  notarize "$stage/submit.zip" "$app"
  "$tools/verify.sh" "$app" notarized
fi

dmg="$stage/$name.dmg"
dmgbuild -s "$tools/dmg.py" -D "stage=$stage" "Blackbird $version" "$dmg"
if [[ "$mode" == developer-id ]]; then
  codesign --force --timestamp --sign "$identity" --identifier io.blackbirdproxy.Blackbird.dmg "$dmg"
  notarize "$dmg" "$dmg"
  codesign --verify --strict "$dmg"
  spctl --assess --type open --context context:primary-signature -vv "$dmg"
  mode=notarized
fi
hdiutil verify -quiet "$dmg"
mkdir -p "$mount"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$dmg"
[[ $(readlink "$mount/Applications") == /Applications ]] || die "镜像缺少应用程序目录入口"
"$tools/verify.sh" "$mount/Blackbird.app" "$mode"
hdiutil detach -quiet "$mount"
publish "$name.dmg"

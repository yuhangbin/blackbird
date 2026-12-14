#!/bin/bash
# No administrator privileges or changes to the active app or launchd.
set -euo pipefail
[[ $EUID != 0 ]] || exit 1
cd "$(dirname "$0")/../.."
work=$(mktemp -d "${TMPDIR:-/tmp}/blackbird-test.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
cp -R cmd internal macos main.go go.mod go.sum "$work/"
cd "$work"
mkdir stubs Library Library/LaunchDaemons
printf '#!/bin/sh\necho "0 valid identities found"\n' > stubs/security
chmod +x stubs/security
unset SIGN_IDENTITY
PATH="$PWD/stubs:$PATH" ./macos/build.sh --local
app=bin/Blackbird.app
helper=$app/Contents/MacOS/BlackbirdProxyHelper
label=io.blackbirdproxy.Blackbird.ProxyHelper
cdhash() { codesign -dvvv "$1" 2>&1 | awk -F= '/^CDHash=/{print $2}'; }
client=$(cdhash "$app")
service=$(cdhash "$helper")
[[ $(plutil -extract CFBundleIconFile raw "$app/Contents/Info.plist") == Blackbird.icns &&
   -s "$app/Contents/Resources/Blackbird.icns" ]] || exit 1
[[ $(plutil -extract BlackbirdLocalHelperCDHash raw -o - "$app/Contents/Info.plist") == "$service" ]] || exit 1
[[ ! -e "$app/Contents/Library/LaunchDaemons/$label.plist" ]] || exit 1
codesign --verify --strict -R="identifier \"io.blackbirdproxy.Blackbird\" and cdhash H\"$client\"" "$app"

# Replace only the temporary copy's executable to test the same code paths
# for obtaining the runtime CDHash and the signed Info.plist value.
ditto "$app" Probe.app
clang -mmacosx-version-min=13.0 -fblocks -DBB_LOCAL_BUILD -Iinternal/systemproxy \
  macos/tests/local-xpc.m internal/systemproxy/xpc_darwin.m \
  -framework Foundation -framework ServiceManagement -framework Security \
  -o Probe.app/Contents/MacOS/blackbird
codesign -fs - -o runtime Probe.app
Probe.app/Contents/MacOS/blackbird "$(cdhash Probe.app)" "$service"

# Run the embedded installer against a private filesystem with launchctl
# simulated. Its real signature checks, plist generation and rollback run.
export work
# Expand these variables in the isolated child shell.
# shellcheck disable=SC2016
sed -e 's|/Library/|$work/Library/|g' -e 's/\$EUID == 0/\$EUID != 0/' \
    -e 's/^chown root:wheel/true/' internal/systemproxy/local_helper.sh > installer
cat > controller <<'SH'
launchctl() {
  case "$1" in
    print) test -f "$work/loaded" ;;
    bootstrap) test -f "$3" && test "${fail:-0}" == 0 && touch "$work/loaded" ;;
    bootout) test -f "$3" && rm "$work/loaded" ;;
    *) exit 1 ;;
  esac
}
source "$work/installer"
SH
run_job() { /bin/bash controller "$@" < "$helper"; }
reject() { if run_job "$@"; then echo "Unexpected success: $1" >&2; exit 1; fi; }
clean() {
  [[ ! -e loaded && ! -e "Library/PrivilegedHelperTools/$label" &&
     ! -e "Library/LaunchDaemons/$label.plist" ]] || exit 1
}
reject install invalid "$service"
reject install "$client" "$client"
clean
fail=1 reject install "$client" "$service"
clean
run_job install "$client" "$service"
cmp "$helper" "Library/PrivilegedHelperTools/$label"
reject install "$client" "$service"
reject uninstall "$service" "$service"
test -f loaded
run_job uninstall "$client" "$service"
clean
echo "Local signing, XPC and simulated helper installation checks passed"

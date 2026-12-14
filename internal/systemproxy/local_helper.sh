#!/bin/bash
# Embedded only in blackbird_local. Run via sudo with the helper on stdin.
set -euo pipefail
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
umask 022
[[ $EUID == 0 && $# == 3 ]] || exit 1
action=$1
client=$2
helper=$3
[[ "$client" =~ ^[0-9a-f]{40}$ && "$helper" =~ ^[0-9a-f]{40}$ ]] || exit 1

label=io.blackbirdproxy.Blackbird.ProxyHelper
tools=/Library/PrivilegedHelperTools
program="$tools/$label"
plist="/Library/LaunchDaemons/$label.plist"
job="system/$label"
requirement="identifier \"$label\" and cdhash H\"$helper\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)"

if [[ "$action" == uninstall ]]; then
  # Refuse to unload a different build or a job registered by SMAppService.
  [[ -f "$plist" && ! -L "$plist" && -f "$program" && ! -L "$program" ]] || exit 1
  [[ $(plutil -extract Program raw -o - "$plist") == "$program" ]] || exit 1
  [[ $(plutil -extract EnvironmentVariables.BLACKBIRD_CLIENT_CDHASH raw -o - "$plist") == "$client" ]] || {
    echo "本机 Helper 属于其他构建，请用安装它的 Blackbird 注销。" >&2
    exit 1
  }
  codesign --verify --strict -R="$requirement" "$program"
  if launchctl print "$job" >/dev/null 2>&1; then launchctl bootout system "$plist"; fi
  rm "$plist" "$program"
  exit 0
fi

[[ "$action" == install ]] || exit 1
if [[ -e "$program" || -L "$program" || -e "$plist" || -L "$plist" ]] ||
   launchctl print "$job" >/dev/null 2>&1; then
  echo "已有 Blackbird Helper，请先用原版 blackbird helper uninstall 注销。" >&2
  exit 1
fi
if [[ ! -d "$tools" ]]; then mkdir -m 755 "$tools"; fi
stage=$(mktemp -d "$tools/.blackbird.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT

# Only publish verified bytes. Never launch root code from a user-writable app.
cat > "$stage/helper"
chmod 755 "$stage/helper"
codesign --verify --strict -R="$requirement" "$stage/helper"
cat > "$stage/job.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>Label</key><string>$label</string>
  <key>Program</key><string>$program</string>
  <key>MachServices</key><dict><key>$label</key><true/></dict>
  <key>EnvironmentVariables</key><dict>
    <key>BLACKBIRD_CLIENT_CDHASH</key><string>$client</string>
  </dict>
  <key>ProcessType</key><string>Background</string>
  <key>AssociatedBundleIdentifiers</key><array><string>io.blackbirdproxy.Blackbird</string></array>
</dict></plist>
PLIST
plutil -lint -s "$stage/job.plist"
chown root:wheel "$stage/helper" "$stage/job.plist"
ln "$stage/helper" "$program"
if ! ln "$stage/job.plist" "$plist"; then
  rm "$program"
  exit 1
fi
rm "$stage/helper" "$stage/job.plist"
if ! launchctl bootstrap system "$plist"; then
  rm "$plist" "$program"
  echo "无法注册本机 Helper，请检查系统设置中的后台运行权限。" >&2
  exit 1
fi

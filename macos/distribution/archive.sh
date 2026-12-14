#!/bin/bash
# Prepare a standard Xcode archive without changing the installed or local development app.
set -euo pipefail
app=$1
archive=$2
info="$app/Contents/Info.plist"
properties="$archive/Info.plist"
[[ ! -e "$archive" && ! -L "$archive" ]] || exit 1
team=$(codesign -dv "$app" 2>&1 | awk -F= '/^TeamIdentifier=/{print $2}')
signer=$(codesign -dvv "$app" 2>&1 | sed -n 's/^Authority=\(Apple Development: .*\)/\1/p')
[[ "$team" =~ ^[A-Z0-9]{10}$ && -n "$signer" ]] || exit 1
mkdir -p "$archive/Products/Applications"
ditto "$app" "$archive/Products/Applications/Blackbird.app"
plutil -create xml1 "$properties"
plutil -insert ArchiveVersion -integer 2 "$properties"
plutil -insert CreationDate -date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$properties"
plutil -insert Name -string Blackbird "$properties"
plutil -insert SchemeName -string Blackbird "$properties"
plutil -insert ApplicationProperties -dictionary "$properties"
plutil -insert ApplicationProperties.ApplicationPath -string Applications/Blackbird.app "$properties"
plutil -insert ApplicationProperties.Architectures -json '["arm64"]' "$properties"
plutil -insert ApplicationProperties.SigningIdentity -string "$signer" "$properties"
plutil -insert ApplicationProperties.Team -string "$team" "$properties"
for key in CFBundleIdentifier CFBundleShortVersionString CFBundleVersion; do
  plutil -insert "ApplicationProperties.$key" -string "$(plutil -extract "$key" raw "$info")" "$properties"
done
plutil -lint "$properties"

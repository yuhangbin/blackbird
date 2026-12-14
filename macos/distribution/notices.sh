#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
printf 'Blackbird\nThird-party notices\n\nGo runtime and standard library\n'
cat "$(go env GOROOT)/LICENSE"
printf '\n\nMetaCubeX/meta-rules-dat\n'
cat internal/georules/data/{README.md,LICENSE}
go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' . ./cmd/blackbird-helper |
  LC_ALL=C sort -u | while IFS='|' read -r module version dir; do
    [[ -n "$module" ]] || continue
    printf '\n\n%s %s\n' "$module" "$version"
    license="$dir/LICENSE"
    if [[ ! -f "$license" ]]; then license="$dir/LICENSE.txt"; fi
    cat "$license"
    if [[ -f "$dir/NOTICE" ]]; then cat "$dir/NOTICE"; fi
  done

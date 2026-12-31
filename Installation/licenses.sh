#!/bin/bash
# Prints the licenses of Go and of every module in the program.
set -euo pipefail
go=${GO:-go}
line=$(printf '=%.0s' {1..72})
part() { printf '\n%s\n%s\n%s\n\n' "$line" "$1" "$line"; }
echo "GODBManager contains the software below, each under its own license."
part "Go standard library and runtime, $("$go" env GOVERSION)"
cat "$("$go" env GOROOT)/LICENSE"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$go" list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/godbmanager | sort -u |
while read -r path version dir; do
  part "$path $version"
  found=
  for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
    if [ -f "$f" ]; then cat "$f"; echo; found=1; fi
  done
  [ -n "$found" ] || { echo "no license file in $path" >&2; exit 1; }
done

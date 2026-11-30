#!/usr/bin/env bash
# Match each Python runtime's pinned SDK without asking the Go proxy to resolve its latest tag.
set -euo pipefail

case "$1" in
  youtube)
    version=0.9.0
    checksum=df3af402a7b683e73a23d4dd1aed12c4d8d989b782016cdd4fa3494313eb4d0d
    ;;
  *)
    version=0.7.8
    checksum=e3b44b75140a4f2294ae6fa73c0d002349a597d234211df15105317e2620330a
    ;;
esac

archive="sokel-gen_${version}_linux_amd64.tar.gz"
directory="$(mktemp -d)"
trap 'rm -rf "$directory"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/sokel-dev/sokel-plugin-sdk/releases/download/v$version/$archive" \
  --output "$directory/$archive"
(
  cd "$directory"
  printf '%s  %s\n' "$checksum" "$archive" > checksums.txt
  sha256sum -c checksums.txt
  tar -xzf "$archive" sokel-gen
)
bin="$(go env GOPATH)/bin"
mkdir -p "$bin"
install -m 0755 "$directory/sokel-gen" "$bin/sokel-gen"

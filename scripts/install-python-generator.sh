#!/usr/bin/env bash
# Keep each Python contract aligned with the SDK pinned in its requirements.
set -euo pipefail

plugin="$1"
case "$plugin" in
  youtube)
    archive=sokel-gen_0.9.0_linux_amd64.tar.gz
    directory="$(mktemp -d)"
    trap 'rm -rf "$directory"' EXIT
    curl --fail --silent --show-error --location --retry 3 \
      "https://github.com/sokel-dev/sokel-plugin-sdk/releases/download/v0.9.0/$archive" \
      --output "$directory/$archive"
    (
      cd "$directory"
      printf '%s  %s\n' df3af402a7b683e73a23d4dd1aed12c4d8d989b782016cdd4fa3494313eb4d0d "$archive" > checksums.txt
      sha256sum -c checksums.txt
      tar -xzf "$archive" sokel-gen
    )
    bin="$(go env GOPATH)/bin"
    mkdir -p "$bin"
    install -m 0755 "$directory/sokel-gen" "$bin/sokel-gen"
    ;;
  *)
    go install github.com/sokel-dev/sokel-plugin-sdk/cmd/sokel-gen@v0.7.8
    ;;
esac

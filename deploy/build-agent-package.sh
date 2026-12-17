#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 || ! ${1:-} =~ ^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)|dev\.[1-9][0-9]*)$ || ${#1} -gt 40 ]]; then
  echo 'Version Agent invalide.' >&2
  exit 2
fi

version=$1
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

export GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=linux GOARCH=amd64
export GOAMD64=v1 GOFLAGS='' GOWORK=off

if [[ $(go env GOVERSION) != go1.27.5 ]]; then
  echo 'Version Go Agent attendue : 1.27.5.' >&2
  exit 1
fi

mkdir out
cd agent

go build -trimpath -ldflags "-s -w -X hma-next-agent/internal/agent.agentVersion=${version}" -o ../out/hma-agent ./cmd/hma-agent

go build -trimpath -ldflags='-s -w' -o ../out/hma-apt-refresh-helper ./cmd/hma-apt-refresh-helper

go build -trimpath -ldflags='-s -w' -o ../out/hma-apt-install-helper ./cmd/hma-apt-install-helper

cd ..

bash agent/install/package-agent.sh \
  "out/hma-next-agent-linux-amd64-${version}.tar.gz" \
  "$version" \
  out/hma-agent \
  out/hma-apt-refresh-helper \
  out/hma-apt-install-helper

#!/usr/bin/env bash
# Assemble le paquet a partir de trois binaires DEJA compiles.
set -euo pipefail
umask 077
if [[ $# -ne 5 ]]; then
  echo "Usage : bash package-agent.sh <archive.tar.gz> <version> <agent> <refresh-helper> <install-helper>" >&2
  exit 2
fi
output=$1; version=$2; agent=$3; refresh=$4; install_helper=$5
version_pattern='^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?|dev\.[1-9][0-9]*)$'
if [[ ! $version =~ $version_pattern || ${#version} -gt 40 ]]; then
  echo "Version invalide." >&2; exit 2
fi
if [[ -e $output || -L $output ]]; then echo "Archive existante." >&2; exit 1; fi
for binary in "$agent" "$refresh" "$install_helper"; do
  if [[ ! -f $binary || ! -x $binary || -L $binary ]]; then
    echo "Binaire absent, non executable ou redirige : $binary" >&2; exit 1
  fi
done
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/pack"
install -m 0755 "$agent" "$tmp/pack/hma-agent"
install -m 0755 "$refresh" "$tmp/pack/hma-apt-refresh-helper"
install -m 0755 "$install_helper" "$tmp/pack/hma-apt-install-helper"
for item in install-agent.sh install-apt-refresh-helper.sh install-apt-install-helper.sh install-complete-agent.sh uninstall-agent.sh upgrade-agent.sh hma-next-agent.service hma-next-apt-refresh.socket hma-next-apt-refresh@.service hma-next-apt-install.socket hma-next-apt-install@.service; do
  install -m 0644 "$script_dir/$item" "$tmp/pack/$item"
done
install -m 0644 "$script_dir/README-installation-complete.md" "$tmp/pack/README.md"
# Licences : conserver le format de paquet historique (liste blanche stricte).
repo_root=$(cd -- "$script_dir/../.." && pwd)
agent_go_licenses="$repo_root/licenses/go/toolchain-go1.27.5"
test -s "$repo_root/LICENSE"
test -s "$agent_go_licenses/LICENSE"
test -s "$agent_go_licenses/PATENTS"
{
  printf '\n\n## License / Licence — HMA Next\n\n```text\n'
  cat "$repo_root/LICENSE"
  printf '\n```\n\n## Third-party notices / Mentions tierces — Go 1.27.5\n'
  find "$agent_go_licenses" -type f -print0 | LC_ALL=C sort -z | while IFS= read -r -d '' notice; do
    printf '\n### %s\n\n```text\n' "${notice#"$agent_go_licenses/"}"
    cat "$notice"
    printf '\n```\n'
  done
} >> "$tmp/pack/README.md"
printf '%s\n' "$version" > "$tmp/pack/VERSION"
tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner -cf - -C "$tmp/pack" . | gzip -n > "$output"

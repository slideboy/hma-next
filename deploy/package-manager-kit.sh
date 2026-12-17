#!/usr/bin/env bash
# Assemble le kit Manager sans sources ni compilation.
set -euo pipefail
umask 077
if [[ $# -ne 2 ]]; then
  echo "Usage : bash package-manager-kit.sh <archive.tar.gz> <version>" >&2; exit 2
fi
output=$1; version=$2
version_pattern='^(v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?|dev\.[1-9][0-9]*)$'
if [[ ! $version =~ $version_pattern || ${#version} -gt 40 ]]; then
  echo "Version invalide." >&2; exit 2
fi
if [[ -e $output || -L $output ]]; then echo "Archive existante." >&2; exit 1; fi
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/pack"
# Templates de distribution explicites ; aucun changement du Compose prive.
if [[ -n ${HMA_KIT_TEMPLATE_DIR:-} ]]; then
  compose_source="$HMA_KIT_TEMPLATE_DIR/compose.yaml"
  guide_source="$HMA_KIT_TEMPLATE_DIR/README-installation.md"
else
  compose_source="$script_dir/../compose.yaml"
  guide_source="$script_dir/README-installation.md"
fi
test -s "$compose_source" && test -s "$guide_source"
pattern='ghcr\.io/[a-z0-9._-]+/[a-z0-9._-]+:(v[0-9][0-9A-Za-z.-]*|dev\.[0-9]+)'
mapfile -t image_names < <(sed -nE 's#^[[:space:]]*image: (ghcr\.io/[a-z0-9._-]+/[a-z0-9._-]+):(v[0-9][0-9A-Za-z.-]*|dev\.[0-9]+)[[:space:]]*$#\1#p' "$compose_source")
[[ ${#image_names[@]} -eq 1 ]] || { echo 'Reference image Compose invalide.' >&2; exit 1; }
image="${image_names[0]}:$version"
sed -E "s#$pattern#$image#g" "$compose_source" > "$tmp/pack/compose.yaml"
sed -E "s#$pattern#$image#g" "$guide_source" > "$tmp/pack/README.md"
grep -Fq "image: $image" "$tmp/pack/compose.yaml"
grep -Fq "$image" "$tmp/pack/README.md"
chmod 0644 "$tmp/pack/compose.yaml" "$tmp/pack/README.md"
# Notices lisibles sans Docker, avec les chemins d'origine.
repo_root=$(cd -- "$script_dir/.." && pwd)
install -m 0644 "$repo_root/LICENSE" "$tmp/pack/LICENSE"
install -m 0644 "$repo_root/THIRD-PARTY-NOTICES" "$tmp/pack/THIRD-PARTY-NOTICES"
mkdir -m 0755 "$tmp/pack/licenses"
cp -R -- "$repo_root/licenses/." "$tmp/pack/licenses/"
find "$tmp/pack/licenses" -type d -exec chmod 0755 {} +
find "$tmp/pack/licenses" -type f -exec chmod 0644 {} +
printf '%s\n' "$version" > "$tmp/pack/VERSION"
tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner -cf - -C "$tmp/pack" . | gzip -n > "$output"

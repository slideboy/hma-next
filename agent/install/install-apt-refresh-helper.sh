#!/usr/bin/env bash
set -euo pipefail

# Select HMA messages without changing the system locale or command output.
if [[ -n ${HMA_LANG:-} ]]; then
    case "$HMA_LANG" in fr) HMA_LANG=fr ;; *) HMA_LANG=en ;; esac
else
    case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in
        fr|fr_*|fr-*|fr.*|fr@*) HMA_LANG=fr ;;
        *) HMA_LANG=en ;;
    esac
fi
export HMA_LANG
hma_message() {
    if [[ $HMA_LANG == fr ]]; then printf '%s' "$1"; else printf '%s' "$2"; fi
}

export PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 077

if [[ $# -ne 1 || $(id -u) -ne 0 ]]; then
  echo "Usage (root): bash install-apt-refresh-helper.sh ./hma-apt-refresh-helper" >&2
  exit 2
fi
hma_debian_host() (
    release=/etc/os-release
    if [ ! -r "$release" ]; then release=/usr/lib/os-release; fi
    [ -r "$release" ] || exit 1
    seen=0
    valid=0
    while IFS= read -r line || [ -n "$line" ]; do
        case "$line" in
            ID=*)
                [ "$seen" = 0 ] || exit 1
                seen=1
                case "$line" in
                    ID=debian|ID=\"debian\"|ID=\'debian\') valid=1 ;;
                esac
                ;;
        esac
    done < "$release"
    [ "$valid" = 1 ]
)
if ! hma_debian_host || [[ $(uname -m) != x86_64 ]]; then
  echo "$(hma_message "Debian amd64 requis." "Debian amd64 required.")" >&2; exit 1
fi
if [[ ! -d /run/systemd/system ]]; then
  echo "$(hma_message "systemd doit etre actif." "systemd must be running.")" >&2; exit 1
fi
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
program=/usr/local/libexec/hma-next/hma-apt-refresh-helper
socket=/etc/systemd/system/hma-next-apt-refresh.socket
service=/etc/systemd/system/hma-next-apt-refresh@.service
for required in systemctl install getent apt-get; do
  command -v "$required" >/dev/null 2>&1 || { echo "$(hma_message "Commande manquante : $required" "Missing command: $required")" >&2; exit 1; }
done
for path in "$program" "$socket" "$service"; do
  if [[ -e $path || -L $path ]]; then
    echo "$(hma_message "Installation déjà présente ou partielle : $path" "Existing or partial installation: $path")" >&2; exit 1
  fi
done
if [[ ! -f $1 || -L $1 ||
      ! -f $script_dir/hma-next-apt-refresh.socket || -L $script_dir/hma-next-apt-refresh.socket ||
      ! -f $script_dir/hma-next-apt-refresh@.service || -L $script_dir/hma-next-apt-refresh@.service ]]; then
  echo "$(hma_message "Binaire ou unités systemd manquants." "Missing binary or systemd units.")" >&2; exit 1
fi
getent group hma-next-agent >/dev/null
systemctl is-active --quiet hma-next-agent.service
install -o root -g root -m 0755 "$1" "$program"
install -o root -g root -m 0644 "$script_dir/hma-next-apt-refresh.socket" "$socket"
install -o root -g root -m 0644 "$script_dir/hma-next-apt-refresh@.service" "$service"
systemctl daemon-reload
systemctl enable --now hma-next-apt-refresh.socket
systemctl restart hma-next-agent.service
systemctl is-active --quiet hma-next-apt-refresh.socket
echo "$(hma_message "Helper d'actualisation APT installé ; Agent reconnecté." "APT refresh helper installed; Agent reconnected.")"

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

if [[ ( $# -ne 1 && $# -ne 2 ) || $(id -u) -ne 0 ]]; then
  echo "Usage (root): bash install-apt-install-helper.sh ./hma-apt-install-helper [--initial-install]" >&2
  exit 2
fi
initial_install=0
if [[ $# -eq 2 ]]; then
  [[ $2 == --initial-install ]] || exit 2
  initial_install=1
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
program=/usr/local/libexec/hma-next/hma-apt-install-helper
socket=/etc/systemd/system/hma-next-apt-install.socket
service=/etc/systemd/system/hma-next-apt-install@.service
for required in systemctl systemd-run install getent apt-get dpkg dpkg-query; do
  command -v "$required" >/dev/null || { echo "$(hma_message "Commande manquante : $required" "Missing command: $required")" >&2; exit 1; }
done
for path in "$program" "$socket" "$service"; do
  if [[ -e $path || -L $path ]]; then echo "$(hma_message "Installation deja presente : $path" "Already installed: $path")" >&2; exit 1; fi
done
[[ -f $1 && ! -L $1 && -f $script_dir/hma-next-apt-install.socket && ! -L $script_dir/hma-next-apt-install.socket && -f $script_dir/hma-next-apt-install@.service && ! -L $script_dir/hma-next-apt-install@.service ]] || { echo "$(hma_message "Binaire ou unites systemd manquants." "Missing helper binary or units")" >&2; exit 1; }
getent group hma-next-agent >/dev/null
if [[ $initial_install == 1 ]]; then
  # Only the fresh complete-install path may skip the Agent restart.
  # At this point the account and binary exist, but enrollment has not begun.
  for identity in /var/lib/hma-next-agent/config.json /var/lib/hma-next-agent/token; do
    if [[ -e $identity || -L $identity ]]; then
      echo "$(hma_message "Identité Agent déjà présente : installation initiale refusée." "Agent identity already exists: initial installation refused.")" >&2
      exit 1
    fi
  done
  if [[ ! -x /usr/local/libexec/hma-next/hma-agent ]] || systemctl is-active --quiet hma-next-agent.service; then
    echo "$(hma_message "Préparation initiale de l'Agent invalide." "Invalid initial Agent preparation.")" >&2
    exit 1
  fi
else
  systemctl is-active --quiet hma-next-agent.service
fi
install -o root -g root -m 0755 "$1" "$program"
install -o root -g root -m 0644 "$script_dir/hma-next-apt-install.socket" "$socket"
install -o root -g root -m 0644 "$script_dir/hma-next-apt-install@.service" "$service"
systemctl daemon-reload
systemctl enable --now hma-next-apt-install.socket
if [[ $initial_install == 0 ]]; then
  systemctl restart hma-next-agent.service
fi
systemctl is-active --quiet hma-next-apt-install.socket
if [[ $initial_install == 1 ]]; then
  echo "$(hma_message "Assistant APT préparé avant association de l'Agent." "APT helper prepared before Agent enrollment.")"
else
  echo "$(hma_message "Assistant d’installation APT installe ; Agent reconnecte avec annonce de capacite." "APT installation helper installed; Agent reconnected with capability advertisement")"
fi

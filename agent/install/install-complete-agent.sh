#!/usr/bin/env bash
# Installation initiale sur Debian amd64 : Agent + deux helpers APT.
# Ne pas utiliser pour mettre a jour une installation existante.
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

if [[ ( $# -ne 4 && $# -ne 5 ) || $(id -u) -ne 0 ]]; then
  echo "$(hma_message "Usage (root): bash install-complete-agent.sh <CA-publique.crt> <URL-manager-HTTPS> <nom-machine> <IP-machine> [--pairing-stdin]" "Usage (root): bash install-complete-agent.sh <public-CA.crt> <Manager-HTTPS-URL> <machine-name> <machine-IP> [--pairing-stdin]")" >&2
  exit 2
fi
ca=$1
manager=$2
machine=$3
ip=$4
pairing_mode=()
if [[ $# -eq 5 ]]; then
  if [[ $5 != --pairing-stdin ]]; then
    echo "$(hma_message "Option d'installation inconnue." "Unknown installation option.")" >&2
    exit 2
  fi
  pairing_mode=(--pairing-stdin)
fi
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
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
if ! hma_debian_host; then
  echo "$(hma_message "Debian requis." "Debian required.")" >&2; exit 1
fi
if [[ $(uname -m) != x86_64 ]]; then
  echo "$(hma_message "Architecture amd64 requise." "amd64 architecture required.")" >&2; exit 1
fi
for tool in bash install useradd runuser systemctl getent id dirname apt-get dpkg dpkg-query systemd-run nologin python3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "$(hma_message "Prerequis manquant : $tool" "Missing prerequisite: $tool")" >&2; exit 1; }
done
[[ -x /usr/sbin/nologin ]] || { echo "$(hma_message "nologin indisponible." "nologin is unavailable.")" >&2; exit 1; }
python3 -I -c 'import sys; sys.exit(sys.version_info < (3, 10))' || { echo "$(hma_message "Python 3.10 ou ulterieur requis." "Python 3.10 or later is required.")" >&2; exit 1; }
if [[ ! -d /run/systemd/system ]]; then
  echo "$(hma_message "systemd doit être actif." "systemd must be running.")" >&2; exit 1
fi
# Vérifier le paquet complet avant d'utiliser un code d'association.
for name in hma-agent hma-apt-refresh-helper hma-apt-install-helper \
  install-agent.sh install-apt-refresh-helper.sh install-apt-install-helper.sh \
  uninstall-agent.sh upgrade-agent.sh hma-next-agent.service \
  hma-next-apt-refresh.socket hma-next-apt-refresh@.service \
  hma-next-apt-install.socket hma-next-apt-install@.service; do
  if [[ ! -f $script_dir/$name || -L $script_dir/$name ]]; then
    echo "$(hma_message "Fichier absent ou lien symbolique interdit : $name" "Missing file or prohibited symbolic link: $name")" >&2; exit 1
  fi
done
if [[ ! -f $ca || -L $ca ]]; then
  echo "$(hma_message "Certificat CA public introuvable (ou lien symbolique)." "Public CA certificate not found (or symbolic link).")" >&2; exit 1
fi
# Aucune installation existante, même partielle, ne doit être écrasée.
for path in /usr/local/libexec/hma-next /etc/hma-next-agent \
  /var/lib/hma-next-agent /etc/systemd/system/hma-next-agent.service \
  /etc/systemd/system/hma-next-apt-refresh.socket \
  /etc/systemd/system/hma-next-apt-refresh@.service \
  /etc/systemd/system/hma-next-apt-install.socket \
  /etc/systemd/system/hma-next-apt-install@.service; do
  if [[ -e $path || -L $path ]]; then
    echo "$(hma_message "Installation existante ou partielle : $path" "Existing or partial installation: $path")" >&2; exit 1
  fi
done
if id -u hma-next-agent >/dev/null 2>&1 || getent group hma-next-agent >/dev/null 2>&1; then
  echo "$(hma_message "Compte ou groupe hma-next-agent déjà présent. Arrêt." "hma-next-agent account or group already exists. Stopping.")" >&2; exit 1
fi
echo "$(hma_message "Installation neuve Debian ; aucune mise à jour APT n'est lancée." "Fresh Debian installation; no APT updates will be started.")"
echo "$(hma_message "En cas d'échec après association, ne pas relancer : conserver l'identité et diagnostiquer." "If installation fails after enrollment, do not retry: preserve the identity and diagnose the failure.")"
bash "$script_dir/install-agent.sh" "$script_dir/hma-agent" "$ca" "$manager" "$machine" "$ip" "${pairing_mode[@]}"
bash "$script_dir/install-apt-refresh-helper.sh" "$script_dir/hma-apt-refresh-helper"
bash "$script_dir/install-apt-install-helper.sh" "$script_dir/hma-apt-install-helper"
for unit in hma-next-agent.service hma-next-apt-refresh.socket hma-next-apt-install.socket; do
  systemctl is-active --quiet "$unit" || {
    echo "$(hma_message "Installation incomplète : $unit est inactif. Diagnostic nécessaire." "Incomplete installation: $unit is inactive. Diagnosis required.")" >&2
    exit 1
  }
done
echo "$(hma_message "Installation terminée : Agent et les deux helpers APT actifs." "Installation completed: Agent and both APT helpers are active.")"

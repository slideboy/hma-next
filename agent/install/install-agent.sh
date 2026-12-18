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

umask 077

if [[ $# -lt 5 || $# -gt 7 ]]; then
    printf "$(hma_message 'Utilisation : %s <binaire-agent> <certificat-ca> <url-manager> <nom-machine> <ip-machine> [--pairing-stdin] [--with-apt-helpers]\n' 'Usage: %s <agent-binary> <ca-certificate> <manager-url> <machine-name> <machine-ip> [--pairing-stdin] [--with-apt-helpers]\n')" "$0" >&2
    exit 2
fi

agent_source=$1
ca_source=$2
manager_url=$3
machine_name=$4
machine_ip=$5
pairing_mode=interactive
with_apt_helpers=0
shift 5
for option in "$@"; do
    case "$option" in
        --pairing-stdin)
            [[ $pairing_mode == interactive ]] || exit 2
            pairing_mode=stdin
            ;;
        --with-apt-helpers)
            [[ $with_apt_helpers == 0 ]] || exit 2
            with_apt_helpers=1
            ;;
        *)
            printf "$(hma_message 'Option d’installation inconnue.\n' 'Unknown installation option.\n')" >&2
            exit 2
            ;;
    esac
done
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)

if [[ $(id -u) -ne 0 ]]; then
    printf "$(hma_message 'Cette installation initiale nécessite une session administrateur (su - ou sudo).\n' 'Initial installation requires an administrator session (su - or sudo).\n')" >&2
    exit 1
fi
for command_name in install useradd runuser systemctl; do
    if ! command -v "$command_name" >/dev/null 2>&1; then
        printf "$(hma_message 'Prérequis manquant : %s\n' 'Missing prerequisite: %s\n')" "$command_name" >&2
        exit 1
    fi
done
if [[ ! -d /run/systemd/system ]]; then
    printf "$(hma_message 'Cette version de l’installateur nécessite systemd.\n' 'This installer requires systemd.\n')" >&2
    exit 1
fi
if [[ ! -f "$agent_source" || ! -f "$ca_source" || ! -f "$script_dir/hma-next-agent.service" || ! -f "$script_dir/uninstall-agent.sh" || ! -f "$script_dir/upgrade-agent.sh" ]]; then
	printf "$(hma_message 'Binaire Agent, certificat CA, unité systemd ou désinstallateur manquant.\n' 'Missing Agent binary, CA certificate, systemd unit or uninstaller.\n')" >&2
    exit 1
fi

# The complete installer requests both helpers before any enrollment or heartbeat.
if [[ $with_apt_helpers == 1 ]]; then
    for name in hma-apt-refresh-helper hma-apt-install-helper \
        install-apt-refresh-helper.sh install-apt-install-helper.sh \
        hma-next-apt-refresh.socket hma-next-apt-refresh@.service \
        hma-next-apt-install.socket hma-next-apt-install@.service; do
        if [[ ! -f $script_dir/$name || -L $script_dir/$name ]]; then
            printf "$(hma_message 'Fichier manquant ou lien symbolique interdit : %s\n' 'Missing file or prohibited symbolic link: %s\n')" "$name" >&2
            exit 1
        fi
    done
fi

agent_target=/usr/local/libexec/hma-next/hma-agent
uninstaller_target=/usr/local/libexec/hma-next/uninstall-agent.sh
ca_target=/etc/hma-next-agent/ca.pem
state_dir=/var/lib/hma-next-agent
service_target=/etc/systemd/system/hma-next-agent.service

# Never overwrite an existing Agent installation or its protected identity.
for target in "$agent_target" "$uninstaller_target" "$ca_target" "$service_target" "$state_dir/config.json" "$state_dir/token"; do
    if [[ -e "$target" || -L "$target" ]]; then
        printf "$(hma_message 'Installation déjà présente ou incomplète : %s. Intervention manuelle nécessaire.\n' 'Existing or incomplete installation: %s. Manual intervention required.\n')" "$target" >&2
        exit 1
    fi
done
for target in "$state_dir" /etc/hma-next-agent /usr/local/libexec/hma-next; do
    if [[ -e "$target" || -L "$target" ]]; then
        printf "$(hma_message 'Répertoire d’installation déjà présent : %s. Arrêt pour préserver son contenu.\n' 'Installation directory already exists: %s. Stopping to preserve its contents.\n')" "$target" >&2
        exit 1
    fi
done

if id -u hma-next-agent >/dev/null 2>&1; then
    printf "$(hma_message 'Compte système hma-next-agent déjà présent : installation refusée pour éviter de réutiliser un compte préexistant.\n' 'System account hma-next-agent already exists: installation refused to avoid reusing an existing account.\n')" >&2
    exit 1
fi
# Read and validate the pairing before creating local Agent files.
set +x
if [[ $pairing_mode == stdin ]]; then
    IFS= read -r pairing_code || {
        printf "$(hma_message 'Code d’association absent.\n' 'Enrollment code missing.\n')" >&2
        exit 1
    }
else
    printf "$(hma_message 'Colle le code d’association temporaire (saisie masquée) : ' 'Paste the temporary enrollment code (hidden input): ')" >&2
    IFS= read -r -s pairing_code < /dev/tty
    printf '\n' >&2
fi

if [[ ! $pairing_code =~ ^[A-Za-z0-9_-]{43}$ ]]; then
    unset pairing_code
    printf "$(hma_message 'Format du code d’association invalide.\n' 'Invalid enrollment code format.\n')" >&2
    exit 1
fi

useradd --system --user-group --no-create-home --home-dir "$state_dir" --shell /usr/sbin/nologin hma-next-agent

install -d -o root -g root -m 0755 /usr/local/libexec/hma-next /etc/hma-next-agent
install -d -o hma-next-agent -g hma-next-agent -m 0700 "$state_dir"
install -o root -g root -m 0755 "$agent_source" "$agent_target"
install -o root -g root -m 0755 "$script_dir/uninstall-agent.sh" "$uninstaller_target"
install -o root -g root -m 0755 "$script_dir/upgrade-agent.sh" /usr/local/libexec/hma-next/upgrade-agent.sh
install -o root -g root -m 0644 "$ca_source" "$ca_target"

# Prepare the APT sockets before the Manager can dispatch any maintenance job.
if [[ $with_apt_helpers == 1 ]]; then
    bash "$script_dir/install-apt-refresh-helper.sh" "$script_dir/hma-apt-refresh-helper" --initial-install
    bash "$script_dir/install-apt-install-helper.sh" "$script_dir/hma-apt-install-helper" --initial-install
    systemctl is-active --quiet hma-next-apt-refresh.socket
    systemctl is-active --quiet hma-next-apt-install.socket
fi

printf '%s\n' "$pairing_code" | runuser -u hma-next-agent -- "$agent_target" enroll \
    --manager "$manager_url" --ca "$ca_target" --name "$machine_name" --ip "$machine_ip" \
    --config "$state_dir/config.json" --token-file "$state_dir/token"
unset pairing_code

# A successful authenticated heartbeat precedes service activation.
runuser -u hma-next-agent -- "$agent_target" --config "$state_dir/config.json" --once
install -o root -g root -m 0644 "$script_dir/hma-next-agent.service" "$service_target"
systemctl daemon-reload
systemctl enable --now hma-next-agent.service
systemctl is-active --quiet hma-next-agent.service
printf "$(hma_message 'HMA Next Agent installé et connecté.\n' 'HMA Next Agent installed and connected.\n')"

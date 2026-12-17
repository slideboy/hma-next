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

if [[ $# -ne 0 || $(id -u) -ne 0 ]]; then
    printf "$(hma_message 'Exécuter ce désinstallateur sans argument depuis une session administrateur (su -).\n' 'Run this uninstaller without arguments from an administrator session (su -).\n')" >&2
    exit 1
fi
for command_name in systemctl userdel groupdel getent id stat install mktemp mv grep awk flock; do
    if ! command -v "$command_name" >/dev/null 2>&1; then
        printf "$(hma_message 'Prérequis manquant : %s\n' 'Missing prerequisite: %s\n')" "$command_name" >&2
        exit 1
    fi
done
if [[ ! -d /run/systemd/system ]]; then
    printf "$(hma_message 'systemd est requis.\n' 'systemd is required.\n')" >&2
    exit 1
fi

service=/etc/systemd/system/hma-next-agent.service
programs=/usr/local/libexec/hma-next
certificate=/etc/hma-next-agent
state=/var/lib/hma-next-agent

# The recovery area is private and never placed in a user-writable directory.
if [[ -L /var/backups/hma-next-agent ]]; then
    printf "$(hma_message 'Le chemin de sauvegarde est redirigé.\n' 'The backup path is redirected.\n')" >&2
    exit 1
fi
if [[ -e /var/backups/hma-next-agent ]] &&
   [[ ! -d /var/backups/hma-next-agent || $(stat -c %u /var/backups/hma-next-agent) -ne 0 ||
      $(stat -c %g /var/backups/hma-next-agent) -ne 0 ||
      $(stat -c %a /var/backups/hma-next-agent) != 700 ]]; then
    printf "$(hma_message 'Le répertoire de sauvegarde existant n’est pas sûr.\n' 'The existing backup directory is not safe.\n')" >&2
    exit 1
fi
install -d -o root -g root -m 0700 /var/backups/hma-next-agent
if [[ -L /var/backups/hma-next-agent || $(stat -c %u /var/backups/hma-next-agent) -ne 0 ||
      $(stat -c %g /var/backups/hma-next-agent) -ne 0 ||
      $(stat -c %a /var/backups/hma-next-agent) != 700 ]]; then
    printf "$(hma_message 'Répertoire de sauvegarde non sûr.\n' 'Unsafe backup directory.\n')" >&2
    exit 1
fi
# Same directory inode and exclusive lock as upgrade-agent.sh.
exec {lock_fd}</var/backups/hma-next-agent
if ! flock -n -x "$lock_fd"; then
    printf "$(hma_message 'Mise à niveau, récupération ou désinstallation déjà en cours.\n' 'Upgrade, recovery or uninstallation already in progress.\n')" >&2
    exit 1
fi
if [[ -e /var/backups/hma-next-agent/upgrade-pending || -L /var/backups/hma-next-agent/upgrade-pending ]]; then
    printf "$(hma_message 'Une récupération Agent est en attente. Désinstallation refusée.\n' 'Agent recovery is pending. Uninstallation refused.\n')" >&2
    exit 1
fi

# Refuse any foreign, partial or redirected installation before touching it.
for path in "$service" "$programs" "$certificate" "$state"; do
    if [[ ! -e "$path" || -L "$path" ]]; then
        printf "$(hma_message 'Installation absente, partielle ou redirigée : %s\n' 'Missing, partial or redirected installation: %s\n')" "$path" >&2
        exit 1
    fi
done
for path in "$programs/hma-agent" "$programs/uninstall-agent.sh" "$certificate/ca.pem" "$state/config.json" "$state/token"; do
    if [[ ! -f "$path" || -L "$path" ]]; then
        printf "$(hma_message 'Fichier Agent manquant ou redirigé : %s\n' 'Missing or redirected Agent file: %s\n')" "$path" >&2
        exit 1
    fi
done
if [[ $(stat -c %u "$service") -ne 0 || $(stat -c %u "$programs") -ne 0 ||
      $(stat -c %u "$certificate") -ne 0 || $(stat -c %u "$programs/uninstall-agent.sh") -ne 0 ]]; then
    printf "$(hma_message 'Propriétaire des fichiers Agent inattendu.\n' 'Unexpected Agent file owner.\n')" >&2
    exit 1
fi
if ! grep -Fxq 'User=hma-next-agent' "$service" ||
   ! grep -Fxq 'ExecStart=/usr/local/libexec/hma-next/hma-agent --config /var/lib/hma-next-agent/config.json' "$service"; then
    printf "$(hma_message 'L’unité systemd ne correspond pas à HMA Next.\n' 'The systemd unit does not match HMA Next.\n')" >&2
    exit 1
fi
account=$(getent passwd hma-next-agent) || {
    printf "$(hma_message 'Compte système hma-next-agent absent.\n' 'System account hma-next-agent is missing.\n')" >&2
    exit 1
}
IFS=: read -r name _ uid gid _ home shell <<< "$account"
if [[ "$name" != hma-next-agent || "$home" != "$state" || "$shell" != /usr/sbin/nologin ||
      $(stat -c %u "$state") != "$uid" ]]; then
    printf "$(hma_message 'Compte système non conforme à l’installation HMA Next.\n' 'System account does not match the HMA Next installation.\n')" >&2
    exit 1
fi
group=$(getent group hma-next-agent) || {
    printf "$(hma_message 'Groupe système hma-next-agent absent.\n' 'System group hma-next-agent is missing.\n')" >&2
    exit 1
}
IFS=: read -r group_name _ group_id members <<< "$group"
if [[ "$group_name" != hma-next-agent || "$group_id" != "$gid" || -n "$members" ]]; then
    printf "$(hma_message 'Le groupe Agent est partagé ou ne correspond pas au compte.\n' 'The Agent group is shared or does not match the account.\n')" >&2
    exit 1
fi

# Same systemd maintenance checks as the upgrade path, including queued jobs.
check_maintenance() {
    local running jobs
    running=$(systemctl list-units 'hma-next-apt-refresh@*.service' 'hma-next-apt-install@*.service' --all --plain --no-legend --no-pager) || {
        printf "$(hma_message 'Impossible de vérifier les assistants APT.\n' 'Unable to verify APT helpers.\n')" >&2; exit 1;
    }
    if awk 'NF >= 4 && $3 != "inactive" { found=1 } END { exit !found }' <<< "$running"; then
        printf "$(hma_message 'Assistant APT actif ou en état incompatible. Désinstallation refusée.\n' 'APT helper active or in an incompatible state. Uninstallation refused.\n')" >&2
        exit 1
    fi
    jobs=$(systemctl list-jobs --no-legend --no-pager) || {
        printf "$(hma_message 'Impossible de vérifier les opérations systemd.\n' 'Unable to verify systemd operations.\n')" >&2; exit 1;
    }
    if grep -Eq 'hma-next-apt-(refresh|install)@[^[:space:]]*\.service' <<< "$jobs"; then
        printf "$(hma_message 'Une opération APT est en attente. Désinstallation refusée.\n' 'An APT operation is pending. Uninstallation refused.\n')" >&2
        exit 1
    fi
}
check_maintenance
for unit in \
    /etc/systemd/system/hma-next-apt-install.socket \
    /etc/systemd/system/hma-next-apt-install@.service \
    /etc/systemd/system/hma-next-apt-refresh.socket \
    /etc/systemd/system/hma-next-apt-refresh@.service; do
    if [[ -L "$unit" || ( -e "$unit" && ! -f "$unit" ) ]]; then
        printf "$(hma_message 'Unité systemd inattendue ou redirigée : %s\n' 'Unexpected or redirected systemd unit: %s\n')" "$unit" >&2
        exit 1
    fi
done

# Stop listeners first; do not terminate a helper that has already accepted a request.
for helper in install refresh; do
    if [[ -f /etc/systemd/system/hma-next-apt-$helper.socket ]]; then
        systemctl stop "hma-next-apt-$helper.socket"
        if [[ $(systemctl show -p ActiveState --value "hma-next-apt-$helper.socket") != inactive ]]; then
            printf "$(hma_message 'Socket APT encore active. Désinstallation interrompue ; diagnostic nécessaire.\n' 'APT socket still active. Uninstallation stopped; diagnosis required.\n')" >&2
            exit 1
        fi
    fi
done
# A request may have arrived just before the sockets stopped.
check_maintenance
systemctl stop hma-next-agent.service
check_maintenance
if systemctl is-active --quiet hma-next-agent.service; then
    printf "$(hma_message 'Le service Agent fonctionne encore. Aucun fichier retiré.\n' 'The Agent service is still running. No files removed.\n')" >&2
    exit 1
fi

# No software or account is removed before the final maintenance check.
for helper in install refresh; do
    if [[ -f /etc/systemd/system/hma-next-apt-$helper.socket ]]; then
        systemctl disable "hma-next-apt-$helper.socket"
    fi
done
systemctl disable hma-next-agent.service
recovery=$(mktemp -d /var/backups/hma-next-agent/recovery.XXXXXXXX)

# userdel fails if the account still owns a running process; never force it.
userdel hma-next-agent
if getent group hma-next-agent >/dev/null 2>&1; then
    groupdel hma-next-agent
fi
mv -- "$service" "$recovery/hma-next-agent.service"
mv -- "$programs" "$recovery/libexec"
mv -- "$certificate" "$recovery/certificate"
mv -- "$state" "$recovery/state"
for unit in \
    /etc/systemd/system/hma-next-apt-install.socket \
    /etc/systemd/system/hma-next-apt-install@.service \
    /etc/systemd/system/hma-next-apt-refresh.socket \
    /etc/systemd/system/hma-next-apt-refresh@.service; do
    if [[ -f "$unit" && ! -L "$unit" ]]; then mv -- "$unit" "$recovery/$(basename "$unit")"; fi
done
systemctl daemon-reload

printf "$(hma_message 'Agent HMA Next désinstallé. Compte système supprimé.\n' 'HMA Next Agent uninstalled. System account removed.\n')"
printf "$(hma_message 'Sauvegarde privée de récupération : %s\n' 'Private recovery backup: %s\n')" "$recovery"
printf "$(hma_message 'Conserver cette sauvegarde avant tout nouvel enrôlement ; elle contient le jeton privé.\n' 'Keep this backup before any new enrollment; it contains the private token.\n')"

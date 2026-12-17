#!/usr/bin/env bash
# HMA Next - mise a niveau locale de l'Agent Debian amd64.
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

programs=/usr/local/libexec/hma-next
units=/etc/systemd/system
certificate=/etc/hma-next-agent
state=/var/lib/hma-next-agent
recovery=/var/backups/hma-next-agent
pending=$recovery/upgrade-pending
last=$recovery/upgrade-last
program_files=(hma-agent hma-apt-refresh-helper hma-apt-install-helper uninstall-agent.sh upgrade-agent.sh)
unit_files=(hma-next-agent.service hma-next-apt-refresh.socket hma-next-apt-refresh@.service
            hma-next-apt-install.socket hma-next-apt-install@.service)
services=(hma-next-apt-refresh.socket hma-next-apt-install.socket hma-next-agent.service)

fail() { echo "$*" >&2; exit 1; }
valid_version() { [[ $1 =~ ^(v[0-9]+\.[0-9]+\.[0-9]+|dev\.[1-9][0-9]*)$ ]]; }
check_path() {
    local path=$1 type=$2 mode=$3
    [[ ! -L $path ]] || fail "$(hma_message "Lien symbolique interdit : $path" "Prohibited symbolic link: $path")"
    if [[ $type == d ]]; then [[ -d $path ]]; else [[ -f $path ]]; fi || fail "$(hma_message "Chemin absent ou incorrect : $path" "Missing or invalid path: $path")"
    [[ $(stat -c '%u:%g:%a' "$path") == "$mode" ]] || fail "$(hma_message "Proprietaire ou permissions non conformes : $path" "Unexpected owner or permissions: $path")"
}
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
check_host() {
    [[ $(id -u) == 0 ]] || fail "$(hma_message "Session root requise." "Root session required.")"
    hma_debian_host && [[ $(uname -m) == x86_64 ]] || fail "$(hma_message "Debian amd64 requis." "Debian amd64 required.")"
    [[ -d /run/systemd/system ]] || fail "$(hma_message "systemd requis." "systemd required.")"
    local tool
    for tool in getent stat cut runuser systemctl awk grep flock mktemp cp cmp mv sync sha256sum timeout cat wc mkdir rm; do
        command -v "$tool" >/dev/null 2>&1 || fail "$(hma_message "Prerequis manquant : $tool" "Missing prerequisite: $tool")"
    done
}
installed_version() {
    local version
    version=$(runuser -u hma-next-agent -- "$programs/hma-agent" --version) || fail "$(hma_message "Version Agent indisponible." "Agent version unavailable.")"
    valid_version "$version" || fail "$(hma_message "Version Agent invalide." "Invalid Agent version.")"
    echo "$version"
}
check_installation() {
    local account name uid gid home shell file version
    account=$(getent passwd hma-next-agent) || fail "$(hma_message "Compte Agent absent." "Agent account missing.")"
    IFS=: read -r name _ uid gid _ home shell <<< "$account"
    [[ $name == hma-next-agent && $uid != 0 && $gid != 0 && $home == "$state" && $shell == /usr/sbin/nologin ]] || fail "$(hma_message "Compte Agent non conforme." "Unexpected Agent account configuration.")"
    [[ $(getent group hma-next-agent | cut -d: -f3) == "$gid" ]] || fail "$(hma_message "Groupe Agent non conforme." "Unexpected Agent group configuration.")"
    check_path "$programs" d 0:0:755
    check_path "$certificate" d 0:0:755
    check_path "$certificate/ca.pem" f 0:0:644
    check_path "$state" d "$uid:$gid:700"
    for file in config.json token; do check_path "$state/$file" f "$uid:$gid:600"; done
    for file in "${program_files[@]}"; do check_path "$programs/$file" f 0:0:755; done
    for file in "${unit_files[@]}"; do check_path "$units/$file" f 0:0:644; done
    [[ ! -e $state/stopped && ! -L $state/stopped ]] || fail "$(hma_message "Agent arrete administrativement." "Agent administratively stopped.")"
    version=$(installed_version)
    echo "$(hma_message "Installation Agent conforme. Version installee : $version" "Agent installation verified. Installed version: $version")"
}
service_state() { systemctl show "$1" -p "$2" --value; }
check_services() {
    local unit active enabled fragment dropins
    for unit in "${services[@]}"; do
        active=$(service_state "$unit" ActiveState)
        enabled=$(service_state "$unit" UnitFileState)
        fragment=$(service_state "$unit" FragmentPath)
        dropins=$(service_state "$unit" DropInPaths)
        [[ $fragment == "$units/$unit" && -z $dropins ]] || fail "$(hma_message "Configuration systemd non standard : $unit" "Nonstandard systemd configuration: $unit")"
        [[ $active == active || $active == inactive ]] || fail "$(hma_message "Etat incompatible : $unit ($active)" "Incompatible state: $unit ($active)")"
        [[ $enabled == enabled || $enabled == disabled ]] || fail "$(hma_message "Activation incompatible : $unit ($enabled)" "Incompatible enablement: $unit ($enabled)")"
        if [[ ${1:-} == ready ]]; then
            [[ $active == active && $enabled == enabled ]] || fail "$(hma_message "Unite non operationnelle : $unit" "Unit not operational: $unit")"
        fi
        echo "$unit : $active / $enabled"
    done
}
check_maintenance() {
    local running jobs
    running=$(systemctl list-units 'hma-next-apt-refresh@*.service' 'hma-next-apt-install@*.service' --all --plain --no-legend --no-pager) || fail "$(hma_message "Impossible de verifier les helpers APT." "Unable to verify APT helpers.")"
    if awk 'NF >= 4 && $3 != "inactive" { found=1 } END { exit !found }' <<< "$running"; then
        fail "$(hma_message "Helper APT actif ou en etat incompatible." "APT helper active or in an incompatible state.")"
    fi
    jobs=$(systemctl list-jobs --no-legend --no-pager) || fail "$(hma_message "Impossible de verifier les operations systemd." "Unable to verify systemd operations.")"
    if grep -Eq 'hma-next-apt-(refresh|install)@[^[:space:]]*\.service' <<< "$jobs"; then fail "$(hma_message "Operation APT en attente." "APT operation pending.")"; fi
    echo "$(hma_message "Aucune maintenance HMA en cours." "No HMA maintenance in progress.")"
}
stop_services() {
    local unit
    check_maintenance
    systemctl stop "${services[@]:0:2}"
    for unit in "${services[@]:0:2}"; do [[ $(service_state "$unit" ActiveState) == inactive ]] || fail "$(hma_message "Socket encore active : $unit" "Socket still active: $unit")"; done
    check_maintenance
    systemctl stop "${services[2]}"
    check_maintenance
    for unit in "${services[@]}"; do [[ $(service_state "$unit" ActiveState) == inactive ]] || fail "$(hma_message "Unite encore active : $unit" "Unit still active: $unit")"; done
}
start_services() {
    local unit
    for unit in "$@"; do systemctl start "$unit" || return 1; done
}

check_python() {
    command -v python3 >/dev/null 2>&1 || fail "$(hma_message "Python 3 requis pour lire le paquet Agent." "Python 3 required to read the Agent package.")"
    python3 -I -c 'import sys; sys.exit(sys.version_info < (3, 9))' || fail "$(hma_message "Python 3.9 ou ulterieur requis." "Python 3.9 or later required.")"
}

# Verifier une copie privee du paquet avant d'en extraire les seuls fichiers utiles.
prepare_package() (
    local archive=$1 sha=$2 version=$3 destination=${4:-} work actual
    [[ -f $archive && ! -L $archive && $sha =~ ^[0-9a-f]{64}$ ]] || fail "$(hma_message "Archive ou empreinte invalide." "Invalid archive or checksum.")"
    valid_version "$version" || fail "$(hma_message "Version attendue invalide." "Invalid expected version.")"
    work=$(mktemp -d)
    trap 'rm -rf -- "$work"' EXIT
    cp -- "$archive" "$work/agent.tar.gz"
    actual=$(sha256sum "$work/agent.tar.gz")
    [[ ${actual%% *} == "$sha" ]] || fail "$(hma_message "Empreinte SHA256 incorrecte." "SHA256 checksum mismatch.")"
    echo "$(hma_message "Empreinte SHA256 conforme." "SHA256 checksum verified.")"
    python3 - "$work/agent.tar.gz" "$version" "$destination" "${program_files[@]}" "${unit_files[@]}" <<'PY'
import sys, tarfile, shutil
from pathlib import Path

import os

def hma_message(fr, en):
    return fr if os.environ.get("HMA_LANG") == "fr" else en

archive, version, destination, *software = sys.argv[1:]
expected = set(software) | {"VERSION", "README.md", "install-agent.sh",
    "install-complete-agent.sh", "install-apt-refresh-helper.sh", "install-apt-install-helper.sh"}
try:
    with tarfile.open(archive, "r:gz") as package:
        files = {}
        for member in package:
            if member.name in (".", "./") and member.isdir():
                continue
            name = member.name.removeprefix("./")
            if name not in expected or name in files or not member.isfile() or member.size <= 0:
                raise ValueError(hma_message("Fichier non conforme : ", "Invalid file: ") + name)
            files[name] = member
        if set(files) != expected:
            raise ValueError(hma_message("Paquet incomplet.", "Incomplete package."))
        if package.extractfile(files["VERSION"]).read() != (version + "\n").encode():
            raise ValueError(hma_message("Version du paquet incorrecte.", "Incorrect package version."))
        if destination:
            for name in software:
                unit = name.endswith((".service", ".socket"))
                target = Path(destination) / ("units" if unit else "programs") / name
                with package.extractfile(files[name]) as source, target.open("xb") as output:
                    shutil.copyfileobj(source, output)
                target.chmod(0o644 if unit else 0o755)
except (OSError, ValueError, tarfile.TarError) as error:
    sys.exit(str(error))
print(hma_message("Paquet conforme : ", "Package verified: ") + version)
PY
)

lock_upgrade() {
    mkdir -p -m 0700 -- "$recovery"
    check_path "$recovery" d 0:0:700
    exec {lock_fd}<"$recovery"
    flock -n -x "$lock_fd" || fail "$(hma_message "Une mise a niveau ou recuperation est deja en cours." "An upgrade or recovery is already in progress.")"
}
# Meme arborescence pour les fichiers prepares et la sauvegarde.
copy_software() {
    local direction=$1 directory=$2 kind file base mode source target tmp
    for kind in programs units; do
        local -a names
        if [[ $kind == programs ]]; then names=("${program_files[@]}"); base=$programs; mode=755
        else names=("${unit_files[@]}"); base=$units; mode=644; fi
        for file in "${names[@]}"; do
            if [[ $direction == backup ]]; then
                source=$base/$file; target=$directory/$kind/$file
                cp -a -- "$source" "$target"
            else
                source=$directory/$kind/$file; target=$base/$file
                check_path "$source" f "0:0:$mode"
                (
                    tmp=$(mktemp -- "${target}.upgrade.XXXXXXXX")
                    trap 'rm -f -- "$tmp"' EXIT
                    cp -a -- "$source" "$tmp"
                    check_path "$tmp" f "0:0:$mode"
                    cmp -- "$source" "$tmp"
                    mv -fT -- "$tmp" "$target"
                )
            fi
            check_path "$target" f "0:0:$mode"
            cmp -- "$source" "$target"
            echo "$direction : $file"
        done
    done
}
verify_recovery() (
    local directory=$1 file
    check_path "$directory" d 0:0:700
    check_path "$directory/programs" d 0:0:700
    check_path "$directory/units" d 0:0:700
    for file in "${program_files[@]}"; do check_path "$directory/programs/$file" f 0:0:755; done
    for file in "${unit_files[@]}"; do check_path "$directory/units/$file" f 0:0:644; done
    for file in VERSION services SHA256SUMS; do check_path "$directory/$file" f 0:0:600; done
    cd "$directory"
    sha256sum --check --strict SHA256SUMS
)
create_recovery() (
    local work unit
    [[ ! -e $pending && ! -L $pending ]] || fail "$(hma_message "Une recuperation est deja en attente." "Recovery is already pending.")"
    work=$(mktemp -d "$recovery/.upgrade.XXXXXXXX")
    trap 'rm -rf -- "$work"' EXIT
    mkdir -m 0700 "$work/programs" "$work/units"
    copy_software backup "$work"
    installed_version > "$work/VERSION"
    # Le cycle actuel exige que les trois unites soient actives et activees.
    for unit in "${services[@]}"; do echo "$unit active enabled"; done > "$work/services"
    (cd "$work"; sha256sum programs/* units/* VERSION services > SHA256SUMS)
    verify_recovery "$work"
    sync -f "$work"
    mv -nT -- "$work" "$pending"
    [[ ! -e $work ]] || fail "$(hma_message "Publication de la sauvegarde impossible." "Unable to publish the backup.")"
    sync -f "$recovery"
)
finalize_recovery() {
    verify_recovery "$pending"
    if [[ -e $last || -L $last ]]; then
        check_path "$last" d 0:0:700
        rm -rf --one-file-system -- "$last"
    fi
    mv -nT -- "$pending" "$last"
    [[ ! -e $pending && ! -L $pending ]] || fail "$(hma_message "Finalisation impossible." "Unable to finalize.")"
    sync -f "$recovery"
    echo "$(hma_message "Sauvegarde conservee : $last" "Backup retained: $last")"
}
reload_software() {
    sync -f "$programs"
    sync -f "$units"
    systemctl daemon-reload
}
recover_pending() {
    local version unit
    verify_recovery "$pending"
    version=$(cat "$pending/VERSION")
    valid_version "$version" || fail "$(hma_message "Version sauvegardee invalide." "Invalid backed-up version.")"
    # Les sauvegardes produites par le cycle de mise a niveau ont ces trois etats.
    for unit in "${services[@]}"; do
        grep -Fxq "$unit active enabled" "$pending/services" || fail "$(hma_message "Etats sauvegardes non supportes." "Unsupported backed-up states.")"
    done
    [[ $(wc -l < "$pending/services") == 3 ]] || fail "$(hma_message "Etats sauvegardes invalides." "Invalid backed-up states.")"
    check_path "$programs" d 0:0:755
    stop_services
    copy_software replace "$pending"
    reload_software
    check_installation
    [[ $(installed_version) == "$version" ]] || fail "$(hma_message "Version restauree incorrecte." "Incorrect restored version.")"
    start_services "${services[@]}"
    check_services ready
    finalize_recovery
    echo "$(hma_message "Recuperation locale reussie." "Local recovery succeeded.")"
}
identity() { sha256sum "$state/config.json" "$state/token" "$certificate/ca.pem"; }
upgrade_agent() (
    local archive=$1 sha=$2 version=$3 work before
    local stopped=0 replacing=0
    check_installation
    check_services ready
    check_maintenance
    [[ $(installed_version) != "$version" ]] || fail "$(hma_message "La version demandee est deja installee." "The requested version is already installed.")"
    [[ ! -e $pending && ! -L $pending ]] || fail "$(hma_message "Une recuperation est deja en attente." "Recovery is already pending.")"
    work=$(mktemp -d)
    cleanup() {
        local result=$? recovery_result
        trap - EXIT INT TERM
        set +e
        if [[ $result != 0 && $replacing == 1 ]]; then
            echo "$(hma_message "=== RETOUR ARRIERE AUTOMATIQUE ===" "=== AUTOMATIC ROLLBACK ===")" >&2
            (set -e; recover_pending)
            recovery_result=$?
            if [[ $recovery_result == 0 ]]; then echo "$(hma_message "Version precedente restauree." "Previous version restored.")"
            else echo "$(hma_message "Recuperation manuelle necessaire." "Manual recovery required.")" >&2; fi
        elif [[ $result != 0 && $stopped == 1 ]]; then
            start_services "${services[@]}" || echo "$(hma_message "Retablissement incomplet." "Incomplete recovery.")" >&2
        fi
        rm -rf -- "$work"
        exit "$result"
    }
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    mkdir -m 0700 "$work/programs" "$work/units"
    prepare_package "$archive" "$sha" "$version" "$work"
    before=$(identity)
    create_recovery
    stopped=1
    stop_services
    replacing=1
    copy_software replace "$work"
    reload_software
    check_installation
    [[ $(installed_version) == "$version" ]] || fail "$(hma_message "Version installee incorrecte." "Incorrect installed version.")"
    timeout 45s runuser -u hma-next-agent -- "$programs/hma-agent" --config "$state/config.json" --once
    [[ ! -e $state/stopped && ! -L $state/stopped ]] || fail "$(hma_message "Agent arrete administrativement." "Agent administratively stopped.")"
    echo "$(hma_message "Communication Manager OK." "Manager communication OK.")"
    start_services "${services[@]}"
    check_services ready
    [[ $(identity) == "$before" ]] || fail "$(hma_message "Identite ou configuration modifiee." "Identity or configuration changed.")"
    echo "$(hma_message "Identite, configuration et certificat inchanges." "Identity, configuration and certificate unchanged.")"
    replacing=0
    stopped=0
    finalize_recovery
    echo "$(hma_message "=== MISE A NIVEAU REUSSIE ===" "=== UPGRADE SUCCEEDED ===")"
)


upgrade_from_manager() (
    local version=$1 work sha
    valid_version "$version" || fail "$(hma_message "Version attendue invalide." "Invalid expected version.")"
    check_path "$certificate/ca.pem" f 0:0:644

    work=$(mktemp -d)
    trap 'rm -rf -- "$work"' EXIT

    echo "$(hma_message "Telechargement du paquet depuis le Manager..." "Downloading the package from the Manager...")"

    sha=$(python3 - "$work/agent.tar.gz" <<'PYDOWNLOAD'
import sys, json, ssl, http.client, subprocess, re
from urllib.parse import urlsplit

import os

def hma_message(fr, en):
    return fr if os.environ.get("HMA_LANG") == "fr" else en


def read_agent_file(name):
    return subprocess.check_output(
        ["/usr/sbin/runuser", "-u", "hma-next-agent", "--",
         "/usr/bin/cat", "/var/lib/hma-next-agent/" + name],
        text=True, timeout=5
    )

config = json.loads(read_agent_file("config.json"))
token = read_agent_file("token").strip()
origin = urlsplit(config["manager_url"])

if (origin.scheme != "https" or not origin.hostname
        or origin.username is not None
        or origin.path not in ("", "/")
        or origin.query or origin.fragment):
    sys.exit(hma_message("URL Manager invalide.", "Invalid Manager URL."))

if not re.fullmatch(r"[A-Za-z0-9_-]{43}", token):
    sys.exit(hma_message("Jeton Agent invalide.", "Invalid Agent token."))

context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
context.load_verify_locations(cafile="/etc/hma-next-agent/ca.pem")

connection = http.client.HTTPSConnection(
    origin.hostname, origin.port or 443,
    context=context, timeout=30
)

try:
    connection.request(
        "POST", "/api/v1/agent/upgrade-package",
        body=json.dumps({"id": config["agent_id"]}),
        headers={"Authorization": "Bearer " + token,
                 "Content-Type": "application/json"}
    )

    response = connection.getresponse()

    if response.status != 200:
        sys.exit(hma_message("Telechargement refuse : HTTP ", "Download refused: HTTP ") + str(response.status))

    sha = response.getheader("X-HMA-Package-SHA256") or ""
    if not re.fullmatch(r"[0-9a-f]{64}", sha):
        sys.exit(hma_message("Empreinte du paquet absente ou invalide.", "Missing or invalid package checksum."))

    total = 0
    with open(sys.argv[1], "xb") as output:
        while chunk := response.read(65536):
            total += len(chunk)
            if total > 64 * 1024 * 1024:
                sys.exit(hma_message("Paquet Agent trop volumineux.", "Agent package too large."))
            output.write(chunk)

    print(sha)
finally:
    connection.close()
PYDOWNLOAD
    )

    upgrade_agent "$work/agent.tar.gz" "$sha" "$version"
)

check_host
case "${1:-}" in
    --check) [[ $# == 1 ]] || fail "$(hma_message "Arguments incorrects." "Incorrect arguments.")"; check_installation; check_services; check_maintenance ;;
    --check-package) [[ $# == 4 ]] || fail "Usage : --check-package <archive> <sha256> <version>"; check_python; check_installation; prepare_package "$2" "$3" "$4" ;;
    --upgrade) [[ $# == 4 ]] || fail "Usage : --upgrade <archive> <sha256> <version>"; check_python; lock_upgrade; upgrade_agent "$2" "$3" "$4" ;;
    --upgrade-from-manager) [[ $# == 2 ]] || fail "Usage : --upgrade-from-manager <version>"; check_python; lock_upgrade; upgrade_from_manager "$2" ;;
    --recover) [[ $# == 1 ]] || fail "$(hma_message "Arguments incorrects." "Incorrect arguments.")"; lock_upgrade; recover_pending ;;
    *) fail "Options : --check, --check-package, --upgrade, --upgrade-from-manager, --recover" ;;
esac

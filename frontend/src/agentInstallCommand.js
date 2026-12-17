// Build one shell command without placing the pairing code in argv.

const terminalMessages = [
  ["Droits root requis. Utilisez su - ou sudo -i.", "Root privileges required. Use su - or sudo -i."],
  ["=== Installation HMA Next Agent ===", "=== HMA Next Agent installation ==="],
  ["Debian requis.", "Debian required."],
  ["Architecture amd64 requise.", "amd64 architecture required."],
  ["systemd doit etre actif.", "systemd must be running."],
  ["Prerequis manquant : $tool.", "Missing prerequisite: $tool."],
  ["Installation Agent existante ou partielle.", "Existing or partial Agent installation."],
  ["Compte ou groupe Agent deja present.", "Agent account or group already exists."],
  ["[ATTENTION] Python 3 n'est pas installe.", "[WARNING] Python 3 is not installed."],
  ["Python 3 est necessaire pour installer et mettre a niveau l'Agent.", "Python 3 is required to install and upgrade the Agent."],
  ["Les commandes proposees sont :", "The proposed commands are:"],
  ["Un acces aux depots APT est necessaire.", "Access to the APT repositories is required."],
  ["Aucune mise a niveau generale ne sera lancee.", "No general system upgrade will be started."],
  ["Autorisez-vous ces operations ? [o/N] : ", "Do you authorize these operations? [y/N]: "],
  ["Confirmation interactive impossible.", "Interactive confirmation is unavailable."],
  ["Installation de Python 3 refusee.", "Python 3 installation declined."],
  ["Cette methode necessite Python 3.", "This method requires Python 3."],
  ["Installation interrompue sans modification.", "Installation stopped without changes."],
  ["Echec de l'actualisation des depots APT.", "Failed to refresh APT repositories."],
  ["Installation de Python 3 non terminee.", "Python 3 installation did not complete."],
  ["Python 3 reste indisponible.", "Python 3 is still unavailable."],
  ["Python 3 disponible. Poursuite de l'installation.", "Python 3 available. Continuing installation."],
]

function shellQuote(value) {
  return "'" + value.replaceAll("'", "'\\''") + "'"
}

export function buildAgentInstallCommand({
  origin,
  certificatePEM,
  code,
  language = 'en',
}, bootstrapSource) {
  if (
    typeof origin !== 'string' ||
    !/^[\x21-\x7e]{1,512}$/.test(origin)
  ) {
    throw new Error('Invalid Manager origin')
  }

  let address

  try {
    address = new URL(origin)
  } catch {
    throw new Error('Invalid Manager origin')
  }

  if (
    address.protocol !== 'https:' ||
    address.origin !== origin ||
    !address.hostname ||
    address.username ||
    address.password ||
    address.port === '0'
  ) {
    throw new Error('Invalid Manager HTTPS origin')
  }

  if (
    typeof code !== 'string' ||
    code.length !== 43 ||
    !/^[A-Za-z0-9_-]{43}$/.test(code)
  ) {
    throw new Error('Invalid Agent pairing code')
  }

  if (
    typeof certificatePEM !== 'string' ||
    certificatePEM.length > 8192 ||
    certificatePEM.trimEnd() + '\n' !== certificatePEM ||
    !/^-----BEGIN CERTIFICATE-----\n(?:[A-Za-z0-9+/=]+\n)+-----END CERTIFICATE-----\n$/.test(certificatePEM)
  ) {
    throw new Error('Invalid Manager public certificate')
  }

  if (
    typeof bootstrapSource !== 'string' ||
    !bootstrapSource.trim() ||
    bootstrapSource.length > 65536 ||
    bootstrapSource.includes('\0')
  ) {
    throw new Error('Invalid Agent bootstrap')
  }

  const payload = JSON.stringify({
    origin,
    certificate_pem: certificatePEM,
    code,
  })

  if (new TextEncoder().encode(payload).length > 16384) {
    throw new Error('Agent installation data too large')
  }

  const delimiter = 'HMA_NEXT_INSTALL_DATA'

  // Leading space limits Bash history exposure when ignorespace
  // or ignoreboth is enabled. Never change the user's history settings.
  //
  // The quoted here-document prevents shell expansion of the data.
  // Python receives the bootstrap as public source and the data on stdin.
  const terminalLanguage = language === 'fr' ? 'fr' : 'en'
  let preflight = String.raw`set +x
export HMA_LANG=${terminalLanguage}
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH

if [ "$(command id -u)" != 0 ]; then
    printf '%s\n' "Droits root requis. Utilisez su - ou sudo -i." >&2
    exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
    printf '%s\n' "=== Installation HMA Next Agent ==="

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
        printf '%s\n' "Debian requis." >&2
        exit 1
    fi

    if [ "$(command uname -m)" != x86_64 ]; then
        printf '%s\n' "Architecture amd64 requise." >&2
        exit 1
    fi

    if [ ! -d /run/systemd/system ]; then
        printf '%s\n' "systemd doit etre actif." >&2
        exit 1
    fi

    for tool in bash install useradd runuser systemctl getent id dirname apt-get dpkg dpkg-query systemd-run nologin; do
        if ! command -v "$tool" >/dev/null 2>&1; then
            printf '%s\n' "Prerequis manquant : $tool." >&2
            exit 1
        fi
    done

    for path in \
        /usr/local/libexec/hma-next \
        /etc/hma-next-agent \
        /var/lib/hma-next-agent \
        /etc/systemd/system/hma-next-agent.service \
        /etc/systemd/system/hma-next-apt-refresh.socket \
        /etc/systemd/system/hma-next-apt-refresh@.service \
        /etc/systemd/system/hma-next-apt-install.socket \
        /etc/systemd/system/hma-next-apt-install@.service
    do
        if [ -e "$path" ] || [ -L "$path" ]; then
            printf '%s\n' "Installation Agent existante ou partielle." >&2
            exit 1
        fi
    done

    if command id -u hma-next-agent >/dev/null 2>&1 ||
       command getent group hma-next-agent >/dev/null 2>&1; then
        printf '%s\n' "Compte ou groupe Agent deja present." >&2
        exit 1
    fi

    printf '%s\n' \
        "[ATTENTION] Python 3 n'est pas installe." \
        "Python 3 est necessaire pour installer et mettre a niveau l'Agent." \
        "Les commandes proposees sont :" \
        "  apt-get -o APT::Update::Error-Mode=any update" \
        "  apt-get install --no-install-recommends --no-remove python3" \
        "Un acces aux depots APT est necessaire." \
        "Aucune mise a niveau generale ne sera lancee."

    printf '%s' "Autorisez-vous ces operations ? [o/N] : "

    if ! IFS= read -r answer </dev/tty; then
        printf '%s\n' "Confirmation interactive impossible." >&2
        exit 1
    fi

    case "$answer" in
        o|O|oui|OUI|y|Y|yes|YES)
            ;;
        *)
            printf '%s\n' \
                "Installation de Python 3 refusee." \
                "Cette methode necessite Python 3." \
                "Installation interrompue sans modification."
            exit 1
            ;;
    esac

    if ! command apt-get -o APT::Update::Error-Mode=any update </dev/null; then
        printf '%s\n' "Echec de l'actualisation des depots APT." >&2
        exit 1
    fi

    if ! command apt-get install --no-install-recommends --no-remove python3 </dev/tty; then
        printf '%s\n' "Installation de Python 3 non terminee." >&2
        exit 1
    fi

    if ! command -v python3 >/dev/null 2>&1; then
        printf '%s\n' "Python 3 reste indisponible." >&2
        exit 1
    fi

    printf '%s\n' "Python 3 disponible. Poursuite de l'installation."
fi`

  // Translate only static user messages, never commands or installation data.
  if (terminalLanguage === 'en') {
    for (const [fr, en] of terminalMessages) {
      preflight = preflight.replace('"' + fr + '"', () => '"' + en + '"')
    }
  }

  return [
    ' (',
    preflight,
    `command python3 -I -c ${shellQuote(bootstrapSource)}`,
    `) <<'${delimiter}'`,
    payload,
    delimiter,
  ].join('\n')
}

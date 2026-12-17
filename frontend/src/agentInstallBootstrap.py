"""HMA Next - private Agent package bootstrap."""

import hashlib
import os
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import hmac
import http.client
import ipaddress
import json
import re
import ssl
import socket
from pathlib import Path
from typing import NamedTuple
from urllib.parse import urlsplit


MAX_PACKAGE_BYTES = 64 * 1024 * 1024


def hma_language():
    explicit = os.environ.get("HMA_LANG")
    if explicit:
        return "fr" if explicit == "fr" else "en"
    locale = next((os.environ.get(name) for name in
                   ("LC_ALL", "LC_MESSAGES", "LANG") if os.environ.get(name)), "")
    return "fr" if re.match(r"^fr(?:$|[_@.\-])", locale) else "en"


def hma_message(fr, en):
    return fr if hma_language() == "fr" else en


class DownloadResult(NamedTuple):
    sha256: str
    machine_name: str
    machine_ip: str


def detect_machine_identity(connected_socket):
    """Use the hostname and the source IP of the Manager connection."""
    name = socket.gethostname()

    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]{0,62}", name):
        raise ValueError(hma_message("Nom d'hote Linux incompatible avec HMA Next.", "Linux hostname is incompatible with HMA Next."))

    local = connected_socket.getsockname()
    address = ipaddress.ip_address(local[0])

    if (
        address.is_unspecified
        or address.is_loopback
        or address.is_multicast
        or getattr(address, "scope_id", None) is not None
        or (address.version == 6 and len(local) > 3 and local[3] != 0)
    ):
        raise ValueError(hma_message("Adresse IP locale non utilisable.", "Local IP address is not usable."))

    return name, str(address)


def download_agent_package(origin, certificate_pem, code, destination):
    """Download only from the authenticated Manager."""
    if any(ord(char) <= 32 or ord(char) >= 127 for char in origin):
        raise ValueError(hma_message("Adresse Manager invalide.", "Invalid Manager address."))

    address = urlsplit(origin)

    if (
        address.scheme != "https"
        or not address.hostname
        or address.username is not None
        or address.password is not None
        or address.path not in ("", "/")
        or address.query
        or address.fragment
    ):
        raise ValueError(hma_message("Adresse HTTPS du Manager invalide.", "Invalid Manager HTTPS address."))

    port = address.port if address.port is not None else 443
    if not 1 <= port <= 65535:
        raise ValueError(hma_message("Port Manager invalide.", "Invalid Manager port."))

    if not re.fullmatch(r"[A-Za-z0-9_-]{43}", code):
        raise ValueError(hma_message("Format du code d'association invalide.", "Invalid enrollment code format."))

    expected_cert = ssl.PEM_cert_to_DER_cert(certificate_pem)

    # Trust only the certificate provided by the Manager interface.
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    context.load_verify_locations(cadata=certificate_pem)

    connection = http.client.HTTPSConnection(
        address.hostname,
        port=port,
        context=context,
        timeout=30,
    )

    destination = Path(destination)
    created = False

    try:
        # Authenticate the Manager before transmitting the code.
        connection.connect()

        peer = connection.sock.getpeercert(binary_form=True)

        if not peer or not hmac.compare_digest(peer, expected_cert):
            raise RuntimeError(hma_message("Identite HTTPS du Manager incorrecte.", "Manager HTTPS identity does not match."))

        machine_name, machine_ip = detect_machine_identity(
            connection.sock
        )

        body = json.dumps({"code": code}).encode("ascii")

        connection.request(
            "POST",
            "/api/v1/agent/install-package",
            body=body,
            headers={
                "Content-Type": "application/json",
                "Accept": "application/gzip",
            },
        )

        response = connection.getresponse()

        # Never follow redirects.
        if response.status == 401:
            raise RuntimeError(
                hma_message("Code d'association invalide, utilise ou expire. Generez une nouvelle commande dans HMA Next.",
                            "Invalid, used or expired enrollment code. Generate a new command in HMA Next.")
            )

        if response.status != 200:
            raise RuntimeError(
                hma_message(f"Telechargement refuse : HTTP {response.status}.", f"Download refused: HTTP {response.status}.")
            )

        if response.getheader("Content-Type") != "application/gzip":
            raise RuntimeError(hma_message("Format du paquet inattendu.", "Unexpected package format."))

        expected_hash = response.getheader("X-HMA-Package-SHA256", "")
        if not re.fullmatch(r"[0-9a-f]{64}", expected_hash):
            raise RuntimeError(hma_message("Empreinte SHA256 absente ou invalide.", "Missing or invalid SHA256 checksum."))

        length = response.getheader("Content-Length", "")
        if not re.fullmatch(r"[0-9]{1,10}", length):
            raise RuntimeError(hma_message("Taille du paquet invalide.", "Invalid package size."))

        expected_size = int(length)
        if not 0 < expected_size <= MAX_PACKAGE_BYTES:
            raise RuntimeError(hma_message("Taille du paquet non autorisee.", "Package size is not permitted."))

        digest = hashlib.sha256()
        received = 0

        with destination.open("xb") as output:
            created = True

            while True:
                chunk = response.read(65536)
                if not chunk:
                    break

                received += len(chunk)
                if received > expected_size:
                    raise RuntimeError(hma_message("Paquet trop volumineux.", "Package is too large."))

                digest.update(chunk)
                output.write(chunk)

        if received != expected_size:
            raise RuntimeError(hma_message("Telechargement incomplet.", "Incomplete download."))

        if not hmac.compare_digest(
            digest.hexdigest(), expected_hash
        ):
            raise RuntimeError(hma_message("Integrite SHA256 incorrecte.", "SHA256 integrity check failed."))

        return DownloadResult(
            sha256=digest.hexdigest(),
            machine_name=machine_name,
            machine_ip=machine_ip,
        )

    except BaseException:
        if created:
            destination.unlink(missing_ok=True)
        raise

    finally:
        connection.close()


# Only files generated by package-agent.sh are accepted.
PACKAGE_BINARIES = {
    "hma-agent",
    "hma-apt-refresh-helper",
    "hma-apt-install-helper",
}

PACKAGE_FILES = PACKAGE_BINARIES | {
    "install-agent.sh",
    "install-complete-agent.sh",
    "install-apt-refresh-helper.sh",
    "install-apt-install-helper.sh",
    "uninstall-agent.sh",
    "upgrade-agent.sh",
    "hma-next-agent.service",
    "hma-next-apt-refresh.socket",
    "hma-next-apt-refresh@.service",
    "hma-next-apt-install.socket",
    "hma-next-apt-install@.service",
    "README.md",
    "VERSION",
}

MAX_EXTRACTED_BYTES = 128 * 1024 * 1024

SYSTEM_PATH = "/usr/sbin:/usr/bin:/sbin:/bin"


def check_prerequisites():
    if os.geteuid() != 0:
        raise RuntimeError(
            hma_message("Ouvrez une session administrateur avec su - ou sudo.", "Open an administrator session using su - or sudo.")
        )

    if sys.version_info < (3, 10):
        raise RuntimeError(hma_message("Python 3.10 ou ulterieur requis.", "Python 3.10 or later is required."))

    distribution = platform.freedesktop_os_release()

    if distribution.get("ID") != "debian":
        raise RuntimeError(hma_message("Debian requis.", "Debian required."))

    if platform.machine() != "x86_64":
        raise RuntimeError(hma_message("Architecture amd64 requise.", "amd64 architecture required."))

    if not Path("/run/systemd/system").is_dir():
        raise RuntimeError(hma_message("systemd doit etre actif.", "systemd must be running."))

    for command in (
        "bash", "install", "useradd", "runuser",
        "systemctl", "getent", "id", "dirname", "apt-get",
        "dpkg", "dpkg-query", "systemd-run", "nologin"
    ):
        if shutil.which(command, path=SYSTEM_PATH) is None:
            raise RuntimeError(
                hma_message(f"Prerequis manquant : {command}.", f"Missing prerequisite: {command}.")
            )

    for path in (
        "/usr/local/libexec/hma-next",
        "/etc/hma-next-agent",
        "/var/lib/hma-next-agent",
        "/etc/systemd/system/hma-next-agent.service",
        "/etc/systemd/system/hma-next-apt-refresh.socket",
        "/etc/systemd/system/hma-next-apt-refresh@.service",
        "/etc/systemd/system/hma-next-apt-install.socket",
        "/etc/systemd/system/hma-next-apt-install@.service",
    ):
        if os.path.lexists(path):
            raise RuntimeError(
                hma_message("Installation Agent existante ou partielle.", "Existing or partial Agent installation.")
            )

    if not os.access("/usr/sbin/nologin", os.X_OK):
        raise RuntimeError(hma_message("nologin indisponible.", "nologin is unavailable."))

    for command in (("id", "-u", "hma-next-agent"),
                    ("getent", "group", "hma-next-agent")):
        result = subprocess.run(command, env={"PATH": SYSTEM_PATH, "LANG": "C"},
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                timeout=5, check=False)
        if result.returncode == 0:
            raise RuntimeError(hma_message("Compte ou groupe Agent deja present.", "Agent account or group already exists."))
        if result.returncode != (1 if command[0] == "id" else 2):
            raise RuntimeError(hma_message("Verification du compte Agent impossible.", "Unable to verify the Agent account."))


def extract_agent_package(archive, destination):
    destination = Path(destination)
    destination.mkdir(mode=0o700)

    seen = set()
    total = 0

    with tarfile.open(archive, "r|gz") as package:
        for member in package:
            name = member.name

            if name in (".", "./") and member.isdir():
                continue

            if name.startswith("./"):
                name = name[2:]

            if (
                name not in PACKAGE_FILES
                or name in seen
                or member.type not in (
                    tarfile.REGTYPE, tarfile.AREGTYPE
                )
                or member.sparse is not None
                or member.size <= 0
            ):
                raise RuntimeError(
                    hma_message("Contenu du paquet Agent non autorise.", "Agent package contents are not permitted.")
                )

            total += member.size

            if total > MAX_EXTRACTED_BYTES:
                raise RuntimeError(
                    hma_message("Taille du paquet extrait excessive.", "Extracted package is too large.")
                )

            source = package.extractfile(member)

            if source is None:
                raise RuntimeError(
                    hma_message("Fichier du paquet illisible.", "Package file cannot be read.")
                )

            target = destination / name

            with source, target.open("xb") as output:
                shutil.copyfileobj(source, output, 65536)

            if target.stat().st_size != member.size:
                raise RuntimeError(
                    hma_message("Extraction du paquet incomplete.", "Incomplete package extraction.")
                )

            target.chmod(
                0o700 if name in PACKAGE_BINARIES else 0o600
            )

            seen.add(name)

    if seen != PACKAGE_FILES:
        raise RuntimeError(hma_message("Paquet Agent incomplet.", "Incomplete Agent package."))


def run_installation(origin, certificate_pem, code):
    check_prerequisites()

    with tempfile.TemporaryDirectory(
        prefix="hma-agent-install-"
    ) as directory:
        work = Path(directory)
        archive = work / "agent.tar.gz"
        extracted = work / "package"
        certificate = work / "manager.crt"

        certificate.write_text(
            certificate_pem, encoding="ascii"
        )
        certificate.chmod(0o600)

        print(hma_message("Telechargement securise du paquet Agent...", "Securely downloading the Agent package..."), flush=True)

        result = download_agent_package(
            origin, certificate_pem, code, archive
        )

        extract_agent_package(archive, extracted)

        print(
            hma_message("Paquet verifie. Machine : ", "Package verified. Machine: ") +
            f"{result.machine_name} ({result.machine_ip})",
            flush=True,
        )

        print(hma_message("Installation et association...", "Installation and enrollment..."), flush=True)

        subprocess.run(
            [
                "/bin/bash",
                str(extracted / "install-complete-agent.sh"),
                str(certificate),
                origin,
                result.machine_name,
                result.machine_ip,
                "--pairing-stdin",
            ],
            input=code + "\n",
            text=True,
            check=True,
            cwd=extracted,
            env={
                "PATH": SYSTEM_PATH,
                "LANG": "C.UTF-8",
                "HMA_LANG": hma_language(),
            },
        )

    print(hma_message("Installation HMA Next Agent terminee.", "HMA Next Agent installation completed."), flush=True)


def main():
    try:
        # Installation data arrives through stdin, not argv.
        data = sys.stdin.buffer.read(16385)

        if len(data) > 16384:
            raise ValueError(hma_message("Donnees d'installation trop grandes.", "Installation data is too large."))

        config = json.loads(data)

        if (
            not isinstance(config, dict)
            or set(config) != {
                "origin", "certificate_pem", "code"
            }
            or not all(
                isinstance(value, str)
                for value in config.values()
            )
        ):
            raise ValueError(hma_message("Configuration d'installation invalide.", "Invalid installation configuration."))

        run_installation(
            config["origin"],
            config["certificate_pem"],
            config["code"],
        )

        return 0

    except subprocess.CalledProcessError:
        print(
            hma_message("Installation incomplete. Diagnostic necessaire. Ne relancez pas automatiquement l'installation.",
                        "Incomplete installation. Diagnosis required. Do not automatically retry the installation."),
            file=sys.stderr,
        )
        return 1

    except Exception as error:
        # Never print raw installation inputs or secrets.
        print(
            hma_message(f"Installation interrompue ({type(error).__name__}).", f"Installation stopped ({type(error).__name__})."),
            file=sys.stderr,
        )

        if isinstance(error, (RuntimeError, ValueError)) and not isinstance(
            error, json.JSONDecodeError
        ):
            # Show only messages generated by our own checks.
            if type(error) is RuntimeError:
                print(str(error), file=sys.stderr)

        return 1


if __name__ == "__main__":
    sys.exit(main())

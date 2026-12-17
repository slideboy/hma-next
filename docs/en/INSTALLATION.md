# Installation

[Home](README.md) · [Usage](USAGE.md) · [FAQ](FAQ.md) · [Français](../fr/INSTALLATION.md)

## Requirements

| | Manager | Agent |
| --- | --- | --- |
| System | Linux amd64 | Debian 12 or 13 amd64 |
| Software | Docker Engine, Compose v2 if used | systemd, APT/dpkg, Python ≥ 3.10 |
| Permissions | Authorized Docker access | Administrator access as `root` (directly or via `sudo`) |
| Network | Access to the distributed image, free HTTPS port | HTTPS access to the Manager, APT repositories for maintenance |
| Recommended available memory | 128 MiB | 64 MiB |
| Recommended available disk space | 500 MiB | 100 MiB |

Manager tested on Debian 13 amd64. Indicative resources for a small installation, excluding the OS, Docker and APT operations; adjust as needed. No Go, Node.js or external database server required.

## 1. Install the Manager

On a trusted local network, use a stable IP address or DNS name and a free HTTPS port. Check Docker access with `docker ps` (or `sudo docker ps`). Use the same account and privileges for all Docker commands. The `docker` group grants root-equivalent privileges.

**Docker Compose (recommended)**: place the release's [compose.yaml](../../compose.yaml) in a directory and open a terminal there. Set the Manager address before the first start.

**Optional — example `.env` file** (in the same directory):

```dotenv
HMA_TLS_HOST=192.168.1.50
HMA_HTTPS_PORT=443
TZ=Europe/Paris
```

Replace `192.168.1.50` with your own server's IPv4 address or DNS name. Adjust the port and time zone if needed (443 and Europe/Paris by default).

Without an `.env` file, set the same variables in your terminal using `export`, for example `export HMA_TLS_HOST=192.168.1.50` (replace the address). Keep the settings for future updates. No account is required to download the published image from the public registry.

```bash
docker compose pull
docker compose up -d
```

With Dockhand, use the same Compose file and set the variables in the stack, without an `.env` file.

<details>
<summary>Alternative: Docker Run</summary>

Example: replace `192.168.1.50` with your own address. Adjust the external port and time zone if needed. Do not use both methods with the same volumes.

```bash
docker run -d \
  --name hma-next-manager \
  --restart unless-stopped \
  --user 1000:1000 \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges:true \
  --tmpfs /tmp:rw,noexec,nosuid,size=16m \
  -e TZ=Europe/Paris \
  -p 443:8443 \
  -v hma-next-data:/data \
  -v hma-next-tls:/tls \
  -v hma-next-backup:/backup \
  ghcr.io/slideboy/hma-next-manager:v1.0.1 \
  serve -db /data/hma.db -listen 0.0.0.0:8443 \
  -tls-cert /tls/hma-manager.crt -tls-key /tls/hma-manager.key \
  -tls-host 192.168.1.50 -frontend /site -backup-dir /backup
```

</details>

## 2. First HTTPS access

Open your Manager address, for example `https://192.168.1.50` (include the port if different from 443). A self-signed certificate is generated automatically. Before entering credentials, compare the browser fingerprint with that of the public certificate retrieved from the trusted Docker host (OpenSSL is required for the second command):

```bash
docker cp hma-next-manager:/tls/hma-next-local-server.crt ./hma-next-local-server.crt
openssl x509 -in hma-next-local-server.crt -noout -fingerprint -sha256
```

After verification, trust the certificate in your browser (exception or public certificate import, depending on the browser). Create the administrator account immediately (password ≥ 12 characters). There is no default account.

Keep the three volumes `hma-next-data`, `hma-next-tls`, `hma-next-backup` when updating. Never disclose the private key or expose the HTTPS port to the Internet.

## 3. Add an Agent

1. In **Machines → Add a machine**, generate a pairing code and copy the command.
2. On the target machine, with no existing Agent, open a terminal, become `root` with `su -` or `sudo -i` as appropriate, then paste and run the command.
3. Check that the machine appears online.

Single-use code, valid for ten minutes. Do not share the command or leave it in an accessible history. No Docker or GitHub access required on the Agent. If Python is missing, assisted installation may be offered with confirmation; have Python 3.10 or later available beforehand on Debian 12.

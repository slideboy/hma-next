# Usage and maintenance

[Home](README.md) · [Installation](INSTALLATION.md) · [FAQ](FAQ.md) · [Français](../fr/UTILISATION.md)

## APT maintenance

On an online machine: refresh repositories if needed, review the simulation, confirm installation and check the result. Confirm reboot or cleanup if needed.

Updates from official, third-party or local repositories configured by the administrator are eligible according to native APT policy. HMA Next does not impose a repository allowlist. Safeguards against package removals and downgrades remain active.

Automatic checks: every 1, 3 or 6 hours (6 by default). Automatic repository refresh is optional. HMA Next never automatically installs or removes packages or reboots machines.

## Backup and restore

Under **Backups**, set the schedule, create or download an archive. Default: 03:00 daily (Europe/Paris time zone), seven automatic and seven manual backups under normal rotation. To change the time zone, recreate the container with `TZ` and the same volumes.

**Keep a secure copy on separate storage: archives are not encrypted and contain the HTTPS private key.**

To restore, select or import an archive and confirm. Prefer the same Manager version. Restoring replaces data with its backed-up state; it does not roll back packages on Agent machines. Check connections after restart.

## Update

**Manager:** create and download a backup, follow the target release instructions, and keep the address, port, time zone and volumes. With Compose, update the image reference and run from its directory:

```bash
docker compose pull
docker compose up -d
```

With Docker Run, recreate the container with the same settings and volumes. Do not simply revert to an older image after a database migration.

**Agent:** confirm the upgrade offered on the machine page, then check its version and reconnection. Do not reuse the initial installer.

## Uninstall

**Agent:** when no maintenance is running, execute as root:

```bash
/usr/local/libexec/hma-next/uninstall-agent.sh
```

Wait until the machine is offline, then remove it from the Manager. The private recovery backup remains in `/var/backups/hma-next-agent/`; delete it only after revocation and if no longer needed.

**Manager:** `docker compose down` (or `docker stop hma-next-manager` followed by `docker rm hma-next-manager`) preserves data. For permanent removal, uninstall the Agents and remove their associations first.

<details>
<summary>Permanently delete Manager data</summary>

After making an external backup if needed, remove the three volumes only if you intend to lose all data, TLS identity and local archives.

```bash
docker volume rm hma-next-data hma-next-tls hma-next-backup
```

</details>

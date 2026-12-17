# FAQ and troubleshooting

[Home](README.md) · [Installation](INSTALLATION.md) · [Usage](USAGE.md) · [Français](../fr/FAQ.md)

## Forgot the administrator password?

On the Docker host, with Docker privileges and the Manager running:

```bash
docker exec -it hma-next-manager /hma-manager reset-admin -db /data/hma.db -user admin
```

Replace `admin` with the existing account name. Enter and confirm a new password (at least 12 characters). The account's sessions are revoked; data is preserved.

## Cannot reach the Manager?

Check Docker, the address, port, firewall and logs:

```bash
docker ps -a --filter name=hma-next-manager
docker logs --tail 50 hma-next-manager
```

Do not remove volumes to fix startup problems.

## Certificate rejected?

Check the address, system time and [fingerprint](INSTALLATION.md#2-first-https-access). The native self-signed certificate is valid for five years; coordinated renewal has not been validated, so plan ahead. Do not delete the TLS volume or disable verification. External certificates and reverse proxies are outside the validated scope.

## Agent offline or installation refused?

Check the requirements, pairing code (ten minutes), network and HTTPS. Agents automatically attempt to reconnect. An APT operation already started may continue; a pending request may run when the connection returns.

```bash
systemctl is-active hma-next-agent.service hma-next-apt-refresh.socket hma-next-apt-install.socket
journalctl -u hma-next-agent.service -n 50 --no-pager
```

Run local diagnostics with the required privileges. Do not reinstall over an already paired Agent. If an APT operation has an unknown result, check its local status before trying again; never remove APT locks.

## Moving servers or recovering from disk loss?

Keep the DNS name/IP, port and TLS identity if possible. Stop the old Manager, transfer all three volumes together or import an external backup into an initialized Manager of a compatible version. Then use the archived credentials and check the certificate. Never run two Managers with the same identity. Recovery after complete physical loss has not been validated end to end.

## Cloning or restoring an Agent snapshot?

Create templates before pairing. Isolate an already paired clone, uninstall its Agent and pair it again without revoking the original. After restoring a snapshot, diagnose any authentication failure before pairing again.

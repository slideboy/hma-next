# HMA Next — Installation / Installation guide

## Français

Sur un réseau local privé uniquement, avec Docker Engine et Compose v2.
Placez `compose.yaml` dans un dossier. Avant le premier démarrage,
définissez `HMA_TLS_HOST` à l'adresse IPv4 ou au DNS de votre Manager
(par exemple `export HMA_TLS_HOST=192.168.1.50`, à adapter).
Utilisez le même compte autorisé à accéder à Docker pour toutes les commandes.

```bash
docker compose pull
docker compose up -d
```

Image de cette version : `ghcr.io/slideboy/hma-next-manager:v1.0.2`.
Consultez les guides complets avant de saisir des identifiants :
https://github.com/slideboy/hma-next/blob/v1.0.2/docs/fr/INSTALLATION.md
Vérifiez l'empreinte du certificat HTTPS, créez le premier administrateur,
puis ajoutez les Agents depuis l'interface. Conservez les volumes persistants.
Ne pas exposer HMA Next directement à Internet.

## English

Private local network only, with Docker Engine and Compose v2.
Place `compose.yaml` in a directory. Before first startup, set
`HMA_TLS_HOST` to the Manager IPv4 address or DNS name (for example,
`export HMA_TLS_HOST=192.168.1.50`, replacing the example address).
Use the same account authorized to access Docker for all commands.

```bash
docker compose pull
docker compose up -d
```

See the complete guide before entering credentials:
https://github.com/slideboy/hma-next/blob/v1.0.2/docs/en/INSTALLATION.md
Verify the HTTPS certificate fingerprint, create the first administrator,
and add Agents from the interface. Preserve the persistent volumes.
Do not expose HMA Next directly to the Internet.

MIT — see LICENSE and THIRD-PARTY-NOTICES in this kit.

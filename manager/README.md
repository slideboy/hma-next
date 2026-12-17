# HMA Next — Manager

Le Manager Go fournit l'interface web, l'authentification administrateur,
la supervision et la maintenance des Agents natifs, ainsi que les
sauvegardes et la restauration. Les données sont stockées dans SQLite.
Les échanges avec les Agents et les navigateurs utilisent HTTPS.

## Installation

Consulter le [guide utilisateur](../docs/fr/INSTALLATION.md) ou sa
[version anglaise](../docs/en/INSTALLATION.md). Le parcours recommandé
utilise le Manager précompilé sous Docker, sans base externe.
Conserver les volumes de données, de certificats et de sauvegardes.
Ne pas exposer le service directement à Internet.

## Construction depuis les sources

Go 1.27.5 est requis pour la recette de fabrication de cette version.
Depuis le répertoire `manager`, pour Linux amd64 :

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath ./cmd/hma-manager
```

Cette commande de développement ne constitue pas un livrable officiel.
Pour le Manager complet, utiliser la recette [Dockerfile](../deploy/Dockerfile)
avec le paquet Agent correspondant et les ressources du frontend.
Ne pas utiliser les données, certificats ou identifiants réels pour construire
ou partager une image.

## Licence

[MIT](../LICENSE) ; [mentions tierces](../THIRD-PARTY-NOTICES).

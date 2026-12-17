# Installation

[Accueil](README.md) · [Utilisation](UTILISATION.md) · [FAQ](FAQ.md) · [English](../en/INSTALLATION.md)

## Prérequis

| | Manager | Agent |
| --- | --- | --- |
| Système | Linux amd64 | Debian 12 ou 13 amd64 |
| Logiciels | Docker Engine, Compose v2 si utilisé | systemd, APT/dpkg, Python ≥ 3.10 |
| Droits | Accès autorisé à Docker | Accès administrateur `root` (direct ou via `sudo`) |
| Réseau | Accès à l’image distribuée, port HTTPS libre | HTTPS vers le Manager, dépôts APT pour la maintenance |
| Mémoire disponible conseillée | 128 Mio | 64 Mio |
| Disque disponible conseillé | 500 Mio | 100 Mio |

Manager testé sur Debian 13 amd64. Ressources indicatives pour une petite installation, hors OS, Docker et opérations APT ; adapter selon les besoins. Aucun Go, Node.js ou serveur de base de données externe requis.

## 1. Installer le Manager

Sur un réseau local de confiance, prévoir une IP ou un DNS stable et un port HTTPS libre. Vérifier l'accès à Docker avec `docker ps` (ou `sudo docker ps`). Garder le même compte et les mêmes droits pour toutes les commandes Docker. Le groupe `docker` confère des droits équivalents à root.

**Docker Compose (recommandé)** : placer le [compose.yaml](../../compose.yaml) de la version distribuée dans un dossier et ouvrir un terminal dans ce dossier. Avant le premier démarrage, définir l’adresse du Manager.

**Facultatif — exemple de fichier `.env`** (dans le même dossier) :

```dotenv
HMA_TLS_HOST=192.168.1.50
HMA_HTTPS_PORT=443
TZ=Europe/Paris
```

Remplacer `192.168.1.50` par l’adresse IPv4 ou le nom DNS de votre serveur. Adapter le port et le fuseau si nécessaire (443 et Europe/Paris par défaut).

Sans fichier `.env`, définir les mêmes variables dans le terminal avec `export`, par exemple `export HMA_TLS_HOST=192.168.1.50` (adresse à remplacer). Conserver les paramètres pour les futures mises à jour. Le registre public ne nécessite pas de compte pour télécharger l’image publiée.

```bash
docker compose pull
docker compose up -d
```

Avec Dockhand, utiliser le même Compose et renseigner les variables dans la stack, sans fichier `.env`.

<details>
<summary>Alternative : Docker Run</summary>

Exemple : remplacer `192.168.1.50` par votre adresse. Adapter le port externe et le fuseau si nécessaire. Ne pas utiliser les deux méthodes sur les mêmes volumes.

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

## 2. Premier accès HTTPS

Ouvrir l’adresse de votre Manager, par exemple `https://192.168.1.50` (ajouter le port si différent de 443). Le certificat autosigné est généré automatiquement. Avant de saisir des identifiants, comparer l'empreinte affichée par le navigateur à celle du certificat public récupéré sur l'hôte Docker de confiance (OpenSSL nécessaire pour la seconde commande) :

```bash
docker cp hma-next-manager:/tls/hma-next-local-server.crt ./hma-next-local-server.crt
openssl x509 -in hma-next-local-server.crt -noout -fingerprint -sha256
```

Après vérification, approuver le certificat dans le navigateur (exception ou import du certificat public, selon le navigateur). Créer immédiatement le compte administrateur (mot de passe ≥ 12 caractères). Aucun compte par défaut.

Conserver les trois volumes `hma-next-data`, `hma-next-tls`, `hma-next-backup` lors des mises à jour. Ne jamais diffuser la clé privée ni exposer le port HTTPS à Internet.

## 3. Ajouter un Agent

1. Dans **Machines → Ajouter une machine**, générer le code et copier la commande.
2. Sur la machine cible, sans Agent existant, ouvrir un terminal, passer en `root` avec `su -` ou `sudo -i` selon votre configuration, puis coller et exécuter la commande.
3. Vérifier que la machine apparaît connectée.

Code à usage unique, valable dix minutes. Ne pas partager la commande ni la laisser dans un historique accessible. Aucun Docker ni accès GitHub requis sur l'Agent. Si Python manque, l'installation assistée peut être proposée avec confirmation ; prévoir Python 3.10 ou supérieur au préalable sur Debian 12.

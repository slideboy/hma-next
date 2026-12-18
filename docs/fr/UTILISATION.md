# Utilisation et entretien

[Accueil](README.md) · [Installation](INSTALLATION.md) · [FAQ](FAQ.md) · [English](../en/USAGE.md)

## Maintenance APT

Sur une machine connectée : actualiser les dépôts si nécessaire, consulter la simulation, confirmer l'installation puis vérifier le résultat. Confirmer le redémarrage ou le nettoyage si nécessaire.

Les mises à jour provenant des dépôts officiels, tiers ou locaux configurés par l'administrateur sont éligibles selon la politique native d'APT. HMA Next n'impose aucune liste de dépôts autorisés. Les protections contre les suppressions et rétrogradations restent actives.

Lecture automatique : toutes les 1, 3 ou 6 heures (6 par défaut). Actualisation automatique des dépôts facultative. Aucune installation, suppression de paquets ou redémarrage automatique par HMA Next.

## Sauvegarde et restauration

Dans **Sauvegardes** : régler l'horaire, créer ou télécharger une archive. Par défaut : 03:00 chaque jour (fuseau Europe/Paris), sept sauvegardes automatiques et sept manuelles en rotation normale. Pour changer le fuseau, recréer le conteneur avec `TZ` et les mêmes volumes.

**Conserver une copie sécurisée sur un autre support : les archives ne sont pas chiffrées et contiennent la clé privée HTTPS.**

Pour restaurer, sélectionner ou importer une archive puis confirmer. Privilégier la même version du Manager. La restauration remplace les données par leur état sauvegardé, sans restaurer les paquets des Agents. Vérifier les connexions après redémarrage.

## Mise à jour

**Manager :** sauvegarder et télécharger l'archive, suivre les instructions de la version cible, conserver adresse, port, fuseau et volumes. Avec Compose, adapter la référence d'image puis exécuter depuis son dossier :

```bash
docker compose pull
docker compose up -d
```

Avec Docker Run, recréer le conteneur avec les mêmes paramètres et volumes. Ne pas revenir simplement à une image ancienne après migration de la base.

**Agent :** confirmer la mise à niveau proposée sur sa fiche, puis vérifier sa version et sa reconnexion. Ne pas réutiliser l'installateur initial.

## Désinstallation

**Agent :** hors maintenance, exécuter en root :

```bash
/usr/local/libexec/hma-next/uninstall-agent.sh
```

Attendre le statut hors ligne, puis retirer la machine du Manager. La sauvegarde privée de récupération reste dans `/var/backups/hma-next-agent/` ; ne l'effacer qu'après révocation et si inutile.

**Manager :** `docker compose down` (ou `docker stop hma-next-manager` puis `docker rm hma-next-manager`) conserve les données. Pour un retrait définitif, désinstaller d'abord les Agents et leurs associations.

<details>
<summary>Effacer définitivement les données du Manager</summary>

Après sauvegarde externe si nécessaire, supprimer les trois volumes uniquement si vous souhaitez tout perdre : données, identité TLS et archives locales.

```bash
docker volume rm hma-next-data hma-next-tls hma-next-backup
```

</details>

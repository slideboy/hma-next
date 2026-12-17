# FAQ et dépannage

[Accueil](README.md) · [Installation](INSTALLATION.md) · [Utilisation](UTILISATION.md) · [English](../en/FAQ.md)

## Mot de passe administrateur oublié ?

Sur l'hôte Docker, avec les droits Docker et le Manager démarré :

```bash
docker exec -it hma-next-manager /hma-manager reset-admin -db /data/hma.db -user admin
```

Remplacer `admin` par le compte existant. Saisir et confirmer le nouveau mot de passe (12 caractères minimum). Les sessions du compte sont révoquées, les données conservées.

## Manager inaccessible ?

Vérifier Docker, l'adresse, le port, le pare-feu et les journaux :

```bash
docker ps -a --filter name=hma-next-manager
docker logs --tail 50 hma-next-manager
```

Ne pas supprimer les volumes pour résoudre un problème de démarrage.

## Certificat refusé ?

Vérifier l'adresse, l'heure système et [l'empreinte](INSTALLATION.md#2-premier-accès-https). Certificat natif autosigné valable cinq ans ; renouvellement coordonné non validé, à anticiper. Ne pas supprimer le volume TLS ni désactiver les vérifications. Certificats externes et reverse proxies hors périmètre validé.

## Agent hors ligne ou installation refusée ?

Vérifier les prérequis, le code (dix minutes), le réseau et HTTPS. Les Agents tentent de se reconnecter automatiquement. Une opération APT déjà lancée peut continuer ; une demande en attente peut être exécutée au retour de la connexion.

```bash
systemctl is-active hma-next-agent.service hma-next-apt-refresh.socket hma-next-apt-install.socket
journalctl -u hma-next-agent.service -n 50 --no-pager
```

Exécuter le diagnostic local avec les droits nécessaires. Ne pas réinstaller par-dessus un Agent déjà associé. Si une opération APT a un résultat inconnu, vérifier son état local avant de réessayer ; ne jamais supprimer les verrous APT.

## Changement de serveur ou perte du disque ?

Conserver si possible DNS/IP, port et identité TLS. Arrêter l'ancien Manager, transférer ensemble les trois volumes ou importer une sauvegarde externe dans un Manager de version compatible initialisé. Utiliser ensuite les identifiants de l'archive et vérifier le certificat. Ne jamais faire fonctionner deux Managers de même identité. Une récupération après perte physique complète n'a pas été validée de bout en bout.

## Clonage ou snapshot d'un Agent ?

Créer les modèles avant association. Isoler un clone déjà associé, désinstaller son Agent puis l'associer à nouveau sans révoquer l'original. Après restauration d'un snapshot, diagnostiquer tout refus d'authentification avant une nouvelle association.

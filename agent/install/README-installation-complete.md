# HMA Next Agent — Installation native / Native installation

## Français

### Prérequis

- Manager HMA Next compatible, accessible en HTTPS sur un réseau local privé.
- Debian 12 ou 13 amd64, systemd, APT/dpkg, Python 3.10 ou supérieur.
- Droits root sur la machine cible, sans Agent existant pour une installation initiale.

Aucun Docker, Go, Node.js ou accès GitHub n'est requis sur la machine Agent.
Les futures versions de Debian ne sont pas déclarées compatibles sans validation.
Sur Debian 13, le bootstrap peut proposer l'installation de Python avec
confirmation ; sur Debian 12, prévoir Python au préalable.

### Installation recommandée

1. Ouvrir le Manager et vérifier son identité HTTPS avant de saisir des identifiants.
2. Dans Machines, choisir Ajouter une machine, générer un code et copier la commande.
3. Sur la machine cible, passer en root (`su -` ou `sudo -i` selon la configuration).
4. Coller et exécuter la commande, puis vérifier la connexion dans le Manager.

Le code est à usage unique et valable dix minutes. Ne jamais partager la
commande ni laisser ses informations sensibles dans un historique accessible.
Le paquet précompilé est fourni directement par le Manager ; son intégrité
est vérifiée avant installation. L'installateur installe l'Agent et les deux
helpers APT, sans mise à niveau générale des paquets ni redémarrage automatique.
Le refus de l'installation en utilisateur non-root ne consomme pas le code.

### Vérification

```bash
systemctl is-active hma-next-agent.service
systemctl is-active hma-next-apt-refresh.socket
systemctl is-active hma-next-apt-install.socket
```

Vérifier également la version et l'état de connexion dans le Manager.

### Mise à niveau, retrait et dépannage

- Ne pas réutiliser l'installateur initial pour mettre à niveau un Agent.
  Utiliser la mise à niveau depuis le Manager lorsqu'elle est proposée pour
  un Agent compatible ; elle conserve l'identité, la configuration et le certificat.
- Si l'association a réussi mais qu'une étape ultérieure échoue, diagnostiquer
  avant de relancer. Si le code a expiré, en générer un nouveau.
- Après restauration d'un snapshot, un HTTP 401 peut signaler une identité
  devenue invalide. Diagnostiquer avant de réassocier ; ne pas effacer
  manuellement les protections ou publier les identifiants.
- Pour retirer l'Agent, utiliser en root le désinstallateur natif
  `/usr/local/libexec/hma-next/uninstall-agent.sh`, attendre le statut hors ligne,
  puis confirmer le retrait dans le Manager. Le jeton est alors révoqué.
  En cas d'opération concurrente ou de récupération en attente, ne pas forcer
  le retrait. Conserver les sauvegardes en lieu sûr.

### Installation manuelle (administrateurs)

Le parcours recommandé reste celui proposé depuis l'interface. Pour une
installation manuelle, utiliser uniquement le paquet Agent correspondant à
la version distribuée et vérifier son empreinte avec les sommes publiées
par une source de confiance. Extraire l'archive dans un dossier privé.
Transférer uniquement le certificat public de la CA du Manager, jamais sa clé.
Depuis le dossier extrait, en root :

```bash
bash install-complete-agent.sh <CA-PUBLIQUE.crt> https://<IP-MANAGER> <NOM-AGENT> <IP-AGENT>
```

Remplacer les valeurs entre chevrons. Le code est demandé sans affichage.
Appliquer les mêmes vérifications et précautions que pour le parcours recommandé.

## English

### Requirements

A compatible HMA Next Manager over HTTPS on a private local network;
Debian 12 or 13 amd64, systemd, APT/dpkg, Python 3.10 or later; root access
and no existing Agent for initial installation. No Docker, Go, Node.js or
GitHub access is required on the Agent. Future Debian versions require validation.
On Debian 13 the bootstrap may offer to install Python with confirmation;
on Debian 12 have Python available beforehand.

### Recommended installation

Verify the Manager's HTTPS identity before entering credentials. In Machines,
choose Add a machine, generate a pairing code and copy the command. On the
target machine become root (`su -` or `sudo -i` as appropriate), paste and run
the command, then verify the connection in the Manager.

The code is single-use and valid for ten minutes. Keep the command and its
sensitive contents private. The Manager supplies the prebuilt package;
its integrity is verified before installation. The Agent and two APT helpers
are installed without a general package upgrade or automatic reboot.
A non-root refusal does not consume the code.

Check the three systemd units listed in the French section above, as well as
the Agent version and connection status in the Manager.

### Upgrade, removal and troubleshooting

Do not use the initial installer for upgrades. Use the Manager's upgrade
feature when offered for a compatible Agent; it preserves the identity,
configuration and certificate. If pairing succeeded but a later step failed,
diagnose before retrying. Generate a new code if the old one expired.
After a snapshot restore, HTTP 401 may indicate an invalid identity; diagnose
before re-enrolling, and never bypass protections or disclose credentials.

For removal, run `/usr/local/libexec/hma-next/uninstall-agent.sh` locally as
root, wait for offline status, then confirm removal in the Manager to revoke
the token. Do not force removal during concurrent operations or pending recovery.
Keep backups private and secure.

For manual installation, use the matching distributed Agent package, verify
its checksum from a trusted source, extract privately and transfer only the
Manager's public CA certificate. Run the command shown in the French section
with the appropriate values, as root. The pairing code is requested without
being displayed. Apply the same checks and precautions as above.

## Licence / License

HMA Next: MIT. Le paquet distribué contient le texte intégral de la licence
et les mentions tierces Go dans ce README. The distributed package includes
the full MIT license and Go third-party notices in this README.

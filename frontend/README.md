# HMA Next — Interface web / Web interface

Interface Vue 3 et Vite, disponible en français et en anglais.
Elle utilise les routes HTTPS du Manager pour l'authentification,
la supervision, la maintenance et la gestion des Agents et sauvegardes.
Aucun compte ou inventaire fictif n'est nécessaire.

## Construction / Build

Node.js 24 est utilisé par la recette de fabrication. Depuis `frontend` :

```bash
npm ci
npm run build
```

Les fichiers statiques sont produits dans `dist/`. Le Manager sert ces
fichiers et fournit les API ; le serveur Vite seul ne remplace pas le Manager.
Ne pas distribuer `node_modules`, les données de travail ou les identifiants.

Static assets are generated in `dist/`. The Manager serves the frontend
and provides its APIs; Vite alone is not a substitute for the Manager.

## Documentation et licence / Documentation and license

[Français](../docs/fr/README.md) · [English](../docs/en/README.md) ·
[MIT](../LICENSE) · [Third-party notices](../THIRD-PARTY-NOTICES).

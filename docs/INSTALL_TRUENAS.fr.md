# Audiograft : guide rapide (TrueNAS)

Audiograft prend la **meilleure image** d'une version d'un film et le **meilleur son** d'une autre, puis les assemble
sans réencoder. C'est comme garder la carrosserie d'une voiture et y installer le moteur d'une autre, sans rien refabriquer.

**Ses forces :** l'image et le son restent intacts, et tout est vérifié avant de remplacer ton fichier.
**Ses limites :** il ne modifie que les fichiers `.mkv`, et le logiciel est encore jeune (version d'essai).

## Installer

1. **TrueNAS → Apps → Discover Apps → Custom App** (ou *Install via YAML*), puis colle le contenu de `docker-compose.yml`
   en remplaçant l'image par `ghcr.io/flipou83/audiograft:latest`.
2. **Les dossiers (le plus important).** Audiograft doit voir les films, les séries et les téléchargements **sous le même
   chemin** que Radarr, Sonarr, SABnzbd et qBittorrent. Exemple : si Radarr a `/mnt/pool/medias:/data/media`, mets la
   même ligne dans Audiograft.
3. Ouvre `http://IP-DU-NAS:8201`. Le bouton **FR/EN** en haut à droite change la langue.

## Régler

1. **Réglages → Connexions** : adresse et clé API de Radarr, Sonarr, Prowlarr, SABnzbd, qBittorrent. Utilise le bouton
   **Tester** de chaque service.
2. **Santé et outils → Vérifier les dossiers** : il te dit si un dossier manque.
3. **Réglages → Recherche et souhaits** : les codecs, résolutions, langues voulues, et leur importance.
4. **Réglages → Moteur → Après le téléchargement** : commence par **avec mon approbation** (tu acceptes chaque changement).
5. Pendant tes essais, coche **Garder une copie du fichier d'origine**.
6. Clique **Analyser la bibliothèque** en haut de la page.

## La page

**Activité** : ce qui se passe maintenant.

![Activité](img/fr-activity.png)

**Médiathèque** : tes films et séries ; tu peux lancer la recherche pour un seul fichier.

![Médiathèque](img/fr-library.png)

**Historique** et **Résultats** : ce qui a été changé, les échecs, l'espace.

![Résultats](img/fr-results.png)

**Réglages** :

![Réglages](img/fr-settings.png)

**Santé et outils** : quand quelque chose ne marche pas, commence ici (l'architecte, le médecin, les fichiers à corriger).

![Santé et outils](img/fr-health.png)

Astuce : le bouton **Copier un court rapport pour Claude** (dans Santé et outils) résume l'état du logiciel. Colle-le
dans la conversation au lieu de tout expliquer.

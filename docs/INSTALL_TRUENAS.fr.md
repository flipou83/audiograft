# Installer Audiograft sur TrueNAS (guide rapide)

1. **Image Docker.** Une fois le projet publié sur GitHub, l'image se construit toute seule (onglet *Actions*).
   Elle sera disponible sous `ghcr.io/TON-NOM-GITHUB/audiograft:latest`.
2. **TrueNAS Community Edition → Apps → Discover Apps → Custom App** (ou *Install via YAML*), puis colle le contenu de `docker-compose.yml`.
3. **Dossiers (très important).** Monte tes dossiers de films/séries et de téléchargements **avec exactement le même chemin**
   que dans Radarr, Sonarr, SABnzbd et qBittorrent. Exemple: si Radarr voit `/data/media/films`, Audiograft doit aussi voir `/data/media/films`.
   Sinon, tu peux ajouter des « correspondances de chemins » dans les Réglages.
   Audiograft est son propre conteneur : il n'utilise pas les montages de Radarr/Sonarr. Donne-lui donc les **mêmes dossiers de TrueNAS** (en lecture/écriture), avec les **mêmes chemins que vu par Radarr/Sonarr** : si Radarr a `/mnt/pool/medias:/data/media`, mets exactement `/mnt/pool/medias:/data/media` dans Audiograft. Fais pareil pour le dossier de téléchargements de SABnzbd/qBittorrent. Dans ce cas, aucune « traduction de dossier » n'est nécessaire. Le bouton **Vérifier qu'Audiograft voit les dossiers...** (Réglages → Dossiers et sauvegardes) te dit ce qui manque.
   Ajoute aussi, si tu veux, un gros disque pour le **dossier de travail**, l'**archive** des fichiers assemblés et les sauvegardes (ex. `/mnt/archive/audiograft:/archive`), puis choisis-les avec le bouton *Parcourir*.
4. Ouvre `http://IP-DU-NAS:8201`. Dans **Réglages**: adresse + clé API de Radarr, Sonarr et **Prowlarr** (puis le bouton « Reprendre les clients de téléchargement de Prowlarr »), adresse de SABnzbd (et sa clé), puis le bouton **Tester** de chaque service.
5. Dans **Préférences**: codecs, résolutions et HDR acceptés (dans l'ordre) ou bannis, plage de débit voulue, pistes audio voulues (langue, type), langues à retirer, et le niveau d'importance de chaque critère. Rien n'est imposé : tout part vide, ou rempli depuis Radarr/Sonarr.
6. Dans **Réglages → Téléchargements**: « Même priorité que Radarr/Sonarr » pour suivre ton choix Usenet d'abord, et choisis « Télécharger chaque version au complet » pour la mesure exacte.
7. Clique **Analyser la bibliothèque**, puis **Chercher** sur un film pour essayer. Commence en mode **semi-automatique** (tu approuves chaque remplacement) et coche « Garder aussi le fichier ORIGINAL en sauvegarde » pendant les tests.

# Migration vers Go + Svelte — état des lieux

Ce document dit **honnêtement** ce qui est fait, ce qui est vérifié, et ce qui reste. La version Python reste la version de référence : rien n'a été retiré, la version Go vit à côté (dossier `go/`, page dans `web/`).

## 1. Où on en est

| Morceau | Python | Go | Vérifié comment |
|---|---|---|---|
| Lecture des fichiers (ffprobe / mediainfo) | oui | **oui** | 6 fichiers générés (ac3, eac3, aac, flac, dts, truehd) : résultats identiques |
| Lecture des noms de versions | oui | **oui** | 5 000 noms : identique à Python |
| Composition des noms | oui | **oui** | 15 000 noms composés : identique |
| Copie locale des scores Radarr/Sonarr | oui | **oui** | ≈ 15 000 réponses comparées à Python |
| Pénalités / faux 4K | oui | **oui** | 4 500 cas identiques |
| Réglages (fichier, migrations v2→v7, secrets masqués) | oui | **oui** | 7 anciens fichiers de réglages : identique |
| Client Radarr/Sonarr | oui | **oui** | faux serveur de test |
| Inventaire + analyse de la bibliothèque | SQLite | **oui, SQLite** (`audiograft-go.db`) | 6 tests + 5 600 fichiers réels |
| Liste paginée, filtres et recherche côté serveur | non | **oui** | tests (pages, tri, recherche, caractères spéciaux) |
| Rafraîchissement au démarrage puis toutes les N h | oui | **oui** | test dédié |
| Page web | HTML | **Svelte 5 (écrite, non compilée)** | voir §4 |
| Planificateur (choix des versions, `prefs.py`) | oui | **oui** (`internal/planner`) | 15 000 situations aléatoires : mêmes décisions, mêmes scores, mêmes explications que Python |
| Clients Prowlarr, SABnzbd, qBittorrent | oui | **oui** (`internal/clients`) | faux serveurs ; comparaison de noms identique à Python sur 6 000 paires |
| Construction de la commande mkvmerge + exécution | oui | **oui** (`internal/mux`) | 600 commandes identiques à Python, faux mkvmerge pour l'exécution |
| Mises à jour en direct (SSE) | non | **oui** | test |
| Tableau de bord (anneaux par codec) | non | **oui** (`/api/stats`) | test |
| Recherche des candidats (`search.py`) : Prowlarr/Radarr/Sonarr, lecture des résultats, score prédit, plafond Remux | oui | **oui** (`engine/search.go`) | test avec faux Radarr (sans version meilleure / version meilleure vue par le nom) ; parties pures testées |
| Téléchargements (`downloads.py`) : SABnzbd/qBittorrent, reprise, espace disque, trop lent | oui | **oui** (`engine/downloads.go`) | faux serveurs |
| Contrôle de synchro audio (`sync.py`, numpy) | oui | **oui** (`engine/sync.go`, FFT maison) | décalage exact et confiance à 1e-3 près contre numpy ; cas de dérive refusé |
| Traitement d'un fichier (`process.py`) : pré-vérification par les noms, boucle plan/téléchargement, alignement, plan stocké | oui | **oui** (`engine/process.go`) | 2 tests de bout en bout (vrai ffprobe, faux Radarr) |
| Assemblage, vérification, remplacement, retour en arrière, protection, Tdarr (`finalize.py`) | oui | **oui** (`engine/finalize.go`) | remplacement/restauration/reprise après coupure testés ; **l'assemblage réel avec mkvmerge n'a pas pu être exécuté ici (mkvmerge absent)** |
| Classement des échecs et réessais automatiques (`fixes.py`) | oui | **oui** (`engine/fixes.go`) | 3 000 cas identiques à Python |
| Nettoyage du disque (`janitor.py`) | oui | **oui** (`engine/janitor.go`) | tests (jamais la bibliothèque, jamais un téléchargement récent) |
| File de travail, reprise après arrêt, pause, « chercher en premier », planificateur, vérifications de démarrage | oui | **oui** (`engine/worker.go`) | tests (journal, reprise, ordre, saisons groupées, raison affichée) |
| Sauvegarde automatique de la base (nouveau) | non | **oui** (`internal/backup`) | test (copie lisible, anciennes copies supprimées) |
| Mise à jour automatique des outils, auto-mise à jour du programme, diagnostic avancé | oui | **non** | — |

Résumé : le **socle** (lire, noter, refuser les faux 4K, régler, afficher) est en Go. Le **cœur du métier** (choisir, télécharger, fusionner) reste à porter. On est loin de la version finale, comme prévu.

## 2. Méthode : comparer Go à Python

Pour ne pas « croire » que le Go est juste, chaque morceau est testé contre le Python :

1. Un script Python (`go/testdata/gen_golden*.py`, à lancer depuis la racine du dépôt) produit des **réponses de référence** (fichiers `golden_*`).
2. Le test Go rejoue les mêmes questions et exige la **même réponse**.
3. J'ai aussi cassé volontairement le code (un mot changé) : le test l'a bien vu.

Un test qui passe toujours ne prouve rien : le jeu de test des scores avait d'abord ce défaut (Python répondait « inconnu » à tout). Il est corrigé et exige maintenant au moins 1 500 vrais scores.

## 3. Problèmes trouvés (à lire)

- **Les regex de Go (RE2) n'ont pas de « look-around » ni de retour arrière.** Les custom formats de Radarr/Sonarr (écrits pour .NET) en utilisent parfois. Dans ce cas Go répond « je ne sais pas » et Audiograft **demande à Radarr/Sonarr** : jamais un faux score. Sur le jeu de test, 397 et 446 cas sont dans ce cas. Solution : le module `github.com/dlclark/regexp2` (compatible .NET). Il n'a pas pu être installé ici (pas de réseau).
- **SQLite (résolu)** : aucun module Go tiers n'était installable, mais la bibliothèque C SQLite l'était. `internal/sqlite` est une petite liaison (≈250 lignes, testée) qui l'appelle via cgo. Conséquence : le Docker doit compiler avec gcc + `libsqlite3-dev` et embarquer `libsqlite3-0` (déjà dans `Dockerfile.go`). Le binaire n'est plus 100 % statique.
- **Pagination (résolue)** : `/api/items` filtre, trie et coupe côté serveur ; la mémoire reste à ~29 Mo (plus de pic à 55 Mo).
- **Fichier de base séparé** : la version Go utilise `audiograft-go.db`, jamais `audiograft.db` (celui de Python, tables différentes). Les deux versions partagent `settings.json` et `scoring.json` (même format) mais pas la base : l'historique Python n'est pas lu par Go.
- **Empreinte des scores** : Python et Go ne calculent pas le même texte avant le hachage ; en changeant de version, la copie des scores est relue une fois et l'empreinte change, sans effet réel (aucun « changement » n'est annoncé si le contenu est identique).
- **Bug trouvé par les tests** : la version du schéma lue dans la base était comprise comme 0 (texte lu comme nombre) : une base d'une version plus récente aurait été acceptée. Corrigé, avec test.
- **Svelte n'a pas pu être compilé ici** (pas de npm). Voir §4.
- Le planificateur Python utilise des regex avec look-around à plusieurs endroits : ils ont été réécrits à la main côté Go (titres) ; à surveiller quand le reste sera porté.

## 4. La page Svelte

- Svelte 5 + Vite, dans `web/`. Fichiers : `App.svelte`, `Library`, `Settings`, `ScoringPanel`, `Activity`, `api.js`, `i18n.svelte.js` (FR/EN).
- Vérifié : chaque bloc `<script>` et chaque fichier `.js` passe l'analyseur de syntaxe (acorn) ; les balises et blocs `{#if}`/`{#each}` sont équilibrés ; les champs JSON lus par la page ont été recoupés avec les structures Go.
- **Pas vérifié** : la compilation, l'affichage. Premier réflexe sur un poste avec Node : `cd web && npm install && npm run dev` (page sur :5173, branchée sur Audiograft :8201). Attendre-vous à corriger quelques détails.
- Dans le Docker, la page est construite automatiquement (`Dockerfile.go`) puis **intégrée dans le programme Go** : un seul fichier à lancer.

## 5. Mémoire mesurée

| | Mémoire (RSS) |
|---|---|
| Python, au repos, bibliothèque vide | ~56 Mo (11 threads) |
| Go + SQLite, 5 600 fichiers, après 10 pages demandées | ~29 Mo (stable, pic 29 Mo) |
| Programme Go (fichier) | ~10 Mo |

Ce n'est pas une comparaison équitable (le Python réel de l'utilisateur affichait 721 Mo avec sa vraie bibliothèque et la page ouverte). L'écart vient surtout des listes complètes et de la page, pas du langage seul. FFmpeg et MKVToolNix, eux, consomment pareil dans les deux versions : le gain Go ne touche pas la vitesse d'encodage.

## 6. Ordre conseillé pour la suite

1. Compiler la page Svelte et corriger ce qui casse.
2. Ajouter `regexp2` (scores locaux fiables à 100 %).
3. (fait) Pagination et SQLite.
4. (fait) Planificateur, clients, commande mkvmerge.
5. Reste : mise à jour automatique des outils et du programme, diagnostic ; puis un essai réel (Radarr/Sonarr/Prowlarr/SABnzbd/qBittorrent + mkvmerge) sur une copie de la bibliothèque avant de remplacer la version Python.
6. (fait) Stockage SQLite.
7. Seulement alors : basculer le Docker `:latest`.

## 7. Idées d'amélioration de l'interface

- Une vue « Pourquoi ce choix ? » par film : versions candidates, score, raison du refus (faux 4K, pénalisé) — les données existent déjà dans la logique de pénalités.
- Pastilles de couleur sur les cartes : rouge = score négatif, doré = HDR/Atmos.
- Barre de progression de l'analyse (le serveur fournit `done`/`total`).
- Affiches de films (via Radarr/Sonarr, qui les ont déjà) dans les cartes.
- Un tableau de bord « combien de fichiers ont encore un audio non lossless ».
- Thème sombre « cinéma » (déjà en place, or sur noir) ; un thème clair en option.

## 8. Lancer

- Tests Go : `cd go && go vet ./... && go test ./...` (la partie scoring est lente avec `-race`, ~80 s).
- Programme : `cd go && go run ./cmd/audiograft -addr :8201`.
- Docker (expérimental) : `docker build -f Dockerfile.go -t audiograft:next .`
- Contrôle de santé : `audiograft -healthcheck` (utilisé par Docker).


## Sécurité du conteneur (Dockerfile.go)

- Le programme tourne avec un utilisateur **non root** (uid 568). Lancer avec `--read-only --tmpfs /tmp` : seuls `/config`, `/tmp` et vos dossiers de médias sont écrits.
- Une sauvegarde de la base est faite au démarrage puis toutes les 24 h (réglage `backup.every_hours`, 0 = jamais), dans `/config/backups` (7 copies gardées).

## Update 2026-12-14: everything is in Go

- Ported: autoconf (import prefs from Radarr/Sonarr), advisor (advice per quality profile), in-app update (downloads the
  program published as release `latest-build`, checks it starts, restarts; "Reset" goes back to the image's version),
  tools updater (ffmpeg/mkvtoolnix), in-flight call tracking (diagnostics), connection tests for Prowlarr, SABnzbd,
  qBittorrent and Tdarr, import of download clients from Prowlarr.
- New: `preferences.video.no_remux` (default on): a Remux video from another release is never used.
- New: the History explains each change: video bit rate before/after and source release, size as a share of the Remux,
  custom formats lost/gained with their points (why the score moved).
- Not exercised for real: mkvmerge assembly, real SAB/qBit/Prowlarr, the CI release publishing and the self-update
  (only unit-tested with fake servers). The first CI run creates the release `latest-build`.
- Still Python-only and not ported: the diagnostic audit page (`diagnose.py`), poster/forecast/browse helper routes.

## Update 2026-12-14 (later): nothing is left in Python

Ported too: the detailed audit (`engine/diagnose.go`, used by `/api/selfcheck`), `/api/browse`, `/api/check-paths`,
`/api/tdarr/libraries`, `/api/test-search`, `/api/selfcheck`, `/api/poster/{key}`, `/api/forecast/{key}`, `/api/logs`,
`/api/releases/{key}`, `/api/history/{key}`, `/api/bulk`, `/api/fix`, `/api/pause`, `/api/queue/*`, `/api/item/cancel`,
`/api/start-search`, `/api/preflight`. New: click the Radarr score in a file's details to see every custom format behind
it, what is planned and the progression of past changes; the new file's NAME is chosen among honest names (groups of
the releases it really comes from, audio tags it really has) for the best Radarr/Sonarr score
(`after.optimize_file_name`, on by default).

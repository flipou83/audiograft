// Two languages. The key is the English sentence; a missing French sentence falls back to English.
const FR = {
  Library: 'Bibliothèque', Settings: 'Réglages', Activity: 'Activité', 'Scan library': 'Analyser la bibliothèque', Update: 'Mettre à jour', 'Audiograft tag': "Étiquette Audiograft", 'Tag in the file name (off = none)': "Étiquette dans le nom du fichier (off = aucune)", 'Points given to the tag (a real, better release can still beat it)': "Points donnés à l'étiquette (une vraie meilleure version peut quand même la battre)", 'Let Audiograft create and maintain the custom format in Radarr/Sonarr': "Laisser Audiograft créer et maintenir le format personnalisé dans Radarr/Sonarr", 'Every file Audiograft makes gets this tag in its name. Audiograft creates the matching custom format in Radarr/Sonarr itself, gives it points in your profiles, keeps it in place, and raises the points if needed so a processed file is never rated below zero.': "Chaque fichier fait par Audiograft reçoit cette étiquette dans son nom. Audiograft crée lui-même le format personnalisé dans Radarr/Sonarr, lui donne des points dans tes profils, le garde en place, et monte les points au besoin pour qu'un fichier traité ne soit jamais sous zéro.", 'What makes the score': 'Ce qui compose le score', 'What is planned': 'Ce qui est prévu', Progression: 'Progression', 'Radarr score': 'Score Radarr', 'Quality profile': 'Profil de qualité', 'Other (quality, language, cutoff)': 'Autre (qualité, langue, seuil)', 'No custom format matches the file name.': 'Aucun format personnalisé ne correspond au nom du fichier.', 'Up to date': 'À jour', 'Updating...': 'Mise à jour...',
  Movies: 'Films', 'TV shows': 'Séries', All: 'Tous', Search: 'Chercher un titre...', 'Nothing here yet.': 'Rien pour l\'instant.',
  Connection: 'Connexion', Address: 'Adresse (avec le port)', 'API key': 'Clé API', Enabled: 'Activé', Test: 'Tester',
  Save: 'Enregistrer', Saved: 'Enregistré', 'Testing...': 'Test en cours...',
  'Copy of the Radarr/Sonarr scoring system': 'Copie du système de scores de Radarr/Sonarr',
  'Audiograft keeps a local copy of the custom formats and profile scores of Radarr and Sonarr. It reads them again at every start-up, then every day, and tells you what changed.':
    'Audiograft garde une copie locale des custom formats et des scores des profils de Radarr et Sonarr. Il les relit à chaque démarrage, puis chaque jour, et te dit ce qui a changé.',
  'Import now': 'Importer maintenant', 'Nothing imported yet: connect Radarr or Sonarr and press Test.':
    'Rien d\'importé : connecte Radarr ou Sonarr et clique sur Tester.',
  'custom formats': 'custom formats', profiles: 'profils', 'read': 'lu il y a', files: 'fichiers',
  'Local scores match Radarr/Sonarr on': 'Les scores locaux correspondent à Radarr/Sonarr sur', releases: 'versions',
  used: 'utilisés', 'not used (Radarr/Sonarr are asked instead)': 'non utilisés (on demande à Radarr/Sonarr)',
  'Not checked yet: needs releases already seen by a search': 'Pas encore vérifié : il faut des versions déjà vues par une recherche',
  'Changes found': 'Changements trouvés', 'just now': 'à l\'instant', 'Differences seen': 'Différences vues',
  'Work out scores here instead of asking Radarr/Sonarr every time (only when the copy matches their scores)':
    'Calculer les scores ici au lieu de demander à Radarr/Sonarr à chaque fois (seulement quand la copie correspond)',
  'Check for changes every N hours (0 = only when Audiograft starts)': 'Vérifier les changements toutes les N heures (0 = seulement au démarrage)',
  'Penalised versions': 'Versions pénalisées',
  'A version rated very low in your profile (a fake 4K upscale at -10000, for example) is never used as the video of a file. Its sound can still be used.':
    'Une version très mal notée dans ton profil (un faux 4K upscalé à -10000, par exemple) n\'est jamais utilisée comme vidéo d\'un fichier. Son audio peut quand même servir.',
  'Never take the video of a version that my profile penalises': 'Ne jamais prendre la vidéo d\'une version que mon profil pénalise',
  'Penalised means a score at or below': 'Pénalisé veut dire un score égal ou inférieur à',
  'Also refuse fake 4K (upscale in the name, or 2160p without HDR)': 'Refuser aussi les faux 4K (upscale dans le nom, ou 2160p sans HDR)',
  'Video': 'Vidéo', Audio: 'Audio', 'Radarr/Sonarr score': 'Score Radarr/Sonarr', Size: 'Taille', Path: 'Chemin',
  'Lossy audio only': 'Audio non lossless seulement', 'H.264 video': 'Vidéo H.264', 'SDR': 'SDR', 'Could not be read': 'Illisible',
  'Waiting to be analysed': 'En attente d\'analyse', 'Select a file to see what is inside.': 'Choisis un fichier pour voir ce qu\'il contient.',
  'Scan': 'Analyse', 'files analysed': 'fichiers analysés', 'Engine': 'Moteur', Filters: 'Filtres', 'Show more': 'Afficher plus',
  Current: 'Actuel', Target: 'Visé', Codecs: 'Codecs', Progress: 'Avancement', 'Why this choice': 'Pourquoi ce choix', 'Video refused': 'Vidéo refusée',
  'Video kept': 'Vidéo gardée', 'Audio taken': 'Audio prise', 'Show full names': 'Voir les noms complets', 'Hide full names': 'Masquer les noms',
  Attempts: 'Tentatives', Looking: 'Recherche', Choice: 'Choix', Download: 'Téléchargement', Merge: 'Fusion', Check: 'Contrôle',
  'No answer from Audiograft': 'Aucune réponse d\'Audiograft',
};

function firstLang() {
  let saved = null;
  try { saved = localStorage.getItem('lang'); } catch { /* private mode */ }
  if (saved === 'fr' || saved === 'en') return saved;
  return (navigator.language || 'en').startsWith('fr') ? 'fr' : 'en';
}

let lang = $state(firstLang());

export const i18n = {
  get lang() { return lang; },
  set lang(v) { lang = v; try { localStorage.setItem('lang', v); } catch { /* private mode */ } },
};

export function t(en) {
  return lang === 'fr' && FR[en] ? FR[en] : en;
}

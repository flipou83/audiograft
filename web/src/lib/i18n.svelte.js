// The key is the English sentence (French for a few old ones, see EN).


// English for the texts that are written in French in the code (the key is the French sentence).
const EN = {
  'À corriger': 'Needs fixing', 'Entretien': 'Upkeep', 'Comprendre': 'Understanding',
  "Comment les points sont calculés": "How the points are calculated",
  "Chaque critère (codec, résolution, HDR, édition, format) a une importance, qui vaut un nombre de points. Une version reçoit ces points multipliés par sa place dans ta liste : 1re place = 100 %, 2e place sur 3 = 67 %, 3e sur 3 = 33 %, absente de la liste = 0. La version qui a le plus de points au total gagne.": "Each criterion (codec, resolution, HDR, edition, format) has an importance, worth a number of points. A version gets these points multiplied by its place in your list: 1st place = 100%, 2nd of 3 = 67%, 3rd of 3 = 33%, not in the list = 0. The version with the most points in total wins.",
  "Importance": "Importance",
  "Points": "Points",
  "Utilité": "Meaning",
  "un petit plus": "a small plus",
  "valeur par défaut de tous les critères": "default value of every criterion",
  "comme important, mais une version hors de ta liste est refusée": "like important, but a version outside your list is refused",
  "domine tout le reste sans interdire les autres": "outweighs everything else without forbidding the others",
  "Débit vidéo : bonus de {n} points au plus (ou les points de l'importance choisie), selon « Débit préféré » (le plus haut, le plus bas ou le milieu de ta fenêtre de débit). Audio : chaque souhait vaut 20 points par défaut + jusqu'à 3 points selon le débit de la piste.": "Video bitrate: a bonus of at most {n} points (or the points of the chosen importance), depending on “Preferred bitrate” (the highest, the lowest or the middle of your bitrate window). Audio: each wish is worth 20 points by default + up to 3 points depending on the track's bitrate.",
  "Pour que le codec l'emporte sur l'édition : mets l'importance du codec à critical (50) et celle de l'édition à nice (5). Un écart de place dans la liste de codecs vaut alors plus que n'importe quelle édition.": "For the codec to beat the edition: set the codec's importance to critical (50) and the edition's to nice (5). A difference of place in the codec list is then worth more than any edition.",
  "Calculateur": "Calculator",
  "Utilise tes réglages enregistrés : enregistre d'abord, puis essaie des versions. Valeurs possibles : codec (av1, hevc, h264), résolution (2160p, 1080p), HDR (sdr, hdr10, hdr10plus, dv, dv_hdr10plus), édition (theatrical, special...).": "Uses your saved settings: save first, then try versions. Possible values: codec (av1, hevc, h264), resolution (2160p, 1080p), HDR (sdr, hdr10, hdr10plus, dv, dv_hdr10plus), edition (theatrical, special...).",
  "Codec": "Codec",
  "Résolution": "Resolution",
  "Édition": "Edition",
  "Débit (Mbps)": "Bitrate (Mbps)",
  "Total": "Total",
  "Refusée": "Refused",
  "Gagnante": "Winner",
  "égalité": "tie",
  "Configuration": "Configuration",
  "Demandé contre fait": "Asked versus done",
  "Risques à venir": "Upcoming risks",
  "Vitesse": "Speed",
  "Relancer la vérification": "Run the check again",
  "Rien à signaler.": "Nothing to report.",
  "Copié !": "Copied!",
  "Copier le rapport pour Claude": "Copy the report for Claude",
  "24 h": "24 h",
  "dernière heure": "last hour",
  "à essayer": "to try",
  "Actualiser": "Refresh",
  "Journal du médecin": "Doctor's journal",
  "L'architecte : vérifier tout le logiciel": "The architect: check the whole software",
  "Réglages entre eux, import Radarr/Sonarr, ce que tu demandes contre ce qui est fait, risques à venir": "Settings against each other, Radarr/Sonarr import, what you ask versus what is done, upcoming risks",
  "Le médecin : pourquoi ça échoue": "The doctor: why it fails",
  "Les causes d'échec regroupées, avec des pistes, et un rapport à copier pour Claude": "Failure causes grouped, with leads, and a report to copy for Claude",
  "Fichiers construits à partir d'un « upscale »": "Files built from an “upscale”",
  "Les versions « AI Upscale » : à remplacer par une vraie version": "“AI Upscale” versions: to replace with a real one",
  "Aucun fichier issu d'un upscale.": "No file made from an upscale.",
  "Chercher une vraie version (l'actuel reste jusque-là)": "Look for a real version (the present one stays until then)",
  "Rien n'est supprimé : l'ancien fichier part seulement quand le nouveau est prêt et vérifié. Son audio peut resservir. Les versions « upscale » ne sont jamais reprises.": "Nothing is deleted: the old file only leaves once the new one is ready and checked. Its sound may be used again. “Upscale” versions are never taken again.",
  "bibliothèque vérifiée": "library checked",
  "toute la bibliothèque": "the whole library",
  "fichiers améliorés": "improved files",
  "Intégrité et nettoyage": "Integrity and cleaning",
  "Films vérifiés, films abîmés, fichiers nettoyés": "Films checked, damaged films, cleaned files",
  "vérifiés": "checked",
  "abîmés": "damaged",
  "attendent le processeur": "wait for the processor",
  "propres": "clean",
  "Nettoyage en cours": "Cleaning",
  "Vérification en cours": "Checking",
  "puce graphique": "graphics chip",
  "Puce graphique": "Graphics chip",
  "Films que la puce ne lit pas (AV1) : le début et la fin d'abord, le film complet quand il n'y aura plus rien à améliorer.": "Films the chip cannot read (AV1): the start and the end first, the whole film once nothing is left to improve.",
  "Début et fin déjà vérifiés": "Start and end already checked",
  "avec un petit défaut sans conséquence": "with a small harmless glitch",
  "Fichiers illisibles": "Unreadable files",
  "Ceux qu'Audiograft ne peut pas lire : Radarr/Sonarr les lisent-ils ?": "The ones Audiograft cannot read: can Radarr/Sonarr read them?",
  "Aucun fichier illisible.": "No unreadable file.",
  "une autre version est cherchée": "another version is looked for",
  "Chercher un remplaçant pour ceux que personne ne lit": "Look for a replacement for those nobody can read",
  "Chercher un remplaçant pour {n} fichier(s) que personne ne lit ? Chaque ancien fichier reste jusqu'à ce que le nouveau soit prêt et vérifié.": "Look for a replacement for {n} file(s) nobody can read? Each old file stays until the new one is ready and checked.",
  "Chercher une vraie version pour {n} fichier(s) construits à partir d'un « upscale » ? Chaque fichier actuel reste jusqu'à ce que le nouveau soit prêt et vérifié.": "Look for a real version of {n} file(s) built from an “upscale”? Each present file stays until the new one is ready and checked.",
  "ni Audiograft ni Radarr/Sonarr ne le lisent": "neither Audiograft nor Radarr/Sonarr can read it",
  "Audiograft ne le voit pas : Radarr/Sonarr vont vérifier, rien ne sera effacé": "Audiograft cannot see it: Radarr/Sonarr will check, nothing will be deleted",
  "Radarr/Sonarr le lisent : gardé": "Radarr/Sonarr can read it: kept",
  "Radarr/Sonarr ne répondent pas": "Radarr/Sonarr do not answer",
  "oublié par Radarr/Sonarr aussi": "forgotten by Radarr/Sonarr too",
  "automatique": "automatic",
  "avec ton approbation": "with your approval",
  " worker(s) · ": " worker(s) · ",
  "recherche auto": "automatic search",
  "recherche manuelle": "manual search",
  "non configuré": "not set up",
  "abandon après ": "give up after ",
  " h · ": " h · ",
  "versions gardées": "versions kept",
  "versions effacées": "versions deleted",
  "copie gardée": "copy kept",
  "sans copie": "no copy",
  "renommage pour le score": "renamed for the score",
  "nom inchangé": "name unchanged",
  "manuelles": "manual",
  "automatiques": "automatic",
  "vidéo vérifiée": "video checked",
  "vidéo non vérifiée": "video not checked",
  " · synchro ±": " · sync ±",
  "ordre du profil": "profile order",
  " · Remux max ": " · Remux max ",
  "sans limite": "no limit",
  "désactivée": "off",
  "activée": "on",
  " à la fois": " at a time",
  " · durée max (jours) : ": " · max age (days): ",
  "langues du profil": "profile languages",
  " + langue d'origine": " + original language",
  "aucune équivalence": "no equivalence",
  "équivalences définies": "equivalences set",
  "protégé par mot de passe": "password protected",
  "ouvert, sans mot de passe": "open, no password",
  "activé": "on",
  "désactivé": "off",
  "Anglais": "English",
  "Français": "French",
  "Espagnol": "Spanish",
  "Allemand": "German",
  "Italien": "Italian",
  "Portugais": "Portuguese",
  "Japonais": "Japanese",
  "Coréen": "Korean",
  "Chinois": "Chinese",
  "Russe": "Russian",
  "Néerlandais": "Dutch",
  "Suédois": "Swedish",
  "Danois": "Danish",
  "Norvégien": "Norwegian",
  "Finnois": "Finnish",
  "Polonais": "Polish",
  "Arabe": "Arabic",
  "Turc": "Turkish",
  "Hindi": "Hindi",
  "Version A": "Version A",
  "Version B": "Version B",
  "failed": "failed",
  "awaiting_approval": "waiting for your approval",
  "up_to_date": "nothing better to take",
  "no_source": "no better version found",
  "skipped": "left alone",
  "done": "improved",
  "ready": "ready to download",
  "wanted": "to be searched",
  "queued": "in line",
  "running": "in progress",
  "auto_retry": "Auto retry",
  "undone": "Built file replaced",
  "check_retry": "Check retry",
  "damaged": "Damaged",
  "file_changed": "File changed",
  "language_retry": "Language retry",
  "unwanted_languages": "Unwanted languages",
  "resumed": "Resumed",
  "archived": "Archived",
  "avoid": "Avoid",
  "cancelled": "Cancelled",
  "checked_detail": "Checked detail",
  "checked_names": "Checked names",
  "announced": "Better version announced",
  "points": "Points of the sound tracks",
  "tidied": "Tidying of the library",
  "cleaned": "Cleaned",
  "download_failed": "Download failed",
  "download_removed": "Download removed",
  "ignored": "Ignored",
  "manual_retry": "Manual retry",
  "manual_search": "Manual search",
  "modified": "Modified",
  "prepared": "Prepared",
  "sources": "Sources",
  "upgrade_possible": "Upgrade possible",
  "verify_retry": "Verify retry",
  "upscale_deleted": "Upscale deleted",
  "replace_asked": "Replacement asked",
  "stuck": "Stuck",
};


// The languages of the page, each under its own name. Its sentences are in ../lang/<code>.json: "ui" for the page, "server" for
// the messages of the server; what is missing there is shown in English. To add a language: one file and one line here.
export const LANGS = [
  ['en', 'English', 'en-CA'], ['fr', 'Français', 'fr-CA'], ['es', 'Español', 'es'], ['de', 'Deutsch', 'de'], ['it', 'Italiano', 'it'],
  ['pt', 'Português (Brasil)', 'pt-BR'], ['nl', 'Nederlands', 'nl'], ['pl', 'Polski', 'pl'], ['sv', 'Svenska', 'sv'], ['ru', 'Русский', 'ru'],
  ['ja', '日本語', 'ja'], ['zh', '简体中文', 'zh-CN'],
];
const known = new Set(LANGS.map((l) => l[0]));

function firstLang() {
  let saved = null;
  try { saved = localStorage.getItem('lang'); } catch { /* private mode */ }
  const asked = [saved, ...(navigator.languages ?? [navigator.language ?? 'en'])];
  return asked.map((l) => String(l ?? '').slice(0, 2).toLowerCase()).find((l) => known.has(l)) ?? 'en';
}

let lang = firstLang();
const files = import.meta.glob('../lang/*.json');
let words = { ui: {}, server: {} };

// The sentences are read before the page is drawn (see main.js), so that no other language flashes by.
export async function loadLang() {
  const file = files[`../lang/${lang}.json`];
  if (file) {
    try { words = (await file()).default; } catch { lang = 'en'; /* the server is restarting: English until the next visit */ }
  }
  document.documentElement.lang = locale();
}
export const serverWords = () => words.server;

export const i18n = {
  get lang() { return lang; },
  // the page is read again: every answer of the server is translated again too
  set lang(v) { try { localStorage.setItem('lang', v); } catch { /* private mode */ } location.reload(); },
};

// numbers and sizes, written the way the language of the page writes them
const DOT = new Set(['en', 'ja', 'zh']);
export function dec(x, digits = 1) {
  const s = Number(x).toFixed(digits);
  return DOT.has(lang) ? s : s.replace('.', ',');
}
const UNITS = { fr: { GB: 'Go', TB: 'To', MB: 'Mo', 'MB/s': 'Mo/s' }, ru: { GB: 'ГБ', TB: 'ТБ', MB: 'МБ', 'MB/s': 'МБ/с' } };
export const unit = (u) => UNITS[lang]?.[u] ?? u;
export const locale = () => LANGS.find((l) => l[0] === lang)[2];

export function t(key) {
  if (lang === 'fr') return words.ui[key] ?? key;
  const en = EN[key] ?? key;
  return words.ui[key] ?? words.ui[en] ?? en;
}

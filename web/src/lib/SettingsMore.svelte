<script>
  // Every other setting, drawn from one list: a title per card, then one line per setting.
  import { api } from './api.js';
  import { t } from './i18n.svelte.js';
  import { unsaved } from './live.svelte.js';

  // only: show just these cards (by title); flat: cards are always open, without the folding header; the section's own button calls save()
  let { only = null, flat = false } = $props();

  const ORDERS = ['worth', 'worst_video', 'lowest_score', 'oldest', 'lossy_only', 'one_language', 'biggest', 'smallest', 'bitrate_high', 'bitrate_low', 'alphabetical'];
  const LEVELS = ['nice', 'important', 'required', 'critical'];
  // what each choice is called on screen (the stored value does not change)
  const OPTS = {
    semi: 'With my approval', auto: 'Automatic', any: 'Movies and series together', movies: 'Movies first', series: 'Series first',
    worth: 'Best gain first', worst_video: 'Worst video first', lowest_score: 'Lowest score first', oldest: 'Checked longest ago first', lossy_only: 'Lossy audio first', one_language: 'Fewest languages first', biggest: 'Biggest files first', smallest: 'Smallest files first', bitrate_high: 'Highest bit rate first', bitrate_low: 'Lowest bit rate first', alphabetical: 'Alphabetical',
    prowlarr: 'Prowlarr', arr: 'Radarr/Sonarr', direct: 'Directly', usenet: 'Usenet, then torrents (only when Usenet has nothing better)', torrent: 'Torrent first', usenet_only: 'Usenet only', torrent_only: 'Torrent only',
    none: 'No', header: 'Read the start of the file', full: 'Download the whole file', never: 'Never', always: 'Always',
    highest: 'The highest', lowest: 'The lowest', middle: 'The middle', nice: 'Nice to have', important: 'Important', required: 'Required', critical: 'Critical',
  };
  // kind: bool | int | num | text | pass | list (comma separated) | json | sel
  const CARDS = [
    { title: 'Engine', sum: (v) => (v['mode'] === 'auto' ? t('automatique') : t('avec ton approbation')) + ' · ' + v['concurrency'] + t(' worker(s) · ') + (v['auto_search'] ? t('recherche auto') : t('recherche manuelle')), hint: 'How Audiograft works through your library.', fields: [
      { k: 'mode', kind: 'sel', label: 'After the download', opts: ['semi', 'auto'], hint: 'With my approval: you accept each change. Automatic: Audiograft applies it by itself.' },
      { k: 'auto_search', kind: 'bool', label: 'Search automatically' },
      { k: 'concurrency', kind: 'int', label: 'Download workers (1 to 8)' },
      { k: 'prepare_workers', def: 4, kind: 'int', label: 'Preparation workers (1 to 6)', hint: 'They search and plan ahead, so downloads can start at once.' },
      { k: 'finalize_workers', def: 0, adv: true, kind: 'int', label: 'Assemblies at the same time (0 = the server decides)' },
      { k: 'search_priority', def: 'any', kind: 'sel', label: 'Prepare first', opts: ['any', 'movies', 'series'] },
      { k: 'search.ready_ahead', def: 24, adv: true, kind: 'int', label: 'Prepared files kept ready in advance' },
      { k: 'search.reuse_hours', def: 48, adv: true, kind: 'int', label: 'Reuse a search made less than N hours ago' },
      { k: 'download.parallel', def: 4, adv: true, kind: 'int', label: 'Versions downloaded at once for one film' },
      { k: 'download.extract_audio', kind: 'bool', label: 'Keep only the sound of a version taken for its sound (needs the work folder)', hint: 'Once downloaded, the wanted audio tracks are copied into a small file in the work folder and the big version is deleted, so the cleaner has nothing left to delete by mistake and the disk frees up at once. Nothing is deleted before the small file has been read back.' },
      { k: 'watchdog_minutes', def: 30, adv: true, kind: 'int', label: 'Warn when a step has not moved for N minutes' },
      { k: 'search_order', kind: 'sel', label: 'Order of the files', opts: ORDERS },
      { k: 'scan_interval_minutes', adv: true, kind: 'int', label: 'Scan the libraries every N minutes (0 = never by itself)' },
      { k: 'recheck_days', adv: true, kind: 'int', label: 'Look again at a finished file after N days' },
    ] },
    { title: 'Prowlarr', sum: (v) => onoff(v['prowlarr.enabled'], v['prowlarr.url']), test: 'prowlarr', fields: [
      { k: 'prowlarr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'prowlarr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'prowlarr.api_key', kind: 'pass', label: 'API key' },
    ] },
    { title: 'SABnzbd', sum: (v) => onoff(v['sabnzbd.enabled'], v['sabnzbd.url']), test: 'sabnzbd', fields: [
      { k: 'sabnzbd.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'sabnzbd.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'sabnzbd.api_key', kind: 'pass', label: 'API key' },
      { k: 'sabnzbd.category', adv: true, kind: 'text', label: 'Category' },
    ] },
    { title: 'qBittorrent', sum: (v) => v['qbittorrent.url'] || t('non configuré'), test: 'qbittorrent', fields: [
      { k: 'qbittorrent.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'qbittorrent.username', kind: 'text', label: 'User name' },
      { k: 'qbittorrent.password', kind: 'pass', label: 'Password' },
      { k: 'qbittorrent.category', adv: true, kind: 'text', label: 'Category' },
      { k: 'qbittorrent.save_path', adv: true, kind: 'text', label: 'Download folder (as qBittorrent sees it)' },
    ] },
    { title: 'Usenet account', sum: (v) => (v['usenet.enabled'] ? t('activé') : t('désactivée')), test: 'usenet', hint: 'With the account SABnzbd uses, Audiograft reads the first 10 MB of a version to know its real picture, languages and Atmos, instead of downloading 5 to 80 GB to find out. It also sees when too many pieces are gone. At the slightest doubt it downloads as before. Uses one or two connections.', fields: [
      { k: 'usenet.enabled', kind: 'bool', label: 'Read the start of the versions before downloading them' },
      { k: 'usenet.password', kind: 'pass', label: 'Password of your Usenet account' },
      { k: 'usenet.username', adv: true, kind: 'text', label: 'User name (empty = the one SABnzbd uses)' },
      { k: 'usenet.url', adv: true, kind: 'text', label: 'News server (empty = the one SABnzbd uses)' },
    ] },
    // the backup: used only when the main qBittorrent does not answer
    { title: 'qBittorrent (backup)', sum: (v) => v['qbittorrent2.url'] || t('non configuré'), test: 'qbittorrent2', fields: [
      { k: 'qbittorrent2.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'qbittorrent2.username', kind: 'text', label: 'User name' },
      { k: 'qbittorrent2.password', kind: 'pass', label: 'Password' },
      { k: 'qbittorrent2.category', adv: true, kind: 'text', label: 'Category' },
      { k: 'qbittorrent2.save_path', adv: true, kind: 'text', label: 'Download folder (as qBittorrent sees it)' },
    ] },
    { title: 'Bazarr', sum: (v) => onoff(v['bazarr.enabled'], v['bazarr.url']), test: 'bazarr', hint: 'Audiograft drives Bazarr so that everything has its subtitles in the languages you keep. Your accounts in Bazarr are never read out nor changed.', fields: [
      { k: 'bazarr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'bazarr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'bazarr.api_key', kind: 'pass', label: 'API key' },
      { k: 'bazarr.free_sites', kind: 'bool', def: true, label: 'Switch on the free sites of subtitles that need no account' },
      { k: 'bazarr.sync', kind: 'bool', def: true, label: 'Set the subtitles in time with the sound' },
    ] },
    { title: 'Jellyfin', sum: (v) => onoff(v['jellyfin.enabled'], v['jellyfin.url']), test: 'jellyfin', hint: 'A film somebody is watching is never replaced: the new one waits until it is over. Audiograft only asks what is being watched; nothing is changed there.', fields: [
      { k: 'jellyfin.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'jellyfin.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'jellyfin.api_key', kind: 'pass', label: 'API key', hint: 'In Jellyfin: Dashboard > API Keys, then +.' },
    ] },
    { title: 'Emby', sum: (v) => onoff(v['emby.enabled'], v['emby.url']), test: 'emby', hint: 'A film somebody is watching is never replaced: the new one waits until it is over. Audiograft only asks what is being watched; nothing is changed there.', fields: [
      { k: 'emby.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'emby.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'emby.api_key', kind: 'pass', label: 'API key', hint: 'In Emby: Settings > Advanced > API Keys, then New API Key.' },
    ] },
    { title: 'Plex', sum: (v) => onoff(v['plex.enabled'], v['plex.url']), test: 'plex', hint: 'A film somebody is watching is never replaced: the new one waits until it is over. Audiograft only asks what is being watched; nothing is changed there.', fields: [
      { k: 'plex.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'plex.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'plex.api_key', kind: 'pass', label: 'Token', hint: 'In Plex on a computer: a film > ⋯ > Get Info > View XML. The token is at the end of the address of the page that opens, after X-Plex-Token=.' },
    ] },
    { title: 'Seerr', sum: (v) => onoff(v['seerr.enabled'], v['seerr.url']), test: 'seerr', hint: 'Seerr, Jellyseerr or Overseerr. When somebody reports a problem with a picture or a sound, Audiograft looks for another version, answers under the problem, and closes it once the file is replaced. For subtitles, Bazarr looks again.', fields: [
      { k: 'seerr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'seerr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'seerr.api_key', kind: 'pass', label: 'API key' },
    ] },
    { title: 'Tdarr', sum: (v) => onoff(v['tdarr.enabled'], v['tdarr.url']), test: 'tdarr', fields: [
      { k: 'tdarr.enabled', kind: 'bool', label: 'Enabled' },
      { k: 'tdarr.url', kind: 'text', label: 'Address (with the port)' },
      { k: 'tdarr.library_movies', adv: true, kind: 'text', label: 'Movies library (identifier)' },
      { k: 'tdarr.library_tv', adv: true, kind: 'text', label: 'TV library (identifier)' },
    ] },
    { title: 'Search', sum: (v) => v['search.source'] + ' · ' + v['search.protocol_priority'], fields: [
      { k: 'search.source', kind: 'sel', label: 'Where to search', opts: ['auto', 'prowlarr', 'arr'] },
      { k: 'search.grab_via', adv: true, kind: 'sel', label: 'How to download', opts: ['direct', 'auto', 'prowlarr'] },
      { k: 'search.protocol_priority', kind: 'sel', label: 'Usenet or torrent', hint: 'With “Usenet, then torrents”, the number of torrents at once and how long a slow one is waited for follow the free space of the drive and what your torrents have taught.', opts: ['arr', 'usenet', 'torrent', 'usenet_only', 'torrent_only'] },
      { k: 'search.full_scan_max', adv: true, kind: 'int', label: 'Versions downloaded in full to be measured, at most' },
      { k: 'search.min_seeders', adv: true, kind: 'int', label: 'Fewest seeders for a torrent' },
      { k: 'search.indexer_timeout', adv: true, kind: 'int', label: 'Time allowed to an indexer (seconds)' },
      { k: 'search.prowlarr_max_results', adv: true, kind: 'int', label: 'Most results asked from Prowlarr' },
      { k: 'search.curious_language', kind: 'bool', def: true, label: 'Measure the versions that may hold a missing language, until it is found', hint: 'When a wanted language is missing, the versions that might carry it (the name says so, MULTI, or nothing is known of their sound) are downloaded and read one after the other until the language is found.' },
      { k: 'search.hunt_best_sound', kind: 'bool', def: true, label: 'Download versions until the best sound is found (Dolby TrueHD Atmos, DTS:X, Dolby Digital Plus Atmos)', hint: 'Each version that could bring a better sound is downloaded and measured, the most promising first, until every wanted language has the best of the list. This can download a lot of data. Each version is checked only once.' },
      { k: 'search.check_dv_fallback', kind: 'bool', def: true, label: 'Let the real file decide when the name is unclear (Dolby Vision without HDR, 4K without HDR)', hint: 'A version is not refused only because its name is incomplete: it is downloaded, its file is read, and it is refused only if the real file confirms the problem.' },
      { k: 'search.news', kind: 'bool', def: true, label: 'Watch the versions the indexers announce (RSS)', hint: 'A finished file is improved as soon as a better version is announced, without waiting for the next look. Each indexer is asked one question per round. Those whose profile in Prowlarr has RSS off are left alone.' },
      { k: 'search.news_minutes', def: 30, adv: true, kind: 'int', label: 'Read the announcements every N minutes (at least 15)' },
      { k: 'search.probe_mode', adv: true, kind: 'sel', label: 'Look inside versions before choosing', opts: ['none', 'header', 'full'] },
      { k: 'search.probe_top_n', adv: true, kind: 'int', label: 'How many versions to look inside' },
      { k: 'search.probe_mb', adv: true, kind: 'int', label: 'Megabytes read when looking inside' },
      { k: 'search.precheck_names', adv: true, kind: 'bool', label: 'Check the names of the versions first' },
      { k: 'search.respect_profile_min_score', adv: true, kind: 'bool', label: 'Respect the minimum score of the Radarr/Sonarr profile' },
    ] },
    { title: 'Download', sum: (v) => t('abandon après ') + v['download.max_hours'] + t(' h · ') + (v['download.keep_versions'] ? t('versions gardées') : t('versions effacées')), fields: [
      { k: 'download.keep_versions', kind: 'bool', label: 'Keep the downloaded versions while a file is being worked on' },
      { k: 'download.cache_max_gb', adv: true, kind: 'num', label: 'Most space for kept versions, in GB (0 = no limit)' },
      { k: 'download.keep_free_gb', kind: 'num', label: 'Free space to keep on the download drive, in GB (0 = off)', hint: 'Below it nothing new is downloaded: what is being assembled finishes and gives its room back, and the cleanup becomes stricter. On a small drive, 15 % at most.' },
      { k: 'download.max_hours', kind: 'num', label: 'Give up a download after N hours' },
      { k: 'download.stall_minutes', adv: true, kind: 'int', label: 'A stuck download is abandoned after N minutes' },
    ] },
    { title: 'Torrent line', sum: (v) => (v['download.torrent_slots'] ? v['download.torrent_slots'] + t(' à la fois') : t('sans limite')) + t(' · durée max (jours) : ') + v['download.torrent_max_days'], hint: 'Torrents are slow, so they wait in their own line: the other films and series go on in the meantime. The time while SABnzbd downloads is not counted as silence.', fields: [
      { k: 'download.torrent_slots', kind: 'int', label: 'Torrents at the same time (0 = no limit)' },
      { k: 'download.torrent_start_minutes', kind: 'int', label: 'Give up a torrent that received nothing at all after (minutes)' },
      { k: 'download.torrent_stall_hours', kind: 'int', label: 'Give up a started torrent that receives nothing for (hours)' },
      { k: 'download.torrent_max_days', kind: 'int', label: 'Give up a torrent not finished after (days, 0 = no limit)' },
      { k: 'download.torrent_keep_free_gb', kind: 'int', label: 'Free space that torrents must leave on the drive (GB)' },
    ] },
    { title: 'After the merge', sum: (v) => (v['after.keep_backup'] ? t('copie gardée') : t('sans copie')) + ' · ' + (v['after.rename_to_match'] ? t('renommage pour le score') : t('nom inchangé')), fields: [
      { k: 'after.zero_formats', adv: true, kind: 'list', label: 'Custom formats to put at 0 in Radarr/Sonarr', hint: 'For a format that punishes a name and not a file, like "No Audio". It is done once per profile, and Audiograft ignores these formats.' },
      { k: 'after.protect', kind: 'sel', label: 'Stop Sonarr from replacing the improved file', opts: ['auto', 'never', 'always'], hint: 'When the improved episode would be rated lower than another version, Audiograft stops watching it in Sonarr so that it is not replaced. This does not keep a copy of your original: that is the next box.' },
      { k: 'after.keep_backup', kind: 'bool', label: 'Keep a copy of the original file' },
      { k: 'after.backup_dir', adv: true, kind: 'text', label: 'Folder for those copies' },
      { k: 'after.work_dir', adv: true, kind: 'text', label: 'Work folder (fast disk)' },
      { k: 'after.archive_dir', adv: true, kind: 'text', label: 'Archive folder' },
      { k: 'after.rename_to_match', kind: 'bool', label: 'Rename the file so Radarr/Sonarr scores it well' },
      { k: 'after.require_score_not_lower', kind: 'bool', label: 'Refuse a change that lowers the Radarr/Sonarr score' },
      { k: 'after.keep_unused_versions', adv: true, kind: 'bool', label: 'Keep versions that were not used' },
      { k: 'after.backup_days', adv: true, kind: 'int', label: 'Keep copies for N days' },
    ] },
    { title: 'Updates', sum: (v) => (v['update.auto'] === false ? t('manuelles') : t('automatiques')), hint: 'When a new version is published on GitHub, nothing new is started, the running files finish, then the update installs by itself and the work resumes. The page is not needed.', fields: [
      { k: 'update.auto', kind: 'bool', def: true, label: 'Update by itself when a new version is published' },
      { k: 'update.check_minutes', def: 30, adv: true, kind: 'int', label: 'Look for a new version every N minutes (at least 10)' },
    ] },
    { title: 'Checks', sum: (v) => (v['checks.verify_video_hash'] ? t('vidéo vérifiée') : t('vidéo non vérifiée')) + t(' · synchro ±') + v['checks.sync_tolerance_ms'] + ' ms', fields: [
      { k: 'checks.verify_video_hash', kind: 'bool', label: 'Check that the video was not altered' },
      { k: 'checks.duration_tolerance_s', adv: true, kind: 'num', label: 'Duration difference allowed (seconds)' },
      { k: 'checks.max_shift_s', adv: true, kind: 'num', label: 'Largest audio shift corrected (seconds)' },
      { k: 'checks.sync_tolerance_ms', kind: 'num', label: 'Sync difference allowed (milliseconds)' },
      { k: 'checks.sync_every_min', adv: true, kind: 'int', label: 'Sync check every N minutes of film' },
    ] },
    { title: 'File integrity', sum: (v) => (v['integrity.library'] ? t('bibliothèque vérifiée') : t('désactivée')), hint: 'Each film is read to the end to find damaged ones. The graphics chip does the work; what it cannot read (AV1) waits until no film is left to improve. A damaged film is never deleted: another version is looked for, and takes its place only once it is ready.', fields: [
      { k: 'integrity.new', kind: 'bool', label: 'Check each new file before it replaces yours' },
      { k: 'integrity.library', kind: 'bool', label: 'Check the whole library, little by little' },
      { k: 'integrity.gpu_device', adv: true, kind: 'text', label: 'Graphics chip (empty = processor only)' },
    ] },
    { title: 'Cleaning of the files', sum: (v) => (v['clean.library'] ? t('toute la bibliothèque') : t('fichiers améliorés')), hint: 'A file is cleaned when it is improved, or once it has nothing more to gain. The picture and the sound that stay are compared bit for bit before anything is replaced. Subtitles without a language are kept.', fields: [
      { k: 'clean.subtitles', kind: 'bool', label: 'Remove the subtitles in other languages' },
      { k: 'clean.subtitle_languages', kind: 'list', label: 'Subtitles to keep' },
      { k: 'clean.posters', kind: 'bool', label: 'Remove the posters stuck to the file' },
      { k: 'clean.commentary', kind: 'bool', label: 'Remove the commentary tracks' },
      { k: 'clean.library', kind: 'bool', label: 'Clean the whole library, little by little' },
      { k: 'clean.doubles', kind: 'bool', label: 'Keep one file only per film and per episode', hint: 'When a folder holds the same film twice, the one with the best score stays, once its picture has been read. The other is deleted for good.' },
      { k: 'clean.gone', kind: 'bool', label: 'Delete the films removed from TheMovieDB', hint: 'They are looked for under another number first, which keeps the file. The film and its file are only deleted when it is nowhere, after two looks a day apart.' },
    ] },
    { title: 'Waiting line of Radarr and Sonarr', sum: (v) => (v['queue.on'] === false ? t('désactivée') : t('activé')), hint: 'Every five minutes: a torrent that receives nothing, a version that is no better, a virus or the wrong film are blocked and another version is searched. What waits for a manual import is imported when its name is the right one and its score is not negative.', fields: [
      { k: 'queue.on', kind: 'bool', def: true, label: 'Keep the waiting line moving by itself' },
      { k: 'queue.adapt', kind: 'bool', def: true, label: 'Learn the limits from my own torrents', hint: 'How long a torrent may be silent or slow, and how often it is started again, follow what really happened to yours. Without this box, the two numbers below are used.' },
      { k: 'queue.stalled_hours', kind: 'num', adv: true, def: 2, label: 'Fixed limit: block a torrent that has received nothing for N hours' },
      { k: 'queue.slow_hours', kind: 'int', adv: true, def: 72, label: 'Fixed limit: block a torrent so slow that more than N hours are left (0 = never)' },
      { k: 'queue.ignore', kind: 'list', adv: true, label: 'Downloads to leave alone (a word of the name, a category, a tag, a tracker)' },
      { k: 'seek.on', kind: 'bool', def: true, label: 'Search what is missing, one film and one episode every 15 minutes', hint: 'Only what Radarr/Sonarr watches and that is out already. What is not found rests for 3 days, then 7, 14 and 30.' },
      { k: 'orphans.on', kind: 'bool', label: 'Put aside what no download claims any more', hint: 'In the download folders of Radarr/Sonarr only, after three days without a change. Without this box they are only counted.' },
      { k: 'orphans.delete_days', kind: 'int', def: 0, label: 'Delete what was put aside after N days (0 = never)' },
    ] },
    { title: 'Comparison and map', sum: (v) => (v['compare.on'] === false ? t('désactivée') : t('activé')), fields: [
      { k: 'compare.on', kind: 'bool', def: true, label: 'Compare the disk with Radarr and Sonarr every day', hint: 'What differs is read again by them; a folder they do not know is recognised and added where it is. Nothing is deleted nor moved.' },
      { k: 'atlas.on', kind: 'bool', def: true, label: 'Work out ahead what each file could gain', hint: 'Only the indexers that run at home are asked (Spottarr, bitmagnet...): the others could close your account. When its turn comes, each file is searched again everywhere.' },
    ] },
    { title: 'Care of the indexers', sum: (v) => (v['indexers.care'] === false ? t('désactivée') : t('activé')), hint: 'Once a day, an indexer that fails is tested, sent through FlareSolverr/Byparr if a protection stops it, and tried at its other addresses.', fields: [
      { k: 'indexers.care', kind: 'bool', def: true, label: 'Test and repair the indexers of Prowlarr' },
      { k: 'indexers.delete_dead', kind: 'bool', def: true, label: 'Delete a public indexer that has not worked for two weeks', hint: 'One with an account is never deleted.' },
      { k: 'indexers.offers', kind: 'bool', def: true, label: 'Look for public indexers that answer, and propose them' },
    ] },
    { title: 'Points of the sound tracks', sum: (v) => (v['after.track_points'] === false ? t('désactivée') : t('activé')), hint: 'Radarr and Sonarr only see one sound track per file. Audiograft counts each format once per language you want, and writes the points they miss in the file name.', fields: [
      { k: 'after.track_points', kind: 'bool', def: true, label: 'Count every sound track' },
      { k: 'after.points_truehd_atmos', kind: 'int', def: 5000, label: 'TrueHD Atmos' },
      { k: 'after.points_dts_x', kind: 'int', def: 4500, label: 'DTS:X' },
      { k: 'after.points_ddp_atmos', kind: 'int', def: 3000, label: 'Dolby Digital Plus Atmos' },
      { k: 'after.points_truehd', kind: 'int', def: 2750, label: 'TrueHD' },
      { k: 'after.points_dtshd_ma', kind: 'int', def: 2500, label: 'DTS-HD MA' },
      { k: 'after.points_flac', kind: 'int', def: 2250, adv: true, label: 'FLAC' },
      { k: 'after.points_pcm', kind: 'int', def: 2250, adv: true, label: 'PCM' },
      { k: 'after.points_dtshd_hra', kind: 'int', def: 2000, adv: true, label: 'DTS-HD HRA' },
      { k: 'after.points_ddp', kind: 'int', def: 1750, adv: true, label: 'Dolby Digital Plus' },
      { k: 'after.points_dts', kind: 'int', def: 1250, adv: true, label: 'DTS' },
      { k: 'after.points_aac', kind: 'int', def: 1000, adv: true, label: 'AAC' },
      { k: 'after.points_ac3', kind: 'int', def: 750, adv: true, label: 'Dolby Digital' },
      { k: 'after.points_mp3', kind: 'int', def: 500, adv: true, label: 'MP3' },
      { k: 'after.points_opus', kind: 'int', def: 250, adv: true, label: 'Opus' },
      { k: 'after.points_other_languages', kind: 'int', def: 0, label: 'Languages you did not ask for (% of these points)' },
    ] },
    { title: 'Video wishes', sum: (v) => (v['preferences.video.codec_order'] || t('ordre du profil')) + t(' · Remux max ') + (v['preferences.video.remux_cap.enabled'] ? v['preferences.video.remux_cap.percent'] + ' %' : t('sans limite')), hint: 'Lists are typed with commas, best first (for example: av1, hevc, h264).', fields: [
      { k: 'preferences.follow_arr_profile', kind: 'bool', label: 'Follow the Radarr/Sonarr profile' },
      { k: 'preferences.optimize_arr_score', kind: 'bool', label: 'Aim for the best Radarr/Sonarr score' },
      { k: 'preferences.video.never_downgrade', kind: 'bool', label: 'Never take a worse video than the current one' },
      { k: 'preferences.video.video_first', kind: 'bool', def: true, label: 'Video first: resolution, then codec, then HDR, then bit rate decide before the sound', hint: 'A 4K HEVC beats a 1080p AV1; at the same resolution AV1 beats HEVC, which beats H.264; then Dolby Vision / HDR10+. The sound only breaks ties and is added afterwards from the other versions.' },
      { k: 'preferences.video.keep_mine', kind: 'bool', def: false, label: 'Only improve the sound: my picture is never replaced', hint: 'A damaged file is still replaced.' },
      { k: 'preferences.video.no_remux', kind: 'bool', def: true, label: 'Refuse the pictures copied from a disc as they are (Remux)' },
      { k: 'preferences.video.codec_order', kind: 'list', label: 'Codec order' },
      { k: 'preferences.video.codec_ban', kind: 'list', label: 'Codecs that are never accepted' },
      { k: 'preferences.video.codec_level', adv: true, kind: 'sel', label: 'Importance of the codec', opts: LEVELS },
      { k: 'preferences.video.resolution_order', kind: 'list', label: 'Resolution order' },
      { k: 'preferences.video.resolution_ban', kind: 'list', label: 'Resolutions that are never accepted' },
      { k: 'preferences.video.resolution_level', adv: true, kind: 'sel', label: 'Importance of the resolution', opts: LEVELS },
      { k: 'preferences.video.hdr_order', adv: true, kind: 'list', label: 'HDR order' },
      { k: 'preferences.video.edition_order', adv: true, kind: 'list', label: 'Edition order (theatrical, special, ...)' },
      { k: 'preferences.video.edition_level', adv: true, kind: 'sel', label: 'Importance of the edition', opts: LEVELS },
      { k: 'preferences.video.kbps_pick', def: 'highest', kind: 'sel', label: 'Preferred video bit rate', opts: ['highest', 'lowest', 'middle'], hint: 'Which bit rate earns the bonus. The middle means the middle of your bit rate window.' },
      { k: 'preferences.video.bitrate_level', adv: true, kind: 'sel', label: 'Importance of the bit rate wish (empty = small bonus of 2 points)', opts: ['', ...LEVELS] },
      { k: 'preferences.level_points.nice', def: 0, adv: true, kind: 'num', label: 'Points of "nice" (0 = default 5)' },
      { k: 'preferences.level_points.important', def: 0, adv: true, kind: 'num', label: 'Points of "important" (0 = default 20)' },
      { k: 'preferences.level_points.required', def: 0, adv: true, kind: 'num', label: 'Points of "required" (0 = default 30)' },
      { k: 'preferences.level_points.critical', def: 0, adv: true, kind: 'num', label: 'Points of "critical" (0 = default 50)' },
      { k: 'preferences.video.hdr_level', adv: true, kind: 'sel', label: 'Importance of HDR', opts: LEVELS },
      { k: 'preferences.video.max_gb', adv: true, kind: 'num', label: 'Largest file in GB (0 = no limit)' },
      { k: 'preferences.video.min_mbps', adv: true, kind: 'num', label: 'Lowest video bit rate in Mbps (0 = none)' },
      { k: 'preferences.video.max_mbps', adv: true, kind: 'num', label: 'Highest video bit rate in Mbps (0 = none)' },
      { k: 'preferences.video.remux_cap.enabled', kind: 'bool', label: 'Never exceed a share of the Remux video bit rate', hint: 'Only the video bit rate counts, compared with the video of the Remux. Sound tracks never count, and your own video is never refused.' },
      { k: 'preferences.video.remux_cap.percent', kind: 'num', label: 'Share of the Remux video bit rate, in %' },
    ] },
    { title: 'Audio wishes', sum: (v) => (v['preferences.audio.languages'] || t('langues du profil')) + (v['preferences.audio.keep_original_language'] ? t(' + langue d\'origine') : ''), hint: 'Lists are typed with commas (for example: fr, en).', fields: [
      { k: 'preferences.audio.keep_original_language', kind: 'bool', label: 'Always keep the original language' },
      { k: 'preferences.audio.languages', kind: 'list', label: 'Languages wanted' },
      { k: 'preferences.audio.prefer_vfq', kind: 'bool', def: true, label: 'French: only the voices of Québec (VFQ) when a version has them' },
      { k: 'preferences.audio.keep_other_languages', kind: 'bool', def: false, label: 'Keep the other languages a version brings along' },
      { k: 'preferences.audio.remove_languages', adv: true, kind: 'list', label: 'Languages to remove' },
      { k: 'preferences.audio.remove_codecs', adv: true, kind: 'list', label: 'Audio codecs to remove' },
    ] },
    { title: 'Folders seen differently', sum: (v) => v['path_maps.arr'] === '[]' && v['path_maps.download'] === '[]' ? t('aucune équivalence') : t('équivalences définies'), hint: 'Only if Audiograft and Radarr/Sonarr/your downloader do not see the same folder names. A JSON list, for example [{"from":"/data/movies","to":"/movies"}].', fields: [
      { k: 'path_maps.arr', kind: 'json', label: 'Radarr/Sonarr folders' },
      { k: 'path_maps.download', kind: 'json', label: 'Download folders' },
    ] },
    { title: 'Watch by Claude', sum: (v) => (v['surveillance.enabled'] ? t('activée') : t('désactivée')), test: 'surveillance', testLabel: 'Send now', hint: 'Audiograft writes its journal (failures, warnings, queue) in a PRIVATE GitHub repository of yours, so that Claude can read it while you are away. Passwords and keys are blanked. Nothing is sent to a public repository, and nothing in the repository can change your settings. To switch it off: untick the box, or put a file named STOP in the repository.', fields: [
      { k: 'surveillance.enabled', kind: 'bool', label: 'Send the journal by itself' },
      { k: 'surveillance.repo', kind: 'text', label: 'Private repository (owner/name)' },
      { k: 'surveillance.token', kind: 'pass', label: 'GitHub key (only for that repository)' },
      { k: 'surveillance.every_hours', kind: 'int', label: 'Send every N hours' },
    ] },
    { title: 'Access', sum: (v) => v['auth.password'] ? t('protégé par mot de passe') : t('ouvert, sans mot de passe'), hint: 'A password of 8 characters at least closes the page: a login form then asks for it, and your password manager can fill it. The user name is optional. Empty both to open the page to the whole home network.', logout: true, fields: [
      { k: 'auth.username', kind: 'text', label: 'User name' },
      { k: 'auth.password', kind: 'pass', label: 'Password' },
    ] },
  ];

  let vals = $state(null);
  let msg = $state('');
  let tests = $state({});

  const onoff = (on, url) => (on ? t('activé') : t('désactivé')) + (url ? ' · ' + url : '');
  let open = $state({});
  let more = $state({});
  const get = (o, path) => path.split('.').reduce((a, k) => (a == null ? undefined : a[k]), o);
  function put(o, path, v) {
    const ks = path.split('.');
    let cur = o;
    for (const k of ks.slice(0, -1)) cur = cur[k] ??= {};
    cur[ks[ks.length - 1]] = v;
  }

  let was = {}; // the values as the server has them: only what differs is sent
  async function read(keep = false) {
    try {
      const s = await api('/api/settings');
      const out = {};
      for (const c of CARDS) for (const f of c.fields) {
        let v = get(s, f.k);
        if (f.kind === 'list') v = (v ?? []).join(', ');
        else if (f.kind === 'json') v = JSON.stringify(v ?? []);
        v = v ?? f.def ?? (f.kind === 'bool' ? false : ''); // def: what the program does when nothing is set
        // a box changed here and not saved yet keeps what was typed
        out[f.k] = keep && vals && vals[f.k] !== was[f.k] ? vals[f.k] : v;
        was[f.k] = v;
      }
      vals = out;
    } catch (e) { msg = String(e.message ?? e); }
  }
  $effect(() => {
    read();
    // the same settings can be changed elsewhere (the Engine line, an import, another window)
    const again = () => read(true);
    addEventListener('ag-settings', again);
    return () => removeEventListener('ag-settings', again);
  });

  const mine = () => CARDS.filter((c) => !only || only.includes(c.title));
  // what was changed in the cards shown here, ready to send (null = nothing)
  function changes() {
    const body = {};
    let n = 0;
    for (const c of mine()) for (const f of c.fields) {
      let v = vals[f.k];
      if (v === was[f.k]) continue;
      if (f.kind === 'int' || f.kind === 'num') {
        if (v === '' || v == null) continue; // an emptied box is not a zero: the value stays
        v = f.kind === 'int' ? Math.round(Number(v)) : Number(v);
      } else if (f.kind === 'list') v = String(v).split(',').map((x) => x.trim()).filter(Boolean);
      else if (f.kind === 'json') v = JSON.parse(v || '[]');
      put(body, f.k, v);
      n++;
    }
    return n ? body : null;
  }
  // the page must not reload itself on what was typed and not saved
  const waiting = () => { try { return !!(vals && changes()); } catch { return true; } };
  $effect(() => { unsaved.add(waiting); return () => unsaved.delete(waiting); });
  // save sends them; the answer is '' or what went wrong
  export async function save() {
    try {
      const body = changes();
      if (!body) { await read(); return ''; } // (an emptied box shows its value again)
      await api('/api/settings', 'POST', body);
      await read();
      dispatchEvent(new Event('ag-settings'));
      return '';
    } catch (e) {
      return e instanceof SyntaxError ? t('A list of folders is not valid JSON') + ': ' + e.message : String(e.message ?? e);
    }
  }

  async function test(svc) {
    tests[svc] = t('Testing...');
    const sec = svc;
    if (svc === 'surveillance') await save(); // what was typed is kept: the journal then leaves by itself
    try {
      const r = await api(`/api/test/${svc}`, 'POST', { url: vals[sec + '.url'], api_key: vals[sec + '.api_key'], username: vals[sec + '.username'], password: vals[sec + '.password'], repo: vals[sec + '.repo'], token: vals[sec + '.token'] }, 60000);
      tests[svc] = (r.ok ? '✓ ' : '✗ ') + r.message;
    } catch (e) {
      tests[svc] = '✗ ' + e.message;
    }
  }
</script>

{#snippet field(f)}
  {#if f.kind === 'bool'}
    <label class="check"><input type="checkbox" bind:checked={vals[f.k]} /> {t(f.label)}</label>
    {#if f.hint}<p class="hint">{t(f.hint)}</p>{/if}
  {:else if f.kind === 'sel'}
    <label class="field"><span>{t(f.label)}</span>
      <select bind:value={vals[f.k]}>{#each f.opts as o}<option value={o}>{OPTS[o] ? t(OPTS[o]) : o}</option>{/each}</select></label>
    {#if f.hint}<p class="hint">{t(f.hint)}</p>{/if}
  {:else if f.kind === 'int' || f.kind === 'num'}
    <label class="field"><span>{t(f.label)}</span><input type="number" step={f.kind === 'num' ? 'any' : '1'} bind:value={vals[f.k]} /></label>
    {#if f.hint}<p class="hint">{t(f.hint)}</p>{/if}
  {:else if f.kind === 'pass'}
    <label class="field"><span>{t(f.label)}</span><input type="password" autocomplete={f.k === 'auth.password' ? 'new-password' : 'off'} bind:value={vals[f.k]} /></label>
    {#if f.hint}<p class="hint">{t(f.hint)}</p>{/if}
  {:else}
    <label class="field"><span>{t(f.label)}</span><input type="text" bind:value={vals[f.k]} /></label>
  {/if}
{/snippet}

{#if vals}
  <div class="grid">
    {#each mine() as c}
      <div class="card sc" class:opened={flat || open[c.title]}>
        {#if flat}
          <h3 class="ttl flat">{t(c.title)}</h3>
        {:else}
        <button class="head" onclick={() => (open[c.title] = !open[c.title])}>
          <span class="ttl">{t(c.title)}</span>
          <span class="sum">{c.sum ? c.sum(vals) : ''}</span>
          <span class="caret">{open[c.title] ? '▾' : '▸'}</span>
        </button>
        {/if}
        {#if flat || open[c.title]}
          {#if c.hint}<p class="hint">{t(c.hint)}</p>{/if}
          {#each c.fields.filter((f) => !f.adv) as f}{@render field(f)}{/each}
          {#if c.fields.some((f) => f.adv)}
            <button class="link" onclick={() => (more[c.title] = !more[c.title])}>{more[c.title] ? t('Fewer options') : t('More options')} ({c.fields.filter((f) => f.adv).length})</button>
            {#if more[c.title]}{#each c.fields.filter((f) => f.adv) as f}{@render field(f)}{/each}{/if}
          {/if}
          {#if c.logout && vals['auth.password']}
            <div class="row"><button onclick={async () => { await api('/api/logout', 'POST', {}); location.reload(); }}>{t('Log out')}</button></div>
          {/if}
          {#if c.test}
            <div class="row"><button onclick={() => test(c.test)}>{t(c.testLabel ?? 'Test')}</button><span class="hint">{tests[c.test] ?? ''}</span></div>
          {/if}
        {/if}
      </div>
    {/each}
  </div>
  {#if msg}<p class="hint">{msg}</p>{/if}
{:else}
  <p class="hint">{msg || '...'}</p>
{/if}

<style>
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 1em; margin-top: 1em; align-items: start; }
  .sc { padding: .2em 1.1em; }
  .head { display: grid; grid-template-columns: 1fr auto; gap: .1em .8em; width: 100%; text-align: left; background: transparent; border: 0; padding: .8em 0; }
  .head:hover:not(:disabled) { border: 0; }
  .ttl { font-weight: 600; font-size: 1.05em; }
  .sum { grid-column: 1; color: var(--dim); font-size: .85em; }
  .caret { grid-row: 1; grid-column: 2; color: var(--gold2); }
  .opened { padding-bottom: .9em; }
  .flat { margin: .8em 0 .3em; color: var(--accent, var(--c-dl)); }
  .link { background: transparent; border: 0; color: var(--gold2); padding: .4em 0; text-decoration: underline; }
</style>

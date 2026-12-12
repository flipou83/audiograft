# Audiograft

**Best video from one release, best audio from another - without re-encoding anything.**

Radarr/Sonarr download *one* release per movie. But the release with the efficient AV1 video usually carries
Opus audio, and the release with lossless TrueHD Atmos usually carries bulky H.264/HEVC video. Audiograft keeps a
database of what every available release really contains, picks the best combination according to **your**
priorities, and assembles it with MKVToolNix: video, audio and subtitles are copied bit for bit.

* Video from release A (e.g. AV1), audio tracks from release B (e.g. TrueHD Atmos, DD+ Atmos, DTS:X, other languages)
* Dolby Vision, HDR10+ and Atmos/DTS:X data are **never touched** (streams are copied, not decoded)
* Works for **movies (Radarr)** and **series (Sonarr)**; downloads through **SABnzbd (Usenet)** and/or **qBittorrent**
* Searches through **Prowlarr** (or, if you prefer, through Radarr/Sonarr's own search), lets Prowlarr send the download
  to the download clients you already configured in it, and uses **Radarr/Sonarr** to recognise each result and to
  predict the score of the file it is about to build.
* Web page for everything: paths, API keys, priorities, progress, release database, logs
* Optional approval step ("semi-automatic") or fully automatic

> **Status: alpha.** The logic is covered by automated tests on synthetic files (see "Tested / not tested" below),
> but it has not yet been run against a real Radarr/Sonarr/SABnzbd/qBittorrent. Start in semi-automatic mode on a few
> files. (Tip: while testing, tick "Also keep the ORIGINAL file as a backup" in Settings > Folders and backups.)

## The web page

Library: one card per movie/episode, with the file you have now on the left and, on the right, **what you would gain** (a better codec, HDR or resolution, an extra lossless track, another language, a different cut) with the **Radarr/Sonarr score before and after**. Five filters at the top (waiting for your approval, can be improved, up to date, in progress, nothing found / problems); the files that gain the most come first. Click a card to see the versions found online, its history and the log.

![Library tab](docs/img/library.png)

Preferences: your "menu", in three plain blocks: Video (codec, quality, bitrate, size), Audio (1. which languages, 2. what quality, 3. what I never want) and the link with Radarr/Sonarr. Each choice is a drop-down (*1st choice, 2nd choice... / Never*). The screenshot shows an **example** menu (nothing here is a default: a fresh install has no preference set).

![Preferences tab, with an example menu](docs/img/preferences-example.png)

Settings: Radarr / Sonarr / Prowlarr, download clients, folders, safety checks.

![Settings tab](docs/img/settings.png)

### Every choice available

| Setting | Choices | Notes |
|---|---|---|
| Video codec | av1, hevc, h264, vc1, mpeg2 | For each codec pick *1st choice*, *2nd choice*... or *Never*; *No preference* if you do not care. One "how much it matters" setting per group (required / important / nice to have). |
| Quality (resolution + HDR together) | 4K HDR, 4K SDR, 1080p HDR, 1080p SDR, 720p, SD ("HDR" = HDR10, HDR10+, HLG or Dolby Vision) | One list instead of two: give each combination a rank or *Never* (for example *4K HDR* 1st choice, *1080p SDR* 2nd choice, the others *Never*). Nothing chosen = resolutions taken from the movie's Radarr/Sonarr profile. |
| HDR flavour (optional) | dv (Dolby Vision), hdr10plus, hdr10, hlg | Under "More options": only to rank the flavours among HDR files. |
| Video bitrate | minimum and maximum | **Mb/s and GB per hour side by side**: change one and the other follows (1 Mb/s = 0.45 GB/h). 0 = automatic from Radarr/Sonarr. When Radarr/Sonarr already have a size limit, it is imported automatically (and shown in both units). |
| Max size of a downloaded version | GB, optional | 0 = no limit. |
| Cap on the final size | on/off, share of the Remux (default 50 %), reference = largest / median / average Remux of the same resolution | Per-case shares: rules by **codec** and/or **HDR vs SDR**, first match wins (e.g. AV1 30 %, HEVC 50 %, H264 40 %, any SDR 35 %). |
| Languages | up to 4, in priority order (original language, English, French, German, Spanish, Italian, Portuguese, Japanese, Korean, Chinese, Russian, Dutch, Swedish) | Pick only 1 or 2 if you want. The final file orders its audio tracks the same way, best quality first. |
| Dolby + DTS together | on/off | For each listed language, a TrueHD (Atmos) track and a DTS-HD MA (DTS:X) track when available. |
| Audio wishes | language + type (Atmos, DD+ Atmos, TrueHD Atmos, lossless, DTS:X, Dolby lossless, DTS lossless, any) + how much it matters | Ordered list; higher wins ties. |
| What I never want | audio formats to delete (Opus, AAC, MP3, DD, DD+, DTS core) and languages to delete, as buttons you click on | A format or language is only deleted when a better track of the same language exists; the original language is never removed unless you untick the protection. |
| If I cannot get everything | keep my current file / take the best available combination | |
| Score optimisation | on/off, weight | Builds the file that Radarr/Sonarr rate highest (needs Radarr 5+ / Sonarr 4+). |

## How it decides (the "menu")

Audiograft **imposes no preferences**. Every list starts empty, which means "no preference". You build your own menu in
the **Preferences** tab, or let it be filled in from Radarr/Sonarr (see below). Each wish has an importance:
*Required* (combinations without it are rejected), *Important* or *Nice to have*.

**Video**:

| Choice | What you can set |
|---|---|
| Codec | which codecs you accept, in order of preference, and which ones to **ban** (for example if your players cannot decode one) |
| Quality | which combinations of resolution and HDR you accept (4K HDR, 4K SDR, 1080p HDR, 1080p SDR, 720p, SD), in order of preference, and which to ban |
| Video bitrate window | minimum and maximum in Mb/s (1 Mb/s is about 0.45 GB per hour). Left at 0, it is taken from the item's Radarr/Sonarr quality profile, and if that has no limit there is none |
| Cap on the final size | on by default at 50 % of the Remux size (same resolution); percentage, reference and per-codec / HDR-vs-SDR rules can be changed, or the cap turned off |
| Never replace the video with a worse one | on by default, can be turned off |

A banned codec or quality (resolution + HDR) combination is never accepted, whatever its importance. If your current file uses one, it is
replaced by an allowed version when one exists.

**Audio**, a list of wishes. Each wish combines:

* a **language**: any language code, or "original" (the language the film was made in),
* a **type**: any track, lossless, Atmos, TrueHD Atmos, DD+ Atmos, DTS:X, and so on,
* an **importance**.

Wishes higher in the list win ties. Among tracks of the same kind, the one with the highest real bitrate is chosen.
You can also list audio **codecs to remove** (only when a better track of the same language is kept) and **languages
to remove**. The film's **original language is never removed** unless you untick that protection, and languages your
file already has are kept when the video comes from another version, unless they are on your removal list. Removals
only happen when the file is being rebuilt anyway for another improvement, never on their own.

**If a wish cannot be met:** keep my file as it is, or take the best available combination.

Audiograft scores every possible combination (video from one version + audio from up to two others, including the
file you already own) and applies it only if it is a real improvement.

### Languages, order of the tracks, Dolby + DTS together

- **Languages (1 to 4):** pick the languages you want, in priority order. One or two is fine, four is the maximum. Each listed language is wanted in its best lossless form; "original language" can be one of the entries.
- **Order in the final file:** when a language list is set, the audio tracks of the rebuilt file follow it (first language first), and inside a language the best quality comes first (lossless, then Atmos / DTS:X, then bitrate). The first audio track is flagged as default. If no language list is set, track order is left as it is. A file is only rebuilt when something else improves, so a re-ordering alone never triggers a rebuild.
- **Dolby + DTS together (optional):** for each listed language, also look for one Dolby lossless track (TrueHD / TrueHD Atmos) and one DTS lossless track (DTS-HD MA / DTS:X), taken from whichever versions have them. Nothing is added if a family is not available.

## Rounds over the whole library, check dates, and what is available

- **Database of every file:** each movie/episode known to Radarr/Sonarr is stored with its current content, the date it was last checked (by names, in detail), the date Audiograft last modified it, what could be fetched for it ("⬆ better audio: TrueHD Atmos; more languages: fra; score 120 -> 310") and a history of every event (checked, upgrade possible, download failed, modified). Open a file in the Library tab to see its history.
- **Names first:** like Radarr/Sonarr, Audiograft first looks at the release *names* only. Nothing is downloaded or opened. Only when the names suggest a gain does it go on with the detailed step (reading the beginning of torrents, or downloading versions, according to your "how to learn what each version contains" setting). Turn this off with "First check release names only".
- **No repeated work:** a file already checked is not looked at again before *N days* (setting, 30 by default), because new versions appear online over time. A file that is changed from outside (for example upgraded by Radarr) is looked at again. A file that Audiograft just modified counts as checked.
- **One full round:** after a scan, every file that is due is queued (setting "Files handled per round", 0 = the whole library). A new scheduled scan does not start until the round is finished.
- **Failed downloads:** a version that cannot be downloaded is ignored from now on: it is never proposed again for that file, does not count as an available version and is hidden from the list. The file itself is *not* ignored: it is simply checked again with the other versions.
- Audiograft keeps working by itself: when nothing is running it takes the next file that was never checked (or not checked for a while), one at a time. Untick "Search automatically" in the settings to stop that. The Library page shows what is running right now.

## Cuts of the film (theatrical, extended, director's cut...)

Audiograft reads the cut from the release name (a name that says nothing is the theatrical cut). Different cuts have different running times, so **sound is only ever taken from a version of the same cut** as the video.

Which cut is best is decided by **Radarr's own score**, not by a list of yours: Audiograft asks Radarr to rate the file each combination would become (the name includes the cut, so the custom formats of your profile for Extended / Director's Cut / Final Cut / Unrated... apply) and it looks at the **total** score. An AV1 extended cut may therefore win over a director's cut even if Radarr likes the director's cut label more, when the whole file scores higher. A different cut is only taken if its total score is higher than your current file's and reaches the minimum score of the profile. Every cut gets its best few combinations rated, so none is overlooked. The Scores tab shows what each cut is worth in your profile. This needs score optimisation to be on (default) and Radarr 5+.

## Knowing what each release really contains

Release names are often wrong or incomplete, so Settings > Downloads (*How to judge each version*) offers three levels:

1. **Release names only (default)** - exactly like Radarr/Sonarr: the score comes from the name of each version (Radarr/Sonarr are asked to rate it). Nothing is downloaded, so it is fast.
2. **Quick look** - downloads only the first MB of torrents and reads the header (codecs, channels, languages, Dolby Vision, estimated bitrate). Usenet cannot do this.
3. **Thorough** - downloads the versions that look best and **checks that the file really matches its name**: real bitrate, Atmos/DTS:X, HDR10+, Dolby Vision, languages. When the name lies (for example it says Atmos but the file has none), the log says so and the **real content is used**: the plan, the new file name and the predicted Radarr/Sonarr score are all based on what the file contains. The result is stored in the release database and each version is checked only once.

*Thorough: which versions are downloaded* is **Usenet only** by default: Usenet is much faster than torrents, so only Usenet versions are checked (torrents stay judged by name). Choose *Usenet and torrents* to check both. Settings > Downloads > *Download priority* also lets you prefer or force one protocol (Usenet first, Torrent first, Usenet only, Torrent only, or the same as Radarr/Sonarr).

## Keeping downloaded versions, ranking, and your Radarr/Sonarr profile

* **Full scans keep the file.** When the judging level is *Thorough*, every version is downloaded completely and measured
  (real bytes per stream, so exact bitrates). The file stays on disk while that title is being worked on, so assembling
  needs no second download. Unused versions are deleted at the end unless you tick *keep unused versions*;
  an optional size cap stops further scans when reached.
* **Highest real bitrate wins.** Among tracks of the same kind (e.g. three TrueHD Atmos), the one with the highest
  measured bitrate is chosen; a better codec class still ranks above a bigger bitrate of a lesser one.
* **Preferences fill themselves in.** On the first save of valid Radarr/Sonarr settings (and with the *Import* button),
  the app reads the most used quality profile: allowed resolutions, size limits (converted to Mb/s), and positive custom
  format scores (codec, HDR, Atmos/lossless). Everything is shown in *Preferences* and stays editable. Each movie/series
  also follows its own profile (untick to disable). A bitrate window left at 0 means "automatic from Radarr/Sonarr". The suggested values are only suggestions that you can change.
* **Protection against replacement.** After the swap, Radarr/Sonarr rescan the file. We read its rating before and after;
  if it dropped, falls under the profile minimum, or cannot be read, the movie/episode is un-monitored and tagged
  `audiograft` so it is not searched/upgraded and replaced. Modes: auto (default), always, never. The file name is not changed.

## Working together with Prowlarr, Radarr and Sonarr

**Prowlarr** searches all your indexers and keeps movies and series apart. Give Audiograft its address and API key
(Settings > Prowlarr). Downloads are then handed to the download clients you already set up *in Prowlarr*; Audiograft
only needs to watch them, so the **Take the download clients from Prowlarr** button copies their addresses into
Audiograft (Prowlarr may hide passwords and API keys: type those once). You can still choose "Radarr/Sonarr" as the
search source, or have Audiograft send downloads itself.

**Radarr/Sonarr scores.** Radarr/Sonarr rate a file with the custom formats of its quality profile, reading the *file name*.
Audiograft therefore asks them how they would rate a name describing the combined file (for example
`Movie.2020.2160p.WEB-DL.DV.AV1.TrueHD.Atmos.7.1-GRP`) *before* building anything, and:

* **optionally builds the file with the best possible score** (Preferences > "Build files that get the best possible
  Radarr/Sonarr score", with a weight). A version with a negative score may still become a good file once its audio is
  replaced by a better track, so versions are not discarded for their own score; the combined file is judged instead,
  including against the profile's minimum score.
* **never swaps in a file that scores lower** than the one it replaces (option, on by default). It checks before
  building, and again after Radarr/Sonarr have rescanned: if they rate the new file lower, the original is put back.
* **renames the new file to describe what it contains** (option, on by default; needed for the two points above).
  The name is built from the video version's own release name with the audio words replaced. Radarr/Sonarr will
  see a new file name after their rescan.
* **keeps Radarr/Sonarr from replacing your work**: after the swap, if they would still look for an "upgrade" (quality or
  score cutoff not reached), or the score dropped, or cannot be read, the title is un-monitored and tagged `audiograft`.
  There is no per-file lock in Radarr/Sonarr, so this is the only way.

The **Scores** tab explains the rest. For every quality profile in use it shows what Radarr/Sonarr give to each codec,
HDR type, resolution and audio kind (and which custom format is responsible), the best score reachable with your
Audiograft menu, the best the profile allows at all, and a list of **changes to make by hand** in the profile (for
example: you prefer AV1 over HEVC but the profile penalises AV1, or no custom format rewards the audio you want, or your
menu can never reach the profile's cutoff). Audiograft never edits your profiles. Needs Radarr 5+ / Sonarr 4+
(the `parse` endpoint that returns a score).

**Size cap from the Remux.** Optional (Preferences > Video): the final file must stay under a percentage (50% by
default) of the Remux versions found for the title, using only Remux of the *same resolution*, with the largest, the
median or the average of their sizes as the reference. The size of a combined file is estimated from its video version
plus the chosen audio. A file you already have is never touched because of this cap.

## Safety

* The new file is built next to the old one under a temporary name, **verified**, then swapped in:
  video stream bit-identical (hash), added audio bit-identical (hash), Dolby Vision / HDR10+ / colour properties equal,
  subtitles/chapters/attachments equal, Atmos/DTS:X classification preserved, and the **sound re-checked for sync** in the final file.
* If anything differs, nothing is replaced and the reason is shown in the log.
* The old file only stays during the swap (as `*.audiograft-bak`, right next to the file, so it can be put back instantly if anything goes wrong) and is deleted once the new file is verified. It was downloaded from the internet, so you can fetch it again. If you prefer, tick "Also keep the ORIGINAL file as a backup" (optionally in a backup folder on a big disk, deleted after N days).
* What is worth keeping is the file Audiograft assembled, because it does not exist online. Set an **archive folder** (Settings > Folders and backups) and a copy of every assembled file is kept there, on a larger disk.
* The new file is assembled in a **work folder** you choose (empty = next to the old file) and then moved in place.
* A different cut (theatrical vs extended, different length) or a track that cannot be lined up is rejected and the
  next version is tried automatically; this is shown in the log and on the item.
* Sync: Audiograft listens to both tracks at several points of the film (cross-correlation), computes the delay, and
  also handles 24 / 23.976 / 25 fps speed differences by rescaling timestamps (no re-encode).

## Install

Needs: Docker (on TrueNAS Community Edition: *Apps > Discover Apps > Custom App* or *Install via YAML*). See `docker-compose.yml`.
**Mount your media and download folders at the same paths Radarr/Sonarr and the download clients use**; otherwise add
path mappings in Settings. Audiograft is its own container: it does not use the mounts of Radarr/Sonarr, so give it the
same host folders as volumes (read/write), for example `/mnt/tank/media:/data/media` and `/mnt/tank/downloads:/downloads`.
If Radarr's container sees `/data/media/movies`, Audiograft must see `/data/media/movies` too, and nothing else is needed. In
Settings, the button *Check that Audiograft sees the folders...* lists the root folders of Radarr/Sonarr and the folders of
qBittorrent/SABnzbd and tells you which ones are not visible. The folder pickers in the settings page browse the
container's own folders (so mount a big disk for the work, backup and archive folders too).

```
docker compose up -d     # then open http://<server>:8201
```

In the web page: add Radarr and/or Sonarr (URL + API key), SABnzbd and/or qBittorrent, pick your priorities, click
**Scan library**. Items that could be improved are listed as *wanted*. Click *Search* on one, or enable
*automatic search* in Settings. ffmpeg and MKVToolNix are installed in the image and kept up to date by the app
(daily check, or the "Update tools" button).

French quick-start: `docs/INSTALL_TRUENAS.fr.md`.

## Limits worth knowing

* Only `.mkv` library files are modified (output is always Matroska).
* If the video comes from a different release, that release's embedded subtitles/chapters are used; your old file's
  embedded ones are not carried over (external `.srt` files are untouched).
* After a swap, Radarr/Sonarr is asked to rescan; it may still display the old release's quality label until you use
  *Refresh & Scan*.
* Usenet downloads grab the whole NZB (no partial download); season-pack NZBs are skipped for single episodes.
* The Tdarr hook (ask Tdarr to scan the folder) is best-effort.

## Tested / not tested

Automated tests (`python -m unittest discover -s tests`, needs ffmpeg + numpy + scipy) cover: language/path handling,
release-name parsing, the combination planner, kept versions and exact bitrates, bitrate ranking, importing a profile, the protection rules, bitrate windows, protocol choice, the SABnzbd client parsing, sync
(constant delay, negative delay, PAL speed-up, different film, different cut), probing and hashing, the full
pipeline from plan to verified replacement, refusing a wrong cut, and a web API smoke test.

**Not covered by tests yet:** the real JSON returned by Prowlarr (search, grab, download clients) and by Radarr/Sonarr's `parse` endpoint (checked only against stand-ins built from the API documentation), whether Radarr/Sonarr rate a renamed file exactly as predicted, the exact JSON that real Radarr/Sonarr return for quality profiles, files and tags (the import and protection code is written from the API documentation and checked only against stand-ins), talking to real Radarr/Sonarr/qBittorrent/SABnzbd servers, the real `mkvmerge` binary
(tests use a stream-copy stand-in; the command line it receives is checked), the Docker build, and Dolby Vision
profile 7 (dual-layer) files. Please report what you see.

## License

MIT

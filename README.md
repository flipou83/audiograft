# Audiograft

**Best video from one release, best audio from another - without re-encoding anything.**

Radarr/Sonarr download *one* release per movie. But the release with the efficient AV1 video usually carries
Opus audio, and the release with lossless TrueHD Atmos usually carries bulky H.264/HEVC video. Audiograft keeps a
database of what every available release really contains, picks the best combination according to **your**
priorities, and assembles it with MKVToolNix: video, audio and subtitles are copied bit for bit.

* Video from release A (e.g. AV1), audio tracks from release B (e.g. TrueHD Atmos, DD+ Atmos, DTS:X, other languages)
* Streams are copied, not re-encoded: Dolby Vision, HDR10+ and Atmos/DTS:X data are kept as they are
* Works for **movies (Radarr)** and **series (Sonarr)**; downloads through **SABnzbd or NZBGet (Usenet)** and/or **qBittorrent, Transmission, Deluge or rTorrent**
* Searches through **Prowlarr** or through Radarr/Sonarr's own search
* One web page for everything, in **12 languages** (menu at the top right)
* Ask before each change, or fully automatic

> **Status: alpha.** Start with "With my approval" on a few files, and keep a copy of the originals while testing
> (Settings > After the download).

French guide: [docs/INSTALL_TRUENAS.fr.md](docs/INSTALL_TRUENAS.fr.md).

## The web page

One page, with sections that open and close. The menu on the left jumps to each one.

**Activity** - what is being prepared, downloaded and assembled right now, what waits, and what finished.

![Activity](docs/img/activity.png)

**Media library** - your movies and series with their current video and audio. Search, filter, and for one file: search
now, move it to the front of the line, see the versions found, a forecast and its history.

![Media library](docs/img/library.png)

**History** and **Results** - every change made, failures, tracks added, space used or freed.

![Results](docs/img/results.png)

**Engine and journal** - pause or resume, number of workers, order of the files, start-up checks and the journal.

**Settings** - connections, engine, search and wishes, after the download, scoring, colors, folders and access.

![Settings](docs/img/settings.png)

**Health and tools** - a check of the whole setup ("the architect"), the reasons behind failures ("the doctor"), files to
fix, download cleanup, group actions, imports from Radarr/Sonarr/Prowlarr, software versions and advice.

![Health and tools](docs/img/health.png)

## How it decides

You set **wishes**: codecs, resolutions, HDR, cuts, video bit rate, languages, and audio to remove. Each wish has an
importance that is worth points (by default: nice to have 5, important 20, required 30, critical 50). Audiograft compares
the combinations it can build from the versions found (and the file you already have) and only proposes a real improvement.

Release names say little about their sound, so Audiograft downloads and measures the versions that could bring something better, the most promising first, until every wanted language has TrueHD Atmos, DTS:X and DD+ Atmos (Usenet only; switch: search.hunt_best_sound). A version is checked only once.

A new video is never taken in 4K H.264, nor in 4K without HDR (its sound can still be used). With "video first": 4K AV1, 4K HEVC, 1080p AV1, 1080p HEVC, 1080p H.264.

The best lossy track of each language is always kept next to the lossless ones: DD+ Atmos, else DTS-HD HRA, DD+, Opus, DTS, DD, AAC, MP3. Surround comes before stereo. A DTS-HD HRA, Opus or DTS winner gets a Dolby (else AAC) backup.

Useful switches (Settings > Search and wishes):

* **Video first** (on by default): resolution, then codec, then HDR, then bit rate decide before the sound.
* **Never take a worse video** than the current one (including a clearly lower bit rate for the same codec, resolution and HDR).
* **Never exceed a share of the Remux video bit rate** (only the video counts, never the sound tracks).
* **Always keep the original language.**
* **Follow the Radarr/Sonarr profile.**

Settings > Scoring shows how the points are calculated and lets you compare two versions by hand.

Release names are often wrong. Audiograft can judge a version by its name only, read the start of the file, or download
it completely and measure it (Settings > Search, "Look inside versions before choosing"). When a language you want is
missing, or when a name is unclear, it can let the real file decide.

Different cuts (theatrical, extended, director's cut) have different running times, so sound is only taken from a version
whose length matches the video.

## Torrents

Torrents are slow, so they wait in their own line (Settings > Engine, "Torrent line"): other films and series keep going
through Usenet meanwhile. A torrent that receives nothing is dropped after 15 minutes, one that stalls after 24 hours and
one that is not finished after 7 days (all adjustable). The time SABnzbd is downloading does not count as silence. A
dropped torrent is deleted **with its files**. As many download programs as you like can be added: by itself, Audiograft
gives the next download to the most reliable and the fastest (a speed test downloads the same free torrent with each of
them), or follows your order, or goes round. Those Radarr/Sonarr use are proposed (type each password once: they never
give it back). A program set to “finishes its own” receives nothing new.

## Integrity and cleaning (off by default)

Settings > After the download. **Integrity**: each film is read to the end and decoded, one at a time, with the graphics chip
(give the container `/dev/dri`). What the chip cannot read (AV1) gets its start and end checked first, and the whole film once
no film is left to improve. A file is not checked again when only its sound changed. A damaged film is
never deleted: another version is looked for and takes its place once it is built and checked. A change of a few bytes can
go unseen: only a file system with checksums (ZFS) finds those. **Cleaning** (`.mkv` only): subtitles in other languages,
posters and commentary tracks are taken out when a file is improved, or once it has nothing more to gain; the picture and the
sound that stay are compared bit for bit first.

## Watch by Claude (optional, off by default)

Audiograft can write its journal (failures, warnings, queue) to a **private** GitHub repository of yours every few hours,
so that Claude can read it while you are away (Settings > Folders and access). Passwords and keys are removed, nothing is
sent to a public repository, and nothing in the repository can change your settings. To stop it, untick the box or put a
file named `STOP` in the repository.

## Safety

* The new file is built next to the old one under a temporary name, **verified**, then swapped in:
  video stream bit-identical (hash), added audio bit-identical (hash), Dolby Vision / HDR10+ / colour properties equal,
  subtitles/chapters/attachments equal, Atmos/DTS:X classification preserved, and the **sound re-checked for sync** in the final file.
* If anything differs, nothing is replaced and the reason is shown in the log.
* The old file only stays during the swap (as `*.audiograft-bak`, right next to the file, so it can be put back instantly if anything goes wrong) and is deleted once the new file is verified. It was downloaded from the internet, so you can fetch it again. If you prefer, tick "Keep a copy of the original file" (optionally in a separate folder, deleted after N days).
* What is worth keeping is the file Audiograft assembled, because it does not exist online. Set an **archive folder** (Settings > After the download) and a copy of every assembled file is kept there, on a larger disk.
* The new file is assembled in a **work folder** you choose (empty = next to the old file) and then moved in place.
* A different cut (theatrical vs extended, different length) or a track that cannot be lined up is rejected and the
  next version is tried automatically; this is shown in the log and on the item.
* Sync: Audiograft listens to both tracks at several points of the film (cross-correlation), computes the delay, and
  also handles 24 / 23.976 fps speed differences by rescaling timestamps (no re-encode). A sound made for 25 fps is refused:
  it would have to be encoded again.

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

In the web page: open **Settings > Connections**, add Radarr and/or Sonarr (address + API key), then SABnzbd and/or
qBittorrent (and Prowlarr if you use it). Choose your wishes, then click **Scan library** at the top. ffmpeg and
MKVToolNix are installed in the image and can be updated from **Health and tools > Software tools**.

Audiograft updates itself when a new version is published (Settings > After the download > Updates). Updating the whole
container image is described in [docs/auto-update.md](docs/auto-update.md).

### Through your own web address

Nginx Proxy Manager, Traefik, Caddy or a Cloudflare tunnel work without any setting, at the root of a name
(`https://films.example.org/`, not `https://example.org/films/`). Choose a password first (Settings > Folders and access).
Without a password, changes are only taken from the home network or through a proxy (https, or the usual port 80); another
name, or an http address on an unusual port, can be allowed with the environment variable `AUDIOGRAFT_HOSTS=films.example.org`.

### Settings that are not on the page

They are written by hand in `/config/settings.json`, with Audiograft stopped. The value after the name is the usual one.

| Setting | What it does |
|---|---|
| `backup.every_hours` 24 | A copy of the database and of the settings every N hours in `/config/backups` (0 = never) |
| `search.exclude_upscale` true | Never take an upscale, not even for its sound |
| `search.season_search` true | One search for a whole season instead of one per episode |
| `search.language_tiers` true | When a wanted language is missing from everything found, search again step by step with other words |
| `search.verify_protocol` "usenet" | Any other word: versions are judged by their name, none is downloaded to be measured |
| `download.group_by_file` true | The next versions of a film already started go first in SABnzbd |
| `download.fetch_wait_minutes` 6 | How long SABnzbd may wait for an NZB before another version is tried |
| `download.indexer_cooldown_minutes` 60 | How long an indexer that refuses downloads is left alone |
| `after.optimize_file_name` true | Choose, among the true names of a file, the one Radarr/Sonarr rates best |
| `checks.spoken_language` true | Listen to the tracks whose language is doubtful |
| `preferences.video.remux_cap.reference` "largest" | Which Remux the share is counted from: "largest", "median" or "mean" |

## Limits worth knowing

* Only `.mkv` library files are modified (output is always Matroska).
* If the video comes from a different release, that release's embedded subtitles/chapters are used; your old file's
  embedded ones are not carried over (external `.srt` files are untouched).
* After a swap, Radarr/Sonarr is asked to rescan; it may still display the old release's quality label until you use
  *Refresh & Scan*.
* Usenet downloads grab the whole NZB (no partial download); season-pack NZBs are skipped for single episodes.
* The Tdarr hook (ask Tdarr to scan the folder) is best-effort.

## Tested / not tested

Automated tests run on every push (`cd go && go vet ./... && go test ./...`, needs ffmpeg, gcc and libsqlite3-dev).
They use stand-ins for Radarr/Sonarr, Prowlarr, the download clients and `mkvmerge`, so behaviour against your real
servers is not covered. Please report what you see.

## License

MIT

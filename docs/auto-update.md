# Automatic updates

Audiograft updates itself. Every push to the main branch is tested and built by GitHub, then published as the release
"latest-build". The program looks for it every 30 minutes and installs it by itself:

1. nothing new is started, and what is being assembled finishes;
2. the new program is downloaded into `/config/code`, its size and its fingerprint are compared with the published
   ones, and it must start and announce the expected version;
3. it restarts and goes on where it was. Downloads continue in SABnzbd or qBittorrent meanwhile.

A new version that stops three times within its first minutes, or whose page does not answer, is put aside and the previous
one runs again. To turn the automatic update off: Settings > Folders and access > Updates; the button at the top of the page
still works.

Do not add Watchtower or another container that restarts Audiograft: it would not wait for the end of an assembly, and it
needs full control of Docker.

Lost the password of the page? Start the container once with the environment variable `AUDIOGRAFT_RESET_PASSWORD=1`,
then remove it.

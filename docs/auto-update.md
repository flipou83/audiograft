# Automatic updates with Watchtower

Audiograft cannot replace its own container (a program cannot swap itself while it runs). Watchtower is a small
companion container that checks every few minutes whether a new image was published on GitHub, downloads it and
restarts Audiograft with the same settings.

Add this to your TrueNAS app YAML, next to the audiograft service (keep your existing volumes and ports):

```yaml
services:
  audiograft:
    # ... your existing settings ...
    labels:
      - com.centurylinklabs.watchtower.enable=true
  watchtower:
    image: nickfedor/watchtower:latest
    restart: unless-stopped
    environment:
      - WATCHTOWER_LABEL_ENABLE=true
      - WATCHTOWER_POLL_INTERVAL=300
      - WATCHTOWER_CLEANUP=true
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
```

Only containers with the label above are touched. The page shows "New version on GitHub" in the header when a newer
version exists, and "Up to date" otherwise.

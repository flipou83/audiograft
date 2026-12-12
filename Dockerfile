FROM python:3.12-slim-bookworm

# MKVToolNix from the official repository (newer than Debian's), plus ffmpeg and MediaInfo.
# At run time Audiograft keeps ffmpeg (static build) and MKVToolNix/MediaInfo (apt) up to date by itself.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl gnupg xz-utils \
 && install -d /etc/apt/keyrings \
 && curl -fsSL https://mkvtoolnix.download/gpg-pub-moritzbunkus.gpg -o /etc/apt/keyrings/gpg-pub-moritzbunkus.gpg \
 && echo "deb [signed-by=/etc/apt/keyrings/gpg-pub-moritzbunkus.gpg] https://mkvtoolnix.download/debian/ bookworm main" \
      > /etc/apt/sources.list.d/mkvtoolnix.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends mkvtoolnix mediainfo ffmpeg \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY audiograft ./audiograft
COPY bootstrap.py .

ENV AUDIOGRAFT_CONFIG_DIR=/config \
    AUDIOGRAFT_IMAGE_DIR=/app \
    AUDIOGRAFT_PORT=8201 \
    PYTHONUNBUFFERED=1
VOLUME /config
EXPOSE 8201
HEALTHCHECK --interval=60s --timeout=5s CMD python -c "import urllib.request,os;urllib.request.urlopen('http://127.0.0.1:%s/api/health'%os.environ.get('AUDIOGRAFT_PORT','8201'))"
CMD ["python", "/app/bootstrap.py"]

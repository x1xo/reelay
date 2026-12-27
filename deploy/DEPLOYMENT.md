# Reelay Deployment Guide

Reelay runs as a single static Go server binary (`linux/amd64` or `linux/arm64`) bound to `127.0.0.1:8080` by default, paired with SQLite in WAL mode. It expects an HTTPS endpoint in front of it. That endpoint can be an outbound tunnel, a reverse proxy, or a private VPN — whichever fits the network.

See the [project README](../README.md) for the project overview and local build commands.

**Before you begin**

- A 64-bit Linux host (for example a Raspberry Pi, mini PC, NAS, VM, or Debian/Alpine server)
- Go 1.26+ on the build machine
- A USB drive or other real Linux mount point for media
- A domain and HTTPS endpoint: an outbound tunnel such as Cloudflare Tunnel, a reverse proxy with a TLS certificate, or a VPN. Cloudflare Tunnel and nginx are used as worked examples below.
- JDK 17, Android SDK 35, and Gradle 8.7 to build the Android app
- Optional: `ffmpeg` for video/HEIC thumbnails
- Optional: Docker for a containerized server deployment

---

## 1. Architecture

- **Admin View**: Hosted **both** inside the Android app (hidden for standard users; accessible via Settings → Open Admin Console for admins) **and** as a lightweight self-contained embedded web UI at `https://<your-domain>/admin/` (strict CSP, zero external CDNs, `HttpOnly; SameSite=Strict; Secure` cookie session + double-submit `X-CSRF-Token` header).
- **Albums Mapping**: Automatically creates `synced` albums per device folder from Android's `BUCKET_DISPLAY_NAME` (falling back to the last segment of `RELATIVE_PATH`, e.g., `Camera`, `Screenshots`, `Download`), plus full CRUD for `custom` albums.
- **Storage Mounts**: Media is stored on existing Linux mount points (for example two USB filesystems) in `<mount>/reelay/{originals,thumbs,tmp}`. The Android Admin Console's **Mounts** tab registers, renames, enables/disables, transfers off, and removes mounts. A file is placed on the enabled online mount with the most free space; users see one combined gallery.
- **Upload Protocol**: Resumable chunked API (`POST /api/v1/uploads`, `GET /api/v1/uploads/{id}`, `PATCH /api/v1/uploads/{id}` with `Upload-Offset`, `POST /api/v1/uploads/{id}/complete`) defaulting to **16 MiB chunks** (server max **25 MiB**), well under common 100 MB proxy/CDN request limits.
- **Zero-Strip Guarantee**: Originals are streamed untouched via `MediaStore.setRequireOriginal(uri)`, SHA-256 verified bit-for-bit on commit, stored under UUID-derived paths with `os.Chtimes`, and never overwritten. Thumbnails/video posters are written separately under `thumbs/` on the same storage mount.
- **Optional Video/HEIC Thumbnails**: Install `ffmpeg` on the server (`sudo apt-get install -y ffmpeg` on Debian/Ubuntu or `apk add ffmpeg` on Alpine) to enable separate video poster frame extraction and HEIC thumbnail previews. Originals are opened strictly read-only.

---

## 2. Server Setup (Linux)

### Build / copy the binary
Build on the server, or cross-compile from a workstation:
```bash
cd server
# Native build for the machine you are on:
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../dist/reelay ./cmd/reelay

# Cross-compile examples:
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o ../dist/reelay-linux-arm64 ./cmd/reelay
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ../dist/reelay-linux-amd64 ./cmd/reelay
```

Copy the binary to the server if you built it elsewhere. Then create the service account and directories (Debian/Ubuntu example):
```bash
sudo useradd --system --home /var/lib/reelay --shell /usr/sbin/nologin reelay
sudo mkdir -p /var/lib/reelay /mnt/gallery/backups/sqlite /etc/reelay
sudo chown -R reelay:reelay /var/lib/reelay /mnt/gallery
sudo chmod 700 /var/lib/reelay /mnt/gallery /mnt/gallery/backups/sqlite

sudo install -m 0755 reelay-linux-arm64 /usr/local/bin/reelay
sudo apt-get update && sudo apt-get install -y ffmpeg sqlite3
```

### Environment file (`/etc/reelay/reelay.env`)
The complete environment template is [`deploy/reelay.env.example`](reelay.env.example). Install and edit it:

```bash
sudo install -m 0640 -o root -g reelay deploy/reelay.env.example /etc/reelay/reelay.env
sudo editor /etc/reelay/reelay.env
```

Core values:

```ini
REELAY_LISTEN_ADDR=127.0.0.1:8080
REELAY_PUBLIC_BASE_URL=https://photos.example.com
REELAY_DB_PATH=/var/lib/reelay/reelay.db
REELAY_DEFAULT_CHUNK_SIZE=16777216
REELAY_MAX_CHUNK_SIZE=26214400
REELAY_ARGON_MEMORY_KIB=65536
REELAY_ARGON_TIME=3
REELAY_ARGON_THREADS=2
REELAY_THUMB_WORKERS=1
REELAY_CLEANUP_INTERVAL=15m
```

The template also lists token/session TTLs and `REELAY_MAX_THUMB_DIM`. Keep `REELAY_ALLOW_NON_LOOPBACK=false` and `REELAY_INSECURE_COOKIES=false` for a normal HTTPS deployment; they are only for local LAN testing.

Protect the env file:
```bash
sudo chown root:reelay /etc/reelay/reelay.env
sudo chmod 640 /etc/reelay/reelay.env
```
> On a 512 MB host, lower `REELAY_ARGON_MEMORY_KIB=32768` and keep `REELAY_THUMB_WORKERS=1`.

### Bootstrap the initial admin account (no default passwords!)
Option A — password + web admin access + QR payload:
```bash
printf '%s\n' 'REPLACE_WITH_A_LONG_UNIQUE_PASSWORD' | \
  sudo -u reelay /usr/local/bin/reelay bootstrap-admin \
    --db /var/lib/reelay/reelay.db \
    --email owner@example.com \
    --display-name "Owner" \
    --public-url https://photos.example.com \
    --password-stdin \
    --qr
```
Option B — QR-only admin (no password stored at all):
```bash
sudo -u reelay /usr/local/bin/reelay bootstrap-admin \
  --db /var/lib/reelay/reelay.db \
  --display-name "Owner" \
  --public-url https://photos.example.com \
  --qr
```
Clear shell history if you typed a password inline, or read from a password manager / stdin pipe.

### Enable the systemd service (Debian/Ubuntu example)
```bash
sudo install -m 0644 deploy/reelay.service /etc/systemd/system/reelay.service
sudo systemctl daemon-reload
sudo systemctl enable --now reelay
sudo systemctl status reelay
curl -s http://127.0.0.1:8080/healthz   # {"status":"ok"}
```

### Example: Alpine Linux / OpenRC

On Alpine, use the OpenRC service instead of the systemd unit. The service user should match the owner of the USB mount roots, or you must chown the mounts:

```bash
sudo addgroup -g 1000 reelay
sudo adduser -S -D -H -h /var/lib/reelay -s /sbin/nologin -G reelay -u 1000 reelay
sudo mkdir -p /var/lib/reelay /etc/reelay
sudo chown -R reelay:reelay /var/lib/reelay
```

Install the init script and enable it:

```bash
sudo install -m 0755 deploy/reelay.openrc /etc/init.d/reelay
sudo rc-update add reelay default
sudo rc-service reelay start
sudo rc-service reelay status
```

The OpenRC script sources `/etc/reelay/reelay.env`, runs as `reelay`, and logs to `/var/log/reelay.log`. OpenRC does not provide systemd's `ReadWritePaths` sandbox, so the mount ownership above is the only permission requirement.

### Docker (optional)

The repository includes a multi-stage `Dockerfile`. It builds the static server binary, runs it as UID/GID 1000, includes `ffmpeg` by default, and exposes a built-in `/healthz` healthcheck. No server source changes are required for container use.

Build the image:
```bash
docker build -t reelay:local .
```
To match a different host UID/GID for a media mount, or to skip `ffmpeg` and keep the image smaller:
```bash
docker build \
  --build-arg UID=1000 \
  --build-arg GID=1000 \
  --build-arg INSTALL_FFMPEG=false \
  -t reelay:local .
```

Create a Docker-specific environment file (do **not** pass the native `/etc/reelay/reelay.env` unchanged — it binds to `127.0.0.1`):
```bash
cp deploy/reelay.env.docker.example deploy/reelay.env.docker
sudo editor deploy/reelay.env.docker
```
Set `REELAY_PUBLIC_BASE_URL` to the public HTTPS URL. The example keeps the container-required values `REELAY_LISTEN_ADDR=0.0.0.0:8080` and `REELAY_ALLOW_NON_LOOPBACK=true`; `deploy/reelay.env.docker` is ignored by Git.

Create a database volume, mount media, and publish only on host loopback:
```bash
docker volume create reelay-data
docker run -d --name reelay --restart unless-stopped \
  --env-file deploy/reelay.env.docker \
  -v reelay-data:/var/lib/reelay \
  -v /mnt/usb1:/mnt/usb1 \
  -p 127.0.0.1:8080:8080 \
  reelay:local
```
The media bind mount must point at an already-mounted host filesystem. Inside the container, register the **container path** (`/mnt/usb1`) in the admin console, not the host path. Host mount roots must be writable by container UID 1000 (or by the UID you supplied at build time).

Bootstrap the first admin through the image; the database volume must be the same one:
```bash
docker run --rm -i \
  --env-file deploy/reelay.env.docker \
  -v reelay-data:/var/lib/reelay \
  reelay:local bootstrap-admin \
    --email owner@example.com \
    --display-name "Owner" \
    --password-stdin \
    --qr
```

Check container health with:
```bash
docker inspect --format '{{.State.Health.Status}}' reelay
```

Do not publish port 8080 directly to the internet. Publish it only on `127.0.0.1` for a host-side tunnel/proxy, or place a TLS-terminating proxy in front of it. If the proxy/tunnel is another container, put both on a shared Docker network and point the proxy at `http://reelay:8080`, or run the proxy with host networking. Keep in mind that client-IP trust in Reelay is loopback-only (`CF-Connecting-IP` is accepted only from `127.0.0.1`/`::1`); a bridge-network proxy will appear as a Docker network address. For strict client-IP behavior, run the proxy and Reelay with host networking (set `REELAY_LISTEN_ADDR=127.0.0.1:8080` for Reelay) or run Reelay natively.

### Storage mounts

This version no longer uses a single `REELAY_STORAGE_ROOT`. Media must live on storage mounts registered from the Android Admin Console. The live SQLite database remains at `REELAY_DB_PATH` on the system disk (`/var/lib/reelay/reelay.db`), never on a storage mount. Files under `/mnt/gallery/backups/sqlite` are optional gzipped SQLite backups created by `backup-sqlite.sh`, not the live database.

1. Mount the storage filesystems in Linux first (fstab or your init system's mount units). Reelay requires a **real Linux mount point**; `/` and ordinary directories are rejected. Example paths: `/mnt/usb1` and `/mnt/usb2`. If you use the provided hardened systemd unit, `ProtectHome=true` means mounts under `/home` are not accessible.
2. Make sure the `reelay` service user can write to the mount roots. For ext4 drives, for example:
   ```bash
   sudo chown -R reelay:reelay /mnt/usb1 /mnt/usb2
   ```
   For exFAT/NTFS, mount with the appropriate `uid`/`gid` for `reelay`.
3. The hardened systemd unit has `ProtectSystem=strict`, so every registered mount point must be listed in `ReadWritePaths`. Add this drop-in if your mounts are `/mnt/usb1` and `/mnt/usb2`:
   ```bash
   sudo systemctl edit reelay
   ```
   ```ini
   [Service]
   ReadWritePaths=/var/lib/reelay /mnt/gallery /mnt/usb1 /mnt/usb2
   ```
   Then run `sudo systemctl daemon-reload && sudo systemctl restart reelay`.
4. Sign in as an admin, open **Settings → Open Admin Console → Mounts**, and add each mount path with a label. Reelay creates `<mount>/reelay/{originals,thumbs,tmp}` and validates the mount when adding it.

Uploads are placed on the enabled, online mount with the most free space after active-upload reservations. Users are not shown mounts; their gallery remains one combined collection. Admin-only mount stats show filesystem free/total, Reelay data bytes, media count, and online/offline state.

**Transfer files** moves all originals and thumbnails to other enabled online mounts and leaves the mount registered. **Remove from Reelay** transfers files first, then removes the registration. Neither action unmounts the Linux filesystem; still run `umount`/eject yourself. If there is no destination with enough space, the job fails safely and the mount remains; an active upload session blocks transfer/remove startup.

> **Beta migration:** this storage schema expects a fresh database. Stop the service and remove the old database (`REELAY_DB_PATH`, plus `-wal`/`-shm`) and old single-root media storage before starting this version. Then re-run `bootstrap-admin`. Previous media rows have no mount assignment and are not migrated.

---

## 3. Remote Access (tunnel, reverse proxy, or VPN)

Reelay binds to loopback by default and does not terminate TLS itself. Choose the HTTPS path that fits the network:

- **Outbound tunnel** — for example Cloudflare Tunnel. Useful when the ISP blocks inbound port forwarding or the server is behind CGNAT. The tunnel connects outbound and forwards to `127.0.0.1:8080`.
- **Reverse proxy** — nginx, Caddy, or similar on a host with reachable ports and a TLS certificate.
- **Private VPN** — WireGuard, Tailscale, or similar if you do not need public exposure.

The examples below use Cloudflare Tunnel and nginx. Reelay does not require either; any HTTPS endpoint that terminates cleanly and proxies to the loopback server should work.

### Option A: outbound tunnel (Cloudflare Tunnel example)

1. Install `cloudflared` on the server (for example, the arm64 `.deb` on Debian/Ubuntu).
2. Authenticate and create a named tunnel:
   ```bash
   cloudflared tunnel login
   cloudflared tunnel create reelay
   cloudflared tunnel route dns reelay photos.example.com
   ```
3. Copy `deploy/cloudflared-config.yml` to `/etc/cloudflared/config.yml`, replacing the tunnel UUID and hostname.
4. Install and start `cloudflared` as a service:
   ```bash
   sudo cloudflared service install
   sudo systemctl enable --now cloudflared
   ```
5. Verify externally: `curl -s https://photos.example.com/healthz` returns `{"status":"ok"}`. No router port forwarding is required.
6. If you are using an outbound tunnel, confirm your firewall denies inbound connections to port 8080 from the internet (Reelay itself refuses non-loopback binds unless `--allow-non-loopback` is explicitly set).

> **Docker note:** If `cloudflared` runs in Docker, start it with host networking. With the default bridge network, `127.0.0.1:8080` inside the container is the container itself, not Reelay, and Cloudflare returns **502 Bad Gateway** even though the server is healthy. For example:
>
> ```bash
> docker run -d --name cloudflared --network host --restart unless-stopped \
>   cloudflare/cloudflared:latest tunnel --no-autoupdate run --token <TUNNEL_TOKEN>
> ```
>
> With a dashboard-managed public hostname, use `http://127.0.0.1:8080` as the service URL.

### Option B: nginx HTTPS reverse proxy

If nginx terminates TLS and proxies to Reelay on `127.0.0.1:8080`, nginx's default `client_max_body_size` of **1 MB** will reject uploads larger than 1 MB with `413 Request Entity Too Large`. Reelay uses up to 25 MiB chunks, so raise the limit in the nginx `server` block:

```nginx
server {
    server_name photos.example.com;

    # Reelay uploads up to 25 MiB chunks; default 1m causes HTTP 413.
    # Keep <=100m if another CDN or proxy sits in front of this nginx.
    client_max_body_size 100m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        # Optional: stream upload chunks straight to Reelay instead of
        # buffering each chunk to an nginx temp file first.
        proxy_request_buffering off;

        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

Then test and reload:
```bash
sudo nginx -t && sudo systemctl reload nginx
```

The Android app's **Settings → Failed uploads** card reports `HTTP 413` for this condition. After adding the directive, tap **Retry failed uploads** (or Sync Now) to resume the failed files.

---

## 4. Automated SQLite Online Backups (`VACUUM INTO`)

Install the backup script and add a daily cron job under `reelay`:
```bash
sudo install -m 0755 deploy/backup-sqlite.sh /usr/local/bin/reelay-backup
sudo crontab -u reelay -e
```
Add:
```cron
15 3 * * * REELAY_DB_PATH=/var/lib/reelay/reelay.db REELAY_BACKUP_DIR=/mnt/gallery/backups/sqlite /usr/local/bin/reelay-backup >> /var/lib/reelay/backup.log 2>&1
```
Back up the database plus every `<mount>/reelay/originals/` directory to an off-site / secondary drive (e.g., `restic` or `rsync`). Thumbnails under `<mount>/reelay/thumbs/` are fully regenerable.

For the Docker deployment, the database lives in the `reelay-data` volume. Run the backup subcommand in a one-off container with the same volume and a mounted backup directory, for example:

```bash
docker run --rm \
  -v reelay-data:/var/lib/reelay \
  -v /mnt/gallery/backups/sqlite:/backups \
  reelay:local backup --db /var/lib/reelay/reelay.db --out /backups/reelay.db
```

---

## 5. Android Release APK Signing

Never commit keystores or passwords to source control. Generate a private release keystore once:
```bash
keytool -genkeypair -v \
  -keystore reelay-release.jks \
  -alias reelay \
  -keyalg RSA -keysize 4096 -validity 9125
```
Store `reelay-release.jks` securely in a password manager / offline backup. Build and sign:
```bash
cd android
gradle assembleRelease --no-daemon

$ANDROID_HOME/build-tools/35.0.0/zipalign -v -p 4 \
  app/build/outputs/apk/release/app-release-unsigned.apk \
  app/build/outputs/apk/release/reelay-aligned.apk

$ANDROID_HOME/build-tools/35.0.0/apksigner sign \
  --ks /path/to/reelay-release.jks \
  --ks-key-alias reelay \
  --out reelay-release.apk \
  app/build/outputs/apk/release/reelay-aligned.apk

$ANDROID_HOME/build-tools/35.0.0/apksigner verify --verbose reelay-release.apk
```
Sideload `reelay-release.apk` onto your Android device (Android 10+ / API 29+). Note that R8 minification & `kotlinx.serialization` keep rules are already configured in `android/app/proguard-rules.pro`.

### Background sync and progress notifications

Manual and scheduled syncs run as a WorkManager foreground worker (`dataSync` service type), so they continue when you leave the Settings screen or background the app. The ongoing notification shows file counts, upload speed, elapsed time, and ETA; a completion notification reports success or the failure count. Android 13+ requires notification permission, which the app requests before starting a manual sync.

Pause is persistent: it cancels all manual/automatic sync work, marks the active upload failed with a paused reason, discards its local upload session so the next run restarts that file, and blocks sync until Resume. Pause is available in Settings and as an action on the ongoing notification; Resume unpauses and starts a sync immediately. Failed uploads are shown in a fixed 300 dp scrollable list with the full reason for each file.

### Local HTTP testing (debug builds only)

Release builds remain HTTPS-only. Debug builds allow `http://` only for localhost, private/LAN IPs, `.local`-style names, and single-label LAN hostnames.

For testing against a LAN server without TLS:

1. Build and install the debug APK (`gradle assembleDebug`).
2. Temporarily bind the server to the LAN:
   ```ini
   REELAY_LISTEN_ADDR=0.0.0.0:8080
   REELAY_ALLOW_NON_LOOPBACK=true
   ```
   Then restart Reelay.
3. On the phone, use the server's LAN URL in the debug app, for example `http://192.168.1.50:8080`.

This exposes login credentials and session tokens as cleartext on the local network. Revert when finished:

```ini
REELAY_LISTEN_ADDR=127.0.0.1:8080
```

Remove `REELAY_ALLOW_NON_LOOPBACK=true` and restart Reelay. The Android release build does not include the debug network override.

---

## 6. Security Notes & Operational Checklist

- Release Android builds enforce `cleartextTrafficPermitted="false"`; release server URLs must use `https://`. Debug builds only allow cleartext for local/private hosts (see above).
- Device access (15m TTL) and refresh (30d TTL) tokens are encrypted with Android Keystore AES-256-GCM and excluded from Android cloud backups (`allowBackup="false"`).
- Refresh token reuse revokes the entire device session chain immediately and logs `refresh_replay_detected` to `audit_logs`.
- Onboarding QR codes contain only a single-use 256-bit CSPRNG token (hashed with SHA-256 server-side, 10m TTL) — never passwords or permanent keys.
- `CF-Connecting-IP` is trusted **only** when the peer socket is loopback (`127.0.0.1` / `::1`).
- Delete-propagation on Android is **OFF by default**; even when enabled, it only moves server copies to Trash and aborts if permissions are revoked, storage is unmounted, or more than `max(5, 25%)` of items appear missing.

## 7. Troubleshooting

- **Cloudflare returns 502 while `curl http://127.0.0.1:8080/healthz` works on the host.**
  The tunnel is probably reaching the wrong `127.0.0.1`. If `cloudflared` runs in Docker, use `--network host` (see the Docker note above). Confirm the container's network mode with `docker inspect cloudflared --format '{{.HostConfig.NetworkMode}}'`.

- **`exec "PRAGMA busy_timeout = 5000;": unable to open database file (14)`.**
  The service user cannot open the SQLite file, usually because `bootstrap-admin` was run as root. Run it as `reelay` and repair ownership:
  ```bash
  sudo chown -R reelay:reelay /var/lib/reelay
  sudo chmod 700 /var/lib/reelay
  sudo rc-service reelay restart   # or: sudo systemctl restart reelay
  ```

- **A mount shows Offline in the admin console.**
  The server expects `<mount>/reelay/{originals,thumbs,tmp}` with the plural `thumbs`, owned by the service user. Verify with `ls -la <mount>/reelay` and fix ownership with `sudo chown -R reelay:reelay <mount>/reelay`.

- **Uploads fail with HTTP 413.**
  nginx's default body limit (1 MB) is lower than Reelay's chunk size. Set `client_max_body_size 100m;` in the TLS server block and reload nginx.

- **Video/HEIC thumbnails are missing.**
  Reelay logs that `ffmpeg` was not found and skips those thumbnails gracefully. Install `ffmpeg` for the service's `PATH`; originals are unaffected.

- **A Docker container is running but not reachable through the proxy.**
  Check `docker inspect --format '{{.State.Health.Status}}' reelay`. Make sure the selected env file keeps `REELAY_LISTEN_ADDR=0.0.0.0:8080` and `REELAY_ALLOW_NON_LOOPBACK=true`; a native host env file that sets `127.0.0.1` will override the image defaults and make the container unreachable through Docker's network.

- **Background sync stops when the screen is off.**
  Allow notification permission on Android 13+, and exempt Reelay from aggressive battery optimization. The persistent status is shown in Settings and as a foreground notification while a sync runs.

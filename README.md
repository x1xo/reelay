# Reelay

**Self-hosted photo and video backup for Android.**

Reelay keeps a private copy of your camera roll on storage you own. A native Android app uploads originals in resumable chunks; a small Go server stores them across mounted drives, tracks them in SQLite, and exposes an admin console. Remote access can go through an outbound tunnel or reverse proxy, so the server can stay on a home network even when inbound ports are blocked.

*Personal project, actively developed — built for my own library and as a portfolio project.*

## Why I built this

I wanted my own local backup gallery: my photos and videos on storage I control, with a proper Android app and a small server that stays in my own network.

My ISP blocks inbound port forwarding, so the usual "open a port and expose a home server" approach was not an option. Rather than give up or move the library to a cloud provider, Reelay is built around that constraint: the server listens on loopback and is reached through an outbound tunnel, a reverse proxy, or a private VPN — whichever fits the network. Nothing in Reelay requires a particular tunnel provider, hostname, or piece of hardware; it runs on any 64-bit Linux host that can hold the library.

## Why Reelay

- **Originals stay originals.** Files are uploaded with Android's `MediaStore.setRequireOriginal`, verified with SHA-256, and stored untouched. Reelay is a backup tool, not a transcoder.
- **Your storage, your rules.** Media lives on Linux-mounted USB drives. There is no third-party photo cloud; files and metadata stay on storage you control.
- **Reliable phone uploads.** Resumable chunked uploads, background foreground-service sync, progress notifications with speed and ETA, and a persistent pause/resume flow.
- **Administration that fits the device in your hand.** Manage users, mounts, albums and cleanup from the Android app or the embedded web admin console.
- **Small operational footprint.** One static Go binary, SQLite in WAL mode, a systemd or OpenRC service, and a tunnel or reverse proxy for HTTPS.

## Features

| Area | What it does |
|---|---|
| Backup | Incremental, resumable uploads of selected Android media folders |
| Storage | Multiple USB mounts; uploads go to the enabled online mount with the most free space |
| Integrity | SHA-256 verification on upload and mount transfers; originals are never modified |
| Albums | Device-folder albums plus custom albums |
| Admin | Android admin console and responsive embedded web UI |
| Access | Self-service QR onboarding, optional password login, and outbound-only remote access |
| Cleanup | Server Trash; delete propagation is off by default and heavily guarded |
| Deployment | systemd and Alpine/OpenRC service files, Cloudflare Tunnel and nginx examples |
| Mobile UX | Material 3 Compose UI; background sync; pause/resume; fixed-height failed-upload list |

## Architecture

```mermaid
flowchart LR
    A["Android app"] -->|"HTTPS · 16 MiB chunks"| B["HTTPS endpoint<br/>tunnel or reverse proxy"]
    B -->|"loopback HTTP"| D["Reelay server<br/>Go + SQLite"]
    D --> E["Media mounts<br/>originals · thumbs · tmp"]
    F["Web admin"] --> B
```

1. The Android app fingerprints selected media with SHA-256 and checks the server for duplicates.
2. New files are uploaded in resumable chunks to Reelay's upload API.
3. Reelay verifies the completed file's SHA-256, writes it to the selected mount, and records metadata in SQLite.
4. Thumbnails are generated separately and are always regenerable. The original file is never rewritten.
5. The Android app and web admin reach the server through HTTPS; the Go process itself binds to loopback.

## Storage model

```text
/mnt/usb1/reelay/
├── originals/   # bit-exact, SHA-256-verified media files
├── thumbs/      # separate thumbnail/preview cache
└── tmp/         # assembly area for in-progress chunked uploads
```

The live database is stored on the system disk at `REELAY_DB_PATH` (for example `/var/lib/reelay/reelay.db`), never on a media mount. Media mounts are registered and managed from the admin console. Backup and deployment details are in the [deployment guide](deploy/DEPLOYMENT.md).

## Tech stack

| Layer | Technology |
|---|---|
| Server | Go, `net/http`, SQLite via `modernc.org/sqlite`, Argon2id, embedded web admin |
| Android | Kotlin, Jetpack Compose, Room, WorkManager, OkHttp, Media3, CameraX, ZXing |
| Storage | Linux mount points, typically ext4 USB drives |
| Remote access | Outbound tunnel or reverse proxy; Cloudflare Tunnel and nginx examples included |
| Operations | systemd / OpenRC, cron SQLite backups |

## Repository layout

```text
server/     Go API, auth, storage, media handlers, thumbnails, embedded web admin
android/    Native Android application
deploy/     systemd/OpenRC services, environment template, tunnel/nginx examples, backups,
            and the full deployment guide
Dockerfile  Multi-stage server image
```

## Build and test

The repository is source-only; build outputs are ignored.

**Server** — requires Go 1.26 or newer:

```bash
cd server
go test ./...
CGO_ENABLED=0 go build -trimpath -o ../dist/reelay ./cmd/reelay
```

The cross-compile shortcuts are in `deploy/Makefile`, for example:

```bash
make -C deploy test-server
make -C deploy build-arm64
```

**Android** — requires JDK 17, Android SDK 35, and Gradle 8.7:

```bash
cd android
gradle assembleDebug --no-daemon
```

Release signing is covered in the [deployment guide](deploy/DEPLOYMENT.md#5-android-release-apk-signing). Debug builds allow local-network HTTP for testing; release builds are HTTPS-only.

**Docker** — the server image is multi-stage and does not require a local Go toolchain:

```bash
docker build -t reelay:local .
```

The runtime image includes `ffmpeg` by default and runs as UID/GID 1000. See [Container deployment](deploy/DEPLOYMENT.md#docker-optional) for the required environment, volumes, mounts, and proxy notes.

## Deployment

The complete walkthrough lives in **[deploy/DEPLOYMENT.md](deploy/DEPLOYMENT.md)**. It covers:

- Linux installation (Debian/systemd and Alpine/OpenRC examples)
- environment configuration and the initial admin bootstrap
- storage-mount setup and the required layout
- Docker image build and container deployment
- remote access through an outbound tunnel (Cloudflare Tunnel example), an nginx HTTPS reverse proxy, or a private VPN
- automated SQLite backups and off-site media backup guidance
- Android release signing
- local HTTP testing, background sync, pause behavior, and troubleshooting

Supporting deployment files:

- [Dockerfile](Dockerfile)
- [Environment template](deploy/reelay.env.example)
- [Docker environment template](deploy/reelay.env.docker.example)
- [systemd unit](deploy/reelay.service)
- [OpenRC init script](deploy/reelay.openrc)
- [Cloudflare Tunnel example](deploy/cloudflared-config.yml)
- [Backup script](deploy/backup-sqlite.sh)

## Security model

- The server binds to `127.0.0.1:8080` by default and requires HTTPS for the public base URL. The container image binds inside its own network namespace.
- Public release builds of the Android app block cleartext traffic.
- Passwords use Argon2id; there are no default accounts or passwords.
- QR onboarding tokens are single-use, 256-bit, hashed server-side, and short-lived.
- Android tokens are encrypted with Android Keystore AES-256-GCM and excluded from cloud backups.
- Delete propagation is off by default and guards against permission loss, unmounted storage, and mass deletion.

## Project status

Reelay is a personal project in ongoing development. The storage schema and API may still change between releases; review the code and keep backups before trusting it with a large library.

Built by [X1x0](https://github.com/x1xo).

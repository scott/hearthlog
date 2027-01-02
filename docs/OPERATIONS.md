# Ledge Operations, Backup, and Recovery Runbook

All configuration values, paths, hosts, identities, and credentials below are
**generic placeholders**. Supply real values outside version control. Do not
commit environment files, keys, certificates, database files, WAL/SHM sidecars,
or backup snapshots.

## 1. Supported target and runtime prerequisites

| Requirement | Supported baseline (Slice 00–11) |
|---|---|
| Target platform | `linux/amd64` only (other OS/architectures are untested and unsupported until verified) |
| Build mode | `GOTOOLCHAIN=local`, `CGO_ENABLED=1`, `-trimpath`, build tags `fts5 sqlite_omit_load_extension` (never `-tags libsqlite3`) |
| SQLite engine | Bundled SQLite `3.54.1` via pinned `github.com/mattn/go-sqlite3 v1.14.53` (FTS5 enabled, JSON built in, dynamic extension loading omitted) |
| C runtime | Native Linux ELF dynamic loader / glibc matching the build target (`libc.so.6`, `libm.so.6`, `/lib64/ld-linux-x86-64.so.2`; **not** a universally static binary) |
| Storage volume | Local durable filesystem with honest fsync semantics and `flock` support; **never** NFS, SMB, or shared network filesystems |
| Volume encryption | SQLite files are not encrypted by default; place `<STATE_DIRECTORY>` on an encrypted host volume (e.g., LUKS/dm-crypt) for sensitive logs |

## 1a. Reproducible build, checksum, and runtime verification

Build a versioned `linux/amd64` binary into an output directory **outside** the
git repository (the script runs `go mod verify`, executes two clean builds with
isolated `GOCACHE` directories, confirms identical SHA-256 bytes, writes
`SHA256SUMS`, runs `ledge version`, and reports dynamic glibc dependencies via
`ldd`):

```bash
scripts/build-release.sh <VERSION> <RELEASE_OUTPUT_DIR>
scripts/build-cli-release.sh <VERSION> <RELEASE_OUTPUT_DIR>
```

GitHub Releases (`.github/workflows/release.yml`, triggered automatically on
merges to `main` and on `v*` tags)
builds the reproducible `linux/amd64` server binary on an Ubuntu 22.04 glibc
2.35 baseline plus the pure-Go portable CLI binaries (`linux/amd64`,
`linux/arm64`, `darwin/amd64`, `darwin/arm64`) and attaches a unified
`SHA256SUMS` file.

### Automated single-node server install (`scripts/install.sh`)

On a fresh `linux/amd64` host with `systemd`, `scripts/install.sh`
downloads and SHA-256 verifies `ledge-<VERSION>-linux-amd64`, verifies `ldd`
and `ledge version` (SQLite FTS5/JSON), creates the `ledge` account and `0700`
directories, installs `ledge.service` and `ledge-backup.timer`, configures
Caddy with automatic HTTPS, and prints the one-time owner setup link:

```bash
# Domain mode (Caddy Let's Encrypt domain cert + WebAuthn passkey 2FA):
curl -fsSL https://getledge.dev/install.sh | sudo sh -s -- \
  --domain <PUBLIC_HOST> --username <OWNER_USER> --yes

# IP address cert mode (Caddy Let's Encrypt shortlived IP cert + TOTP 2FA):
curl -fsSL https://getledge.dev/install.sh | sudo sh -s -- \
  --ip <PUBLIC_IP> --username <OWNER_USER> --yes
```

Ensure TCP ports `80` and `443` are reachable for Let's Encrypt HTTP-01 /
TLS-ALPN-01 validation. Because WebAuthn forbids IP literals as RP IDs, Ledge
automatically switches `-owner-auth` second-factor verification to RFC 6238
TOTP authenticator codes whenever `-origin` uses an IP address.

Before installing or upgrading any binary, verify its checksum, embedded SQLite
features (via in-memory `:memory:` probe without creating files), and dynamic
linker dependencies on the target host:

```bash
(cd <RELEASE_OUTPUT_DIR> && sha256sum -c SHA256SUMS)
<RELEASE_OUTPUT_DIR>/ledge-<VERSION>-linux-amd64 version
<RELEASE_OUTPUT_DIR>/ledge-<VERSION>-linux-amd64 -version
ldd <RELEASE_OUTPUT_DIR>/ledge-<VERSION>-linux-amd64
```

Confirm `"sqlite_version": "3.54.1"`, `"fts5_enabled": true`,
`"json_enabled": true`, and `"cgo_enabled": true`, and confirm `ldd` resolves
every shared library (`libc.so.6`, `libm.so.6`, `ld-linux-x86-64.so.2`) without
`not found` entries.

## 2. Service identity and filesystem permissions

Create a dedicated nonprivileged system account (`<SERVICE_USER>`) and private
directories outside any source repository:

```bash
sudo useradd --system --home-dir /nonexistent --shell /usr/sbin/nologin <SERVICE_USER>
sudo install -d -m 0700 -o <SERVICE_USER> -g <SERVICE_USER> <STATE_DIRECTORY>
sudo install -d -m 0700 -o <SERVICE_USER> -g <SERVICE_USER> <BACKUP_DIRECTORY>
sudo install -d -m 0700 -o <SERVICE_USER> -g <SERVICE_USER> <CONFIG_DIRECTORY>
```

Permission invariants enforced at startup and during backup/restore:

| Path | Required mode | Ownership | Notes |
|---|---|---|---|
| `<STATE_DIRECTORY>` | `0700` | `<SERVICE_USER>` | Must be an absolute, non-symlink directory |
| `<STATE_DIRECTORY>/ledge.db` | `0600` | `<SERVICE_USER>` | Main SQLite database (`WAL`, `FULL`, `INCREMENTAL` auto-vacuum) |
| `<STATE_DIRECTORY>/ledge.db-wal` | `0600` | `<SERVICE_USER>` | Persistent WAL state; **never delete manually** |
| `<STATE_DIRECTORY>/ledge.db-shm` | `0600` | `<SERVICE_USER>` | WAL shared-memory index; **never delete manually** |
| `<STATE_DIRECTORY>/ledge.db.lock` | `0600` | `<SERVICE_USER>` | Single-instance exclusive `flock`; a second process fails closed |
| `<BACKUP_DIRECTORY>` | `0700` | `<SERVICE_USER>` | Destination for encrypted snapshots (`*.enc`) and manifests (`*.manifest.json`), both `0600` |
| `<BACKUP_KEY_FILE>` | `0600` | `<SERVICE_USER>` | Operator-generated 32-byte raw or 64-char hex key; store outside `<STATE_DIRECTORY>` and back up separately in operator key custody |
| `<TLS_KEY_PATH>`, `<OIDC_SECRET_FILE>` | `0600` | `<SERVICE_USER>` | Regular non-symlink files only |

> [!CAUTION]
> **Never manually delete `ledge.db-wal` or `ledge.db-shm`**, and **never copy
> an open `ledge.db` with `cp`/`rsync`**. Deleting a live WAL destroys committed
> transactions and can corrupt the database. Always use `ledge backup` (SQLite
> Online Backup API) for live snapshots.

## 3. Configuration reference (placeholders only)

Pass flags directly in the service unit or operator-managed configuration
outside version control (do not ship `.env` files in repositories):

| Flag | Default | Placeholder / purpose |
|---|---|---|
| `-state` | *(required)* | `<STATE_DIRECTORY>` (absolute `0700` local directory) |
| `-listen` | `127.0.0.1:8787` | `0.0.0.0:8443` (non-loopback requires TLS + OIDC) |
| `-origin` | `http://<listen>` | `https://<PUBLIC_HOST>` (exact scheme + host + optional port) |
| `-tls-cert` | *(empty)* | `<TLS_CERT_PATH>` (PEM certificate chain) |
| `-tls-key` | *(empty)* | `<TLS_KEY_PATH>` (`0600` PEM private key) |
| `-trust-tls-proxy` | `false` | Trust a local loopback reverse proxy (e.g., Caddy) for TLS termination; strictly requires loopback `-listen`, `https://` `-origin`, and `-owner-auth` or OIDC, and uses proxy-overwritten `X-Real-IP` for per-IP auth rate limiting |
| `-owner-auth` | `false` | Enable built-in owner password (Argon2id) + 2FA sign-in: WebAuthn passkeys on DNS origins, or RFC 6238 TOTP authenticator codes on IP literal origins (bootstrap via `ledge setup-owner`) |
| `-oidc-issuer` | *(empty)* | `https://<OIDC_ISSUER>` (exact `iss` claim) |
| `-oidc-client-id` | *(empty)* | `<OIDC_CLIENT_ID>` |
| `-oidc-client-secret-file` | *(empty)* | `<OIDC_SECRET_FILE>` (`0600`, optional for public PKCE clients) |
| `-oidc-audience` | *(client ID)* | `<OIDC_AUDIENCE>` |
| `-bootstrap-operator-sub` | *(empty)* | `<OPERATOR_SUBJECT>` (initial allowlisted operator `sub`) |
| `-bootstrap-workspace` | `ws_demo_a` | `<WORKSPACE_ID>` |
| `-retention-interval` | `1m` | Background bounded retention loop interval |
| `-checkpoint-interval` | `5s` | Background passive checkpoint interval while active |
| `-disk-reserve-bytes` | `104857600` (`100 MiB`) | Minimum free bytes on `<STATE_DIRECTORY>` filesystem |
| `-disk-reserve-percent` | `20.0` | Minimum free disk percentage (whichever of bytes or percent is more protective) |
| `-update-mode` | *(empty; default `prompt`)* | Optional pinned update policy (`prompt`, `auto`, or `off`; also honors `LEDGE_UPDATE_MODE`); when unset, operators configure policy under `/admin/updates` |
| `-update-trigger` | *(empty)* | Optional absolute trigger file inside `<STATE_DIRECTORY>` (e.g. `<STATE_DIRECTORY>/update.request`) watched by `ledge-update.path` to enable in-place upgrades from `/admin/updates` |
| `-update-repo` | `getledge/ledge` | GitHub repository (`owner/repo`) used for release update checks |

Source write tokens (`<INGEST_TOKEN>`) are provisioned through the operator-only
`/admin/sources` UI (displayed once, stored only as SHA-256 hashes, rotatable
with bounded overlap and immediately revocable).

## 4. Service supervision (`systemd`)

Example unit `/etc/systemd/system/ledge.service` (replace all `<...>`
placeholders before installing):

```ini
[Unit]
Description=Ledge Structured Log Investigation Service
After=network-online.target local-fs.target
Wants=network-online.target

[Service]
Type=simple
User=<SERVICE_USER>
Group=<SERVICE_USER>
ExecStart=<INSTALL_BIN_DIR>/ledge \
  -state <STATE_DIRECTORY> \
  -listen 0.0.0.0:8443 \
  -origin https://<PUBLIC_HOST> \
  -tls-cert <TLS_CERT_PATH> \
  -tls-key <TLS_KEY_PATH> \
  -oidc-issuer https://<OIDC_ISSUER> \
  -oidc-client-id <OIDC_CLIENT_ID> \
  -oidc-client-secret-file <OIDC_SECRET_FILE> \
  -disk-reserve-bytes 104857600 \
  -disk-reserve-percent 20
Restart=on-failure
RestartSec=5s
TimeoutStopSec=15s
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=<STATE_DIRECTORY>

[Install]
WantedBy=multi-user.target
```

### Startup, health, stop, and restart checks

```bash
# Enable and start
sudo systemctl daemon-reload
sudo systemctl enable --now ledge.service

# Readiness probe (returns HTTP 200 "ok")
curl --fail --silent https://<PUBLIC_HOST>/health

# Operator-only non-secret storage diagnostics (requires authenticated operator session)
# GET https://<PUBLIC_HOST>/admin/diagnostics
# Inspect: retention_lag_seconds, retention_alarm, wal_size_bytes,
#          checkpoint_lag_seconds, last_checkpoint_ok, freelist_pages,
#          free_disk_bytes, free_disk_percent, disk_guard_active,
#          wal_hard_cap_active, last_backup_ok, backup_age_seconds, backup_age_alarm

# Graceful stop (drains HTTP <=5s, stops retention/checkpoint loops, closes SQLite)
sudo systemctl stop ledge.service

# Restart and verify persistence
sudo systemctl restart ledge.service
curl --fail --silent https://<PUBLIC_HOST>/health
```

### Local loopback clean-install verification (synthetic)

To verify a freshly built binary in an isolated `0700` local directory (loopback
HTTP only; synthetic `read.token` and `write.token` are auto-generated with mode
`0600` inside `<STATE_DIRECTORY>`):

```bash
umask 077
mkdir -p <STATE_DIRECTORY> && chmod 0700 <STATE_DIRECTORY>
<RELEASE_OUTPUT_DIR>/ledge-<VERSION>-linux-amd64 \
  -state <STATE_DIRECTORY> \
  -listen 127.0.0.1:<PORT> &
LEDGE_PID=$!

# 1. Readiness check
curl --fail --silent http://127.0.0.1:<PORT>/health

# 2. Authenticate a local operator session and extract the session-bound CSRF token
COOKIE_JAR="<TEMP_DIR>/cookies.txt"
READ_TOK=$(cat <STATE_DIRECTORY>/read.token)
curl --fail --silent -c "$COOKIE_JAR" \
  -H "Origin: http://127.0.0.1:<PORT>" \
  --data-urlencode "token=$READ_TOK" \
  http://127.0.0.1:<PORT>/login
CSRF=$(curl --fail --silent -b "$COOKIE_JAR" http://127.0.0.1:<PORT>/investigate \
  | sed -n 's/.*name="csrf" value="\([0-9a-f]\{64\}\)".*/\1/p' | head -n 1)

# 3. Search historical logs (/investigate/search) and inspect one event (/investigate/detail)
curl --fail --silent -b "$COOKIE_JAR" \
  -H "Origin: http://127.0.0.1:<PORT>" -H "HX-Request: true" \
  --data-urlencode "csrf=$CSRF" --data-urlencode "preset=15m" \
  --data-urlencode "source=src_demo_api" --data-urlencode "severity=1" \
  --data-urlencode "term=<MARKER_TOKEN>" \
  http://127.0.0.1:<PORT>/investigate/search

curl --fail --silent -b "$COOKIE_JAR" \
  -H "Origin: http://127.0.0.1:<PORT>" -H "HX-Request: true" \
  --data-urlencode "csrf=$CSRF" --data-urlencode "preset=15m" \
  --data-urlencode "source=src_demo_api" --data-urlencode "severity=1" \
  --data-urlencode "id=<INGEST_ID>" \
  http://127.0.0.1:<PORT>/investigate/detail

# 4. Start Live tail, emit a new event, and poll /investigate/live
curl --fail --silent -D "<TEMP_DIR>/live_start.hdr" -b "$COOKIE_JAR" \
  -H "Origin: http://127.0.0.1:<PORT>" -H "HX-Request: true" \
  --data-urlencode "csrf=$CSRF" --data-urlencode "intent=start" \
  --data-urlencode "client=dryrunclient1" --data-urlencode "live_gen=1" \
  --data-urlencode "source=src_demo_api" --data-urlencode "severity=1" \
  http://127.0.0.1:<PORT>/investigate/live
# (Extract X-Live-Cursor-Received, X-Live-Cursor-Id, X-Live-As-Of from live_start.hdr,
#  emit a new event, wait >=250ms, then POST intent=poll with those cursor fields.)

# 5. Graceful stop and restart to prove persistence across process restarts
kill -TERM "$LEDGE_PID" && wait "$LEDGE_PID"
<RELEASE_OUTPUT_DIR>/ledge-<VERSION>-linux-amd64 \
  -state <STATE_DIRECTORY> \
  -listen 127.0.0.1:<PORT> &
LEDGE_PID=$!
```

## 5. Retention, checkpoint pressure, and disk guard behavior

- **7-day retention**: Search, Detail, and Live immediately exclude rows whose
  `received_at` is older than 7 days (UTC minute cutoff), even if background
  deletion lags. Every minute, the retention worker deletes `<=1,000` expired
  log rows per bounded writer transaction using `idx_logs_retention` (removing
  FTS5 entries transactionally via `logs_ad`) and separately deletes expired
  `receipts` (`replay_until <= now` and age `>=48h`). `metadata.watermark` and
  `metadata.receipt_hi` are **never** reset even if all log rows are deleted.
- **Retention lag backpressure**: If remaining expired logs lag more than `10m`
  past cutoff (`retention_alarm=true`), ingest endpoints return HTTP `503`
  (`storage_unavailable`) with `Retry-After: 5` until retention catches up.
- **Checkpoints and reader-gap pauses**: Active `PASSIVE` checkpoints run after
  write bursts and every `5s` while active (`wal_autocheckpoint=1000` remains
  as fallback). At `64 MiB` WAL or `30s` checkpoint lag, new reader admission
  pauses briefly (`<=1s`), over-deadline readers are canceled, and a coordinated
  bounded `TRUNCATE`/`PASSIVE` checkpoint runs. Busy or incomplete checkpoints
  set `last_checkpoint_ok=false` and are never masked as success.
- **Disk guard & WAL hard cap**: When free space drops below `20%` OR
  `-disk-reserve-bytes` (whichever is more protective), or WAL reaches `256 MiB`,
  ingest returns HTTP `503` (`storage_unavailable`) with `Retry-After: 5`.
  Existing logs are **never silently deleted early**; read queries remain
  available while safe.
- **Page reclaim and FTS maintenance**: `auto_vacuum=INCREMENTAL` is enabled at
  initialization. Incremental vacuum (`<=256` pages) and FTS5 merges (`64`
  pages) run only in bounded maintenance slots—never full live `VACUUM`.
  Retention does not guarantee forensic erasure from freed pages, WAL, or
  existing snapshots; rely on pre-transmission redaction and 7-day backup expiry.

## 6. Hourly encrypted online backup

Provision a 32-byte operator key outside version control (store an offline copy
in your secret manager / key custody system):

```bash
umask 0077
openssl rand -hex 32 | sudo tee <BACKUP_KEY_FILE> >/dev/null
sudo chown <SERVICE_USER>:<SERVICE_USER> <BACKUP_KEY_FILE>
sudo chmod 0600 <BACKUP_KEY_FILE>
```

Run an online backup safely **while `ledge.service` is running** (uses a
dedicated read-only SQLite Online Backup API connection, capped at 1 concurrent
backup, bounded retries, 5-minute timeout, offline `integrity_check` +
`foreign_key_check` + FTS5 external-content `integrity-check` rank=1 + sentinel
counts + AES-256-GCM encryption + atomic `fsync`+rename publication):

```bash
sudo -u <SERVICE_USER> <INSTALL_BIN_DIR>/ledge backup \
  -state <STATE_DIRECTORY> \
  -dest <BACKUP_DIRECTORY> \
  -key-file <BACKUP_KEY_FILE> \
  -timeout 5m
```

If a backup fails or times out, temporary staging files are removed, the last
verified snapshot remains intact, and the command exits non-zero.

### Example hourly `systemd` backup service and timer

`/etc/systemd/system/ledge-backup.service`:

```ini
[Unit]
Description=Ledge Encrypted Online Backup
After=ledge.service

[Service]
Type=oneshot
User=<SERVICE_USER>
Group=<SERVICE_USER>
ExecStart=<INSTALL_BIN_DIR>/ledge backup \
  -state <STATE_DIRECTORY> \
  -dest <BACKUP_DIRECTORY> \
  -key-file <BACKUP_KEY_FILE> \
  -timeout 5m
UMask=0077
```

`/etc/systemd/system/ledge-backup.timer`:

```ini
[Unit]
Description=Hourly Ledge Encrypted Online Backup

[Timer]
OnCalendar=hourly
RandomizedDelaySec=120
Persistent=true

[Install]
WantedBy=timers.target
```

Copy published `*.enc` and `*.manifest.json` files off-host using your operator
backup transport, and expire off-host encrypted snapshots after **7 days** so
deleted logs do not persist indefinitely.

> [!NOTE]
> Provisional recovery targets (measured, not guaranteed): hourly schedule,
> backup completion `<=5m`, maximum tolerated age of verified off-host snapshot
> capture start `<=2h`, intended RPO `<=2h` and RTO `<=60m`. No point-in-time
> recovery or continuous WAL archiving exists in v1. Recovery is **unready**
> until an operator-managed off-host destination is configured and verified.

## 7. Isolated restore procedure

Always restore into a **new, empty `0700` directory** while the service is
stopped. `ledge restore` refuses to write into any directory containing an
existing `*.db`, `*-wal`, `*-shm`, or `*.lock` file.

```bash
# 1. Stop the running service before promoting any restored state
sudo systemctl stop ledge.service

# 2. Fetch the verified encrypted snapshot (.enc) and .manifest.json from off-host
#    storage into a private 0700 directory, then run isolated restore:
sudo -u <SERVICE_USER> <INSTALL_BIN_DIR>/ledge restore \
  -manifest <BACKUP_DIRECTORY>/<SNAPSHOT_NAME>.manifest.json \
  -target-state <RESTORE_STATE_DIRECTORY> \
  -key-file <BACKUP_KEY_FILE>
```

`ledge restore` performs all of the following before succeeding:
1. Verifies ciphertext SHA-256, decrypts AES-256-GCM with manifest metadata AAD,
   and verifies plaintext SHA-256.
2. Initializes and verifies expected SQLite PRAGMAs (`WAL`, `FULL`,
   `foreign_keys=ON`, `auto_vacuum=INCREMENTAL`, `query_only=1` on readers) and
   SQLite version/FTS5/JSON probes.
3. Verifies `PRAGMA integrity_check`, `PRAGMA foreign_key_check`, and FTS5
   external-content `integrity-check` (`rank=1`).
4. Compares restored sentinel counts (`logs`, `receipts`, `watermark`,
   `sources`, `memberships`) against the manifest.
5. Rotates `metadata.cursor_epoch` so all pre-restore search cursors are
   explicitly invalidated.
6. Runs a clean checkpoint and enforces `0600` permissions.

### Deliberate promotion and rollback preservation

```bash
# 3. Preserve the prior state directory for rollback (never overwrite in place)
sudo mv <STATE_DIRECTORY> <STATE_DIRECTORY>.pre-restore.<UTC_STAMP>
sudo mv <RESTORE_STATE_DIRECTORY> <STATE_DIRECTORY>

# 4. Start service and verify /health and /admin/diagnostics
sudo systemctl start ledge.service
curl --fail --silent https://<PUBLIC_HOST>/health
```

If recovery followed a host compromise or credential exposure, rotate OIDC
client secrets, source ingest tokens (via `/admin/sources`), and revoke active
sessions rather than reusing prior credentials.

## 8. Upgrades, schema migrations, and rollback boundaries

Ledge displays the running release version next to the logo in the authenticated
topbar and provides an operator-only **Admin → Updates** (`/admin/updates`)
panel for checking GitHub Releases and triggering verified in-place upgrades.

### In-place upgrades via Admin → Updates (`systemd.path`)

When installed with `scripts/install.sh`, `ledge.service` keeps
`NoNewPrivileges=true` and `ProtectSystem=strict`, and delegates privileged
binary replacement to a root-owned `systemd.path` watcher:

- **Background checks**: Release builds check `https://github.com/getledge/ledge/releases/latest`
  shortly after startup and every 6 hours (User-Agent `ledge-update`, no host or
  instance telemetry), caching verified metadata in `<STATE_DIRECTORY>/update.json`
  (`0600`). Development (`dev`) builds and `off` mode skip all outbound requests.
- **Policies**: Operators choose **Ask me** (`prompt`, default), **Install updates
  automatically** (`auto`), or **Don't check** (`off`) in `/admin/updates`
  (or pin it via `-update-mode` / `LEDGE_UPDATE_MODE`).
- **Safe apply flow**: Clicking **Update now** writes `<STATE_DIRECTORY>/update.request`,
  triggering `ledge-update.path` → `ledge-update.service` → `/usr/local/sbin/ledge-update`
  (which ignores all arguments and runs `ledge update apply`). The root helper:
  1. Removes `update.request` under an exclusive lock (`/run/ledge-update.lock`).
  2. Re-fetches the latest release, verifies `SHA256SUMS`, checks free disk space,
     runs `ldd`, and verifies `<candidate> version` (`cgo_enabled`, `fts5_enabled`,
     `json_enabled`, and expected version).
  3. Runs a pre-upgrade encrypted online backup (`pre-upgrade-<UTC_STAMP>`) when
     `<BACKUP_KEY_FILE>` is present; aborts before stopping the service on failure.
  4. Saves the previous binary at `<INSTALL_BIN>.prev`, stops `ledge.service`,
     atomically replaces `<INSTALL_BIN>`, starts `ledge.service`, and polls `/health`.
  5. Automatically restores `<INSTALL_BIN>.prev` and restarts `ledge.service` if
     startup or `/health` verification fails, recording the result in
     `<STATE_DIRECTORY>/update-status.json`.

Ledge tracks schema versions via `PRAGMA user_version` and fails closed on
startup if a database has a newer `user_version` than the binary supports.
Destructive in-place downgrades are **not supported**.

### Manual safe upgrade procedure

1. **Preflight verified backup** while the current version is healthy:
   ```bash
   sudo -u <SERVICE_USER> <INSTALL_BIN_DIR>/ledge backup \
     -state <STATE_DIRECTORY> \
     -dest <BACKUP_DIRECTORY> \
     -key-file <BACKUP_KEY_FILE> \
     -name pre-upgrade-<UTC_STAMP>
   ```
2. **Verify the new binary** checksum and target compatibility (`linux/amd64`,
   glibc runtime, bundled SQLite `3.54.1` with FTS5/JSON).
3. **Stop service**, install the new binary, and start service:
   ```bash
   sudo systemctl stop ledge.service
   sudo install -m 0755 <NEW_BINARY_PATH> <INSTALL_BIN_DIR>/ledge
   sudo systemctl start ledge.service
   ```
4. **Validate health** (`/health`, `/admin/diagnostics`, search, and Live).

### Stopped-service rollback

- **Same `user_version` (patch/additive upgrade without breaking schema)**:
  Stop service, restore the previous binary, and start service.
- **After a `user_version` bump**: Stop service, restore the previous binary,
  restore the verified `pre-upgrade-<UTC_STAMP>` encrypted backup into a clean
  `<RESTORE_STATE_DIRECTORY>` via `ledge restore`, move the upgraded state
  directory aside, promote `<RESTORE_STATE_DIRECTORY>`, and start the previous
  binary. Any events ingested after the pre-upgrade snapshot are outside that
  snapshot's RPO boundary.

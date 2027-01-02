# Ledge

**Ledge** is a self-hosted structured log investigation and error-tracking platform in a single Go binary backed by SQLite (`github.com/getledge/ledge`).

It is built for small-to-medium single-node deployments that want fast full-text and structured-attribute search, live tailing, trace correlation, grouped error triage, and headless CLI/API access without operating a distributed search cluster.

**Core stack:** Go, bundled SQLite `3.54.1` (`WAL`, `synchronous=FULL`, FTS5, JSON1), server-rendered `html/template`, and self-hosted htmx 2.x. Logs and error tracking only — no metrics platform, billing, or public signup.

![Ledge Investigation UI showing the severity volume histogram, structured log table with trace correlation, FTS5 and attribute filters, and saved views](docs/assets/ledge-ui.png)

---

## Product Highlights

- **Log Investigation UI (`/investigate`)**: Always-live dense log table with automatic real-time refresh (plus Pause/Resume and automatic pause on scroll, detail view, or historical time windows), unified query bar (`level:ERROR http.status>=500 -health "timeout"`), positive and excluded FTS5 phrase search, exact/multi-severity band filters, typed attribute predicates (`eq`, `neq`, `gt`, `gte`, `lt`, `lte`, `prefix`, `contains`, `exists`, `missing`), one-click attribute filter/exclude, 24-bucket severity volume histogram, surrounding-log context, bounded exports, saved views, and keyboard navigation.
- **Error Tracking & Triage (`/errors`)**: Automatic deterministic error grouping inside the ingest transaction (`ERROR`/`FATAL` events or `exception.*` / `error.*` attributes), volatile token normalization (`<TS>`, `<UUID>`, `<IP>`, `<HEX>`, `<NUM>`), stack-trace inspection, `open` / `resolved` / `ignored` triage, automatic regression reopening (`resolved -> open`), and one-click navigation to correlated logs.
- **Error & Saved-View Webhook Alerts (`/alerts`)**: Non-blocking post-commit webhooks for new/regressed error issues and scheduled saved-view threshold/absence rules with `json`/`slack`/`discord` payloads, write-only HMAC-SHA256 signing, per-key cooldowns, and strict SSRF protection ([docs/ALERTS.md](docs/ALERTS.md)).
- **End-to-End Trace Correlation**: Indexes W3C `trace_id` and `span_id` across ingest, search, error issues, CLI, and UI.
- **Three Ways to Ingest Logs**:
  - **Vendor-neutral shipper (`ledge ship`)**: Tails `systemd-journald` units (`--unit`) or `--stdin` using the lightweight v1 JSON log contract below (with plain-text fallback), atomic `__CURSOR` checkpointing, redaction, and idempotent retries — zero dependencies added to your application.
  - **Zero-dependency Go SDK (`getledge.dev/sdk`)**: Pure standard-library client (`CGO_ENABLED=0`, no external dependencies) that bridges `log/slog` and stdlib `log`, wraps HTTP handlers with W3C `traceparent` + panic/`5xx` capture, and runs as a safe no-op when unconfigured.
  - **Scoped OTLP Logs (`POST /v1/logs`)**: Verified OpenTelemetry Go logs-only subset ([docs/OTLP.md](docs/OTLP.md)).
- **Headless CLI, Built-in MCP Server (`POST /mcp` & `ledge mcp`) & JSON Read API (`/api/v1/*`)**: `ledge query`, `tail`, `detail`, `context`, `sources`, `views`, `diagnostics`, `errors`, and `mcp` (read-only stdio MCP server + remote Streamable HTTP `POST /mcp` endpoint for AI assistants, with opt-in triage) with deterministic exit codes (`--fail-on-match` for CI gates, `compact`/`jsonl`/`json` output for scripts and AI agents), backed by scoped read-only API tokens (`read` and `operator_read`).
- **Single-Node Security & Operations**:
  - Built-in two-step owner sign-in (Argon2id password + WebAuthn passkey 2FA via `-owner-auth` / `ledge setup-owner`) **or** OIDC (`-oidc-*`) with workspace RBAC (`reader` / `operator`).
  - Direct TLS 1.2+ or loopback reverse-proxy TLS mode (`-trust-tls-proxy`).
  - Strict separation of write source tokens and read API tokens, CSRF + `Origin` checks, recursive pre-transmission redaction, 7-day background retention, disk-space ingest guard, and encrypted online backups (`ledge backup` / `ledge restore`).

---

## How Ledge Works

```text
  Apps (JSON stdout/journald) ──▶ ledge ship ──┐
  Go services (ledge/sdk)     ─────────────────┼──▶ POST /api/v1/batches (Bearer source write token)
  OTel Go logs                ──▶ POST /v1/logs┘           │
                                                           ▼
                                          HTTP admission cap (64 in-flight)
                                                           │
                                                           ▼
                                       Single-writer queue (64 jobs / 16 MiB)
                                                           │
                                                           ▼
                                      SQLite WAL (synchronous=FULL, 48h receipts,
                                        FTS5 index, error issue fingerprinting)
                                                           │
                                                           ▼
                                      4-conn query-only reader pool (100k VM steps,
                                                 signed keyset cursors)
                                                           │
                                   ┌───────────────────────┴───────────────────────┐
                                   ▼                                               ▼
                     Web UI (/investigate, /errors)                 Headless JSON API (/api/v1/*)
                                                                       & CLI (ledge query/tail/errors)
```

- **Durable writes with idempotent retries**: Every batch carries a client-generated UUIDv4 `batch_id`. Ledge commits the batch and its receipt in one SQLite `WAL` (`synchronous=FULL`) transaction and deduplicates replays for 48 hours, so network retries after an ambiguous timeout never create duplicate rows.
- **Isolated read concurrency**: Historical queries, live polling, exports, and CLI requests run on a bounded 4-connection query-only SQLite reader pool with a 100k SQLite VM-step budget and HMAC-signed keyset cursors, without blocking the writer queue.
- **Intentionally single-node SQLite**: SQLite keeps operations simple for low-volume single-node deployments. PostgreSQL is not implemented speculatively and would only be evaluated after measured load triggers a documented architecture review (see [docs/READINESS.md](docs/READINESS.md)).

---

## Lightweight Structured JSON Log Line Contract (v1)

Services that want to stay completely decoupled from Ledge can simply emit **one UTF-8 JSON object per line** to `stdout`/`stderr` (captured by `systemd-journald` or piped to `ledge ship --stdin`). The contract directly matches Go's `slog.NewJSONHandler` output and works from any language.

### Example Log Line

```json
{"time":"2026-06-15T12:00:01.123456Z","level":"ERROR","msg":"order save failed","trace_id":"0123456789abcdef0123456789abcdef","span_id":"0123456789abcdef","http.method":"POST","http.status":500,"attempt":2,"latency_ms":14.5,"exception.type":"*sqlite.Error","exception.message":"database is locked","exception.stacktrace":"goroutine 1:\nmain.saveOrder(order.go:88)"}
```

### Field Mapping

| JSON Key | Behavior in `ledge ship` (NATIVE-V1 Mapping) |
| --- | --- |
| `time` | RFC3339 / RFC3339Nano UTC timestamp, truncated to microseconds. If absent, invalid, or outside Ledge's admission window (`-7d` to `+5m`), falls back to journald `__REALTIME_TIMESTAMP` (when in window) or current UTC; out-of-window events without a valid fallback are dropped cleanly so one stale line never rejects a batch. |
| `level` | `TRACE`, `DEBUG`, `INFO`, `WARN`/`WARNING`, `ERROR`/`ERR`, `FATAL`, plus Go `slog` offset syntax (`ERROR+4` → `FATAL`, `DEBUG-4` → `TRACE`). Maps to `(severity_number, severity_text)`: `TRACE=1`, `DEBUG=5`, `INFO=9`, `WARN=13`, `ERROR=17`, `FATAL=21`. Absent levels fall back to journald `PRIORITY` or `INFO`. |
| `msg` (or `message`) | Mapped to NATIVE-V1 `message`, scrubbed of configured secrets, coerced to valid UTF-8, and truncated to `16 KiB`. |
| `trace_id` | Valid 32-character lowercase non-zero hex is promoted to top-level `trace_id` and removed from `attributes`. |
| `span_id` | Valid 16-character lowercase non-zero hex is promoted to top-level `span_id` **only when a valid `trace_id` is also present**; otherwise left out of top-level fields. |
| `exception.*` / `error.*` | Flat dotted keys (`exception.type`, `exception.message`, `exception.stacktrace`, `error.type`, `error.message`, `error.stack`) are preserved intact and prioritized during attribute capping so Ledge `/errors` extracts stack traces and groups issues automatically. |
| All other keys | Mapped to NATIVE-V1 `attributes`, preserving nested objects, arrays, booleans, nulls, `int64` integers, and finite `float64` reals (`1.0` stays real; `NaN`/`Inf`/underflow omitted). In `--unit` mode, compact `attributes.systemd` (`unit`, `pid`) is attached without overwriting an existing `systemd` key. |

**Plain-text fallback:** Non-JSON lines (such as Go `panic:` traces or legacy stdout logs) are still shipped with `attributes.format = "text"`, journald `PRIORITY` mapped to severity and escalated upward on `panic:`/`fatal`, `error`/`failed`, or `warn`.

### Pre-Transmission Redaction & Bounds

Before any event leaves the host via `ledge ship` (or `getledge.dev/sdk`):

- **Sensitive keys dropped recursively** at every nesting depth when a key name contains (case-insensitive): `password`, `secret`, `token`, `authorization`, `cookie`, `header`, `body`, or `credential`.
- **Literal secret scrubbing**: The source write token and any `--extra-secret` literals are replaced with `[REDACTED]` across `message`, attribute keys, and string values (including inside arrays).
- **Reserved root keys**: Root attribute keys matching `workspace_id`, `source_id`, `received_at`, `ingest_id`, `service`, or `environment` are prefixed with `attr_` (nested keys remain untouched).
- **NATIVE-V1 bounds**: `<= 128` recursive object members, container nesting depth `<= 8`, array length `<= 128`, key `<= 128` bytes, string value `<= 8 KiB`, `message <= 16 KiB`, serialized event `<= 32 KiB` (oversized lines `> 256 KiB` and events still `> 32 KiB` after truncation are dropped with counted diagnostics).

See [docs/SHIPPER.md](docs/SHIPPER.md) for the complete shipper specification, CLI flags, retry/cursor guarantees, and a hardened `systemd` unit example, and [docs/INTEGRATIONS.md](docs/INTEGRATIONS.md) for copy-pasteable Node.js/TypeScript, Python, Rust, Ruby/Rails, and PHP recipes.

---

## Quick Start

### 1. Install a Server (`linux/amd64` VPS + Caddy Auto-HTTPS)

Prebuilt, SHA-256 verified server and portable CLI binaries are published via GitHub Releases (`.github/workflows/release.yml`, automatically on merges to `main` and on `v*` tags), so target hosts do not need Go or `gcc`:

```bash
# Interactive server install (prompts for domain or public IP cert + owner username):
curl -fsSL https://getledge.dev/install.sh | sudo sh

# Non-interactive with a DNS domain (Caddy auto-HTTPS + WebAuthn passkey 2FA):
curl -fsSL https://getledge.dev/install.sh | sudo sh -s -- --domain <PUBLIC_HOST> --username admin --yes

# Non-interactive with a public IP cert (Caddy Let's Encrypt shortlived IP cert + TOTP 2FA):
curl -fsSL https://getledge.dev/install.sh | sudo sh -s -- --ip auto --username admin --yes
```

Or build reproducibly from source (`linux/amd64` only, `CGO_ENABLED=1`, `GOTOOLCHAIN=local`, build tags `fts5 sqlite_omit_load_extension`, native glibc dynamic linking):

```bash
# Reproducible versioned builds into an output directory outside the git repo:
scripts/build-release.sh v0.11.0 <RELEASE_OUTPUT_DIR>
scripts/build-cli-release.sh v0.11.0 <RELEASE_OUTPUT_DIR>

# Verify checksum, bundled SQLite 3.54.1 + FTS5 + JSON probe, and dynamic glibc links:
(cd <RELEASE_OUTPUT_DIR> && sha256sum -c SHA256SUMS)
<RELEASE_OUTPUT_DIR>/ledge-v0.11.0-linux-amd64 version
ldd <RELEASE_OUTPUT_DIR>/ledge-v0.11.0-linux-amd64
```

### 2. Run Locally (Loopback Dev Mode)

```bash
ledge serve -state /tmp/ledge-state -listen 127.0.0.1:8787
```

For production deployments with `-owner-auth` (password + passkey 2FA) or OIDC, reverse-proxy TLS (`-trust-tls-proxy`), `systemd` supervision, and hourly encrypted backups, see [docs/OPERATIONS.md](docs/OPERATIONS.md) and [docs/AUTH.md](docs/AUTH.md).

### 3. Ship Logs

**Option A — Vendor-neutral JSON logs via `ledge ship`:**

```bash
# Tail a systemd unit with atomic cursor checkpointing:
ledge ship \
  --url "https://<PUBLIC_HOST>" \
  --token-file /etc/ledge/ship-write.token \
  --unit demo-app.service \
  --cursor-file /var/lib/ledge-shipper/demo-app.cursor

# Or pipe newline-delimited JSON directly via stdin:
printf '%s\n' '{"level":"INFO","msg":"synthetic startup check","attempt":1}' | \
  ledge ship --url http://127.0.0.1:8787 --token-file /tmp/ledge-state/write.token --stdin
```

**Option B — Embedded zero-dependency Go SDK (`getledge.dev/sdk`):**

```go
ledgeClient, err := sdk.InitFromEnv("my-service")
if err != nil {
    log.Printf("ledge disabled: %v", err)
}
restore := ledgeClient.InstallDefault()
defer restore()
defer func() {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    _ = ledgeClient.Shutdown(ctx)
}()

handler := ledgeClient.WrapHTTP(myMux)
```

### 4. Install & Use the Remote CLI (Linux & macOS)

Install the prebuilt portable pure-Go CLI (`./cmd/ledge-cli`, zero Go/git needed on the target) or run the interactive configurator (`scripts/install-cli.sh` — see [docs/CLI.md](docs/CLI.md)):

```bash
# Quick prebuilt CLI install (Linux & macOS, amd64 & arm64):
curl -fsSL https://getledge.dev/install-cli.sh | sh

# Or interactive TUI wizard from a local checkout:
scripts/install-cli.sh

# Or non-interactive with flags/env vars:
printf '%s\n' '<API_READ_TOKEN>' | scripts/install-cli.sh --host '<PUBLIC_HOST>' --token-stdin

# Once configured (~/.config/ledge/cli.json + 0600 read.token):
ledge query --since 1h --severity ERROR --format compact
ledge tail  --source src_demo_api
ledge errors list --status open
```

---

## Documentation

### Product & Integration Guides
- [Journald & stdin log shipper (`ledge ship`) & v1 JSON contract](docs/SHIPPER.md)
- [Language & framework integration guides (Node.js/TS, Python, Rust, Ruby/Rails, PHP)](docs/INTEGRATIONS.md)
- [Zero-dependency Go SDK (`getledge.dev/sdk`)](sdk/README.md) & [internal slog SDK guide](docs/SDK.md) (`examples/slogservice`)
- [Headless CLI client (`ledge query`, `tail`, `detail`, `context`, `errors`, ...)](docs/CLI.md)
- [Built-in Read-Only MCP Server (`POST /mcp` & `ledge mcp`)](docs/MCP.md)
- [Headless JSON Read API (`v1`)](docs/API.md)
- [Error Tracking & Issue Grouping](docs/ERRORS.md)
- [Webhook Alerts (Error & Saved-View)](docs/ALERTS.md)
- [Scoped OpenTelemetry Go logs guide](docs/OTLP.md) (`examples/otlpservice`)

### Security & Operations
- [Identity, workspace scope, RBAC, and source lifecycle (Owner Auth / OIDC / TLS)](docs/AUTH.md)
- [Operations, reproducible builds, systemd supervision, backup, restore, and upgrades](docs/OPERATIONS.md)
- [SQLite/htmx readiness report & rollout boundaries](docs/READINESS.md)

### Architecture, Contracts & Design Records
- [Native v1 ingest contract](docs/contracts/NATIVE-V1.md) & [Security/public-content contract](docs/contracts/SECURITY-V1.md)
- [SQLite/target ADR](docs/adr/0001-sqlite-target.md) & [Investigation Flow](docs/ui/INVESTIGATION.md)
- [Product brief](docs/BRIEF.md), [implementation plan](docs/PLAN.md), [slices](docs/SLICES.md), and [consolidated audit plan](docs/AUDIT-PLAN.md)

<details>
<summary>Historical MVP Slice Evidence (Slices 00–11)</summary>

- [Slice 00 capability and review evidence](docs/evidence/SLICE00.md)
- [Slice 02 local run/test guide](docs/SLICE02.md) and [scope notes](docs/SLICE02-SCOPE.md)
- [Slice 03 slog SDK evidence](docs/evidence/SLICE03.md)
- [Slice 04 single-writer replay evidence](docs/evidence/SLICE04.md)
- [Slice 05 search and keyset cursor evidence](docs/evidence/SLICE05.md)
- [Slice 06 investigation UI evidence](docs/evidence/SLICE06.md)
- [Slice 07 Live polling evidence](docs/evidence/SLICE07.md)
- [Slice 08 identity, workspace scope, and source lifecycle evidence](docs/evidence/SLICE08.md)
- [Slice 09 scoped OTel Go logs evidence](docs/evidence/SLICE09.md)
- [Slice 10 retention, checkpoint, and online recovery evidence](docs/evidence/SLICE10.md)
- [Slice 11 readiness proof and clean-install dry-run evidence](docs/evidence/SLICE11.md)

</details>

---

## Operational & Public Repository Notes

- **Fail-closed schema guards**: A database written before the receipts schema or with a newer `PRAGMA user_version` than supported fails closed on startup rather than risking silent corruption.
- **Bounded concurrency**: The HTTP server admits at most 64 in-flight requests; the writer queue separately admits at most 64 jobs and 16 MiB (returning `503` when full). Searches run on the separate 4-connection query-only reader pool.
- **UI attribution**: The investigation workflow takes inspiration from Better Stack Telemetry while using original UI design and self-hosted assets.
- **Public repository safety**: All examples and test evidence in this repository are synthetic. Never commit real application configuration, credentials, environment files, database/WAL/SHM files, backup snapshots, or production log captures.

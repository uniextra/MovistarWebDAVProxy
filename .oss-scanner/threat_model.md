# Threat Model — Movistar / O2 Cloud WebDAV Proxy

## What this project does and where untrusted input enters
`MovistarWebDAVProxy` is a self-hosted Go proxy that exposes **Movistar Cloud / O2 Cloud** (Telefónica SAPI) as a standard **WebDAV** server (`:8080`, typically mapped to `:5050` on the host) together with a **WebUI management panel** (`:5000`) and a **Web Explorer / Virtual Gallery** (`:5050`).

Untrusted input enters through:
- **WebDAV endpoint (`internal/webdav/`):** HTTP/WebDAV methods (`PROPFIND`, `PUT`, `GET`, `HEAD`, `MKCOL`, `DELETE`, `MOVE`, `COPY`, `LOCK`, `UNLOCK`, `Range`), Basic and NTLMv2 authentication headers, XML request bodies, file paths, filenames, and query strings.
- **Web Explorer & Gallery (`internal/webdav/browser_ui.go`, `internal/webdav/gallery.go`):** Authenticated/shared-session browser requests, multipart/drag-and-drop uploads, media streaming requests, and path/search parameters.
- **WebUI control panel (`internal/webui/`):** Login forms, session cookies, CSRF/Origin headers, OAuth linking callbacks, account configuration forms, backup progress reporting (`POST /.nube-estado`), diagnostic endpoints, and real-time log/SSE streams.
- **Upstream responses (`internal/sapi/`, `internal/auth/`):** JSON/HTML responses, cookies, `Authorization` headers, redirects, and signed download URLs returned by Telefónica/Movistar/O2 SAPI and CloudFront.
- **Optional Web Mode (`internal/webclient/`):** Headless Chromium session management, remote login canvas (`/web-login/`, `/web-relogin/`), and cookie/session bridging (`WEB_SESSION=true`).
- **Persisted state (`internal/config/`, `internal/cache/`):** Encrypted/plaintext `.env` account token files (`TOKENS_DIR`), SQLite metadata database (`modernc.org/sqlite`), and environment variables.

## Components that matter most / least
- **Highest priority (in scope):**
  - `internal/webdav/` — WebDAV protocol handling, authentication (Basic/NTLMv2), path normalization/traversal prevention, XML parsing, Explorer & Gallery HTTP handlers, upload/download handling.
  - `internal/webui/` — Authentication, session management, CSRF protection, XSS prevention, log/config exposure, OAuth callback handling, brute-force protection.
  - `internal/config/` — Password hashing/verification, `TOKENS_ENCRYPTION_KEY` (AES-256-GCM) token storage, trusted proxy / IP handling, `.env` parsing.
  - `internal/auth/` — OAuth PKCE flow, token refresh, TLS transport, DNS cache.
  - `internal/sapi/` — Upstream API client, filename escaping (`toCloudName`/`fromCloudName`), signed URL handling, error parsing.
  - `internal/cache/` — SQLite queries, schema handling, metadata synchronization.
  - `internal/webclient/` — Web Mode browser automation, `/web-login/` & `/web-relogin/` handlers.
  - `cmd/server/` — Server startup, HTTP timeouts, graceful shutdown, healthcheck.
- **Lower priority / out of scope:**
  - `site/` — Static client-side GitHub Pages configuration generator (no backend, no credentials processed).
  - `docs/`, `README.md`, `CHANGELOG.md` — Documentation only.
  - `scratch/` — Local untracked workspace files (not part of the repository).

## How to exercise it
- **Compiled binary:** `/src/bin/movistar-proxy` (built from `./cmd/server`).
- **Tests:** Run offline inside `/src` with:
  ```bash
  go test ./cmd/... ./internal/...
  ```
  Core security-relevant suites include `internal/config`, `internal/auth`, `internal/webdav`, `internal/webui`, `internal/sapi`, `internal/cache`, and `internal/webclient`.

## How we rate severity
- **Critical:** Pre-authentication RCE, pre-auth arbitrary file read/write outside `TOKENS_DIR`/`WEBDAV_TMPDIR`, complete authentication bypass on WebDAV or WebUI when `REQUIRE_AUTH`/credentials are configured, or unauthenticated leakage of OAuth/session tokens (`account_*.env`).
- **High:** Post-auth path traversal/arbitrary file read/write, SSRF to internal networks via untrusted URLs/headers, SQL injection in `internal/cache`, command injection, NTLMv2/session/CSRF bypass allowing account takeover or destructive cloud operations, stored XSS in WebUI/Explorer.
- **Medium:** Reflected XSS, brute-force/rate-limit bypass via spoofed headers when `TRUSTED_PROXIES` is properly configured, credential exposure in logs, denial of service (memory exhaustion / panic / deadlock) triggered by malformed HTTP/WebDAV/XML input.
- **Low:** Missing defense-in-depth hardening headers, minor information disclosure, issues requiring an already privileged host user.

## Anything to leave alone
- **`internal/auth/tls_fingerprint.go` (`HelloO2Windows`):** The custom uTLS `ClientHello` (TLS 1.0–1.3, no ALPN) is intentionally pinned to match the official Windows desktop client required by CloudFront WAF; do not flag legacy TLS version support inside this specific outbound fingerprint as a server vulnerability.
- **`docker-entrypoint.sh` root fallback:** Dropping privileges to `app` (UID `10001`) with a fallback to root when host bind mounts block `chown` is intentional for Synology DSM compatibility.
- **Self-signed / plain HTTP on container ports `:5000` and `:8080`:** TLS termination is intentionally delegated to the user's reverse proxy (documented in `SECURITY.md`).

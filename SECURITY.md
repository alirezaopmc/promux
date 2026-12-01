# Security Policy

## Supported Versions

| Version | Supported          |
| ------- | ------------------ |
| 1.2.x   | :white_check_mark: |
| <= 1.1.x | :x:               |

## Security Model & Token Handling

Promux manages local OAuth credentials and Cloud Code Assist quota hot-swapping in Go with least-privilege filesystem controls:

- **Local Isolation**: Vaulted credentials, cache entries, state files, and lock files are stored under `~/.promux/tools/agy/` with `0700` directory permissions and `0600` file permissions (owner-only read/write on POSIX).
- **Profile Name Validation**: All vault operations strictly reject path traversal, separators (`/`, `\`), leading `-`/`.`, whitespace, and control characters.
- **Atomic Operations**: All state, cache, and token writes go through `internal/fsutil` using a `0600` temporary file in the target directory, `fsync`, and atomic `os.Rename`. Corrupt or unreadable `state.json` files fail loudly rather than resetting state.
- **Advisory Locking**: Vault and cache mutations are serialized via cross-platform advisory file locks (`syscall.Flock` with `O_NOFOLLOW` on POSIX, `LockFileEx` on Windows).
- **No Embedded OAuth Secrets**: Promux does not hardcode OAuth client credentials in source. Native HTTP token refresh requires `PROMUX_OAUTH_CLIENT_ID` and `PROMUX_OAUTH_CLIENT_SECRET` (or build-time `-ldflags` injection); otherwise Tier 1 fails fast and Promux falls back to headless `agy models` if available.

## Reporting a Vulnerability

If you discover a security vulnerability in Promux, please **do not report it via a public GitHub issue**.

Instead, report it privately via GitHub's [Security Advisories](https://github.com/alirezaopmc/promux/security/advisories) on this repository.

Please include:
- A description of the issue and potential impact
- Step-by-step instructions or proof-of-concept to reproduce the vulnerability
- Any proposed remediation or mitigation

You will receive an acknowledgment within 48 hours, followed by updates as the issue is investigated and patched.

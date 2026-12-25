# Spec Delta

## Purpose

Defines the private, read-only administrator inventory tool (`relay-manager.exe`) and Ed25519-authenticated discovery responder so the administrator can list active relay instances across the plant intranet without exposing discovery to colleagues or leaking credentials.

## ADDED Requirements

### Requirement: Ed25519-authenticated read-only relay status advertisement
`relay-server.exe` SHALL support an Ed25519 `admin_public_key` injected at build time (`-ldflags -X`) and overridable via `config.yaml`, disabling discovery automatically when no public key is set or `discovery_enabled: false`, and displaying discovery status on startup. When enabled, it SHALL verify `magic`, `version`, `timestamp` (±5m), unique `nonce`, and Ed25519 `signature`, apply response rate limiting, and return sanitized metadata omitting all secrets.

#### Scenario: Build-time injected public key enables discovery and config.yaml overrides it
- **WHEN** `relay-server.exe` is built with `-AdminPublicKey` and started (optionally with a different `admin_public_key` in `config.yaml`)
- **THEN** `relay-server.exe` prints that discovery is enabled on startup and verifies probes using the `config.yaml` key if present, or the build-time injected public key otherwise

#### Scenario: Valid Ed25519-signed probe returns sanitized metadata
- **WHEN** `relay-server.exe` has `discovery_enabled: true` and an active `admin_public_key` and receives a validly signed probe within ±5 minutes with an unseen nonce
- **THEN** it replies with hostname, LAN IP, operator name, entry port, uptime, laptop status, and active `target_ip`, omitting all secrets

#### Scenario: Invalid signature, replayed nonce, or clock skew receives no response
- **WHEN** `relay-server.exe` receives a probe with an invalid Ed25519 signature, a replayed nonce, or a timestamp outside ±5 minutes
- **THEN** it sends no network response, and if the failure is due to excessive clock skew it records a local log entry on Server A

#### Scenario: Missing public key or discovery_enabled false disables discovery
- **WHEN** `relay-server.exe` starts without any `admin_public_key` (neither injected nor in `config.yaml`) or with `discovery_enabled: false`
- **THEN** it prints that discovery is disabled, does not open the discovery UDP listener, and sends no discovery responses

### Requirement: Private relay-manager CLI with keygen and file-based private key
The system SHALL build a private standalone Go executable `relay-manager.exe` (excluded from the Orca plugin distribution) providing a `keygen` subcommand to generate an Ed25519 key pair and a scan mode reading the private key exclusively from `--key-file`. Private keys SHALL NEVER be compiled into any binary, committed to the repository, or included in `dist/share/`.

#### Scenario: Administrator generates Ed25519 key pair
- **WHEN** the administrator runs `relay-manager.exe keygen`
- **THEN** it outputs the Ed25519 public key for `relay-server.exe` configuration and writes the private key to the specified local key file

#### Scenario: Same-subnet broadcast and rate-limited targeted scan
- **WHEN** the administrator runs `relay-manager.exe --key-file <path>` (or adds `--cidr 10.10.2.0/24 --rate 50` / `--targets 10.10.2.15,10.10.2.42`)
- **THEN** it sends Ed25519-signed probes with `magic`, `version`, UTC `timestamp`, and random `nonce` respecting any configured rate limit and prints an aligned table of responding relays

#### Scenario: No active relays found
- **WHEN** `relay-manager.exe` receives zero responses before timeout
- **THEN** it prints a clear message stating no active relay servers were discovered and exits with code 0

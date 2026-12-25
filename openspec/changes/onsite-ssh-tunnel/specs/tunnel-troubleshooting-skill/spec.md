# Spec Delta

## Purpose

Defines a dedicated administrator-only tunnel troubleshooting skill (`wd-onsite-tunnel`) stored at `skills/wd-onsite-tunnel/` so the administrator troubleshooting Server B over the tunnel never accidentally queries Server A, verifies target identity across MySQL and SFTP, maintains strict read-only SQL rules, and performs explicitly confirmed SFTP uploads.

## ADDED Requirements

### Requirement: Admin-only tunnel skill leaving wd-onsite-readonly untouched
The system SHALL provide an administrator-only skill `wd-onsite-tunnel` at local `skills/wd-onsite-tunnel/` (description stating "隧道排查"), leaving `wd-onsite-readonly` untouched and excluding it from public Git commits (`/skills/`), `dist/share/`, and the Orca plugin. Skill files SHALL contain zero credentials; at runtime it SHALL read account credentials from the local `wd-onsite-readonly` guide while ignoring direct-link host/ports, stopping if that guide is missing.

#### Scenario: Skill files contain no secrets and stay excluded from Git and dist/share
- **WHEN** `skills/wd-onsite-tunnel/` is inspected, checked with `git check-ignore`, and `scripts/build.ps1` packages `dist/share/`
- **THEN** the skill files contain no passwords, tokens, or private keys, `/skills/` is ignored by Git, and `wd-onsite-tunnel` is excluded from `dist/share/` and the Orca plugin package

#### Scenario: Missing local wd-onsite-readonly guide halts execution
- **WHEN** `wd-onsite-tunnel` runs on a machine that does not have the local `wd-onsite-readonly` connection guide
- **THEN** the skill stops immediately and informs the administrator that the local connection guide is required

### Requirement: Strict tunnel state gating and mid-task change protection
`wd-onsite-tunnel` SHALL run only when `%USERPROFILE%\.ssh-tunnel\current-target.json` exists, is `online`, and has `updated_at` within `15s`, never falling back to direct-link IPs. It SHALL record initial `target_ip` (and `hostname` when MySQL is reachable) and re-check before every action; any `target_ip` or `hostname` change SHALL halt execution, discard changed-target data, void pending upload approvals, and require confirmation.

#### Scenario: Missing, offline, or expired state file halts execution
- **WHEN** `wd-onsite-tunnel` is invoked while `current-target.json` is missing, `status` is not `online`, or `updated_at` is older than `15s`
- **THEN** the skill stops immediately, notifies the administrator that no active tunnel is available, and refuses to connect to `192.168.5.107` or any other direct-link address

#### Scenario: Mid-task target_ip or hostname change stops and invalidates pending upload approval
- **WHEN** `target_ip` in `current-target.json` or `SELECT @@hostname` changes from the recorded Server B mid-task
- **THEN** the skill stops immediately, discards any data from the changed host, voids any unexecuted upload approval, and proceeds with the new Server B only after explicit user confirmation and re-recording of `target_ip` and `hostname`

### Requirement: Per-query MySQL hostname check and SFTP fallback when MySQL is unavailable
`wd-onsite-tunnel` SHALL run SFTP on `127.0.0.1:2222` using `HostKeyAlias=<target_ip>` and `%USERPROFILE%\.ssh-tunnel\known_hosts` (`accept-new` initially, stopping on key change). When MySQL (`127.0.0.1:13306`) is reachable, it SHALL run `SELECT @@hostname` in the same connection before every business query, enforce read-only SQL, and tag `[隧道排查 | <target_ip> | <hostname>]`. When MySQL is unreachable, SFTP log reading SHALL continue tagged `[隧道排查 | <target_ip> | 主机名未知]`.

#### Scenario: Same-connection hostname check guards every MySQL query
- **WHEN** MySQL is reachable and a business query executes on `127.0.0.1:13306`
- **THEN** the skill runs `SELECT @@hostname` in the same MySQL connection immediately before the business query, verifies it matches the recorded hostname, and tags the report `[隧道排查 | <target_ip> | <hostname>]`

#### Scenario: SFTP log inspection continues when MySQL is unreachable
- **WHEN** MySQL on `127.0.0.1:13306` cannot connect while SFTP on `127.0.0.1:2222` is reachable
- **THEN** the skill verifies Server B identity via `HostKeyAlias=<target_ip>` in `%USERPROFILE%\.ssh-tunnel\known_hosts`, reads authorized logs over SFTP, notes that the database could not be reached, and tags the conclusion `[隧道排查 | <target_ip> | 主机名未知]`

#### Scenario: Host key mismatch stops SFTP access
- **WHEN** SFTP to `127.0.0.1:2222` with `HostKeyAlias=<target_ip>` detects a changed host key in `%USERPROFILE%\.ssh-tunnel\known_hosts`
- **THEN** the skill stops immediately and alerts the administrator without bypassing host-key verification

### Requirement: Single-use confirmed SFTP upload with pre-transfer re-check
`wd-onsite-tunnel` SHALL allow SFTP uploads only after presenting `target_ip`, `hostname`, local file path, file size, remote destination path, and overwrite status and obtaining explicit single-use approval. Immediately after approval and before starting the transfer, it SHALL re-check `current-target.json` and `target_ip` (aborting if expired, offline, or changed). It SHALL prohibit deleting or renaming remote files and executing remote commands.

#### Scenario: Upload re-verifies state after approval and before transfer
- **WHEN** the administrator approves an upload after reviewing `target_ip`, `hostname`, local file, size, remote path, and overwrite status
- **THEN** the skill re-checks `current-target.json` and `target_ip` immediately before transferring, executes only that single upload if unchanged and online, and requires fresh confirmation for any subsequent upload

#### Scenario: Target change between approval and transfer aborts upload
- **WHEN** the administrator approves an upload for `10.10.2.88` and `target_ip` changes to `10.10.2.95` before transfer starts
- **THEN** the pre-transfer re-check detects the change, aborts the upload, voids the approval, and asks the administrator to confirm the new target

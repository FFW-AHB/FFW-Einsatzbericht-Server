# Server operations

## Prepare a host

Build the [server binary](../README.md#build-and-test) from the intended release and run it as a dedicated, unprivileged user. Provision a dedicated database on a durable PostgreSQL instance administered separately from the service. Give the application a dedicated database role with the privileges its startup migrations need on its own database and schema, not cluster superuser privileges. Use PostgreSQL TLS with certificate verification for a remote database.

For production, terminate HTTPS at a local reverse proxy and keep the Go listener on loopback. Set `FFW_ORIGIN` to the exact public origin clients use, such as `https://reports.example.org` (scheme, hostname and port if non-default, with no path or trailing slash). Plain HTTP is only for loopback development, e.g. `http://127.0.0.1:8080`. Do not expose the Go listener directly over the network. Rate-limit authentication and setup POSTs per client at the trusted proxy, including `/login`, `/login/otp`, `/setup` and `/account/totp/*`. The Go process keeps global and per-account attempt ceilings without trusting client-supplied forwarding headers or treating every proxied login as one client. Omit query parameters from access logs for invite requests at every layer, and do not capture invite request bodies, tokens, or full URLs in tracing or error reporting.

| Environment variable | Purpose |
| --- | --- |
| `FFW_DATABASE_URL` | PostgreSQL connection URL, including any required TLS settings. Treat it as a credential. |
| `FFW_ORIGIN` | Exact public origin used for origin checks and generated invite links. |
| `FFW_LISTEN` | Loopback IP and port; defaults to `127.0.0.1:8080`. |
| `FFW_TOTP_KEY_FILE` | Path to the stable key file containing 32 bytes encoded as Base64, required by `serve` even if no user has enabled TOTP. Recommended path: `/etc/ffw-einsatzbericht-server/totp.key`. |

Keep the operator-managed settings under `/etc/ffw-einsatzbericht-server`. With a locally managed systemd unit, for example, use a root-only (`0600`) `EnvironmentFile` and set `ExecStart` to the absolute path of the binary followed by `serve`. Give the service user read access to the key, not write access (for example `root:<service-group>` and `0640` on the key, with the directory traversable by the service group). Do not check either file into source control, put secrets on the command line, or run with shell tracing enabled. The CLI reads the environment; it does not load `/etc` automatically. Supply the intended environment securely when running maintenance commands, and verify which database they target.

### Generate the key once

On a new installation only, from a privileged shell with the built binary in the current directory and the protected configuration directory already in place:

```sh
(
  umask 077
  set -C
  ./ffw-einsatzbericht-server keygen > /etc/ffw-einsatzbericht-server/totp.key
)
```

`keygen` writes to standard output; `set -C` refuses to overwrite an existing regular file. Stop if the command fails. A failed generation can leave an empty file on a new installation; resolve that before starting the service. Set the service read permissions above and take a protected backup. **Do not generate a replacement on an existing installation.** Losing or replacing this key makes the stored TOTP secrets unreadable. Keep every instance using a given database on the same key.

## Migrate and invite the first administrator

`serve` applies pending, versioned PostgreSQL migrations at startup before serving. All pending migrations and their ledger entries are applied in one transaction. If that batch fails, it rolls back in full; only versions committed by earlier runs remain applied. The explicit `migrate` command runs the same batch without starting the listener. Investigate the first error rather than repeatedly restarting or modifying migration state by hand.

On an empty, prepared database, use the following with the configured environment. Replace the illustrative name, date of birth and username with those of the first administrator. Do not retain real member information in shell history or shared command logs.

```sh
./ffw-einsatzbericht-server migrate
./ffw-einsatzbericht-server bootstrap -first Demo -last Admin -birth 2000-01-01 -username demo-admin
./ffw-einsatzbericht-server serve
```

In production use the service manager instead of the foreground `serve` example. Send the bootstrap invitation privately to the intended administrator and have them set their password over the configured HTTPS origin. Treat the single-use invitation URL as a credential. Bootstrap is not an upgrade step. It can also create an emergency administrator if no administrator has a password configured; to recover an existing account, use `reinvite` instead.

## Recover account access and TOTP

Authenticator-app TOTP is opt-in and off for new accounts. Advise users to store the single-use recovery codes shown at enrollment in a safe place; they are not shown again. If a user loses the authenticator but still has their password, they can enter an unused recovery code at the second-factor prompt.

For a lost password or a replacement invitation, identify the workspace account using its member ID and username, verify the person's identity through your organization's recovery process, and issue a new invite from the operator CLI. Reinviting invalidates the old password, outstanding invite and sessions. Keep TOTP enabled unless the authenticator also needs to be reset and the user cannot recover with a saved code.

```sh
./ffw-einsatzbericht-server reinvite -id MEMBER_ID -username USERNAME
# Only if the account holder has lost access to the authenticator:
./ffw-einsatzbericht-server reinvite -id MEMBER_ID -username USERNAME -reset-totp
```

The reset clears TOTP and invalidates recovery codes for that account; the account holder can enroll again after accepting the new invitation. Do not treat `-reset-totp` as a substitute for identity verification. Keep the server and authenticators time-synchronized. If multiple enrolled users are suddenly unable to sign in, check time and the configured key before resetting accounts. If the key is lost, restore the original from a protected backup. Without it, existing authenticator secrets cannot be recovered; affected accounts must be reset individually and re-enrolled. Replacing the key is not a rotation mechanism.

## Back up and rehearse recovery

- Back up PostgreSQL (including migration history and account/member data), the environment configuration and the matching TOTP key. Retain the running release and locally managed unit/proxy configuration so you can restore the same version. Record the backup time and release together.
- Use encrypted, access-controlled storage; protect the database dump as personal data and hold the TOTP key in a separately access-controlled backup. Restrict access to both and do not paste dumps or secrets into support tickets. Use a protected PostgreSQL service/passfile or your database backup service rather than passing live credentials as command arguments.
- For a logical backup, use `pg_dump --format=custom` with a compatible PostgreSQL client. Check the archive with `pg_restore --list` and regularly restore into a separate empty database with the required database role and ownership. An archive listing alone is not a restore test. Verify with a matching binary and key, isolated from production traffic, including sign-in for a TOTP-enrolled test account. If using point-in-time recovery, test it as well.

## Upgrade and roll back

1. Read the release notes, check proposed migration and configuration changes, and rehearse the upgrade and restore on an isolated copy using the existing key. For production, schedule downtime and stop the service and other writers before taking the pre-upgrade backup. Preserve the old binary and unit revision.
2. Replace the binary and, if needed, the service unit. Reload the service manager if the unit changed. Keep `/etc/ffw-einsatzbericht-server` and its secrets, the same database and its data, and the same key. Run `migrate` with the new binary while the service is stopped if you want to check this step separately; otherwise `serve` runs it on startup. If migration fails, stay in maintenance mode and assess the committed schema versions.
3. Start the new service and verify successful startup, the public HTTPS endpoint, a normal sign-in and role-appropriate access; verify sign-in for an enrolled account. Reopen traffic only after these checks. Do not run first-admin bootstrap, re-seed accounts, or drop the database as part of an upgrade.
4. If rollback is needed, stop the service and preserve a separate copy of the failed/new state and relevant sanitized logs. Revert just the binary/unit only if the old version is known to support the current schema and configuration. Otherwise restore the pre-upgrade database backup into a separate empty database and restore the matching configuration and TOTP key as needed. Point the old binary at the recovered database, check startup and sign-in, and only then return it to service. A pre-upgrade restore omits writes made after that backup; assess any data loss and retain the current database for reconciliation. Downgrading the binary does not reverse migrations.

### Future Debian and APT delivery

A future package should replace only the server binary and its packaged systemd unit. Existing operator configuration and the persistent key under `/etc/ffw-einsatzbericht-server` must survive upgrade and reinstall; no package script should regenerate the key, seed or reset accounts, or drop the separately managed PostgreSQL database.

[KidControl](https://github.com/tseiman/KidControl) is the packaging reference: its [tag workflow](https://github.com/tseiman/KidControl/blob/main/.github/workflows/release.yml) checks package contents and tests the installation lifecycle on Debian Bookworm and Trixie, then publishes verified release assets and dispatches a central APT rebuild. Reuse the lifecycle and data-preservation tests, not KidControl's SQLite layout. For this server, test a real version-to-version upgrade and verify that configuration, the TOTP key and real PostgreSQL rows survive. No Debian package, maintainer scripts or APT publishing workflow are provided in this phase.

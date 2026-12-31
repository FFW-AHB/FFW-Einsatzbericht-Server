# FFW-Einsatzbericht Server

A Go server with a German-language web interface for FFW-Einsatzbericht account and member management. This is the server-only phase; this repository does not ship a desktop or mobile app update or client synchronization.

## Access and accounts

| Access level | App access | Web workspace | Administration |
| --- | --- | --- | --- |
| None | No | No | No |
| App | Yes | No | No |
| App + workspace | Yes | Yes | No |
| App + workspace + admin | Yes | Yes | Yes |

These are cumulative access levels, not independent permissions. Administrators manage members, including their date of birth. A member record is distinct from a login account. TOTP (authenticator-app codes) is optional per account and off by default.

## Build and test

Requires Go 1.25 or newer. The server requires PostgreSQL; CI tests against PostgreSQL 15.

```sh
go build -o ffw-einsatzbericht-server ./cmd/ffw-einsatzbericht-server
go test ./...
```

To include database integration tests locally, set `FFW_TEST_DATABASE_URL` to a **disposable test database**, never to a live installation or any database with data to keep. With the variable unset, PostgreSQL integration tests are skipped.

See the [operations guide](docs/OPERATIONS.md) for configuration, first-admin setup, TOTP recovery, backups, upgrades and rollback. Debian packaging and APT publication are not part of this phase.

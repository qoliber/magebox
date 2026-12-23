# Database Engines: Registry and PostgreSQL Support

Status: implemented for 2.4.0 · Issue: [#146](https://github.com/qoliber/magebox/issues/146)

## Summary

What MageBox knows about its database engines used to be copied by hand into many files. It now lives in one package, `internal/database`. PostgreSQL is the third engine on top of it, for Laravel projects.

## What was wrong before

MySQL and MariaDB branching appeared in 14 files. The version-to-port table alone was written out five times: `cmd/magebox/db.go`, `internal/docker/compose.go` (twice), `internal/project/env.go`, `cmd/magebox/check.go` and `cmd/magebox/new.go`. The copies had drifted apart:

| Where | Bug |
|---|---|
| `magebox check` | Checked every MariaDB version on port 33106 and MySQL 5.7 on 33080. Looked for a database named `cfg.Name` instead of `cfg.DatabaseName()`, so `my-store` was reported as missing `my_store`. Only ran the database check at all for MySQL projects. |
| `magebox status` | Did not show MariaDB. |
| `magebox expose` | Ran `mysql` directly, which MariaDB 11.0 and later images no longer ship. |
| `magebox start` | Created the database right after `docker compose up`, which fails while a container's first start is still initializing its data directory. |
| `magebox new --quick` | Took the MySQL version from the version registry but hard-coded port 33080. |
| `magebox init` | Wrote both `mysql` and `mariadb` when both had a global default. |
| `mysql: true` | Produced the image name `mysql:`. |
| Port tables | An unlisted version fell back to 33080 or 33106 and collided with another container. |

## Design

### Package `internal/database`

The package has no internal dependencies, so `config` and `docker` can both import it.

- **`Engine`** describes one server product: name, display name, `Family` (MySQL or PostgreSQL), the versions MageBox offers and tests, the default version, version validation, host, container and standard ports, the container spec (image, environment, data path, command, health check, custom config file), and the argument lists of its client commands: shell, import, dump, query, top and readiness check, plus the SQL to create, drop and look up a database.
- **`Instance`** is one engine at one version. It derives the compose service, container and volume names, runs commands in the container with `docker exec`, and offers `Query`, `DatabaseExists`, `CreateDatabase`, `DropDatabase`, `ResetDatabase` and `WaitReady`.
- **`config.Services.Database()`** returns the project's instance, or an error for two engines or an invalid version. Every consumer goes through it.

The docker package builds the compose service from the engine's container spec. It owns ports, volumes and networks, and decides which instance also gets the standard port.

`Family` keeps tools that only work with one engine family from showing up for the wrong one: phpMyAdmin, magerun2, Magento's `env.php`, `expose` and `innotop` belong to the MySQL family.

### Ports come from a formula

Every port MageBox ever used follows one formula, so the registry computes ports instead of listing them:

- **MySQL and MariaDB:** 33000 + major × 10 + minor (8.0 → 33080, 10.11 → 33111, 11.4 → 33114)
- **PostgreSQL:** 54300 + major (18 → 54318)

Every existing port stays where it was. A version MageBox does not list, such as MariaDB 11.8 or MySQL 9.1, works and gets its own port. The proposal had made unknown versions an error. That would have broken projects that already use such versions, which the old tables had served on the wrong port. Validation rejects only values that do not look like a version.

### Standard ports

The version of each engine in `default_services` is also published on the engine's standard port, as before: MySQL's default gets 3306; MariaDB's default gets 3306 only when no MySQL container runs at all. PostgreSQL's default gets 5432.

### Readiness

Each engine has a readiness check over TCP inside the container (`mysql -h 127.0.0.1 -e 'SELECT 1'`, `pg_isready -h 127.0.0.1`). The temporary server that initializes a new data directory only listens on the socket, so the check passes once the real server runs. `magebox start` waits for it, for at most two minutes, before creating the database.

### Configuration rules

- **At most one database engine per project.**
- **A database engine in `.magebox.local.yaml` replaces the project's.** Switching from MySQL to MariaDB locally does not need `mysql: false` as well.
- **PostgreSQL needs `type: laravel`.**
- **`init` writes one engine:** PostgreSQL for Laravel when it is the global default, otherwise MySQL, otherwise MariaDB.

## PostgreSQL

| Aspect | Choice |
|---|---|
| Image | `postgres:<major>` |
| Versions | 15–19, default 18. 13 and 14 are past end of life. |
| Credentials | `root` / `magebox`, the same as MySQL and MariaDB, through `POSTGRES_USER` and `POSTGRES_PASSWORD` |
| Data volume | Mounted at `/var/lib/postgresql` from 18 on (the image keeps `PGDATA` in `18/docker` below it), at `/var/lib/postgresql/data` before |
| Memory | `memory:` sets `shared_buffers` (`1g` → `1GB`) |
| Shell, import, export | `psql`, `psql -v ON_ERROR_STOP=1`, `pg_dump --no-owner --no-privileges`, over the container's trusted local socket |
| Drop | `DROP DATABASE ... WITH (FORCE)`, which ends open sessions as MySQL's drop does not wait for them |
| `db top` | `pg_stat_activity` with `\watch 2`, piped in, because psql refuses `\watch` from a second `-c` |
| PHP | `magebox start` installs `pdo_pgsql` for the project's PHP version when it is missing, or prints the command when there is no terminal or passwordless sudo |
| SQLite | Not an engine: there is no server to run. A Laravel project whose `.env` sets `DB_CONNECTION=sqlite` gets `pdo_sqlite` installed by `magebox start` the same way, and needs no database service |
| phpMyAdmin | Not supported. `phpmyadmin open` prints the connection details instead. |

## Verification

- **Unit tests** cover every existing port, the formula, names, binaries, command arguments, SQL quoting, container specs, validation, local overrides, standard-port ownership, compose output and `init`.
- **Against a running MageBox installation (read-only):** MySQL 8.0, MySQL 8.4 and MariaDB 10.6 resolved to their existing containers and ports.
- **Throwaway PostgreSQL 17 and 18 and MariaDB 11.4 containers**, generated by the new compose code: every `db` command run through the built binary.
- **On a freshly wiped PostgreSQL volume**, creating the database without waiting failed, which is the old `start` race. After `WaitReady` it succeeded.

## Not in scope

- PostgreSQL for Magento or WordPress, which neither supports.
- More than one database engine in one project. Use `compose_file` for a side database.
- A PostgreSQL web UI such as pgAdmin or Adminer.
- Honouring `services.<db>.port`. The field exists in `ServiceConfig`, but no database code reads it.
- Moving data between engines.

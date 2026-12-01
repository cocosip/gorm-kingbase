# gorm-kingbase development plan and progress

This document defines the development tasks derived from [design.md](design.md). The **Status** column
tracks progress directly; this file is the single source of truth for "what is done".

**Current progress: 17 / 38 completed, 0 in progress, 21 not started, 0 blocked. Next: M2, starting at
G30 (mode profiles for `oracle` and `mysql`).**

**M1 is closed.** `pg` mode is accepted against a live KingbaseES deployment — 2026-12-01, KingbaseES
V009R001C010, `server_version="12.1"`, `mode=pg`, `ModeVerified=true`, go-kingbase v0.1.1. Nine
integration tests pass with zero skips, `golangci-lint run --build-tags=integration ./...` reports
0 issues, and the offline suite is green. Live acceptance caught two defects that offline snapshots
could not: a `numeric` identity column is rejected by the server (SQLSTATE 22023), and GORM's generic
`MigrateColumn` mis-reads the driver's column metadata and emits invalid `ALTER TABLE` on every second
`AutoMigrate`. Both are fixed and covered by live tests.

The driver dependency is the published `github.com/cocosip/go-kingbase` **v0.1.1** (no `replace`).
Only the `pg` column of the feature matrix is verified; every other mode stays unclaimed until its own
integration task passes.

**Maintenance rules**:

- Set a task to `◐` when starting, `✅` only after its acceptance criteria are met, or `⚠️` when blocked,
  with a one-line reason in the row. Partially done work stays `◐` with the remaining work described.
- Whenever a status changes, update the progress summary, the next task, the phase overview, and the
  feature × mode matrix (§6).
- Edit task scope, dependencies, and acceptance criteria in place, and keep `design.md` in sync. Do not
  append work logs or change histories at the end.
- Documentation edits, temporary experiments, and driver-side tests never complete a task here.
- A `verify` cell in design.md §2.2 may only be resolved by an integration run in that mode; a unit test
  or a dry run cannot confirm server syntax.

**Status legend**: ☐ Not started | ◐ In progress | ✅ Completed | ⚠️ Blocked/on hold | — Not applicable

---

## 1. Phase overview

| Phase | Goal | Design sections | Status |
| --- | --- | --- | --- |
| M0 | Repository skeleton: module, docs, CI/CD, lint, gitignore | §3, §13 | ◐ |
| M1 | **Fully usable `pg` mode** (first usable release) | §4–§10 | ✅ |
| M2 | Usable `oracle` and `mysql` modes | §2, §6, §7, §8, §9 | ☐ |
| M3 | `sqlserver` mode, `MERGE` upsert, matrix runner, compatibility matrix, extension docs | §2, §6.6, §11, §12 | ☐ |

---

## 2. M0: repository skeleton

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G01 | Initialize module | `go.mod`: module `github.com/cocosip/gorm-kingbase`, `go 1.26.0`; `doc.go` package comment. The two dependency baselines (`gorm.io/gorm@v1.31.2`, `github.com/cocosip/go-kingbase@v0.1.0`, no `replace`) are recorded in design.md and pinned by G10, the first task that imports them — `go mod tidy` must stay clean at every commit | — | `go build ./...`, `go vet ./...` and `go mod tidy -diff` pass | ✅ |
| G02 | README skeleton | Purpose, supported modes, quick start matching design.md §4, documentation index, `sslmode` default warning | G01 | Review passes | ✅ |
| G03 | CI/CD skeleton | `.github/workflows/ci.yml` (matrix build + vet + tests, race/coverage, integration compile check, gofmt, `go mod tidy -diff`, actionlint, golangci-lint), `codeql.yml`, `release.yml`, `dependabot.yml`, `.golangci.yml`, `.gitignore`, `.gitattributes` (LF normalization) | G01 | Workflow files present and lint-clean; local equivalents (`gofmt -l`, `go mod tidy -diff`, `go test ./...`) pass | ✅ |
| G04 | Design and development documents | `docs/design.md`, `docs/development.md` in English, consistent cross-references | — | Review passes | ✅ |
| G05 | License file | Owner decision on the license; add `LICENSE` and the README statement | — | File present and referenced | ☐ |

---

## 3. M1: fully usable `pg` mode

### 3.1 Entry points and initialization

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G10 | Config and entry points | Fields from design.md §4; `Open`/`New` perform no networking; validate `DSN`/`DriverConfig`/`Conn` exclusivity; parse through `kingbase.ParseConfig`; clone `DriverConfig` instead of serializing it back; never relax driver validation | G01 | Unit tests: every input branch, no side effects, configuration errors surface from `Initialize`, caller config unmodified | ✅ |
| G11 | Mode resolution | Precedence `Config.Mode` > DSN/`DriverConfig` mode > driver default; concrete vs `ModeAuto`; record `mode` and `modeVerified`; reject `Conn` without a concrete mode; expose `Mode()`/`ModeVerified()`; modes without a profile fail closed | G10 | Unit tests: every profile selection, unimplemented modes rejected with the mode named, auto without a server report rejected, external pool without a mode rejected | ✅ |
| G12 | Metadata-driven initialize | Borrow one `*sql.Conn` from the internal pool, call `kingbase.ConnectionMetadata`; no dialect-issued `SELECT version()` for internal pools; map failures to `Initialize` errors; external pool path uses `ServerVersion` or one `SELECT version()`; `SkipInitializeWithVersion` affects recording only | G10, G11 | Unit tests: external path issues no version query when skipped; unknown version tolerated; internal metadata read is exercised live in G22 | ✅ |
| G13 | Initialize wiring and ownership | Register default callbacks with `CreateClauses = [INSERT, VALUES, ON_CONFLICT, RETURNING]` (omit `RETURNING` when `WithoutReturning`); install `NowFunc` precision only when the caller supplied none; install `NamingStrategy{IdentifierMaxLength: 63}` only when the caller supplied none; attach the pool last; close only owned pools on failure; implement `SavePointerDialectorInterface`; `db.DB()` works | G12 | Unit tests: `RETURNING` present/absent as configured, caller `NowFunc` and `NamingStrategy` untouched when set, identifier limit applied when unset, failed `gorm.Open` leaves no attached pool | ✅ |

### 3.2 Dialect behavior

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G14 | `QuoteTo` | Double quotes with `""` escaping, dotted segments, already-quoted segment passthrough (`"x"`, `` `x` ``, `[x]`); never uppercase | G10 | Unit tests: GORM snake_case names, embedded quotes, dotted and pre-quoted input, MySQL/SQLServer quote forms preserved | ✅ |
| G15 | `BindVarTo`, `DefaultValueOf`, `Explain` | `?` placeholders; `DEFAULT`; `logger.ExplainSQL`; generated SQL never emits `$n` or `:name` | G10 | Unit tests: `?` only in DryRun SQL, `DEFAULT` expression, explain renders values inline | ✅ |
| G16 | `DataTypeOf` (`pg` profile) | Table in design.md §7: bool/int/uint/float/string/time/bytes/custom; string sizing rules; `numeric(20,0)` for a plain uint64 and `bigint GENERATED BY DEFAULT AS IDENTITY` for an auto-increment key (a numeric identity column is rejected, SQLSTATE 22023); `DefaultDatetimePrecision`/`DisableDatetimePrecision`; `type:` tag passthrough | G10 | Snapshot tests for every row, sizing precedence, datetime precision on/off/default, identity DDL, custom tag passthrough, parsed-model check, and live DDL acceptance in G22 | ✅ |
| G17 | `ClauseBuilders` | Verify that GORM's default `ON CONFLICT`, `FOR` and `LIMIT` builders are already correct for `pg`, so no override is registered; mode fallbacks arrive with G33 | G13, G15 | DryRun snapshots of upsert insert/update/DoNothing, locking and pagination exercised through the callbacks | ✅ |
| G18 | Migrator (`pg`) | Embed `migrator.Migrator` and reuse its information_schema readers and `ALTER TABLE` forms; override the MySQL-shaped helpers (`CurrentDatabase`, `HasIndex`, `DropIndex`, `RenameIndex`, `GetIndexes`, `TableType`) and normalize the column view `MigrateColumn` compares, because the driver reports internal type names and byte widths | G13, G16 | Offline: generated DDL snapshots plus alias/base-type unit tests. Live: repeated and incremental `AutoMigrate` accepted in G22 | ✅ |
| G19 | Error translation | `errors.As(*kingbase.Error)`; `23505`→`ErrDuplicatedKey`, `23503`→`ErrForeignKeyViolated`; unmatched and non-driver errors unchanged; `UncertainError` returned as-is so it cannot invite a retry | G10 | Unit tests: matched, unmatched, wrapped, non-driver, nil, uncertain | ✅ |
| G20 | Version recording | `version.go`: record the raw startup version and release string from the driver metadata; `Mode()`/`ModeVerified()`/`ServerVersion()` accessors; no parser and no gate until a live acceptance needs one | G12 | Unit tests: startup version preferred, release fallback, empty input tolerated | ✅ |

### 3.3 Tests and documentation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G21 | Offline test suite | Unit + SQL snapshots for G10–G20 using a real offline configuration (external `Conn`, concrete `Mode`, `SkipInitializeWithVersion`) and a recording pool; failure paths through `gorm.Open`; no live database required | G10–G20 | `go test ./... -count=1` passes offline; no test requires a DSN | ✅ |
| G22 | `pg` integration tests | Build tag `integration`, `KINGBASE_PG_DSN`: CRUD, generated keys (single and batch), upsert, pagination, locking, savepoints, AutoMigrate and incremental DDL, type round-trips including the uint64 boundary and NUL bytes in `bytea`, error translation, concurrency; functions named `TestPg…` so `-run Pg` selects them | G13–G20 | **Live 2026-12-01: KingbaseES V009R001C010, `server_version` 12.1, `mode=pg`, `ModeVerified=true`, go-kingbase v0.1.1 — 9 pass, 0 fail, 0 skip.** Missing DSN is a skip, not a pass; a `-run` filter that matches nothing is not acceptance | ✅ |
| G23 | Usage documentation | README: DSN/`sslmode` default, mode selection and precedence, one mode per DB, quoting case behavior, `uint64`/decimal scanning, `WithoutReturning` limits, extension pointers | G21, G22 | Review passes; every claim backed by a passing test or acceptance record | ☐ |

---

## 4. M2: usable `oracle` and `mysql` modes

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G30 | Mode profiles | `modeProfile` table for all four modes; selection from the resolved mode; fail-closed `ErrUnsupportedFeature` for unverified features; error text names the mode | G11, G17 | Unit tests: profile selection, fail-closed paths, error messages | ☐ |
| G31 | `DataTypeOf` (`oracle`) | Table in design.md §7; `boolean` for Bool with a documented rationale; `NUMBER(p,0)` sizing; `VARCHAR2`/`CLOB`; `BLOB`/`RAW`; timestamp variants by tag; identity DDL | G16, G30 | Snapshot tests; live DDL acceptance in G38 | ☐ |
| G32 | `DataTypeOf` (`mysql`) | Table in design.md §7; `tinyint`/`int`/`bigint`; `datetime`/`timestamp`; `longtext`; `varbinary`/`blob`; `boolean` for Bool (MySQL `BIT` is not `bool`) | G16, G30 | Snapshot tests; live DDL acceptance in G39 | ☐ |
| G33 | Pagination and locking fallbacks | Per-mode `LIMIT`/`OFFSET` builder and `FOR` builder; `SHARE`→`UPDATE` in `oracle`; documented semantic change | G17, G30 | DryRun snapshots per mode; live acceptance in G38/G39 | ☐ |
| G34 | Upsert (`oracle`) | Confirm `ON CONFLICT` acceptance live; if rejected, disable upsert with `ErrUnsupportedFeature` until G51 `MERGE` lands | G17, G30 | Integration: insert/update/DoNothing and the documented rejection path | ☐ |
| G35 | Upsert (`mysql`) | Confirm `ON CONFLICT` live; fallback builder `ON DUPLICATE KEY UPDATE` with `excluded`→`VALUES(col)`; DoNothing form | G17, G30 | DryRun snapshots and live acceptance in G39 | ☐ |
| G36 | Migrator (`oracle`) | Catalog readers verified in Oracle mode (`information_schema` first, `pg_catalog` fallback); identity/default detection; feature flags per verified behavior | G18, G31 | Integration: full AutoMigrate and incremental DDL in Oracle mode | ☐ |
| G37 | Migrator (`mysql`) | Same for MySQL mode; index metadata path verified (`information_schema.statistics` fallback) | G18, G32 | Integration: full AutoMigrate and incremental DDL in MySQL mode | ☐ |
| G38 | `oracle` integration tests | `KINGBASE_ORACLE_DSN`: full CRUD/migrations/upsert/pagination/locking/types/errors; resolve every `verify` cell in design.md §2.2 and §7; functions named `TestOracle…` | G31, G33, G34, G36 | Live run recorded with version and counts; profile cells updated from evidence | ☐ |
| G39 | `mysql` integration tests | `KINGBASE_MYSQL_DSN`: same coverage; confirm the identifier-quoting behavior (double quotes accepted) and `RETURNING` support; functions named `TestMySQL…` | G32, G33, G35, G37 | Live run recorded with version and counts; profile cells updated from evidence | ☐ |
| G40 | Mode documentation | README/docs: mode matrix, differences from Oracle/MySQL conventions, mode-specific limitations and error codes | G38, G39 | Review passes; every claim backed by an acceptance record | ☐ |

---

## 5. M3: `sqlserver` mode and enhancements

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G50 | `DataTypeOf` (`sqlserver`) | Table in design.md §7; `bit` for Bool (driver-decoded), `nvarchar`, `varbinary`, `datetime`/`smalldatetime` boundaries | G30 | Snapshot tests; live DDL acceptance in G53 | ☐ |
| G51 | `MERGE` upsert | Custom Create callback for `oracle`/`sqlserver` profiles: build and execute `MERGE`, keep transaction/hook/association callbacks, populate keys where supported, reject unsupported conflict targets before DML | G34, G38 | SQL snapshots without duplicated prefixes; live insert/update/DoNothing; fail-closed rejections | ☐ |
| G52 | Migrator (`sqlserver`) | Catalog readers verified in SQLServer mode; feature flags per verified behavior | G18, G50 | Integration: full AutoMigrate and incremental DDL in SQLServer mode | ☐ |
| G53 | `sqlserver` integration tests | `KINGBASE_SQLSERVER_DSN`: full coverage as G38; functions named `TestSQLServer…` | G50, G51, G52 | Live run recorded with version and counts; profile cells updated from evidence | ☐ |
| G54 | Cross-mode matrix runner | `cmd/gorm-kbtest`: one binary, shared case list, per-mode DSNs, JSON report with pass/fail/skip/not-applicable | G22, G38, G39, G53 | Report produced for all four modes on one deployment; counts recorded here | ☐ |
| G55 | Compatibility matrix | `docs/compatibility.md`: feature × mode × KingbaseES/GORM/driver version × validation status, including upsert and `RETURNING` limits | G54 | Review passes; no `verify` cell left in design.md §2.2 | ☐ |
| G56 | Extension bridge | `options.go` `WithConn[T]`: reuse the current `*sql.Conn`, borrow from plain pools, reject transaction contexts; examples for COPY, cursors, listeners, `sql.Out` | G13 | Unit tests: borrow/return, reuse, transaction rejection, cancellation; examples compile | ☐ |
| G57 | Extension documentation | README/docs: COPY, cursor, listener, routine OUT, per-connection metadata, transaction boundaries | G56 | Review passes; examples compile and match driver signatures | ☐ |

---

## 6. Feature × mode matrix

`✅` = implemented and verified live in that mode · `◐` = implemented, live verification pending ·
`☐` = not implemented · `—` = not applicable to that mode.

| Feature | `pg` | `oracle` | `mysql` | `sqlserver` | Task |
| --- | --- | --- | --- | --- | --- |
| Connect + mode resolution | ✅ | ☐ | ☐ | ☐ | G11, G12 |
| Identifier quoting | ✅ | ☐ | ☐ | ☐ | G14 |
| Placeholders (`?`) | ✅ | ☐ | ☐ | ☐ | G15 |
| Data types | ✅ | ☐ | ☐ | ☐ | G16, G31, G32, G50 |
| Pagination | ✅ | ☐ | ☐ | ☐ | G17, G33 |
| Row locking | ✅ | ☐ | ☐ | ☐ | G17, G33 |
| Create + generated keys (`RETURNING`) | ✅ | ☐ | ☐ | ☐ | G13, G16 |
| Upsert (`ON CONFLICT`) | ✅ | ☐ | ☐ | ☐ | G17, G34, G35 |
| Upsert (`MERGE`) | — | ☐ | — | ☐ | G51 |
| Savepoints | ✅ | ☐ | ☐ | ☐ | G13 |
| AutoMigrate | ✅ | ☐ | ☐ | ☐ | G18, G36, G37, G52 |
| Error translation | ✅ | ☐ | ☐ | ☐ | G19 |
| Extension bridge (COPY/cursor/listener) | ☐ | ☐ | ☐ | ☐ | G56 |

---

## 7. Verification commands

Offline (no database, what CI runs):

```sh
go build ./...
go vet ./...
go test ./... -count=1
go test -tags=integration ./... -run '^$'   # compile the integration suite only
gofmt -l .
go mod tidy -diff
golangci-lint run --build-tags=integration ./...
```

Live acceptance (explicit, local; one DSN per mode):

```sh
KINGBASE_PG_DSN="host=127.0.0.1 port=54321 user=app password=secret dbname=app sslmode=disable compatibility_mode=pg" \
  go test -tags=integration ./tests/integration -run Pg -count=1

KINGBASE_ORACLE_DSN="... compatibility_mode=oracle"   go test -tags=integration ./tests/integration -run Oracle -count=1
KINGBASE_MYSQL_DSN="... compatibility_mode=mysql"     go test -tags=integration ./tests/integration -run MySQL -count=1
KINGBASE_SQLSERVER_DSN="... compatibility_mode=sqlserver" go test -tags=integration ./tests/integration -run SQLServer -count=1
```

A skipped run (missing DSN) never counts as acceptance. Each mode's tests carry the matching name prefix
(`TestPg`, `TestOracle`, `TestMySQL`, `TestSQLServer`); a `-run` filter that matches nothing exits 0 with
"no tests to run", so check the reported test count, not just the exit code. Record the server version
and the pass/fail/skip counts in the task row when completing an integration task.

---

> G05, G51–G57 are outside the M1/M2 delivery commitment; they complete the "all modes" claim and the
> documented extension surface.

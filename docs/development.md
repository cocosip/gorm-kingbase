# gorm-kingbase development plan and progress

This document defines the development tasks derived from [design.md](design.md). The **Status** column
tracks progress directly; this file is the single source of truth for "what is done".

**Current progress: 38 / 38 M-phase tasks completed. Post-M3 hardening G60–G74 is implemented;
G60–G68, G70, G73 and G74 are live-verified on 2026-12-15 against the TLS-enabled KingbaseES deployment
(go-kingbase v0.2.0), while G69/G71/G72 are offline-verified. The v0.3.0 release baseline G75
(go-kingbase v0.3.0, Go 1.27.0) is implemented and offline-verified; its live re-validation is pending.**

**M2 and most of M3 are closed.** All four compatibility modes (`pg`, `oracle`, `mysql`, `sqlserver`) are
implemented and accepted against the same live KingbaseES V009R001C010 deployment (`server_version` 12.1,
go-kingbase v0.1.2, 2026-12-03): 88 integration tests pass (22 cases × 4 modes, zero skips), the offline
suite is green, and `golangci-lint run --build-tags=integration ./...` reports 0 issues. Every mode's
type spellings, pagination, locking, upsert, generated keys, DDL and error translation are covered by
those tests; the evidence is recorded per mode in [compatibility.md](compatibility.md).

A pre-release review against the same deployment extended the suite with associations, the migrator
surface and index tags. It found four defects that are now fixed and covered: index tags were emitted
inline in `CREATE TABLE` (rejected by every mode), `GetTables` filtered on MySQL's `SELECT DATABASE()`,
a `type:` tag was ignored on relationship fields, and a `uint`/`uint64` foreign key did not match its
key's column type. Integer widths now keep one spelling per mode, which makes `gorm.Model`-shaped
associations migrate; a `uint64` above 2^63-1 is rejected by the server instead of being silently
truncated.

The release-readiness pass then added the cases the plan did not name: transactions, `PrepareStmt`,
`WithoutReturning`, has-one/belongs-to/many2many/polymorphic associations, integer and calendar
boundaries, exact decimals scanned into strings, identifier truncation, the two sizing options, the
query surface (batching, `FirstOrCreate`, aggregates), two-session locking with `NOWAIT`/`SKIP LOCKED`,
migration conflicts and quoting/`Explain` fuzz targets with benchmarks. Two live findings belong to
go-kingbase; both are fixed in **v0.1.2**, which is now the pinned baseline. Its timestamptz decoder used
to reject the year-10000 wall clock a UTC+8 session renders for the last instant of 9999, and its
`LastInsertId` capture used to exist only in `pg` mode so `WithoutReturning` could not recover a key
elsewhere. `Test*TypeBoundaries` now round-trips `9999-12-31T23:59:59.999999Z` and
`Test*WithoutReturning` asserts the captured key in every mode. A third gap, SQL Server mode's unreported
character length, is closed here instead: `Migrator.ColumnTypes` reads `pg_attribute.atttypmod` for
columns the driver leaves lengthless, so a `size:` change is applied in every mode, and reports the
mode's `nvarchar(max)` sentinel as unknown rather than as a 536,870,908-character width. The same
override closes a fourth gap the driver cannot: a `RowDescription` has no nullability, so
`ColumnTypes` reads `information_schema.columns.is_nullable` and `MigrateColumn` emits
`SET`/`DROP NOT NULL` itself — GORM's own branch spells `ALTER COLUMN … TYPE`, which changes no
constraint and is a syntax error with `NOT NULL` in three modes. `Test*MigrationConflicts` asserts both
directions and that a repeated `AutoMigrate` stays silent; `Test*WithoutReturning` now also pins that a
batch create without `RETURNING` fails closed instead of writing keyless rows.
A fifth gap turned up while testing the fourth: GORM's generic `AlterColumn` puts the full column
definition into `ALTER … TYPE`, so **any** model carrying a `default:` tag failed its second
`AutoMigrate` (`SQLSTATE 42601`) in all four modes, and so did a not-null column whose width changed.
`ColumnTypes` now reports the catalog default and the dialect's `AlterColumn` emits `TYPE`,
`SET`/`DROP DEFAULT`; `Test*MigrationConflicts` walks a default from `alice` to `bob` to none and pins
that a repeated run issues no `ALTER`, for a string, an `int` and a `bool`. The `bool` case exposed one
more mode quirk: SQL Server mode revalidates an existing default against the new type, so a `bit` column
carrying a boolean default rejects `ALTER COLUMN … TYPE bit`; the default is therefore cleared before
the type change. `Test*TypeBoundaries` also pins that the mode's `nvarchar(max)` sentinel stays
lengthless.

Live acceptance changed four planned decisions, each because the server contradicted an assumption:

- **`FOR SHARE` works in all four modes**, so the Oracle/SQL Server fallback to `FOR UPDATE` was removed
  instead of shipping a documented semantic change (G33).
- **`ON CONFLICT` works in all four modes**, so neither `ON DUPLICATE KEY UPDATE` nor a `MERGE` create
  callback is needed (G34, G35, G51). Both alternative forms are also accepted by the server, but
  GORM's own builder is already correct everywhere.
- **SQL Server mode rejects `GENERATED BY DEFAULT AS IDENTITY`** and its `IDENTITY` columns reject the
  explicit key value an upsert by primary key sends, so the mode uses the sequence-backed
  `serial`/`bigserial` spelling instead (G50).
- **Zone-less time columns shift the instant**: `datetime`/`TIMESTAMP` in the non-PG modes read back as
  UTC and SQL Server's `datetime` rejects the driver's offset text (SQLSTATE 22007), so every mode uses
  the zoned `timestamptz(p)` spelling by default; a zone-less type stays available through a `type:` tag.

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
| M0 | Repository skeleton: module, docs, CI/CD, lint, gitignore, license | §3, §13 | ✅ |
| M1 | **Fully usable `pg` mode** (first usable release) | §4–§10 | ✅ |
| M2 | Usable `oracle` and `mysql` modes | §2, §6, §7, §8, §9 | ✅ |
| M3 | `sqlserver` mode, matrix runner, compatibility matrix, extension docs | §2, §6.6, §11, §12 | ✅ |

---

## 2. M0: repository skeleton

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G01 | Initialize module | `go.mod`: module `github.com/cocosip/gorm-kingbase`, `go 1.26.0`; `doc.go` package comment. The two dependency baselines (`gorm.io/gorm@v1.31.2`, `github.com/cocosip/go-kingbase@v0.1.2`, no `replace`) are recorded in design.md and pinned by G10, the first task that imports them — `go mod tidy` must stay clean at every commit | — | `go build ./...`, `go vet ./...` and `go mod tidy -diff` pass | ✅ |
| G02 | README skeleton | Purpose, supported modes, quick start matching design.md §4, documentation index, `sslmode` default warning | G01 | Review passes | ✅ |
| G03 | CI/CD skeleton | `.github/workflows/ci.yml` (matrix build + vet + tests, race/coverage, integration compile check, gofmt, `go mod tidy -diff`, actionlint, golangci-lint), `codeql.yml`, `release.yml`, `dependabot.yml`, `.golangci.yml`, `.gitignore`, `.gitattributes` (LF normalization) | G01 | Workflow files present and lint-clean; local equivalents (`gofmt -l`, `go mod tidy -diff`, `go test ./...`) pass | ✅ |
| G04 | Design and development documents | `docs/design.md`, `docs/development.md` in English, consistent cross-references | — | Review passes | ✅ |
| G05 | License file | Owner decision on the license; add `LICENSE` and the README statement | — | Apache-2.0 chosen by the owner; `LICENSE` is the canonical text (byte-identical to the base driver's) and the README and design §16 D2 state it | ✅ |

---

## 3. M1: fully usable `pg` mode

### 3.1 Entry points and initialization

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G10 | Config and entry points | Fields from design.md §4; `Open`/`New` perform no networking; validate `DSN`/`DriverConfig`/`Conn` exclusivity; parse through `kingbase.ParseConfig`; clone `DriverConfig` instead of serializing it back; never relax driver validation | G01 | Unit tests: every input branch, no side effects, configuration errors surface from `Initialize`, caller config unmodified | ✅ |
| G11 | Mode resolution | Precedence `Config.Mode` > DSN/`DriverConfig` mode > driver default; concrete vs `ModeAuto`; record `mode` and `modeVerified`; reject `Conn` without a concrete mode; expose `Mode()`/`ModeVerified()`; a mode without a profile fails closed | G10 | Unit tests: every profile selection, an unknown mode rejected with the mode named, auto without a server report rejected, external pool without a mode rejected | ✅ |
| G12 | Metadata-driven initialize | Borrow one `*sql.Conn` from the internal pool, call `kingbase.ConnectionMetadata`; no dialect-issued `SELECT version()` for internal pools; map failures to `Initialize` errors; external pool path uses `ServerVersion` or one `SELECT version()`; `SkipInitializeWithVersion` affects recording only | G10, G11 | Unit tests: external path issues no version query when skipped; unknown version tolerated; internal metadata read is exercised live in G22 | ✅ |
| G13 | Initialize wiring and ownership | Register default callbacks with `CreateClauses = [INSERT, VALUES, ON_CONFLICT, RETURNING]` (omit `RETURNING` when `WithoutReturning`); install `NowFunc` precision only when the caller supplied none; install `NamingStrategy{IdentifierMaxLength: 63}` only when the caller supplied none; attach the pool last; close only owned pools on failure; implement `SavePointerDialectorInterface`; `db.DB()` works | G12 | Unit tests: `RETURNING` present/absent as configured, caller `NowFunc` and `NamingStrategy` untouched when set, identifier limit applied when unset, failed `gorm.Open` leaves no attached pool | ✅ |

### 3.2 Dialect behavior

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G14 | `QuoteTo` | Double quotes with `""` escaping, dotted segments, already-quoted segment passthrough (`"x"`, `` `x` ``, `[x]`); never uppercase | G10 | Unit tests: GORM snake_case names, embedded quotes, dotted and pre-quoted input, MySQL/SQLServer quote forms preserved | ✅ |
| G15 | `BindVarTo`, `DefaultValueOf`, `Explain` | `?` placeholders; `DEFAULT`; `logger.ExplainSQL`; generated SQL never emits `$n` or `:name` | G10 | Unit tests: `?` only in DryRun SQL, `DEFAULT` expression, explain renders values inline | ✅ |
| G16 | `DataTypeOf` (`pg` profile) | Table in design.md §7: bool/int/uint/float/string/time/bytes/custom; string sizing rules; one integral spelling per width (so keys and foreign keys match) and the auto-increment clause; `DefaultDatetimePrecision`/`DisableDatetimePrecision`; `type:` tag passthrough | G10 | Snapshot tests for every row, sizing precedence, datetime precision on/off/default, identity DDL, `type:` tag passthrough on relationship fields, custom tag passthrough, parsed-model check, and live DDL acceptance in G22 | ✅ |
| G17 | `ClauseBuilders` | Verify that GORM's default `ON CONFLICT`, `FOR`, `LIMIT` and `OFFSET` builders are already correct for `pg`, so no override is registered; the per-mode snapshot is G30 | G13, G15 | DryRun snapshots of upsert insert/update/DoNothing, locking and pagination in `TestModeSQLSnapshots`; live acceptance in G22 | ✅ |
| G18 | Migrator (`pg`) | Embed `migrator.Migrator` and reuse its information_schema readers and `ALTER TABLE` forms; override the MySQL-shaped helpers (`CurrentDatabase`, `HasIndex`, `DropIndex`, `RenameIndex`, `GetIndexes`, `TableType`) and normalize the column view `MigrateColumn` compares, because the driver reports internal type names and byte widths | G13, G16 | Offline: generated DDL snapshots plus alias/base-type unit tests. Live: repeated and incremental `AutoMigrate` accepted in G22 | ✅ |
| G19 | Error translation | `errors.As(*kingbase.Error)`; `23505`→`ErrDuplicatedKey`, `23503`→`ErrForeignKeyViolated`; unmatched and non-driver errors unchanged; `UncertainError` returned as-is so it cannot invite a retry | G10 | Unit tests: matched, unmatched, wrapped, non-driver, nil, uncertain | ✅ |
| G20 | Version recording | `version.go`: record the raw startup version and release string from the driver metadata; `Mode()`/`ModeVerified()`/`ServerVersion()` accessors; no parser and no gate until a live acceptance needs one | G12 | Unit tests: startup version preferred, release fallback, empty input tolerated | ✅ |

### 3.3 Tests and documentation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G21 | Offline test suite | Unit + SQL snapshots for G10–G20 using a real offline configuration (external `Conn`, concrete `Mode`, `SkipInitializeWithVersion`) and a recording pool; failure paths through `gorm.Open`; no live database required | G10–G20 | `go test ./... -count=1` passes offline; no test requires a DSN | ✅ |
| G22 | `pg` integration tests | Build tag `integration`, `KINGBASE_PG_DSN`: CRUD, generated keys (single and batch), upsert, pagination, locking, savepoints, AutoMigrate and incremental DDL, index DDL, associations, migrator DDL, transactions, prepared statements, two-session locking, type boundaries, naming and sizing options, the query surface, migration conflicts, a zone-less-time guard, type round-trips including the uint64 boundary and NUL bytes in `bytea`, error translation, concurrency; functions named `TestPg…` so `-run Pg` selects them | G13–G20 | **Live 2026-12-03: KingbaseES V009R001C010, `server_version` 12.1, `mode=pg`, `ModeVerified=true`, go-kingbase v0.1.2 — 22 pass, 0 fail, 0 skip.** Missing DSN is a skip, not a pass; a `-run` filter that matches nothing is not acceptance | ✅ |
| G23 | Usage documentation | README: DSN/`sslmode` default, mode selection and precedence, one mode per DB, quoting case behavior, time column semantics, `uint64`/decimal scanning, `WithoutReturning` limits, extension pointers | G21, G22 | Review passes; every claim backed by a passing test or acceptance record | ✅ |

---

## 4. M2: usable `oracle` and `mysql` modes

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G30 | Mode profiles | `modeProfile` table for all four modes: identity DDL, per-mode type spellings, driver-metadata aliases; selection from the resolved mode; an unknown mode fails closed; error text names the mode | G11, G17 | Unit tests: profile selection, fail-closed path, error message, per-mode DryRun snapshots (`TestModeSQLSnapshots`) | ✅ |
| G31 | `DataTypeOf` (`oracle`) | Table in design.md §7: `boolean` for Bool; integral widths `smallint`/`integer`/`bigint` for both signed and unsigned types (a numeric identity key is rejected, and a foreign key must match its key's type); `numeric(p,s)` for an exact decimal tag; `VARCHAR2`/`CLOB`; `BLOB` (the mode has no RAW); `timestamptz(p)`; integral identity DDL | G16, G30 | Snapshot tests; live DDL and AutoMigrate in G38 | ✅ |
| G32 | `DataTypeOf` (`mysql`) | Table in design.md §7: `smallint`/`int`/`bigint` for Int and Uint (one spelling per width, so keys and foreign keys match); `decimal(p,s)` for an exact decimal tag; `longtext`; `varbinary(n)`/`blob`; `timestamptz(p)`; `boolean` for Bool (MySQL `BIT` is not a `bool`) | G16, G30 | Snapshot tests; live DDL and AutoMigrate in G39 | ✅ |
| G33 | Pagination and locking | Verify the native `LIMIT`/`OFFSET` and `FOR UPDATE`/`FOR SHARE` forms per mode; no fallback builder unless the server rejects one | G17, G30 | DryRun snapshots per mode; **live: both forms accepted in all four modes, so no override was added** | ✅ |
| G34 | Upsert (`oracle`) | Confirm `ON CONFLICT` acceptance live; a fallback was only needed if the server rejected it | G17, G30 | **Live: `ON CONFLICT DO UPDATE`/`DO NOTHING` accepted in Oracle mode; no `MERGE` builder needed** | ✅ |
| G35 | Upsert (`mysql`) | Confirm `ON CONFLICT` live; the `ON DUPLICATE KEY UPDATE` fallback was only needed if `ON CONFLICT` was rejected | G17, G30 | **Live: `ON CONFLICT` accepted in MySQL mode; `ON DUPLICATE KEY UPDATE` is accepted too but unused** | ✅ |
| G36 | Migrator (`oracle`) | Catalog readers verified in Oracle mode (`information_schema`, `pg_indexes`, `pg_index` all resolve); the driver's internal type names are normalized per mode; feature flags per verified behavior | G18, G31 | Integration: full AutoMigrate and incremental DDL in Oracle mode, with a regression guard that a repeated AutoMigrate issues no `ALTER TABLE` | ✅ |
| G37 | Migrator (`mysql`) | Same for MySQL mode; index metadata path verified | G18, G32 | Integration: full AutoMigrate and incremental DDL in MySQL mode, same guard | ✅ |
| G38 | `oracle` integration tests | `KINGBASE_ORACLE_DSN`: the shared case list (CRUD, generated keys, upsert, pagination/locking, savepoints, types, error translation, incremental DDL, index DDL, associations, migrator DDL, transactions, prepared statements, locking across two sessions, type boundaries, naming and sizing options, the query surface, migration conflicts, the zone-less-time guard, concurrency); functions named `TestOracle…` | G31, G33, G34, G36 | **Live 2026-12-02: 22 pass, 0 fail, 0 skip, `mode=oracle`, `ModeVerified=true`** | ✅ |
| G39 | `mysql` integration tests | `KINGBASE_MYSQL_DSN`: same coverage (including index DDL, associations, migrator DDL, transactions, prepared statements, two-session locking, type boundaries, naming and sizing options, the query surface, migration conflicts and the zone-less-time guard); quoting (double quotes accepted) and `RETURNING` confirmed; functions named `TestMySQL…` | G32, G33, G35, G37 | **Live 2026-12-02: 22 pass, 0 fail, 0 skip, `mode=mysql`, `ModeVerified=true`** | ✅ |
| G40 | Mode documentation | README/docs: mode matrix, differences from Oracle/MySQL conventions, time and identity semantics, mode-specific limitations and error codes | G38, G39 | Review passes; every claim backed by an acceptance record | ✅ |

---

## 5. M3: `sqlserver` mode and enhancements

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G50 | `DataTypeOf` (`sqlserver`) | Table in design.md §7: `bit` for Bool (driver-decoded), `nvarchar`/`nvarchar(max)`, `varbinary(n)`/`varbinary(max)`, `timestamptz(p)` (zone-less `datetime` rejects the driver's offset text), and the sequence-backed `serial`/`bigserial` auto-increment key because `GENERATED … AS IDENTITY` is rejected and an `IDENTITY` column rejects explicit keys | G30 | Snapshot tests; live DDL, generated keys, upsert and AutoMigrate in G53 | ✅ |
| G51 | Upsert (`oracle`/`sqlserver`) | Confirm `ON CONFLICT` live in both modes before building a `MERGE` create callback | G34, G38 | **Live: `ON CONFLICT` accepted in both modes, so no `MERGE` callback is needed; the evidence is recorded in compatibility.md** | ✅ |
| G52 | Migrator (`sqlserver`) | Catalog readers verified in SQLServer mode; the driver's internal names normalized; the `nvarchar` size gap (the server reports no `character_maximum_length` in this mode) documented instead of worked around | G18, G50 | Integration: full AutoMigrate and incremental DDL in SQLServer mode, same guard | ✅ |
| G53 | `sqlserver` integration tests | `KINGBASE_SQLSERVER_DSN`: the shared case list (including index DDL, associations, migrator DDL, transactions, prepared statements, two-session locking, type boundaries, naming and sizing options, the query surface, migration conflicts and the zone-less-time guard); functions named `TestSQLServer…` | G50, G51, G52 | **Live 2026-12-02: 22 pass, 0 fail, 0 skip, `mode=sqlserver`, `ModeVerified=true`** | ✅ |
| G54 | Cross-mode matrix runner | `cmd/gorm-kbtest`: one binary, shared case list, per-mode DSNs, JSON report with pass/fail/skip counts; a missing DSN marks cases skipped and any failure exits non-zero | G22, G38, G39, G53 | **Live 2026-12-02: `go run ./cmd/gorm-kbtest` — four modes, 12 cases each, pass=48 fail=0 skip=0, report written to `gorm-kbtest-report.json`** | ✅ |
| G55 | Compatibility matrix | `docs/compatibility.md`: feature × mode × KingbaseES/GORM/driver version × validation status, including upsert and `RETURNING` limits | G38, G39, G53 | Review passes; no `verify` cell left in design.md §2.2 | ✅ |
| G56 | Extension bridge | `options.go` `WithConn[T]`: reuse the current `*sql.Conn`, borrow from plain pools, unwrap a prepared-statement pool, reject transaction contexts; examples for COPY, cursors, listeners, `sql.Out` | G13 | Unit tests: borrow, reuse, transaction rejection, cancellation, error propagation, prepared-statement unwrap, unsupported pool; examples compile | ✅ |
| G57 | Extension documentation | README/docs: COPY IN/OUT, cursor, listener, routine OUT, per-connection metadata, transaction boundaries | G56 | Review passes; examples compile and match driver signatures (`CopyIn` on `Tx.Prepare`, `NewCursor(*sql.Tx)`, `NewListener(ctx, cfg, channels…)`, `sql.Out` through `Raw`) | ✅ |

---

## 6. Feature × mode matrix

`✅` = implemented and verified live in that mode · `◐` = implemented, live verification pending ·
`☐` = not implemented · `—` = not applicable to that mode.

| Feature | `pg` | `oracle` | `mysql` | `sqlserver` | Task |
| --- | --- | --- | --- | --- | --- |
| Connect + mode resolution | ✅ | ✅ | ✅ | ✅ | G11, G12 |
| Identifier quoting | ✅ | ✅ | ✅ | ✅ | G14 |
| Placeholders (`?`) | ✅ | ✅ | ✅ | ✅ | G15 |
| Data types | ✅ | ✅ | ✅ | ✅ | G16, G31, G32, G50 |
| Pagination | ✅ | ✅ | ✅ | ✅ | G17, G33 |
| Row locking (`FOR SHARE` included) | ✅ | ✅ | ✅ | ✅ | G17, G33 |
| Create + generated keys (`RETURNING`) | ✅ | ✅ | ✅ | ✅ | G13, G16 |
| Upsert (`ON CONFLICT`) | ✅ | ✅ | ✅ | ✅ | G17, G34, G35, G51 |
| Upsert (`MERGE`) | — | — | — | — | G51, closed as unnecessary |
| Savepoints | ✅ | ✅ | ✅ | ✅ | G13 |
| AutoMigrate | ✅ | ✅ | ✅ | ✅ | G18, G36, G37, G52 |
| Error translation | ✅ | ✅ | ✅ | ✅ | G19 |
| Extension bridge (COPY/cursor/listener) | ✅ | ✅ | ✅ | ✅ | G56 |
| Column comments (`comment:`) | ✅ | ✅ | ✅ | ✅ | G60 |
| Unique constraint diffing (`unique:`) | ✅ | ✅ | ✅ | ✅ | G61 |
| Check constraints (`check:`) | ✅ | ✅ | ✅ | ✅ | G62 |
| Index tag options (`type:`, `where:`, `comment:`, `option:`) | ✅ | ✅ | ✅ | ✅ | G63 |
| `TxConn` + `PrepareStmt` transaction bridge | ✅ | ✅ | ✅ | ✅ | G64 |
| Error translation `23514` | ✅ | ✅ | ✅ | ✅ | G65 |
| Error translation `42703` | ✅ | ✅ | ✅ | ✅ | G70 |
| Schema-qualified `TableName()` (migrator + catalog) | ✅ | ✅ | ✅ | ✅ | G67 |
| Prepared-statement cache reset after column DDL | ✅ | ✅ | ✅ | ✅ | G68 |
| Identifier truncation: pre-quoted, UTF-8, catalog | ✅ | ✅ | ✅ | ✅ | G69 (offline) |
| `SkipInitializeWithVersion` metadata handling | ✅ | ✅ | ✅ | ✅ | G71 (offline) |
| DropTable with a dependent foreign key (`CASCADE`) | ✅ | ✅ | ✅ | ✅ | G74 |
| v0.2.0 behavior tests: prepared re-prepare, session reset, extension bridge, arrays | ✅ | ✅ | ✅ | — | G73 (arrays skipped in SQL Server) |

The extension bridge is mode-independent: its pool handling is verified offline with a real `*sql.DB`,
`*sql.Conn` and `*sql.Tx` from a fake driver, and the driver features it exposes are verified by
go-kingbase's own acceptance runs.

---

## 7. Verification commands

Offline (no database, what CI runs):

```sh
go build ./...
go vet ./...
go test ./... -count=1
go test . -coverprofile=coverage.out && go tool cover -func=coverage.out | tail -1
go test -tags=integration ./... -run '^$'   # compile the integration suite only
gofmt -l .
go mod tidy -diff
golangci-lint run --build-tags=integration ./...
```

Live acceptance (explicit, local; one DSN per mode):

```sh
KINGBASE_PG_DSN="host=127.0.0.1 port=54321 user=app password=secret dbname=app sslmode=disable compatibilityMode=pg" \
  go test -tags=integration ./tests/integration -run Pg -count=1

KINGBASE_ORACLE_DSN="... compatibilityMode=oracle"   go test -tags=integration ./tests/integration -run Oracle -count=1
KINGBASE_MYSQL_DSN="... compatibilityMode=mysql"     go test -tags=integration ./tests/integration -run MySQL -count=1
KINGBASE_SQLSERVER_DSN="... compatibilityMode=sqlserver" go test -tags=integration ./tests/integration -run SQLServer -count=1
```

A skipped run (missing DSN) never counts as acceptance. Each mode's tests carry the matching name prefix
(`TestPg`, `TestOracle`, `TestMySQL`, `TestSQLServer`); a `-run` filter that matches nothing exits 0 with
"no tests to run", so check the reported test count, not just the exit code. Record the server version
and the pass/fail/skip counts in the task row when completing an integration task.

---

## 8. Post-M3 hardening (2026-12-09)

| ID | Task | Scope | Acceptance | Status |
| --- | --- | --- | --- | --- |
| G60 | Column comments | `ColumnTypes` reads `pg_description`; `CreateTable`/`AddColumn` emit `COMMENT ON COLUMN`; `MigrateColumn` applies a changed comment without re-running the type change; a comment is set, never cleared | Offline SQL and catalog tests pass; `Test*MigratorDDL` asserts the comment after create and after an update, and that a repeated `AutoMigrate` issues no `COMMENT`/`ALTER` | ✅ implemented, live |
| G61 | Unique constraint diffing | `ColumnTypes` reports the GORM-named single-column unique constraint from `information_schema.table_constraints`/`key_column_usage`; `MigrateColumnUnique` creates and drops it; a hand-named constraint is left alone | Offline tests for the reported value and the emitted `ADD/DROP CONSTRAINT`; `Test*MigratorDDL` drops the tag and asserts the constraint is gone | ✅ implemented, live |
| G62 | Check constraints | Reuse GORM's `HasConstraint`/`CreateConstraint` path (`ALTER TABLE … ADD CONSTRAINT … CHECK`); add a `check:` tag to the shaped live model | Offline `HasConstraint` compatibility is unchanged; `Test*MigratorDDL` asserts the constraint exists after `CreateTable` | ✅ implemented, live |
| G63 | Index tag options | Override `CreateIndex`: `CREATE [UNIQUE] INDEX [CONCURRENTLY] … [USING <method>] (…) [option] [WHERE <predicate>]`, then `COMMENT ON INDEX` | Offline SQL snapshots for every option; `Test*MigratorDDL` asserts the partial predicate and the index comment through the catalog | ✅ implemented, live |
| G64 | Transaction bridge | `WithConn` rejects `*gorm.PreparedStmtTX` with `ErrTransactionConnection`; new `TxConn` unwraps it and returns the `*sql.Tx`; COPY IN/cursor examples use it | Offline tests for both pool shapes; examples compile; `Test*PrepareStmt` exercises the rejection and unwrap live | ✅ implemented, live |
| G65 | Error translation `23514` | Map check violations to `gorm.ErrCheckConstraintViolated` | Unit test for the mapped, unmatched and uncertain cases; live check violation in `Test*ErrorTranslation` | ✅ implemented, live |
| G66 | Catalog observability | A failed catalog query in `ColumnTypes` is logged through GORM's logger and the answers that arrived are kept | Unit test with a recording logger asserts every warning | ✅ implemented |

The v0.2.0 re-validation ran on 2026-12-15 against the TLS-enabled KingbaseES V009R001C010 deployment
(`172.16.2.101`, `server_version` 12.1, `sslmode=require`): 115 tests passed, 0 failed, 1 skipped
(`TestSQLServerArrays`; SQL Server mode rejects `[]` by design). G60–G65 are therefore live-verified.

---

## 9. Post-M3 upgrade (2026-12-15: go-kingbase v0.2.0, Go 1.26.0 baseline)

| ID | Task | Scope | Acceptance | Status |
| --- | --- | --- | --- | --- |
| G67 | Schema-qualified tables | Split `schema.table` / GORM's `TableExpr` into schema and bare table (decoding pre-quoted segments); bind the schema in every catalog query (`HasTable`, `HasColumn`, `HasConstraint`, `ColumnTypes`, comments, unique constraints, lengths, defaults, nullability, indexes, `TableType`); qualify DDL (`CreateIndex` comment, `DropIndex`, `RenameIndex`, `DropConstraint`) and use the full table spelling for GORM constraint names | Offline `migrator_schema_test.go` pins every query and DDL, pre-quoted/spaced names, and relationship constraint tables; `Test*SchemaQualified` exercises AutoMigrate, catalog lookups, CRUD and a stable repeated AutoMigrate live | ✅ implemented, live |
| G68 | Prepared-statement cache reset | Reset `*gorm.PreparedStmtDB` after `CreateTable`, `AddColumn`, `AlterColumn`, `DropColumn` and `RenameColumn` | Offline `TestMigratorResetsPreparedStatements`; `Test*PreparedMigration` adds a column after warming the cache and re-queries/inserts | ✅ implemented, live |
| G69 | Identifier truncation edges | Truncate pre-quoted segments while preserving quote style/escaping; cut at a UTF-8 boundary; truncate table names in `GetIndexes`, `columnNamesByAttnum` and `TableType` | Offline `TestQuoteTo` cases and `TestCatalogLookupsTruncateLongTableNames` | ✅ implemented |
| G70 | Error translation `42703` | Map undefined column to `gorm.ErrInvalidField` | Offline `TestTranslate`; live assertion in `Test*ErrorTranslation` (also `23514` check violation) | ✅ implemented, live |
| G71 | `SkipInitializeWithVersion` | Keep mode resolution from connection metadata; skip version recording when the flag is set | Offline `TestServerInfoFromMetadataHonoursSkipVersion` | ✅ implemented |
| G72 | Dependency and toolchain | Pin go-kingbase v0.2.0; keep `go 1.26.0`; CI/CodeQL/Release use Go 1.26.0 | `go build`, `go vet`, `go test`, `go test -race`, integration compile, `gofmt`, `go mod tidy` under Go 1.26.0 | ✅ implemented |
| G73 | v0.2.0 behavior and bridge tests | Live suite cases for prepared re-prepare after `DEALLOCATE ALL`, session reset on checkout, `ErrTransactionRolledBack` on commit of an aborted transaction, extension bridge (metadata, COPY text/binary, cursor), arrays; suite now has 29 cases per mode | Live 2026-12-15 (TLS): 115 pass, 0 fail, 1 skip (`Test*Arrays` in SQL Server mode, server rejects `[]`) | ✅ implemented, live |
| G74 | `DropTable` CASCADE | Match GORM's PostgreSQL driver: `DROP TABLE IF EXISTS <table> CASCADE`; a parent referenced by a foreign key drops and the referencing child table remains | Offline `TestDropTableUsesCascadeAndQualifiedTable`; all four modes live-verified by `Test*DropTableCascade`; without CASCADE the server rejects with `SQLSTATE 2BP01` | ✅ implemented, live |

Dependency note: the v0.2.0 upgrade changed behavior only; its exported API is unchanged from v0.1.3.

---

## 10. Post-M3 upgrade (2026-12-23: go-kingbase v0.3.0, Go 1.27.0 baseline)

| ID | Task | Scope | Acceptance | Status |
| --- | --- | --- | --- | --- |
| G75 | Dependency and toolchain | Pin go-kingbase v0.3.0 (from v0.2.1); set `go 1.27.0`; CI/CodeQL/Release use Go 1.27.0; `gorm.io/gorm` stays v1.31.2 and `golang.org/x/text` stays v0.45.0, both already latest | `go build`, `go vet`, `go test`, `go test -race`, integration compile, `gofmt -l`, `go mod tidy -diff`, `go mod verify` under Go 1.27.5; docs baselines updated | ✅ implemented, offline (live re-validation pending) |

Dependency note: the v0.3.0 upgrade fixes COPY completion errors being masked by stream-state errors
and raises the driver's Go baseline to 1.27.0; its exported API is unchanged. The latest live
four-mode acceptance remains the 2026-12-15 run on go-kingbase v0.2.0 (115 pass, 0 fail, 1 skip).

### Release checklist (v0.3.0)

- [x] `go.mod` declares Go 1.27.0 and pins go-kingbase v0.3.0; `go.sum` tidied and verified
- [x] CI, CodeQL and Release workflows install Go 1.27.0
- [x] README, design and compatibility baselines updated; historical live evidence stays labelled v0.2.0
- [ ] Live four-mode re-validation on go-kingbase v0.3.0, recording server version and pass/fail/skip counts
- [ ] Tag `v0.3.0`; `.github/workflows/release.yml` generates the changelog and publishes the GitHub release

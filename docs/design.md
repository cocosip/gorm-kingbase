# gorm-kingbase design

This document defines the GORM dialector built on [go-kingbase](https://github.com/cocosip/go-kingbase)
(the `database/sql` driver), targeting KingbaseES **PG-wire V9** deployments in **all four compatibility
modes**: `pg`, `oracle`, `mysql` and `sqlserver`. See [development.md](development.md) for implementation
and acceptance status.

- Module path: `github.com/cocosip/gorm-kingbase`; package name: `kingbase`
- Development baseline: `gorm.io/gorm` **v1.31.2** (current latest); it is the only version this
  module is tested against. Older GORM versions are not currently claimed as supported.
- Driver baseline: `github.com/cocosip/go-kingbase` **v0.3.0**
- Go version: 1.27.0, as required by the underlying driver

---

## 1. Background and constraints

### 1.1 What the driver provides

| Capability | Details | Implications for GORM |
| --- | --- | --- |
| Registration | Package `kingbase`, driver name `kingbase`, standard library only, no CGO | The dialect imports the package directly and does not need a blank import |
| Entry points | `kingbase.ParseConfig(dsn) (*Config, error)` and `kingbase.NewConnector(cfg) (*Connector, error)` → `sql.OpenDB`; both DSN shapes (`key=value`, URL) are accepted and unknown parameters are errors | `Initialize` must use `sql.OpenDB(connector)` and must not invent a DSN format; the driver parser owns validation and defaults |
| Compatibility modes | `ModeAuto`, `ModePG`, `ModeOracle`, `ModeMySQL`, `ModeSQLServer` (`Config.CompatibilityMode`, DSN `compatibilityMode` plus aliases) | One GORM `*gorm.DB` instance carries exactly one mode |
| Mode authority | A declared mode is validated against the server's `database_mode`; a conflict fails the connection. `auto` requires server evidence and fails when none exists. The connector pins the resolved mode after the first connection | The dialect must never guess a mode, and must not treat "declared but unverified" as verified |
| Mode diagnostics | `kingbase.ConnectionMetadata(*sql.Conn) (ServerMetadata, error)` returns `ConfiguredMode`, `Mode`, `ModeSource`, `ModeVerified`, `Profile`, `ServerVersion`, `ServerVersionNum`, `Release`, `CatalogStatus` | Mode and version are read from connection diagnostics instead of probe SQL (§5) |
| Placeholders | `?` is rewritten to `$n` for **every** mode; mixing `?` with `$n` is an error; native `:n` / `@var` pass through untouched in their own modes | `BindVarTo` emits `?` and generated SQL must never emit `$n` or bare `:name` |
| Identifier quoting | `"` is a quote character in all four modes; backticks are additionally scanned in MySQL mode and brackets in SQLServer mode | One double-quote implementation serves all modes |
| Errors | `*kingbase.Error` with SQLSTATE in `Code` plus `Message`, `Detail`, `Hint`, `ConstraintName`, …; `*kingbase.UncertainError` marks "may have executed" | `Translate` maps by SQLSTATE and must not retry uncertain failures (§9) |
| Generated IDs | `LastInsertId` is an opt-in, single-row, single generated integral column capture (`get_last_insert_id`); otherwise it returns a typed unavailable/overflow error, never `0` | Create must use `RETURNING`, not `LastInsertId` (§6.5) |
| Type catalog | Read from the server at connect; no built-in OID table; mode-specific type families exist (`tinyint` … `nvarchar`, `datetime`, `money`, `uint4`, `uint8`); unknown types stay `string`/`[]byte` | `DataTypeOf` must only emit type names the target mode accepts, and explicit `type:` tags always pass through (§7) |
| Values | Standard scalars map to `int64`, `float64`, `bool`, `string`, `[]byte`, `time.Time`; `numeric`/`money` stay exact decimal **text**; arrays use the driver's `kdriver.Array[T]` with an explicit `type:` tag; date/timestamp use `time.Time` for years 1..9999 as the session renders them | Model scanning works for ordinary GORM fields; decimal fields scanned into `float64`/`string` are supported by `database/sql` conversion, but exact decimals should use `string` or a caller scanner |
| Extensions | `CopyIn`/`CopyInBinary`/`CopyInRaw*`/`CopyOut`, `NewCursor(tx, name)`, `NewListener`, `sql.Out` routine arguments (PG/Oracle/MySQL), `QuoteIdentifier`, `VarChar` wrappers, `ConnectionMetadata` | Exposed through `options.go` helpers instead of being hidden behind the `Dialector` interface (§11) |
| Transport security | `sslmode` defaults to `require`; there is never a TLS→plaintext downgrade | Documentation and examples must pass `sslmode` explicitly |

Two driver behaviours are recorded because they shape this dialect: `ConnectionMetadata` reports
internal type names (`INT8`, `FLOAT8`, `BOOL`) and a byte width through `ColumnType.Length()`, which
GORM's migrator reads as a character length (§8); and from v0.1.1 `[]byte` parameters round-trip
arbitrary binary, which makes `bytea` usable for non-UTF-8 payloads (v0.1.0 sent them as text and
failed with SQLSTATE 22021).

### 1.2 What the dialect must add

1. GORM entry points (`Open`, `New`, `Config`) and a mode-aware `Initialize`.
2. Per-mode SQL generation: identifier quoting, data types, pagination, locking, upsert, DDL.
3. A Migrator over Kingbase catalogs, per mode.
4. Error translation from SQLSTATE to GORM sentinel errors.
5. Mode/version recording and conservative capability gating.
6. A documented bridge for driver extensions that GORM cannot express.

### 1.3 Non-goals

- **Native MySQL transport.** `wire_protocol=mysql` is a conditional, unimplemented driver backend. This
  dialect's `mysql` mode is KingbaseES' MySQL *compatibility mode* over PG wire — a KingbaseES server,
  not a MySQL server.
- **KingbaseES V8 / V8R6** deployments. The driver scopes live acceptance to V9 PG-wire; V8 support is
  not claimed here.
- **TLS certificate verification policy.** The driver's TLS trust policy is implemented and covered
  offline; the 2026-12-15 live matrix exercises TLS with `sslmode=require` on the test deployment and does
  not independently re-verify `verify-full` hostname/CA checks.
- ORM behaviour outside the GORM dialector contract (no query builder, no migration framework, no
  connection pool manager).

---

## 2. Compatibility modes

KingbaseES runs one compatibility mode per **database** (reported as `database_mode`). The dialect treats
the mode as a first-class input because it changes SQL generation, and never as a runtime guess.

### 2.1 Resolution rules

```
Config.Mode (nonzero, concrete)  >  DSN compatibilityMode or DriverConfig.CompatibilityMode  >  driver default (auto)
```

- `ModeAuto` means "let the driver discover it"; it is never a semantic default. `auto` fails at connect
  when the server reports no evidence, so the dialect can never fall back to PG semantics silently.
- `kdriver.ModeAuto` is the enum's zero value, so "not set" and "auto" are the same input. The dialect
  does not give zero a second meaning; ask for a concrete mode to pin one.
- A declared concrete mode is validated by the driver against the server; a conflict fails the connection
  before any GORM statement runs.
- `ServerMetadata.Mode` is authoritative for SQL generation. `ModeVerified=false` (declared but no server
  evidence) is accepted, recorded, and surfaced through `Dialector.ModeVerified()`; the dialect does not
  refuse to work, because the driver already rejected every known conflict.
- One `*gorm.DB` carries one mode. Mixing modes on one pool is unsupported: SQL generation is fixed at
  `Initialize`, and the driver's connector pins the mode for every later physical connection.

### 2.2 Mode profile

All mode differences live in one `modeProfile` value selected once in `Initialize`:

| Aspect | `pg` | `oracle` | `mysql` | `sqlserver` |
| --- | --- | --- | --- | --- |
| `Name()` | `kingbase` | `kingbase` | `kingbase` | `kingbase` |
| Identifier quoting | `"` | `"` | `"` | `"` |
| `BindVarTo` | `?` | `?` | `?` | `?` |
| Pagination | `LIMIT n OFFSET m` | same | same | same |
| Upsert | gorm `ON CONFLICT` | same | same | same |
| `RETURNING` | yes | yes | yes | yes |
| Row locking | `FOR UPDATE` / `FOR SHARE` | same | same | same |
| Auto-increment DDL | `GENERATED BY DEFAULT AS IDENTITY` | same | same | `serial` / `bigserial` |
| Boolean column | `boolean` | `boolean` | `boolean` | `bit` |
| Time column | `timestamptz(p)` | same | same | same |
| Migrator catalog | `information_schema` (+ `pg_catalog`) | same | same | same |

Every cell above is confirmed against a live deployment in that mode; the evidence and the accepted
and rejected spelling probes are in [compatibility.md](compatibility.md). Earlier drafts of this table
contained `verify` cells and fallbacks (`MERGE`, `ON DUPLICATE KEY UPDATE`, `FOR SHARE`→`FOR UPDATE`,
`OFFSET … FETCH`); live runs showed that `LIMIT`/`OFFSET`, `FOR SHARE`, `ON CONFLICT` and `RETURNING`
are accepted in all four modes, so those fallbacks were deleted instead of shipped. The two cells that
did change are the SQL Server identity spelling (see §7) and the time column (see §6.8).

### 2.3 Fail-closed principle

A mode that has no profile, and `auto` without a server report, fail at `Initialize` instead of borrowing
another mode's SQL. Every SQL form the dialect emits for the four supported modes is verified live, so no
runtime `ErrUnsupportedFeature` path exists; the fail-closed decision now happens once, at profile
selection. Silent degradation stays forbidden: a wrong `MERGE` or a dropped conflict clause silently
corrupts data, which is why an unverified form would be rejected rather than approximated.

---

## 3. Overall structure

One package serves all four modes; the mode is a value, not a package boundary.

```
gorm-kingbase/
├── kingbase.go          # Config, Open(dsn), New(cfg), Dialector, Apply, Initialize, mode resolution
├── dialect.go           # modeProfile per mode, QuoteTo, BindVarTo, DefaultValueOf, Explain, SavePoint
├── datatype.go          # DataTypeOf per mode, string sizing, identity DDL, width tables
├── migrator.go          # Migrator: generic reuse, index/catalog helpers, per-mode column normalization
├── error_translator.go  # *kingbase.Error SQLSTATE → gorm.ErrDuplicatedKey / ErrForeignKeyViolated
├── version.go           # raw server version/release recording
├── options.go           # pinned-connection bridge for COPY, cursors, listeners, sql.Out (G56)
├── doc.go               # package documentation
├── *_test.go            # offline unit and SQL-snapshot tests
├── docs/
│   ├── design.md        # this document
│   ├── development.md   # task list, progress, acceptance status
│   └── compatibility.md # feature × mode × version matrix and live evidence
├── cmd/gorm-kbtest/     # standalone behaviour matrix runner across modes (G54)
└── tests/integration/   # build tag `integration`, DSNs from environment
```

**Tradeoff**: no `pgmode` / `oraclemode` / `mysqlmode` subpackages. Users configure the mode once;
`Config`, error translation, the Migrator, and the test harness stay shared. Splitting by mode would
duplicate `Initialize`, error translation, and every test, and would make cross-mode regression
testing harder — the exact property this project must guarantee.

---

## 4. Config and entry points

```go
type Config struct {
    DSN          string              // key=value or URL form accepted by kingbase.ParseConfig
    DriverConfig *kdriver.Config     // structured alternative to DSN; cloned, never serialized back
    Conn         gorm.ConnPool       // external pool; mutually exclusive with DSN/DriverConfig

    Mode kdriver.CompatibilityMode   // nonzero overrides DSN/DriverConfig; ModeAuto means "discover"

    DefaultStringSize        uint    // 0 → text (pg/oracle) or the mode's long-text type
    DefaultDatetimePrecision *int    // nil → dialect default per mode
    DisableDatetimePrecision bool
    WithoutReturning         bool    // for pools/proxies that reject RETURNING; needs get_last_insert_id

    SkipInitializeWithVersion bool    // skip version recording, never mode resolution
    ServerVersion             string  // supplied version; skips the version query for external pools

    // Internal state, fixed by Initialize.
    mode        kdriver.CompatibilityMode
    modeVerified bool
    version     version
}
```

This is a field sketch; `kdriver` aliases `github.com/cocosip/go-kingbase`. `Open/New` perform **no**
networking: they record configuration and let `Initialize` return parsing/configuration errors, so
`gorm.Open` reports failures in the normal way.

```go
gorm.Open(kingbase.Open("host=127.0.0.1 port=54321 user=app password=secret dbname=app sslmode=disable compatibilityMode=pg"), &gorm.Config{})
gorm.Open(kingbase.New(kingbase.Config{DriverConfig: cfg, Mode: kdriver.ModeOracle}), &gorm.Config{})
```

Rules:

1. **Exclusive inputs.** Exactly one of `DSN`, `DriverConfig`, `Conn`. Anything else is a configuration
   error returned from `Initialize`.
2. **Driver validation is not relaxed.** Unknown DSN parameters, unsupported `wire_protocol=mysql`,
   invalid `sslmode`, and mode conflicts stay errors. Top-level overrides only override *values the driver
   allows*.
3. **Mode precedence** follows §2.1; `Config.Mode` may only be `ModeAuto` or a concrete mode.
4. **External `Conn`** requires a concrete `Mode` (the dialect cannot ask an arbitrary pool for driver
   metadata) and must not be modified, wrapped in another pool, or closed by the dialect.
5. **Time zone.** `NowFunc` is truncated to the mode's timestamp precision (default: microseconds) only
   when the caller did not supply one.
6. **Identifier length.** When the caller supplies no `NamingStrategy`, `Apply` installs
   `schema.NamingStrategy{IdentifierMaxLength: 63}`, matching the PG-wire 63-byte identifier limit
   (`NAMEDATALEN` 64). GORM then truncates deterministically (prefix + 8-hex hash), so a name stays
   stable across migrations and cannot collide after silent server-side truncation. A caller-supplied
   naming strategy is never mutated; the limit is re-verified per mode in M2/M3.

---

## 5. Initialize flow

```
Initialize(db)
 ├─ 1. Validate input exclusivity; ParseConfig or clone DriverConfig; apply Mode precedence
 ├─ 2. Build the internal connector: sql.OpenDB(NewConnector(cfg)) — no probing, no extra pool
 ├─ 3. Read connection metadata from ONE borrowed *sql.Conn via kingbase.ConnectionMetadata
 │      → effective mode, ModeVerified, ServerVersion/Release (zero extra SQL, §5.1)
 │      → external Conn: requires concrete Mode; version from ServerVersion or one SELECT version()
 │        (that query is verified per mode in M2; SkipInitializeWithVersion avoids it)
 ├─ 4. Select the modeProfile; install NowFunc precision when the caller supplied none
 ├─ 5. Register callbacks: CreateClauses = [INSERT, VALUES, ON_CONFLICT, RETURNING]
 │      (RETURNING omitted when WithoutReturning; then Create falls back to the driver's opt-in
 │      LastInsertId path and its documented limits, §6.5)
 ├─ 6. Register mode-specific ClauseBuilders when the profile has any, without replacing
 │      caller-registered builders of the same name (pg needs none: GORM's defaults are correct)
 ├─ 7. Attach the pool to db.ConnPool only after every fallible step succeeded
 └─ 8. Expose db.DB() through the real *sql.DB; implement SavePointerDialectorInterface
```

### 5.1 Metadata instead of probe SQL

The driver already captures, per physical connection: the effective mode and its provenance, the raw
startup `server_version`/`server_version_num`, and the bounded `SELECT version()` release string. The
dialect therefore borrows one connection at `Initialize` and reads diagnostics — **it issues no
`SELECT version()` of its own** for internal pools. This removes an entire class of "probe SQL differs
per mode" problems (`SELECT version()` vs `SELECT version() FROM dual`) and keeps startup to one
round trip that the pool would pay anyway.

Consequences:

- `SkipInitializeWithVersion` only suppresses version *recording*; mode resolution is not skippable,
  because SQL generation depends on it.
- `IdentityStatus == IdentityUnavailable` or an empty `Release` yields an unknown version, not an error.
  Unknown versions disable unverified gates (§10) and never change SQL generation for verified features.
- A metadata read failure is an `Initialize` error, not a silent PG fallback.

### 5.2 Resource ownership on failure

GORM v1.31.2 closes the pool obtained from `db.DB()` when `Dialector.Initialize` fails. Therefore:

- Build the internal pool as a **local candidate** and attach it to `db.ConnPool` only after every
  fallible step (metadata read, connector creation) succeeded.
- If early attachment is unavoidable, clear `db.ConnPool` and `db.Statement.ConnPool` before returning
  the error so GORM cannot close a pool the dialect does not own.
- Never close an external `Conn`; the caller owns it.
- Offline tests must prove that a failed `gorm.Open` leaves a caller-supplied pool and an open
  transaction usable.

---

## 6. Dialect behavior

### 6.1 Identifiers (`QuoteTo`)

One implementation for all modes: wrap in `"`, double any embedded `"`, and pass through dotted segments
individually. A segment that is already quoted (`"x"`, `` `x` ``, `[x]`) is preserved only when it is
well formed; otherwise it is escaped like any other name, so the output always balances. Each segment is
truncated to the server's 63 bytes here, which is the single place identifiers are written.
double-quoted, because the driver's lexer accepts all three forms. Identifiers are **never** uppercased:
GORM's `NamingStrategy` produces lowercase snake_case, and consistent quoting makes the name exact in
every mode, including Oracle mode's uppercase folding for unquoted names. This deliberately differs from
Oracle-client conventions and is documented in the README.

### 6.2 Placeholders (`BindVarTo`)

Always `?`. The driver rewrites `?` to `$n` per statement, so generated SQL must never contain `$n` and
must never contain bare `:name` (PG mode would treat it as a named bind; compatibility modes would pass
it to the server). Literal `?` inside strings, comments, or dollar-quoted bodies is safe: the driver's
lexer skips quoted regions.

### 6.3 `DefaultValueOf` and `Explain`

- `DefaultValueOf` returns `clause.Expr{SQL: "DEFAULT"}`.
- `Explain` uses `logger.ExplainSQL(sql, nil, '\'', vars...)`; both the driver and GORM expect `?`
  placeholders in the rendered SQL.

### 6.4 Pagination and locking

- `LIMIT`/`OFFSET` use GORM's native builders in every mode: `LIMIT ? OFFSET ?` is accepted live in all
  four (compatibility.md), so no clause override exists.
- `FOR UPDATE` and `FOR SHARE` are both accepted in all four modes, so GORM's `FOR` builder is kept
  unchanged and `SHARE` is never silently promoted to an exclusive lock.

### 6.5 Create, RETURNING and generated keys

GORM uses `RETURNING` when the dialect lists it in `CreateClauses`; otherwise it falls back to
`LastInsertId`. The driver's `LastInsertId` is opt-in, single-row, and limited to one generated integral
column — and returns a typed error (never `0`) everywhere else. Therefore:

- Default: `CreateClauses = [INSERT, VALUES, ON_CONFLICT, RETURNING]`, exactly like the GORM PostgreSQL
  driver. GORM adds `clause.Returning` for default-valued primary keys and scans the result into the
  model; batch inserts keep input order.
- `WithoutReturning: true` is an explicit escape hatch for pools/proxies that reject `RETURNING`. It
  restores the driver's opt-in `LastInsertId` path and its documented limits; the dialect documents the
  loss (no key population for batch inserts, typed errors for unsupported shapes) and never invents
  `MAX(id)` fallbacks or write replays. Because that capture is opt-in, the same mode also requires
  `get_last_insert_id=true` in the DSN; without it Create fails with the driver's typed unavailable
  error, which the dialect propagates instead of papering over. As of go-kingbase v0.1.2 the capture
  answers in all four modes (verified live by `Test*WithoutReturning`), so this is no longer a
  `pg`-only path.
- `RETURNING` is accepted live in all four modes (including SQL Server mode with a `serial` key), so it
  stays in `CreateClauses` for every profile.

### 6.6 Upsert

`ON CONFLICT … DO UPDATE` and `… DO NOTHING` are accepted by the server in **all four** modes, so the
dialect keeps GORM's own `ON CONFLICT` builder through `CreateClauses` and registers no override. The
alternative forms are also accepted (`ON DUPLICATE KEY UPDATE` in MySQL mode, `MERGE` in
Oracle/SQL Server mode) but are unnecessary, so no `MERGE` create callback exists and an upsert never
needs statement reconstruction. An upsert by primary key sends the explicit key, which is why SQL Server
mode uses `serial` rather than an `IDENTITY` column (§7).

### 6.7 Savepoints

Implement `SavePointerDialectorInterface`: `SAVEPOINT <name>` and `ROLLBACK TO SAVEPOINT <name>`.
Names are quoted identifiers, matching GORM's `nested_transaction` usage.

---

## 7. Data types

`DataTypeOf` is mode-driven. Rules that apply everywhere:

1. An explicit `gorm:"type:..."` tag always passes through unchanged; the dialect never second-guesses it.
2. String sizing: `Size` > 0 → `varchar(n)`-family; otherwise `DefaultStringSize`; otherwise the mode's
   long-text type (`text`, `clob`, `longtext`, `nvarchar(max)`). No universal `191` default.
3. A Go width has **one** spelling for signed and unsigned types, and that spelling is also the
   auto-increment base type: `smallint`/`integer`/`bigint`/`bigint` in `pg` and `oracle`,
   `smallint`/`int`/`bigint`/`bigint` in `mysql` and `sqlserver`. A primary key and the foreign keys
   that reference it are therefore textually identical, which the server requires (`SQLSTATE 42804`
   or `42830` otherwise). Auto-increment keys add `GENERATED BY DEFAULT AS IDENTITY` in `pg`, `oracle`
   and `mysql`; SQL Server mode rejects that clause and its `IDENTITY` columns reject the explicit key
   an upsert by primary key sends (`SQLSTATE 428C9`), so it uses `smallserial`/`serial`/`bigserial`,
   which allows explicit keys and still populates generated ones through `RETURNING`.
4. `uint64` is `bigint`, so its range stops at 2^63-1 and the server rejects a larger value instead of
   truncating it. The alternative (`numeric(20,0)`) was rejected because it made every `uint`/`uint64`
   association fail: a foreign key must have the same type as the key it references, and an identity key
   cannot be numeric (`identity column type must be tinyint, smallint, integer, bigint or int16`,
   `SQLSTATE 22023`, live). Exact decimals beyond 2^63 remain available through `type:decimal(p,0)`.
5. Time columns use the driver's verified `time.Time` contract (years 1..9999) and default to
   `timestamptz(p)` in **every** mode. A zone-less `datetime`/`TIMESTAMP` column drops the offset and
   reads back as UTC, shifting the instant by the client's offset, and SQL Server mode's `datetime`
   rejects the offset text outright (`SQLSTATE 22007`); a caller that wants wall-clock semantics passes
   an explicit `type:` tag.
   AutoMigrate never converts a legacy zone-less column: the server rejects the implicit cast
   (`SQLSTATE 42804`), so the normalized view reports it as equivalent and the conversion stays an
   explicit `USING` migration the caller owns.
6. Arrays and named types require explicit `type:` tags; the dialect never infers either from a Go
   slice.

Per-mode mappings, each accepted by the live deployment in that mode:

**`pg` mode** (baseline, verified first)

| `schema.DataType` | SQL type |
| --- | --- |
| Bool | `boolean` |
| Int (8/16/32/64) | `smallint` / `integer` / `bigint` / `bigint` |
| Uint (8/16/32/64) | same as Int (rule 3); an auto-increment key adds the identity clause |
| Float | `numeric(p,s)` / `real` / `double precision` |
| String | `varchar(n)` / `text` |
| Time | `timestamptz(p)` (default precision 6) |
| Bytes | `bytea` |
| Custom | pass-through `type:` tag |

**`oracle` mode**

| `schema.DataType` | SQL type |
| --- | --- |
| Bool | `boolean` (strict domain, decoded as `bool`). Oracle-style `NUMBER(1)` also scans into `bool` — `database/sql` converts int 0/1 — but it accepts 2..9, which then fail at scan time; use it only through an explicit `type:` tag for Oracle-schema interop |
| Int (8/16/32/64) | `smallint` / `integer` / `bigint` / `bigint` — integral, so an identity key and the foreign keys that reference it share one type |
| Uint (8/16/32/64) | same as Int |
| Float | `numeric(p,s)` / `real` / `double precision` (`BINARY_FLOAT` is rejected by the server) |
| String | `VARCHAR2(n)` / `CLOB` |
| Time | `timestamptz(p)`; a zone-less `TIMESTAMP(p)` stays available through a `type:` tag |
| Bytes | `BLOB` (`RAW(n)` is rejected by the server) |
| Custom | pass-through |

**`mysql` mode**

| `schema.DataType` | SQL type |
| --- | --- |
| Bool | `boolean` (the driver decodes MySQL `BIT` as a bit string, never `bool`; `tinyint(1)` scans only 0/1, the same caveat as `NUMBER(1)`) |
| Int (8/16/32/64) | `smallint` / `int` / `bigint` / `bigint` |
| Uint (8/16/32/64) | same as Int |
| Float | `decimal(p,s)` / `float` / `double` |
| String | `varchar(n)` / `longtext` |
| Time | `timestamptz(p)`; a zone-less `datetime(p)`/`timestamp(p)` stays available through a `type:` tag |
| Bytes | `varbinary(n)` / `blob` |
| Custom | pass-through |

**`sqlserver` mode**

| `schema.DataType` | SQL type |
| --- | --- |
| Bool | `bit` (the driver decodes SQLServer `bit` as `bool`) |
| Int (8/16/32/64) | `smallint` / `int` / `bigint` / `bigint`; auto-increment keys use `smallserial` / `serial` / `bigserial` / `bigserial` (rule 3) |
| Uint (8/16/32/64) | same as Int |
| Float | `decimal(p,s)` / `real` / `float` |
| String | `nvarchar(n)` / `nvarchar(max)` |
| Time | `timestamptz(p)`; `datetime`/`smalldatetime` exist but reject the driver's offset text, so they stay available only through a `type:` tag |
| Bytes | `varbinary(n)` / `varbinary(max)` |
| Custom | pass-through |

Any row that live acceptance rejects is corrected in the profile **and** the matrix; a mapping is never
"fixed" by relaxing a test.

---

## 8. Migrator

The Migrator embeds `migrator.Migrator` and reuses it wherever the generic code is already
PostgreSQL-compatible — which is most of it:

| Kept from the generic migrator | Why it already fits |
| --- | --- |
| `HasColumn`, `HasConstraint` | `information_schema.columns`/`table_constraints` queries |
| `CreateTable`, `AddColumn` | the `ALTER TABLE`/`CREATE TABLE` forms are standard SQL; the overrides add the column comments the generic definition cannot carry |
| `RenameColumn`, `DropColumn` | `ALTER TABLE` forms are standard SQL |
| `CreateConstraint`, `DropConstraint` | `ALTER TABLE … ADD/DROP CONSTRAINT` |
| `MigrateColumnUnique`, `AutoMigrate` | diffing driven by `ColumnTypes`, which now also reports the GORM-named single-column unique constraint |

| Overridden | Why the generic code does not fit |
| --- | --- |
| `CurrentDatabase` | the generic implementation runs MySQL's `SELECT DATABASE()`; the catalog filters need the current **schema** |
| `HasIndex` | generic uses MySQL's `information_schema.statistics`, which does not exist on PostgreSQL wire |
| `DropIndex` | generic emits MySQL's `DROP INDEX name ON table` form |
| `RenameIndex` | generic emits MySQL's `ALTER TABLE … RENAME INDEX` |
| `GetIndexes` | generic reports "not supported"; index columns come from `pg_index`/`pg_attribute`. `indkey` is read as text and resolved through a second `pg_attribute` query: an array cast such as `int2[]` is rejected by the SQL Server mode, which reads the brackets as a quoted identifier |
| `TableType` | generic reports "not supported" |
| `HasTable` | the generic lookup compares the untruncated name, which the MySQL compatibility mode never matches; the override truncates to the server's 63 bytes first |
| `CreateIndex` | generic appends MySQL's `COMMENT '…'` clause, drops a partial index's `WHERE`, and writes `USING` after the column list; the override spells `CREATE [UNIQUE] INDEX [CONCURRENTLY] … [USING method] (columns) [option] [WHERE predicate]` and applies the index comment as a separate `COMMENT ON INDEX` |
| `ColumnTypes` | Fills in what a `RowDescription` cannot carry, from the catalog, one query per table and only when a column needs it: the declared width SQL Server mode leaves unreported (`pg_attribute.atttypmod`, with the mode's `nvarchar(max)` sentinel reported as unknown), nullability (`is_nullable`), the default value (`column_default`, normalized past the cast the server adds), the column comment (`pg_description`), and the GORM-named single-column unique constraint (`information_schema.table_constraints`/`key_column_usage`). Without the width a `size:` change is invisible (character **and** binary); without nullability no `not null` change can be detected; without the default every `default:` tag would look like a change; without the comment or the unique constraint neither can be migrated. A failed catalog query is logged and the answers that did arrive are kept |
| `AlterColumn` | GORM's generic form puts `FullDataTypeOf` — the whole column definition, including `NOT NULL` and `DEFAULT` — into `ALTER … ALTER COLUMN … TYPE`, which the server rejects (`SQLSTATE 42601`) in three of the four modes. The override emits the statements the server accepts: `DROP DEFAULT`, `TYPE <type>` with the type inlined, then `SET DEFAULT <expr>` when the model declares one. The default is cleared first because the server revalidates it against the new type, and SQL Server mode's `bit` column above a boolean default rejects the `TYPE` step otherwise. Nullability is applied separately (§8 `MigrateColumn`) |
| `MigrateColumn` | Wraps the generic call in a normalized column view: the driver reports internal type names (`INT8`, `FLOAT8`, `BYTEA`, `NUMERIC`) and byte widths (`Length()=8` for `int8`, `float8`, `timestamptz`), which the generic comparison treats as SQL spellings and character lengths. Live, that produced `ALTER COLUMN … TYPE bigint GENERATED BY DEFAULT AS IDENTITY` on every second `AutoMigrate` (SQLSTATE 42601) in `pg`, and spurious `ALTER COLUMN` statements in the other three modes. The wrapper maps the reported names to each mode's generated base spelling (per-profile `typeAliases`) and reports `Length()` only for character and binary types, through the column view. Defaults keep GORM's comparison. It then applies nullability (`SET`/`DROP NOT NULL`) and the declared column comment itself, for two reasons: GORM's only branch for nullability spells `ALTER COLUMN … TYPE`, which cannot change a constraint and is a syntax error with `NOT NULL` in three modes (and SQL Server mode's `TYPE` form silently drops an existing `NOT NULL`), and its only branch for a comment re-runs that whole type change when a `COMMENT ON COLUMN` suffices. A comment is only ever set, never cleared, so a comment added directly in the database survives AutoMigrate. A test asserts that a repeated `AutoMigrate` issues no `ALTER TABLE` at all |
| `HasColumn`, `HasConstraint`, `DropConstraint`, `MigrateColumnUnique`, `ColumnTypes` | Read or address the schema named by a schema-qualified `TableName()`: catalog queries bind the explicit schema instead of `current_schema()`, the `ColumnTypes` probe uses the qualified table, and unique-constraint names use GORM's full `schema.table` spelling |
| `CreateTable`, `AddColumn`, `AlterColumn`, `DropColumn`, `RenameColumn` | Reset GORM's `PreparedStmtDB` cache after column-changing DDL, because a cached statement still describes the old table shape |

Feature flags (`Config.DontSupportRenameIndex`, `DontSupportRenameColumn`, `DontSupportNullAsDefaultValue`,
…) are set per mode only where verified; the default is "supported", and a mode that rejects a DDL form
gets its flag plus a regression test.

`information_schema` is the primary catalog because it is standard and least likely to be hidden by a
compatibility mode; `pg_catalog` is used only where it carries data `information_schema` lacks, which is
why `ColumnTypes` reads `atttypmod` and the comment (`pg_description`) there, while `is_nullable`, the
default value and the unique constraint come from `information_schema`. A schema-qualified `TableName`
(`schema.table`) is split into schema and bare table for every catalog lookup and DDL statement; a table
with no qualifier keeps filtering on `current_schema()`. AutoMigrate never creates named types, arrays, or
extensions.

---

## 9. Error translation

`Translate(err)` uses `errors.As` for `*kingbase.Error` and maps `Code` (SQLSTATE):

| SQLSTATE | GORM error |
| --- | --- |
| `23505` unique violation | `gorm.ErrDuplicatedKey` |
| `23503` foreign key violation | `gorm.ErrForeignKeyViolated` |
| `23514` check violation | `gorm.ErrCheckConstraintViolated` |
| `42703` undefined column | `gorm.ErrInvalidField` |

Rules:

- Unmatched errors are returned unchanged; non-driver errors pass through.
- Mode-specific server codes (Oracle-style `ORA-…`, MySQL errno) are mapped **only** after a live
  capture proves what the PG-wire error actually carries in that mode. No code is added from
  documentation or vendor folklore.
- `*kingbase.UncertainError` is never converted into a retry-friendly error and never into a sentinel
  that triggers GORM-side retries; it is returned as-is with the driver's message.
- Translation is opt-in through `gorm.Config{TranslateError: true}`, as GORM requires.

---

## 10. Version and capability gating

`version.go` records the raw startup version and the `SELECT version()` release string captured by the
driver. No parser is committed yet: nothing gates on a version, and a parser written before its first
consumer is unverified code. The first gate that needs one adds it together with its live acceptance
record. It exposes:

```go
func (d *Dialector) ServerVersion() string
func (d *Dialector) Mode() kdriver.CompatibilityMode
func (d *Dialector) ModeVerified() bool
```

Rules:

- **No feature gate exists until a live acceptance record justifies it.** The default for an unknown
  version is "use only verified behaviour", not "assume the newest".
- A gate may only *disable* a form; it may never enable an unverified one.
- Version parsing failures are recorded, not fatal.

---

## 11. Driver extensions outside the Dialector

`options.go` provides a single pinned-connection helper; it does not wrap the driver:

```go
// WithConn reuses the current *sql.Conn, or borrows one from a plain pool and
// returns it. It rejects transaction contexts, whose owner must pass the
// *sql.Tx instead. It returns fn's value alongside fn's error.
func WithConn[T any](db *gorm.DB, fn func(ctx context.Context, conn *sql.Conn) (T, error)) (T, error)
```

- `WithConn` handles three pool shapes: the `*sql.Conn` a statement is already pinned to (used as is),
  a plain `*sql.DB` (a connection is borrowed and returned), and a `*gorm.PreparedStmtDB` (unwrapped,
  because the statement cache is irrelevant to a raw handle). A `*sql.Tx` and a
  `*gorm.PreparedStmtTX` both yield `ErrTransactionConnection`; no statement is ever run on a second
  connection inside a transaction.
- `TxConn` returns the `*sql.Tx` a statement is pinned to, unwrapping `*gorm.PreparedStmtTX`. It is
  the handle COPY IN and cursors need inside a transaction, where a `tx.Statement.ConnPool.(*sql.Tx)`
  assertion fails as soon as `PrepareStmt` wraps the transaction.
- COPY IN (`CopyIn*`) must run on the transaction's `*sql.Tx` (the driver serves `COPY … FROM STDIN`
  through `Tx.Prepare` only), COPY OUT is read through `conn.QueryContext`, a cursor belongs to its
  transaction, and a listener owns its own connection. Handles must not outlive their owner.
- `sql.Out` routine arguments need no helper: GORM's `Raw` already passes `sql.Out` through.
- `ConnectionMetadata` is reachable through `WithConn` for per-connection diagnostics.
- `example_test.go` carries compile-checked examples for COPY OUT, COPY IN, cursors, listeners,
  `sql.Out` and `ConnectionMetadata`; they carry no output block. The integration suite's
  `Test*ExtensionBridge` exercises metadata, COPY text/binary and a cursor live in all four modes.

---

## 12. Test strategy

1. **Offline unit tests** (no server): input exclusivity and mode precedence, `QuoteTo` cases,
   `DataTypeOf` per mode, `BindVarTo`, `Explain`, `DefaultValueOf`, error translation, version recording,
   and DryRun SQL snapshots per mode. The offline path is a real configuration, not a test hook: an
   external `Conn` with a concrete `Mode` and `SkipInitializeWithVersion` reaches `Initialize` without a
   server, and a recording pool captures the SQL that DDL and DML would send. No unexported test seam
   exists.
2. **Failure-path tests through `gorm.Open`**: prove that a failed `Initialize` leaves a caller-supplied
   pool and an open transaction usable (GORM closes `db.DB()` on failure). Implemented as
   `TestFailedOpenLeavesCallerPoolUsable`, with `TestInitializeRejectsInvalidInputs` covering the input
   branches.
3. **Integration tests**, build tag `integration`, one DSN per mode from the environment:
   `KINGBASE_PG_DSN`, `KINGBASE_ORACLE_DSN`, `KINGBASE_MYSQL_DSN`, `KINGBASE_SQLSERVER_DSN`.
   Coverage: CRUD, every association kind, transactions/savepoints, AutoMigrate and incremental DDL,
   index DDL (`HasIndex`, `GetIndexes`, `RenameIndex`, `DropIndex`), the zone-less-time guard,
   generated-key population (single and batch), upsert per mode, pagination, two-session locking
   (`NOWAIT`/`SKIP LOCKED`), prepared statements, `WithoutReturning`, the query surface, type and
   calendar boundaries, identifier truncation, sizing options, migration conflicts and error
   translation, schema-qualified tables, prepared-statement migration/re-prepare, session reset, the
   extension bridge and arrays. A missing DSN is a **skip**, never a pass. Test functions are named `TestPg…`,
   `TestOracle…`, `TestMySQL…`, `TestSQLServer…` so the documented `-run` filters select them; a filter
   that matches no test reports success with nothing run and is never acceptance.
4. **Cross-mode matrix runner** (`cmd/gorm-kbtest`, G54): one binary that runs the same case list against
  every configured mode and writes a JSON report with pass/fail/skip counts, so mode
   parity is measurable instead of asserted.
5. **Benchmarks and fuzz targets** (`bench_test.go`): `QuoteTo` and `DataTypeOf` benchmarks, and fuzz
   targets that keep quoting and the logged-SQL formatter total and deterministic.

---

## 13. CI/CD

| Workflow | Trigger | Content |
| --- | --- | --- |
| `ci.yml` | push to `master`/`main`/`develop` and tags `v*`, PR, manual | Linux test job (`go test ./...` offline, root-package coverage floor 96% with artifact, integration-suite **compile** check); platform job on Linux arm64/Windows/macOS (build, vet, unit tests); lint (gofmt, `go mod tidy -diff`, actionlint, golangci-lint); Linux race job; five-target CGO-disabled cross-build; tag-only release job gated on all five jobs |
| `codeql.yml` | push to `master`/`main`/`develop` and tags `v*`, PR, weekly, manual | Go static analysis |
| `release.yml` | `workflow_call` from the `ci.yml` release job | changelog from git history, prerelease classification, GitHub release; no duplicate tests or builds |
| `dependabot.yml` | weekly | grouped GitHub Actions and Go module updates |

Rules:

- CI never requires a live database. Live acceptance is an explicit, local, documented run; CI only
  proves the integration suite compiles.
- Coverage is measured on the library root package (`.`) so the live acceptance runners in `cmd/`
  do not dilute the denominator; `go test ./...` still runs every offline package test.
- A tag release is created only after test, platform, lint, race and build all pass. Prerelease tags
  (`rc`, `alpha`, `beta`, `pre`, `dev`, `snapshot`, `nightly`) are published as prereleases and are
  not marked latest.
- `golangci-lint` config is committed (`.golangci.yml`); `gofmt -l` and `go mod tidy -diff` must be clean.
- `.gitattributes` normalizes every text file to LF (`* text=auto eol=lf`) so a Windows checkout with
  `core.autocrlf=true` cannot make `gofmt -l` disagree with Linux CI.
- A release is cut only from a commit whose development plan shows every M-phase task `✅` for the
  claimed scope.

---

## 14. Milestones

| Phase | Scope | Acceptance |
| --- | --- | --- |
| **M0** | Repository skeleton: module, docs, CI/CD, lint, gitignore, gitattributes | `go build ./...`, `go vet ./...`, `go mod tidy -diff` and `gofmt -l` clean; workflow files present; docs reviewed |
| **M1** | Fully usable **`pg` mode**: Config/entry points, metadata-driven mode resolution, Initialize, quoting, placeholders, types, RETURNING create, Migrator, error translation | Offline snapshots pass; live PG-mode CRUD/associations/transactions/migrations/generated keys/upsert/pagination pass with recorded versions |
| **M2** | **`oracle` and `mysql` modes**: type tables, upsert, locking, pagination, Migrator catalog verification, error codes | Live CRUD/migrations/upsert per mode; every profile cell confirmed or replaced by a verified form |
| **M3** | **`sqlserver` mode**, cross-mode matrix runner, `compatibility.md`, extension bridge docs | Live sqlserver acceptance; matrix report across all four modes; documented extension examples |

M1 acceptance record (2026-12-01): KingbaseES V009R001C010, `ConnectionMetadata` reports
`server_version="12.1"`, `mode=pg`, `ModeVerified=true`, go-kingbase v0.1.1. All nine tests that existed
at that milestone
pass (`CRUD`, generated keys single and batch, upsert, pagination and locking, savepoints, error
translation, type round-trips including a `uint64` upper-bound value, incremental `AutoMigrate`,
concurrent writes).

M2/M3 mode acceptance record (2026-12-02, same deployment, `ModeVerified=true` in every mode): the
eleven cases run under `TestOracle…`, `TestMySQL…` and `TestSQLServer…` — 33 more passes, 0 fail, 0 skip.
The two later cases cover index DDL in every mode (`HasIndex`, `GetIndexes` with real column lists,
`RenameIndex`, `DropIndex`) and the zone-less-time-column guard.
`golangci-lint run --build-tags=integration ./...` reports 0 issues. `docs/compatibility.md` carries the
accepted and rejected spelling probes; the M3 matrix runner (G54) and extension bridge (G56/G57) are the
remaining M3 items.

Post-M3 acceptance record (2026-12-15, `172.16.2.101`, KingbaseES V009R001C010, `server_version` 12.1,
go-kingbase v0.2.0, TLS `sslmode=require`): 29 cases per mode, 115 passed, 0 failed, 1 skipped
(`TestSQLServerArrays`, because SQL Server mode rejects the `[]` syntax). This run covers schema-qualified
tables, prepared-statement cache reset and re-prepare, session reset, the extension bridge, arrays in
the three supporting modes, error translation `23514`/`42703`, aborted-transaction commit handling,
`DropTable` with a dependent foreign key, and the column-comment, unique, check and index-comment DDL
added after the previous acceptance run.

v0.3.0 upgrade record (2026-12-23, offline only): the module moves to go-kingbase v0.3.0 and declares
Go 1.27.0, the driver's new baseline. v0.3.0 fixes COPY completion errors being masked by stream-state
errors; its exported API is unchanged. Under Go 1.27.5, `go build`, `go vet`, `go test`, `go test -race`,
the integration compile check, `gofmt -l` and `go mod tidy -diff` pass. The four-mode live
re-validation on v0.3.0 is pending, so the 2026-12-15 v0.2.0 run above remains the latest live evidence.

---

## 15. Risks and open questions

| # | Risk/question | Mitigation |
| --- | --- | --- |
| R1 | Compatibility modes may reject PG-native syntax (`LIMIT`, `ON CONFLICT`, `RETURNING`) | Verified live: all four modes accept them, so the dialect emits the native forms and a mode without a profile fails closed. Re-run the matrix after a driver or server upgrade |
| R2 | The driver is pre-1.0 (`v0.3.0`); its API may change | Pin the version, depend only on `Config`/`Connector`/`ConnectionMetadata`/`Error`, and re-run the matrix on every upgrade |
| R3 | `ModeVerified=false` (declared, no server evidence) could hide a mismatch | The driver already fails known conflicts; record and surface the flag, and document that unverified modes are best-effort |
| R4 | Oracle-mode identifier case conventions differ from `"lowercase"` quoting | Always quote; never uppercase; document the deviation and its migration implication |
| R5 | A `uint64` cannot be both exact and association-friendly | One integral spelling per width keeps keys and foreign keys identical, so `uint64` stops at 2^63-1 and the server rejects a larger value instead of truncating it. Exact decimals stay available through `type:decimal(p,0)`; the boundary and the rejection are tested live |
| R6 | `RETURNING` unsupported behind some proxies | `WithoutReturning` escape hatch with documented limits; never fall back to `MAX(id)` or replay writes |
| R7 | GORM closes `db.DB()` when `Initialize` fails | Attach the pool last, detach on early failure, and test caller-pool usability through `gorm.Open` |
| R8 | Numeric/money arrive as exact decimal text | Document `string`/scanner usage; test `float64` and `string` paths |
| R9 | `sslmode` defaults to `require`; a plaintext listener fails to connect | Examples always pass `sslmode`; README explains the default and the no-downgrade rule |
| R10 | MySQL mode is often mistaken for a MySQL server | Name the modes explicitly in docs and errors (`kingbase (mysql compatibility mode)`) |
| R11 | `MERGE` upserts cannot be expressed through GORM's `VALUES` builder | Not needed: `ON CONFLICT` is accepted in every mode, so GORM's builder is kept and no statement is reconstructed |
| R12 | One mode per `*gorm.DB` is not obvious to users | Documented; the driver's connector pins the mode; mismatches fail at connect |
| R13 | `[]byte` parameters were sent as UTF-8 text, so non-UTF-8 `bytea` values failed (SQLSTATE 22021) | Fixed in go-kingbase v0.1.1; the dependency is pinned and `TestPgTypes` writes NUL and `0xff` bytes so a regression fails loudly |
| R14 | Driver column metadata reports internal type names and byte widths, which GORM's migrator misreads | `Migrator.MigrateColumn` normalizes the view per mode (§8); `Test*AutoMigrateIncremental` re-runs `AutoMigrate` against a live database and asserts that no `ALTER TABLE` is issued |
| R15 | Zone-less time columns shift the instant, and SQL Server's `datetime` rejects the driver's offset text | Every mode defaults to `timestamptz(p)`; a zone-less column needs an explicit `type:` tag and caller-managed zones |
| R16 | The driver exposes no character length in SQL Server mode, although the server keeps `atttypmod` | Closed here: `Migrator.ColumnTypes` fills the length from `pg_attribute.atttypmod` for text columns the driver leaves lengthless, so a `size:` change is applied in every mode. `Test*MigratorDDL` and `Test*MigrationConflicts` assert it. A go-kingbase fix that reports the `sys` character families is in flight; the fallback goes quiet once it lands and can then be deleted. The same override also reports `nvarchar(max)` as unknown instead of the mode's sentinel width |
| R17 | The driver captured `LastInsertId` only in `pg` mode, so `WithoutReturning` could not recover a generated key elsewhere | Closed by go-kingbase v0.1.2; `Test*WithoutReturning` asserts the captured key in every mode |
| R18 | The driver's timestamptz decoder rejected the year-10000 wall clock a UTC+8 session renders for the last instant of 9999 | Closed by go-kingbase v0.1.2; `Test*TypeBoundaries` round-trips `9999-12-31T23:59:59.999999Z` |
| R19 | The driver's result metadata carries no nullability, so GORM's generic comparison cannot see a `not null` change | Closed here: `ColumnTypes` reads `information_schema.columns.is_nullable` and `MigrateColumn` emits `SET`/`DROP NOT NULL`. `Test*MigrationConflicts` asserts both directions, and that a repeated `AutoMigrate` stays silent |
| R20 | GORM's generic `AlterColumn` puts `NOT NULL`/`DEFAULT` inside the `ALTER … TYPE` clause, which the server rejects, so any `default:` tag (or a not-null column whose type changes) failed the second `AutoMigrate` with `SQLSTATE 42601` | Closed here: `ColumnTypes` reports the catalog default and the `AlterColumn` override emits `TYPE`, `SET DEFAULT`/`DROP DEFAULT` and lets `MigrateColumn` apply nullability. `Test*MigrationConflicts` changes a default and a width on a not-null column, and asserts a repeated run stays silent |

---

## 16. Open decisions

| # | Decision | Default taken here |
| --- | --- | --- |
| D1 | Module path / GitHub owner | `github.com/cocosip/gorm-kingbase`, matching the driver and the reference project |
| D2 | License | Apache License 2.0, matching the base driver; `LICENSE` is committed and the README states it |
| D3 | Minimum Go version | 1.27.0, the driver's baseline |

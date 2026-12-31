# gorm-kingbase compatibility matrix

This document records the live evidence behind every mode claim. A row is only marked **verified** after
an integration run against the deployment below; a `verify` cell from an earlier design draft is never
carried here.

## Environment

| Component | Value |
| --- | --- |
| Server | KingbaseES V009R001C010, `server_version` `12.1`, `172.16.2.101`, four instances, TLS on (matrix run uses `sslmode=require`) |
| Modes and ports | `oracle` 54321, `mysql` 54322, `pg` 54323, `sqlserver` 54324 (database `appdb`) |
| Driver | `github.com/cocosip/go-kingbase` v0.2.0 (the last live acceptance run; the module now pins v0.4.0) |
| GORM | `gorm.io/gorm` v1.31.2 |
| Dialector | `github.com/cocosip/gorm-kingbase` (this module) |
| Last full acceptance run | 2026-12-15, go-kingbase v0.2.0, 29 integration cases per mode, 115 pass, 0 fail, 1 skip (SQL Server `Test*Arrays`: server rejects `[]`) |
| Pinned baseline | go-kingbase v0.4.0 on Go 1.27.0; offline suite green, live re-validation pending |
| Re-validation | v0.4.0 pending: next full four-mode run against the deployment above |

The feature rows below record the 2026-12-15 live run on go-kingbase v0.2.0. Since then v0.3.0 fixed
COPY completion errors being masked by stream-state errors and raised the driver's Go baseline to
1.27.0; v0.4.0 adds vendor-compatible PG-mode `:n`/`$name` binds and live TLS acceptance, and its
exported API is unchanged. Rows stay attributed to the run that verified them until the v0.4.0
re-validation completes.

## Feature × mode

`✅` verified live · `◐` implemented, live verification pending · `—` not applicable · `☐` not implemented.

| Feature | `pg` | `oracle` | `mysql` | `sqlserver` | How it was verified |
| --- | --- | --- | --- | --- | --- |
| Mode resolution from connection metadata | ✅ | ✅ | ✅ | ✅ | `Dialector.Mode()`/`ModeVerified()` logged by every integration test |
| Identifier quoting (`"` everywhere) | ✅ | ✅ | ✅ | ✅ | every table/column in the suite is quoted |
| `?` placeholders (driver rewrites to `$n`) | ✅ | ✅ | ✅ | ✅ | offline `TestModeSQLSnapshots`, all CRUD SQL |
| `RETURNING` on create | ✅ | ✅ | ✅ | ✅ | single and batch generated keys |
| Pagination `LIMIT`/`OFFSET` | ✅ | ✅ | ✅ | ✅ | `Test*PaginationAndLocking` |
| `FOR UPDATE` / `FOR SHARE` | ✅ | ✅ | ✅ | ✅ | `Test*PaginationAndLocking`, `TestModeSQLSnapshots` |
| Upsert `ON CONFLICT … DO UPDATE` / `DO NOTHING` | ✅ | ✅ | ✅ | ✅ | `Test*Upsert` |
| Savepoints | ✅ | ✅ | ✅ | ✅ | `Test*Savepoint` |
| AutoMigrate + incremental DDL | ✅ | ✅ | ✅ | ✅ | `Test*AutoMigrateIncremental` (a repeated run must issue no `ALTER TABLE`) |
| Error translation (`23505`, `23503`) | ✅ | ✅ | ✅ | ✅ | `Test*ErrorTranslation`; the driver reports the same SQLSTATE in every mode |
| Error translation (`23514` check, `42703` undefined column) | ✅ | ✅ | ✅ | ✅ | `Test*ErrorTranslation`; offline `TestTranslate` pins all mappings |
| `uint64` integral column, capped at 2^63-1 | ✅ | ✅ | ✅ | ✅ | `Test*Types` writes `math.MaxInt64` and asserts a larger value is rejected |
| Binary round-trip with non-UTF-8 bytes | ✅ | ✅ | ✅ | ✅ | `Test*Types` writes `0x00 0xff 0xfe` |
| Associations (foreign key, preload, soft delete) | ✅ | ✅ | ✅ | ✅ | `Test*Associations` with `uint` keys, a `foreignKey` tag, `DeletedAt` and an orphan insert |
| Has-one, belongs-to, many2many, polymorphic | ✅ | ✅ | ✅ | ✅ | `Test*AssociationsExtended` (member rows in the join table, both polymorphic directions) |
| Transactions: commit, error rollback, nested savepoint, panic rollback | ✅ | ✅ | ✅ | ✅ | `Test*Transaction` |
| `PrepareStmt: true` | ✅ | ✅ | ✅ | ✅ | `Test*PrepareStmt` (create, update, upsert, delete) |
| Second-session locking (`NOWAIT`, `SKIP LOCKED`) | ✅ | ✅ | ✅ | ✅ | `Test*LockingModes`: the locked row returns `55P03` for `NOWAIT` and is skipped by `SKIP LOCKED` |
| Query surface: `CreateInBatches`, `FirstOrCreate`, conditional `Update`, `Pluck`, `Distinct`, `Group`/`Having` | ✅ | ✅ | ✅ | ✅ | `Test*QuerySurface` |
| Integer edges, year 1/9999, exact decimal into `string` | ✅ | ✅ | ✅ | ✅ | `Test*TypeBoundaries` |
| 63-byte identifier truncation | ✅ | ✅ | ✅ | ✅ | `Test*NamingAndOptions`: the catalog keeps the truncated name and `HasTable` agrees |
| `DefaultStringSize`, `DisableDatetimePrecision` | ✅ | ✅ | ✅ | ✅ | `Test*NamingAndOptions` asserts the generated DDL |
| Migration conflicts: wider column, `not null` change, default change, view/table name clash, rename onto a table | ✅ | ✅ | ✅ | ✅ | `Test*MigrationConflicts`: the size change, `SET`/`DROP NOT NULL` and `SET`/`DROP DEFAULT` are applied once, then a repeated `AutoMigrate` issues no `ALTER` |
| `WithoutReturning` insert | ✅ | ✅ | ✅ | ✅ | `Test*WithoutReturning`: no statement carries `RETURNING`, and `get_last_insert_id` recovers the key in every mode |
| Index tags in `CreateTable` | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` plus `Test*Associations` (the soft-delete index) |
| Migrator surface: `GetTables`, `TableType`, views, constraints, column DDL, rename | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` |
| Column comments (`comment:` tag) on create, add and migrate | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` (shaped table); unit tests pin the emitted `COMMENT ON COLUMN` |
| Single-column `unique` constraint creation and removal on an existing table | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` (the shaped table drops the tag and the constraint must go) |
| Check constraints (`check:` tag) through `HasConstraint`/`CreateConstraint` | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` (the shaped table declares `kb_it_name_checker`) |
| Index tag options: `type:`, `where:`, `comment:`, `option:` | ✅ | ✅ | ✅ | ✅ | `Test*MigratorDDL` (partial index and its comment); unit tests pin the SQL |
| `WithConn`/`TxConn` inside `PrepareStmt` transactions | ✅ | ✅ | ✅ | ✅ | `Test*PrepareStmt`; offline unit tests cover `*gorm.PreparedStmtTX` |
| Schema-qualified `TableName()` through migrator DDL and catalog queries | ✅ | ✅ | ✅ | ✅ | `Test*SchemaQualified`; offline schema catalog tests pin every query, including pre-quoted and spaced names |
| Prepared-statement cache reset after DDL | ✅ | ✅ | ✅ | ✅ | `Test*PreparedMigration` live smoke; offline `TestMigratorResetsPreparedStatements` pins the cache reset |
| Prepared handle survives `DEALLOCATE ALL` | ✅ | ✅ | ✅ | ✅ | `Test*PreparedReprepare` (go-kingbase v0.2.0) |
| Session state reset on pool checkout | ✅ | ✅ | ✅ | ✅ | `Test*SessionReset` (go-kingbase v0.2.0) |
| Extension bridge live: `WithConn`, `TxConn`, COPY text/binary, cursor | ✅ | ✅ | ✅ | ✅ | `Test*ExtensionBridge`; offline unit tests pin the pool shapes |
| Arrays (`kdriver.Array[T]` + `type:text[]`) | ✅ | ✅ | ✅ | — | `Test*Arrays`; SQL Server mode rejects the `[]` syntax and skips |
| `DropTable` with a dependent foreign key (`CASCADE`) | ✅ | ✅ | ✅ | ✅ | `Test*DropTableCascade`: parent drops, referencing child table remains |

The `WithConn` extension bridge (COPY, cursors, listeners, `sql.Out`, per-connection metadata) is
mode-independent: its pool handling is verified offline against real `*sql.DB`/`*sql.Conn`/`*sql.Tx`
values, and `Test*ExtensionBridge` now exercises metadata, COPY text/binary and a cursor against the
live server in all four modes.

## Type spellings

Generated by `DataTypeOf`. Every spelling below was accepted by the server in that mode.

| GORM type | `pg` | `oracle` | `mysql` | `sqlserver` |
| --- | --- | --- | --- | --- |
| Bool | `boolean` | `boolean` | `boolean` | `bit` |
| Int 8 / 16 / 32 / 64 | `smallint` / `integer` / `bigint` / `bigint` | `smallint` / `integer` / `bigint` / `bigint` | `smallint` / `int` / `bigint` / `bigint` | `smallint` / `int` / `bigint` / `bigint` |
| Uint 8 / 16 / 32 / 64 | same as Int | same as Int | same as Int | same as Int |
| Float 32 / 64 | `real` / `double precision` | `real` / `double precision` | `float` / `double` | `real` / `float` |
| Decimal (`precision` tag) | `numeric(p,s)` | `numeric(p,s)` | `decimal(p,s)` | `decimal(p,s)` |
| String with size | `varchar(n)` | `VARCHAR2(n)` | `varchar(n)` | `nvarchar(n)` |
| String without size | `text` | `CLOB` | `longtext` | `nvarchar(max)` |
| Bytes (`size` tag) | `bytea` | `BLOB` | `varbinary(n)` | `varbinary(n)` |
| Bytes (no size) | `bytea` | `BLOB` | `blob` | `varbinary(max)` |
| Time | `timestamptz(6)` | `timestamptz(6)` | `timestamptz(6)` | `timestamptz(6)` |
| Auto-increment 64-bit key | `bigint GENERATED BY DEFAULT AS IDENTITY` | `bigint GENERATED BY DEFAULT AS IDENTITY` | `bigint GENERATED BY DEFAULT AS IDENTITY` | `bigserial` |
| Auto-increment 8 / 16 / 32-bit key | `smallint` / `integer` / `bigint` + identity clause | same as `pg` | `smallint` / `int` / `bigint` + identity clause | `smallserial` / `serial` / `bigserial` |

A width keeps **one** spelling for both signed and unsigned types, and that spelling is also the
auto-increment base type. A primary key and the foreign keys that reference it therefore always have the
same column type, which the server requires (`SQLSTATE 42804`/`42830` otherwise). The cost is the `uint64`
range: an integral column stops at 2^63-1 and the server rejects a larger value, so it is never silently
truncated.

## Known limitations, and which layer causes them

Each row was reproduced live; the "cause" column says who owns the behavior.

| Limitation | Evidence | Cause | Can it be fixed here? |
| --- | --- | --- | --- |
| A legacy zone-less time column is not converted to `timestamptz` | the implicit cast succeeds in `pg`/`oracle`/`mysql`, while SQL Server mode's `timestamp` is `rowversion` (`SQLSTATE 42703`) | dialect decision, prompted by SQL Server's meaning of `timestamp` | No, by design: the conversion stays an explicit `ALTER ... USING`, which a generic migrator cannot spell safely in every mode. |
| `uint64` above 2^63-1 is rejected | `SQLSTATE 22003`; a numeric identity key is rejected with `SQLSTATE 22023` | server range plus dialect choice: one integral spelling per width keeps keys and foreign keys identical | Only by giving up association compatibility. `type:decimal(p,0)` covers exact larger numbers. |
| Arrays need both the driver's `kdriver.Array[T]` value and a `type:` tag | `[]string` is encoded as a record (`SQLSTATE 42804`); `kdriver.Array[string]` with `type:text[]` creates and reads correctly in three modes | GORM does not infer array types; the driver's array codec needs its own type | Partly: the dialect passes the tag through, and SQL Server mode rejects the `[]` syntax itself (`SQLSTATE 42601`). |

Two gaps that belonged to go-kingbase are closed in **v0.1.2** and are no longer limitations: the driver
now captures a generated key in every mode (`WithoutReturning` recovers it with `get_last_insert_id`),
and it decodes the year-10000 wall clock a UTC+8 session renders for the last instant of 9999.
`Test*WithoutReturning` and `Test*TypeBoundaries` pin both.

Two more gaps are in what a `RowDescription` can carry, and the dialect answers both from the catalog:

- **Character length in SQL Server mode.** The driver reports no length for `nvarchar`/`varchar`/`char`
  (their catalog identity is `sys.nvarchar`, `sys.varcharbyte`, `sys.bpcharbyte`), so `ColumnTypes` reads
  `pg_attribute.atttypmod` for those columns. This mode encodes `nvarchar(max)` as a sentinel typmod
  (`0x20000000`), not as -1: the sentinel is reported as unknown, never as a width, so a migration cannot
  "size" an unbounded column. A go-kingbase fix that reports the `sys` families is in flight; the
  `atttypmod` read goes quiet on its own once the driver answers, and can then be deleted.
- **Nullability.** No `RowDescription` carries it, so the driver reports "unknown" in every mode (by
  design). `ColumnTypes` reads `information_schema.columns.is_nullable` and `MigrateColumn` emits
  `SET NOT NULL` / `DROP NOT NULL` itself: GORM's own branch can only spell `ALTER COLUMN … TYPE`, which
  cannot change a constraint, and which is a syntax error with `NOT NULL` in `pg`/`oracle`/`mysql`.
  A `not null` tag is therefore applied to, and removed from, an existing column.
- **Default values.** `ColumnTypes` reads `information_schema.columns.column_default` (the server's
  `'alice'::varchar` cast is stripped) and the `AlterColumn` override emits `SET DEFAULT` / `DROP
  DEFAULT`. Without it, GORM's generic form would put `DEFAULT` inside the `ALTER … TYPE` clause and fail
  with `SQLSTATE 42601` the moment a model carried a `default:` tag. The default is cleared **before** the
  type change: SQL Server mode revalidates it against the new type, and a `bit` column above a boolean
  default rejects `ALTER COLUMN … TYPE bit` (`SQLSTATE 42804`) otherwise.

Notes on forms that were **rejected** or avoided:

- `RAW(n)` does not exist in Oracle mode, so `BLOB` is the only binary column there. Integers stay
  integral in Oracle mode rather than `NUMBER(p,0)`: an identity key cannot be numeric, and a foreign key
  must match its key's type.
- `GENERATED BY DEFAULT AS IDENTITY` is rejected in SQL Server mode (`SQLSTATE 42601`), and an `IDENTITY`
  column rejects the explicit key an upsert by primary key sends (`SQLSTATE 428C9`, `IDENTITY_INSERT is
  OFF`). The mode therefore uses `serial`/`bigserial`, which allows explicit keys and still populates
  generated ones through `RETURNING`.
- An identity/numeric combination is rejected everywhere (`identity column type must be tinyint,
  smallint, integer, bigint or int16`, `SQLSTATE 22023`), so keys are integral. A `uint64` column is
  `bigint` like the key it may reference, and a value above 2^63-1 is rejected by the server.
- `datetime`/`smalldatetime` are accepted as DDL in SQL Server mode but reject the zone offset the driver
  sends for a Go `time.Time` (`SQLSTATE 22007`); zone-less `TIMESTAMP`/`datetime` in the other modes
  reads back as UTC, shifting the instant by the client offset. Every mode therefore defaults to
  `timestamptz(p)`; a zone-less column stays available through a `type:` tag when the caller manages the
  time zone itself.
- `nvarchar(max)`/`longtext`/`CLOB` are mode-specific: `nvarchar(max)` is rejected outside SQL Server
  mode, `longtext` only exists in MySQL mode, `CLOB` in Oracle/MySQL mode. The dialect never emits one
  outside its mode.

## Upsert forms accepted by the server

All forms were probed live; only the first row is generated and used.

| Form | `pg` | `oracle` | `mysql` | `sqlserver` |
| --- | --- | --- | --- | --- |
| `ON CONFLICT (col) DO UPDATE/NOTHING` | ✅ used | ✅ used | ✅ used | ✅ used |
| `ON DUPLICATE KEY UPDATE` | rejected | rejected | accepted | rejected |
| `MERGE INTO … USING …` | rejected | accepted | rejected | accepted |

Because `ON CONFLICT` is accepted everywhere, GORM's own clause builder is kept in all four modes and no
`MERGE` create callback exists.

## Pagination and locking forms

| Form | `pg` | `oracle` | `mysql` | `sqlserver` |
| --- | --- | --- | --- | --- |
| `LIMIT n OFFSET m` | ✅ used | ✅ used | ✅ used | ✅ used |
| `OFFSET m ROWS FETCH FIRST/NEXT n ROWS ONLY` | accepted | accepted | accepted | accepted |
| `LIMIT m, n` | rejected | accepted | accepted | accepted |
| `FOR UPDATE` | ✅ | ✅ | ✅ | ✅ |
| `FOR SHARE` | ✅ | ✅ | ✅ | ✅ |

The dialect emits only `LIMIT ? OFFSET ?` and `FOR UPDATE`/`FOR SHARE`, all of which are accepted
everywhere, so no mode needs a clause override.

## DDL forms the migrator emits

Verified in all four modes: `CREATE TABLE`, `ALTER TABLE … ADD <col> <type>` (the generic migrator's form
without the `COLUMN` keyword; SQL Server mode rejects `ADD COLUMN`), `ALTER TABLE … DROP COLUMN`,
`ALTER TABLE … ALTER COLUMN <col> TYPE <type>`, `ALTER TABLE … RENAME COLUMN`, `ALTER TABLE … ADD/DROP
CONSTRAINT`, `CREATE [UNIQUE] INDEX`, `ALTER INDEX … RENAME TO`, `DROP INDEX [IF EXISTS]`, `DROP TABLE
[IF EXISTS] … CASCADE`, `ALTER TABLE … RENAME TO`, and `ALTER TABLE … ALTER COLUMN <col> SET/DROP NOT NULL`
or `SET/DROP DEFAULT`.

The forms added after the v0.1.2 run are verified live as of 2026-12-15: `COMMENT ON COLUMN`,
`COMMENT ON INDEX`, `CREATE [UNIQUE] INDEX [CONCURRENTLY] … [USING <method>] (…) [option]
[WHERE <predicate>]`, and `CREATE INDEX` followed by `COMMENT ON INDEX` for an index comment.

Table existence, listing and type use `pg_catalog.pg_class`/`pg_namespace`: MySQL mode's
`information_schema.tables` view invokes `sys_freespace` and can fail for a database owner without an
extra grant. Columns, constraints, indexes and comments use `information_schema.columns`,
`information_schema.table_constraints`/`key_column_usage`, `pg_indexes`, `pg_index`/`pg_attribute` and
`pg_description`, all of which resolve for the tested deployment user in every mode. The facts a
`RowDescription` cannot answer — SQL Server mode's character length, every mode's nullability, and the
default value — come from `pg_attribute.atttypmod`, `information_schema.columns.is_nullable` and
`information_schema.columns.column_default`.

## Known limitations

- **`nvarchar(max)` reports no length, by design.** The mode stores it as a sentinel typmod rather than
  as a declared width, and the dialect reports it as unknown so no migration tries to size an unbounded
  column. A `size:` change on a bounded column is applied in all four modes (verified: `varchar(20)` →
  `nvarchar(60)`, and `varchar(50)` → `varchar(120)` elsewhere).
- **AutoMigrate leaves a zone-less time column alone.** A legacy `timestamp`/`datetime` column cannot be
  converted in place: the server rejects the implicit cast (`SQLSTATE 42804`), and converting it means
  choosing a zone for the existing wall-clock values. AutoMigrate therefore reports the column as
  equivalent and issues no `ALTER`; converting it is an explicit migration, for example
  `ALTER TABLE t ALTER COLUMN created_at TYPE timestamptz(6) USING created_at AT TIME ZONE 'UTC'`.
  This is verified per mode by a case that creates such a column and migrates over it.
- **A `uint64` auto-increment key caps at 2^63-1** in every mode: the server only accepts integral
  identity columns (`SQLSTATE 22023`). A non-identity `uint64` column keeps the full 20 digits.
- **No built-in type catalog for arrays or named types.** An array column needs an explicit `type:` tag;
  AutoMigrate never creates arrays, named types or extensions.
- **A literal dot inside a single identifier is not supported.** A `TableName()` that returns
  `schema.table` is treated as schema plus table and is honored by the migrator; a name that contains a
  dot as part of the identifier itself would be split as a qualifier.
- **Index introspection is limited to what `gorm.Index` can express**: name, uniqueness, primary-key flag
  and column names. The access method, partial predicate, sort order and index comment are not exposed
  (the interface has no comment field); the comment is still created.
- **A column comment is set, never cleared.** Removing a `comment:` tag leaves the comment in the
  database, matching GORM's PostgreSQL driver; a comment added directly in the database therefore
  survives AutoMigrate.
- **Only GORM-named single-column unique constraints are diffed.** A constraint whose name was chosen by
  hand is left untouched, because the drop path can only address the name the naming strategy builds.
- **`WithoutReturning` relies on the driver's opt-in `LastInsertId`** (`get_last_insert_id=true`), which
  recovers one generated key per statement in every mode. A batch create therefore fails closed with the
  driver's typed error and GORM rolls the statement back, rather than writing rows without keys;
  `Test*WithoutReturning` asserts the row count is unchanged. `RETURNING` is verified in every mode, so
  this is an escape hatch for proxies, not a mode requirement.

## Re-validation

Re-run the matrix after any driver or server upgrade, recording the server version and the
pass/fail/skip counts:

```sh
KINGBASE_PG_DSN=...    go test -tags=integration ./tests/integration -run Pg -count=1
KINGBASE_ORACLE_DSN=...    go test -tags=integration ./tests/integration -run Oracle -count=1
KINGBASE_MYSQL_DSN=...     go test -tags=integration ./tests/integration -run MySQL -count=1
KINGBASE_SQLSERVER_DSN=... go test -tags=integration ./tests/integration -run SQLServer -count=1
```

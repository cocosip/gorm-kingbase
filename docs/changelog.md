# Changelog

Notable changes to `github.com/cocosip/gorm-kingbase`. Releases are git tags on
the module root, so a consumer pins one with `go get
github.com/cocosip/gorm-kingbase@<version>`.

## v0.4.0 — 2026-12-31

### Changed

- **Dependency and toolchain.** `github.com/cocosip/go-kingbase` is upgraded from
  v0.3.0 to v0.4.0; `gorm.io/gorm` stays v1.31.2 and `golang.org/x/text` stays
  v0.45.0 (both current latest); the Go baseline remains 1.27.0. `go.sum` is
  tidied and verified.
- **Base driver v0.4.0 behaviour.** In PG mode the driver now rewrites `:n`
  positional binds (in occurrence order) and `$name` named binds to `$n`, matching
  the vendor SDK; compatibility modes keep their native `:n`/`@var` pass-through.
  The dialect emits only `?` placeholders, so generated SQL is unchanged. The
  driver's live TLS acceptance (`require`, `verify-ca`, `verify-full`, client
  certificate material and missing/wrong-CA rejection) is recorded in its own
  evidence; its exported API is unchanged from v0.3.0.

### Documentation

- Removed the development plan and progress document. `README.md`,
  `docs/design.md` and `docs/compatibility.md` now point at the design,
  compatibility matrix and this changelog instead.
- Added `docs/changelog.md` with the release history and updated the v0.4.0
  release baseline and the record of the last live acceptance run (v0.2.0).

### Verification

Offline on Go 1.27.5: `go build ./...`, `go vet ./...`, `go test ./... -count=1`,
`go test -race ./...`, the integration-suite compile check, `gofmt -l`,
`go mod tidy -diff`, `go mod verify` and
`golangci-lint run --build-tags=integration ./...` (0 issues). The four-mode live
re-validation on go-kingbase v0.4.0 is pending; the latest live evidence remains
the 2026-12-15 run on v0.2.0 (115 pass, 0 fail, 1 skip).

## v0.3.0 — 2026-12-23

### Changed

- Go baseline raised to 1.27.0 and `github.com/cocosip/go-kingbase` upgraded to
  v0.3.0 (from v0.2.1); CI, CodeQL and Release install Go 1.27.x.
- Driver v0.3.0 no longer masks COPY completion errors with stream-state errors;
  its exported API is unchanged.

## v0.2.1 — 2026-12-17

### Changed

- `github.com/cocosip/go-kingbase` upgraded to v0.2.1 and `golang.org/x/text` to
  v0.45.0.
- Driver v0.2.1 bounds `COMMIT` by the transaction context: cancellation or
  deadline expiry during a blocked commit retires the connection and leaves the
  outcome uncertain.

## v0.2.0 — 2026-12-15

### Added

- Schema-qualified `TableName()` (`schema.table`) support across migrator DDL and
  catalog queries, including pre-quoted and spaced segments.
- Column comments, single-column unique-constraint diffing, check constraints and
  index tag options (`type:`, `where:`, `comment:`, `option:`).
- `TxConn` for COPY IN and cursors inside prepared-statement transactions;
  `WithConn` rejects transaction contexts with `ErrTransactionConnection`.
- Error translation for `23514` (check violation) and `42703` (undefined column).
- Prepared-statement cache reset after column DDL and `DropTable`; identifier
  truncation for pre-quoted, UTF-8 and catalog names; `DropTable` uses `CASCADE`.
- Integration coverage for prepared re-prepare after `DEALLOCATE ALL`, session
  reset on pool checkout, the extension bridge, arrays and `DropTable` with a
  dependent foreign key.

### Fixed

- Nullability and default changes are applied with `SET`/`DROP NOT NULL` and
  `SET`/`DROP DEFAULT`; a default is cleared before a type change.
- Character lengths the driver leaves unreported in SQL Server mode are read from
  `pg_attribute.atttypmod`, with `nvarchar(max)` reported as unknown.
- Relation constraint targets and quoted schema names are preserved on
  schema-qualified models.

### Changed

- `github.com/cocosip/go-kingbase` upgraded to v0.2.0; live acceptance on
  2026-12-15: 29 cases per mode, 115 pass, 0 fail, 1 skip (SQL Server `Test*Arrays`).

## v0.1.0 — 2026-12-09

Initial release: a GORM dialector for KingbaseES PG-wire V9 deployments covering
`pg`, `oracle`, `mysql` and `sqlserver` compatibility modes; mode resolution from
driver metadata, per-mode data types and identity DDL, `?` placeholders, quoting
with 63-byte truncation, `RETURNING` creates, `ON CONFLICT` upserts, pagination and
locking, savepoints, a catalog-backed migrator with incremental DDL, SQLSTATE error
translation, the `WithConn` extension bridge, `cmd/gorm-kbtest`, and an offline
unit/snapshot suite with live integration tests. Baseline: Go 1.26.0, go-kingbase
v0.1.3; live acceptance on 2026-12-03 passed 22 cases per mode (88 tests).

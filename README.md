# gorm-kingbase

A [GORM](https://gorm.io) driver for [KingbaseES](https://www.kingbase.com.cn/), built on the pure-Go
[`go-kingbase`](https://github.com/cocosip/go-kingbase) `database/sql` driver.

KingbaseES runs one **compatibility mode** per database. This driver supports all four modes over the
same package:

| Mode | `compatibility_mode` | Notes |
| --- | --- | --- |
| PostgreSQL | `pg` | Baseline mode; first fully supported target |
| Oracle | `oracle` | Oracle-style DDL/types, no shared-lock reads |
| MySQL | `mysql` | KingbaseES MySQL compatibility, **not** a MySQL server |
| SQL Server | `sqlserver` | SQL Server-style types, no shared-lock reads |

`auto` lets the driver discover the mode from the server; it fails at connect when the server reports no
evidence, so a mode is never guessed. One `*gorm.DB` carries exactly one mode.

## Status

Pre-release. The `pg` compatibility mode is **verified against a live KingbaseES deployment**
(V009R001C010, `server_version` 12.1, go-kingbase v0.1.1): CRUD, generated keys, upsert, pagination,
locking, savepoints, migrations and type round-trips all pass the integration suite. The `oracle`,
`mysql` and `sqlserver` modes are not implemented yet and fail closed with an explicit error, so a
`*gorm.DB` opened against one of those modes never runs unverified SQL.

## Quick start

```go
import (
	"gorm.io/gorm"

	"github.com/cocosip/gorm-kingbase"
)

db, err := gorm.Open(kingbase.Open(
	"host=127.0.0.1 port=54321 user=app password=secret dbname=app sslmode=disable compatibility_mode=pg",
), &gorm.Config{})
```

The DSN is the driver's own DSN: `key=value` pairs or a URL, with unknown parameters rejected. `sslmode`
defaults to `require` and the driver never downgrades to plaintext, so pass `sslmode=disable` only for a
listener that really has no TLS.

To configure the connection programmatically, or to reuse an existing pool:

```go
import (
	kdriver "github.com/cocosip/go-kingbase"
)

cfg, err := kdriver.ParseConfig(dsn)
// ...
db, err := gorm.Open(kingbase.New(kingbase.Config{DriverConfig: cfg, Mode: kdriver.ModeOracle}), &gorm.Config{})
```

Both packages are named `kingbase`, so import the driver with an alias (`kdriver` is used throughout the
documents).

## Documentation

| Document | Content |
| --- | --- |
| [docs/design.md](docs/design.md) | Driver constraints, mode profiles, structure, initialization, SQL generation, types, testing, CI/CD, risks |
| [docs/development.md](docs/development.md) | Task list, acceptance criteria, progress, feature × mode matrix, verification commands |
| [docs/compatibility.md](docs/compatibility.md) | Feature × mode × version matrix (planned, M3) |

## Development

Requires Go 1.26.0 or newer.

```sh
go build ./...
go vet ./...
go test ./... -count=1
go test -tags=integration ./... -run '^$'   # compile the integration suite; needs no database
gofmt -l .
go mod tidy -diff
golangci-lint run --build-tags=integration ./...
```

Live acceptance runs are explicit and local; each mode takes its own DSN
(`KINGBASE_PG_DSN`, `KINGBASE_ORACLE_DSN`, `KINGBASE_MYSQL_DSN`, `KINGBASE_SQLSERVER_DSN`). See
[docs/development.md](docs/development.md) §7.

## License

Pending owner decision (see [docs/design.md](docs/design.md) §16).

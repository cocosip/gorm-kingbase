// Package kingbase implements a GORM dialector for KingbaseES, built on the
// pure-Go github.com/cocosip/go-kingbase database/sql driver.
//
// KingbaseES runs one compatibility mode per database, reported by the server as
// database_mode. This package supports all four modes over PG wire:
//
//	pg         PostgreSQL compatibility (baseline)
//	oracle     Oracle compatibility
//	mysql      MySQL compatibility (a KingbaseES server, not a MySQL server)
//	sqlserver  SQL Server compatibility
//
// A mode is never guessed. The dialect resolves the effective mode from the
// driver's per-connection metadata, validates a declared mode against the
// server, and fixes SQL generation for the lifetime of the *gorm.DB. One
// *gorm.DB therefore carries exactly one mode.
//
// Open and New perform no networking; configuration errors are returned from
// Initialize so gorm.Open reports them in the usual way.
//
// The design, compatibility matrix and release history are the source of truth
// for behaviour and support claims:
//
//	docs/design.md
//	docs/compatibility.md
//	docs/changelog.md
package kingbase

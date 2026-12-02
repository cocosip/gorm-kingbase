//go:build integration

package integration

import "testing"

func TestPgCRUD(t *testing.T)                   { runCRUD(t, "KINGBASE_PG_DSN") }
func TestPgGeneratedKeys(t *testing.T)          { runGeneratedKeys(t, "KINGBASE_PG_DSN") }
func TestPgUpsert(t *testing.T)                 { runUpsert(t, "KINGBASE_PG_DSN") }
func TestPgPaginationAndLocking(t *testing.T)   { runPaginationAndLocking(t, "KINGBASE_PG_DSN") }
func TestPgSavepoint(t *testing.T)              { runSavepoint(t, "KINGBASE_PG_DSN") }
func TestPgErrorTranslation(t *testing.T)       { runErrorTranslation(t, "KINGBASE_PG_DSN") }
func TestPgTypes(t *testing.T)                  { runTypes(t, "KINGBASE_PG_DSN") }
func TestPgAutoMigrateIncremental(t *testing.T) { runAutoMigrateIncremental(t, "KINGBASE_PG_DSN") }
func TestPgConcurrentWrites(t *testing.T)       { runConcurrentWrites(t, "KINGBASE_PG_DSN") }
func TestPgIndexDDL(t *testing.T)               { runIndexDDL(t, "KINGBASE_PG_DSN") }
func TestPgLegacyTimeColumn(t *testing.T)       { runLegacyTimeColumn(t, "KINGBASE_PG_DSN") }
func TestPgAssociations(t *testing.T)           { runAssociations(t, "KINGBASE_PG_DSN") }
func TestPgMigratorDDL(t *testing.T)            { runMigratorDDL(t, "KINGBASE_PG_DSN") }

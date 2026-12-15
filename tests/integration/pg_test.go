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
func TestPgTransaction(t *testing.T)            { runTransaction(t, "KINGBASE_PG_DSN") }
func TestPgPrepareStmt(t *testing.T)            { runPrepareStmt(t, "KINGBASE_PG_DSN") }
func TestPgWithoutReturning(t *testing.T)       { runWithoutReturning(t, "KINGBASE_PG_DSN") }
func TestPgAssociationsExtended(t *testing.T)   { runAssociationsExtended(t, "KINGBASE_PG_DSN") }
func TestPgTypeBoundaries(t *testing.T)         { runTypeBoundaries(t, "KINGBASE_PG_DSN") }
func TestPgNamingAndOptions(t *testing.T)       { runNamingAndOptions(t, "KINGBASE_PG_DSN") }
func TestPgQuerySurface(t *testing.T)           { runQuerySurface(t, "KINGBASE_PG_DSN") }
func TestPgLockingModes(t *testing.T)           { runLockingModes(t, "KINGBASE_PG_DSN") }
func TestPgMigrationConflicts(t *testing.T)     { runMigrationConflicts(t, "KINGBASE_PG_DSN") }
func TestPgSchemaQualified(t *testing.T)        { runSchemaQualified(t, "KINGBASE_PG_DSN") }
func TestPgPreparedMigration(t *testing.T)      { runPreparedMigration(t, "KINGBASE_PG_DSN") }
func TestPgPreparedReprepare(t *testing.T)      { runPreparedReprepare(t, "KINGBASE_PG_DSN") }
func TestPgSessionReset(t *testing.T)           { runSessionReset(t, "KINGBASE_PG_DSN") }
func TestPgExtensionBridge(t *testing.T)        { runExtensionBridge(t, "KINGBASE_PG_DSN") }
func TestPgArrays(t *testing.T)                 { runArrays(t, "KINGBASE_PG_DSN") }
func TestPgDropTableCascade(t *testing.T)       { runDropTableCascade(t, "KINGBASE_PG_DSN") }

//go:build integration

package integration

import "testing"

func TestOracleCRUD(t *testing.T)                 { runCRUD(t, "KINGBASE_ORACLE_DSN") }
func TestOracleGeneratedKeys(t *testing.T)        { runGeneratedKeys(t, "KINGBASE_ORACLE_DSN") }
func TestOracleUpsert(t *testing.T)               { runUpsert(t, "KINGBASE_ORACLE_DSN") }
func TestOraclePaginationAndLocking(t *testing.T) { runPaginationAndLocking(t, "KINGBASE_ORACLE_DSN") }
func TestOracleSavepoint(t *testing.T)            { runSavepoint(t, "KINGBASE_ORACLE_DSN") }
func TestOracleErrorTranslation(t *testing.T)     { runErrorTranslation(t, "KINGBASE_ORACLE_DSN") }
func TestOracleTypes(t *testing.T)                { runTypes(t, "KINGBASE_ORACLE_DSN") }
func TestOracleAutoMigrateIncremental(t *testing.T) {
	runAutoMigrateIncremental(t, "KINGBASE_ORACLE_DSN")
}
func TestOracleConcurrentWrites(t *testing.T)     { runConcurrentWrites(t, "KINGBASE_ORACLE_DSN") }
func TestOracleIndexDDL(t *testing.T)             { runIndexDDL(t, "KINGBASE_ORACLE_DSN") }
func TestOracleLegacyTimeColumn(t *testing.T)     { runLegacyTimeColumn(t, "KINGBASE_ORACLE_DSN") }
func TestOracleAssociations(t *testing.T)         { runAssociations(t, "KINGBASE_ORACLE_DSN") }
func TestOracleMigratorDDL(t *testing.T)          { runMigratorDDL(t, "KINGBASE_ORACLE_DSN") }
func TestOracleTransaction(t *testing.T)          { runTransaction(t, "KINGBASE_ORACLE_DSN") }
func TestOraclePrepareStmt(t *testing.T)          { runPrepareStmt(t, "KINGBASE_ORACLE_DSN") }
func TestOracleWithoutReturning(t *testing.T)     { runWithoutReturning(t, "KINGBASE_ORACLE_DSN") }
func TestOracleAssociationsExtended(t *testing.T) { runAssociationsExtended(t, "KINGBASE_ORACLE_DSN") }
func TestOracleTypeBoundaries(t *testing.T)       { runTypeBoundaries(t, "KINGBASE_ORACLE_DSN") }
func TestOracleNamingAndOptions(t *testing.T)     { runNamingAndOptions(t, "KINGBASE_ORACLE_DSN") }
func TestOracleQuerySurface(t *testing.T)         { runQuerySurface(t, "KINGBASE_ORACLE_DSN") }
func TestOracleLockingModes(t *testing.T)         { runLockingModes(t, "KINGBASE_ORACLE_DSN") }
func TestOracleMigrationConflicts(t *testing.T)   { runMigrationConflicts(t, "KINGBASE_ORACLE_DSN") }
func TestOracleSchemaQualified(t *testing.T)      { runSchemaQualified(t, "KINGBASE_ORACLE_DSN") }
func TestOraclePreparedMigration(t *testing.T)    { runPreparedMigration(t, "KINGBASE_ORACLE_DSN") }
func TestOraclePreparedReprepare(t *testing.T)    { runPreparedReprepare(t, "KINGBASE_ORACLE_DSN") }
func TestOracleSessionReset(t *testing.T)         { runSessionReset(t, "KINGBASE_ORACLE_DSN") }
func TestOracleExtensionBridge(t *testing.T)      { runExtensionBridge(t, "KINGBASE_ORACLE_DSN") }
func TestOracleArrays(t *testing.T)               { runArrays(t, "KINGBASE_ORACLE_DSN") }
func TestOracleDropTableCascade(t *testing.T)     { runDropTableCascade(t, "KINGBASE_ORACLE_DSN") }

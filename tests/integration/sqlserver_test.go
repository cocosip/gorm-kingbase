//go:build integration

package integration

import "testing"

func TestSQLServerCRUD(t *testing.T)          { runCRUD(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerGeneratedKeys(t *testing.T) { runGeneratedKeys(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerUpsert(t *testing.T)        { runUpsert(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerPaginationAndLocking(t *testing.T) {
	runPaginationAndLocking(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerSavepoint(t *testing.T)        { runSavepoint(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerErrorTranslation(t *testing.T) { runErrorTranslation(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerTypes(t *testing.T)            { runTypes(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerAutoMigrateIncremental(t *testing.T) {
	runAutoMigrateIncremental(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerConcurrentWrites(t *testing.T) { runConcurrentWrites(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerIndexDDL(t *testing.T)         { runIndexDDL(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerLegacyTimeColumn(t *testing.T) { runLegacyTimeColumn(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerAssociations(t *testing.T)     { runAssociations(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerMigratorDDL(t *testing.T)      { runMigratorDDL(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerTransaction(t *testing.T)      { runTransaction(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerPrepareStmt(t *testing.T)      { runPrepareStmt(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerWithoutReturning(t *testing.T) { runWithoutReturning(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerAssociationsExtended(t *testing.T) {
	runAssociationsExtended(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerTypeBoundaries(t *testing.T)   { runTypeBoundaries(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerNamingAndOptions(t *testing.T) { runNamingAndOptions(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerQuerySurface(t *testing.T)     { runQuerySurface(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerLockingModes(t *testing.T)     { runLockingModes(t, "KINGBASE_SQLSERVER_DSN") }
func TestSQLServerMigrationConflicts(t *testing.T) {
	runMigrationConflicts(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerSchemaQualified(t *testing.T) {
	runSchemaQualified(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerPreparedMigration(t *testing.T) {
	runPreparedMigration(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerPreparedReprepare(t *testing.T) {
	runPreparedReprepare(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerSessionReset(t *testing.T) {
	runSessionReset(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerExtensionBridge(t *testing.T) {
	runExtensionBridge(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerArrays(t *testing.T) {
	runArrays(t, "KINGBASE_SQLSERVER_DSN")
}
func TestSQLServerDropTableCascade(t *testing.T) {
	runDropTableCascade(t, "KINGBASE_SQLSERVER_DSN")
}

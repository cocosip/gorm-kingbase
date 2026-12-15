//go:build integration

package integration

import "testing"

func TestMySQLCRUD(t *testing.T)                 { runCRUD(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLGeneratedKeys(t *testing.T)        { runGeneratedKeys(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLUpsert(t *testing.T)               { runUpsert(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLPaginationAndLocking(t *testing.T) { runPaginationAndLocking(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLSavepoint(t *testing.T)            { runSavepoint(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLErrorTranslation(t *testing.T)     { runErrorTranslation(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLTypes(t *testing.T)                { runTypes(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLAutoMigrateIncremental(t *testing.T) {
	runAutoMigrateIncremental(t, "KINGBASE_MYSQL_DSN")
}
func TestMySQLConcurrentWrites(t *testing.T)     { runConcurrentWrites(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLIndexDDL(t *testing.T)             { runIndexDDL(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLLegacyTimeColumn(t *testing.T)     { runLegacyTimeColumn(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLAssociations(t *testing.T)         { runAssociations(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLMigratorDDL(t *testing.T)          { runMigratorDDL(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLTransaction(t *testing.T)          { runTransaction(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLPrepareStmt(t *testing.T)          { runPrepareStmt(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLWithoutReturning(t *testing.T)     { runWithoutReturning(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLAssociationsExtended(t *testing.T) { runAssociationsExtended(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLTypeBoundaries(t *testing.T)       { runTypeBoundaries(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLNamingAndOptions(t *testing.T)     { runNamingAndOptions(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLQuerySurface(t *testing.T)         { runQuerySurface(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLLockingModes(t *testing.T)         { runLockingModes(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLMigrationConflicts(t *testing.T)   { runMigrationConflicts(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLSchemaQualified(t *testing.T)      { runSchemaQualified(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLPreparedMigration(t *testing.T)    { runPreparedMigration(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLPreparedReprepare(t *testing.T)    { runPreparedReprepare(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLSessionReset(t *testing.T)         { runSessionReset(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLExtensionBridge(t *testing.T)      { runExtensionBridge(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLArrays(t *testing.T)               { runArrays(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLDropTableCascade(t *testing.T)     { runDropTableCascade(t, "KINGBASE_MYSQL_DSN") }

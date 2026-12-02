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
func TestMySQLConcurrentWrites(t *testing.T) { runConcurrentWrites(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLIndexDDL(t *testing.T)         { runIndexDDL(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLLegacyTimeColumn(t *testing.T) { runLegacyTimeColumn(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLAssociations(t *testing.T)     { runAssociations(t, "KINGBASE_MYSQL_DSN") }
func TestMySQLMigratorDDL(t *testing.T)      { runMigratorDDL(t, "KINGBASE_MYSQL_DSN") }

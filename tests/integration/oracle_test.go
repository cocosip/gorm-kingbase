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
func TestOracleConcurrentWrites(t *testing.T) { runConcurrentWrites(t, "KINGBASE_ORACLE_DSN") }
func TestOracleIndexDDL(t *testing.T)         { runIndexDDL(t, "KINGBASE_ORACLE_DSN") }
func TestOracleLegacyTimeColumn(t *testing.T) { runLegacyTimeColumn(t, "KINGBASE_ORACLE_DSN") }
func TestOracleAssociations(t *testing.T)     { runAssociations(t, "KINGBASE_ORACLE_DSN") }
func TestOracleMigratorDDL(t *testing.T)      { runMigratorDDL(t, "KINGBASE_ORACLE_DSN") }

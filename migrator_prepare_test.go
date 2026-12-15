package kingbase

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
)

// TestMigratorResetsPreparedStatements proves each column-changing DDL clears
// GORM's prepared-statement cache, so a statement that described the old shape
// is not reused.
func TestMigratorResetsPreparedStatements(t *testing.T) {
	cases := []struct {
		name string
		run  func(*gorm.DB) error
	}{
		{
			name: "CreateTable",
			run:  func(db *gorm.DB) error { return db.Migrator().CreateTable(&indexedTestUser{}) },
		},
		{
			name: "AddColumn",
			run:  func(db *gorm.DB) error { return db.Migrator().AddColumn(&catalogUser{}, "Name") },
		},
		{
			name: "AlterColumn",
			run:  func(db *gorm.DB) error { return db.Migrator().AlterColumn(&defaultUser{}, "Status") },
		},
		{
			name: "DropColumn",
			run:  func(db *gorm.DB) error { return db.Migrator().DropColumn(&catalogUser{}, "Age") },
		},
		{
			name: "RenameColumn",
			run:  func(db *gorm.DB) error { return db.Migrator().RenameColumn(&catalogUser{}, "Name", "Nickname") },
		},
		{
			name: "DropTable",
			run:  func(db *gorm.DB) error { return db.Migrator().DropTable(&catalogUser{}) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := &scriptedPool{answers: []scriptedAnswer{
				{
					match:   "SELECT 1",
					columns: []scriptedColumn{{name: "one", typeName: "int8"}},
					rows:    [][]driver.Value{{int64(1)}},
				},
				{match: "ALTER TABLE"},
				{match: "CREATE TABLE"},
				{match: "CREATE INDEX"},
				{match: "DROP TABLE"},
			}}
			db := openScriptedWithConfig(t, pool, kdriver.ModePG, gorm.Config{PrepareStmt: true})

			var one int64
			if err := db.Raw("SELECT 1").Scan(&one).Error; err != nil {
				t.Fatalf("warm prepared cache: %v", err)
			}
			pdb, ok := db.ConnPool.(*gorm.PreparedStmtDB)
			if !ok {
				t.Fatalf("ConnPool = %T, want *gorm.PreparedStmtDB", db.ConnPool)
			}
			if len(pdb.Stmts.Keys()) == 0 {
				t.Fatal("prepared cache stayed empty after a query")
			}

			if err := tc.run(db); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if keys := pdb.Stmts.Keys(); len(keys) != 0 {
				t.Fatalf("%s left %d cached statements: %v", tc.name, len(keys), keys)
			}
		})
	}
}

func TestAlterColumnResetsPreparedStatementsAfterTypeChange(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "SELECT 1",
			columns: []scriptedColumn{{name: "one", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{match: "DROP DEFAULT"},
		{match: "SET DEFAULT", err: errors.New("set default failed")},
		{match: "ALTER COLUMN"},
	}}
	db := openScriptedWithConfig(t, pool, kdriver.ModePG, gorm.Config{PrepareStmt: true})

	var one int64
	if err := db.Raw("SELECT 1").Scan(&one).Error; err != nil {
		t.Fatalf("warm prepared cache: %v", err)
	}
	pdb, ok := db.ConnPool.(*gorm.PreparedStmtDB)
	if !ok {
		t.Fatalf("ConnPool = %T, want *gorm.PreparedStmtDB", db.ConnPool)
	}

	err := db.Migrator().AlterColumn(&defaultUser{}, "Status")
	if err == nil || !strings.Contains(err.Error(), "set default failed") {
		t.Fatalf("AlterColumn error = %v, want the SET DEFAULT failure", err)
	}
	if keys := pdb.Stmts.Keys(); len(keys) != 0 {
		t.Fatalf("AlterColumn left %d cached statements after changing the type: %v", len(keys), keys)
	}
}

package kingbase

import (
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestModeSQLSnapshots proves every mode relies on GORM's native builders for
// upsert, pagination and locking, and that the generated SQL carries neither a
// $n placeholder nor a bare :name. These forms are accepted live in all four
// modes (docs/compatibility.md).
func TestModeSQLSnapshots(t *testing.T) {
	modes := []kdriver.CompatibilityMode{
		kdriver.ModePG, kdriver.ModeOracle, kdriver.ModeMySQL, kdriver.ModeSQLServer,
	}

	for _, mode := range modes {
		t.Run(mode.String(), func(t *testing.T) {
			db, _ := openOffline(t, offlineConfigFor(mode))
			dry := func() *gorm.DB { return db.Session(&gorm.Session{DryRun: true}) }

			upsert := dry().Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns([]string{"name"}),
			}).Create(&testUser{ID: 1, Name: "a"}).Statement.SQL.String()
			if !strings.Contains(upsert, "ON CONFLICT") || !strings.Contains(upsert, "DO UPDATE SET") {
				t.Fatalf("upsert SQL = %q, want ON CONFLICT DO UPDATE", upsert)
			}

			doNothing := dry().Clauses(clause.OnConflict{DoNothing: true}).
				Create(&testUser{ID: 1, Name: "a"}).Statement.SQL.String()
			if !strings.Contains(doNothing, "DO NOTHING") {
				t.Fatalf("DoNothing SQL = %q, want DO NOTHING", doNothing)
			}

			page := dry().Limit(2).Offset(1).Find(&[]testUser{}).Statement.SQL.String()
			if !strings.Contains(page, "LIMIT ?") || !strings.Contains(page, "OFFSET ?") {
				t.Fatalf("pagination SQL = %q, want LIMIT/OFFSET", page)
			}

			locked := dry().Clauses(clause.Locking{Strength: "UPDATE"}).
				First(&testUser{}, 1).Statement.SQL.String()
			if !strings.Contains(locked, "FOR UPDATE") {
				t.Fatalf("locking SQL = %q, want FOR UPDATE", locked)
			}
			shared := dry().Clauses(clause.Locking{Strength: "SHARE"}).
				First(&testUser{}, 1).Statement.SQL.String()
			if !strings.Contains(shared, "FOR SHARE") {
				t.Fatalf("locking SQL = %q, want FOR SHARE", shared)
			}

			for _, sql := range []string{upsert, doNothing, page, locked, shared} {
				if strings.Contains(sql, "$") || strings.Contains(sql, ":") {
					t.Fatalf("SQL %q contains a placeholder the driver would not rewrite", sql)
				}
			}
		})
	}
}

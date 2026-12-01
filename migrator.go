package kingbase

import (
	"database/sql"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/migrator"
)

// Migrator implements gorm.Migrator for KingbaseES. The generic migrator is
// reused for everything standard: its information_schema catalog queries and
// its ALTER TABLE forms are already PostgreSQL-compatible. Only the helpers that
// the generic implementation spells for MySQL are overridden here.
type Migrator struct {
	migrator.Migrator
}

// Migrator implements gorm.Dialector.
func (d *Dialector) Migrator(db *gorm.DB) gorm.Migrator {
	return Migrator{Migrator: migrator.Migrator{Config: migrator.Config{DB: db, Dialector: d}}}
}

// CurrentDatabase returns the current schema, which is the filter the generic
// information_schema queries expect.
func (m Migrator) CurrentDatabase() (name string) {
	m.DB.Raw("SELECT current_schema()").Scan(&name)
	return
}

// HasIndex overrides the generic MySQL information_schema.statistics lookup.
func (m Migrator) HasIndex(value interface{}, name string) bool {
	var count int64
	m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}

		return m.DB.Raw(
			"SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = ? AND indexname = ?",
			stmt.Table, name,
		).Row().Scan(&count)
	})

	return count > 0
}

// DropIndex overrides the generic MySQL "DROP INDEX name ON table" form.
func (m Migrator) DropIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}

		return m.DB.Exec("DROP INDEX IF EXISTS ?", clause.Column{Name: name}).Error
	})
}

// RenameIndex overrides the generic MySQL "ALTER TABLE ... RENAME INDEX" form.
func (m Migrator) RenameIndex(value interface{}, oldName, newName string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(oldName); idx != nil {
				oldName = idx.Name
			}
			if idx := stmt.Schema.LookIndex(newName); idx != nil {
				newName = idx.Name
			}
		}

		return m.DB.Exec("ALTER INDEX ? RENAME TO ?",
			clause.Column{Name: oldName}, clause.Column{Name: newName}).Error
	})
}

// GetIndexes reads pg_index directly, because the generic implementation
// reports "not supported" and information_schema carries no index columns on
// PostgreSQL.
func (m Migrator) GetIndexes(dst interface{}) ([]gorm.Index, error) {
	indexes := make([]gorm.Index, 0)

	err := m.RunWithValue(dst, func(stmt *gorm.Statement) error {
		rows, err := m.DB.Raw(`
SELECT i.relname AS index_name,
       ix.indisunique AS is_unique,
       ix.indisprimary AS is_primary,
       a.attname AS column_name
FROM pg_index AS ix
JOIN pg_class AS i ON i.oid = ix.indexrelid
JOIN pg_class AS t ON t.oid = ix.indrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
JOIN LATERAL unnest(ix.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord) ON true
JOIN pg_attribute AS a ON a.attrelid = t.oid AND a.attnum = k.attnum
WHERE t.relname = ? AND n.nspname = current_schema()
ORDER BY i.relname, k.ord`, stmt.Table).Rows()
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()

		var current *migrator.Index
		for rows.Next() {
			var (
				name    string
				unique  bool
				primary bool
				column  string
			)
			if err := rows.Scan(&name, &unique, &primary, &column); err != nil {
				return err
			}

			if current == nil || current.NameValue != name {
				current = &migrator.Index{
					TableName:       stmt.Table,
					NameValue:       name,
					PrimaryKeyValue: sql.NullBool{Bool: primary, Valid: true},
					UniqueValue:     sql.NullBool{Bool: unique, Valid: true},
				}
				indexes = append(indexes, current)
			}
			current.ColumnList = append(current.ColumnList, column)
		}

		return rows.Err()
	})

	return indexes, err
}

// TableType reads the table kind from information_schema; the generic
// implementation reports "not supported".
func (m Migrator) TableType(dst interface{}) (gorm.TableType, error) {
	var tableType migrator.TableType

	err := m.RunWithValue(dst, func(stmt *gorm.Statement) error {
		return m.DB.Raw(`
SELECT table_schema, table_name, table_type
FROM information_schema.tables
WHERE table_schema = current_schema() AND table_name = ?`, stmt.Table).
			Row().Scan(&tableType.SchemaValue, &tableType.NameValue, &tableType.TypeValue)
	})

	return tableType, err
}

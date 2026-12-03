package kingbase

import (
	"database/sql"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
)

// Migrator implements gorm.Migrator for KingbaseES. The generic migrator is
// reused for everything standard: its information_schema catalog queries and
// its ALTER TABLE forms are already PostgreSQL-compatible. Only the helpers that
// the generic implementation spells for MySQL are overridden here.
type Migrator struct {
	migrator.Migrator
	// profile is the effective mode's type equivalences, used to normalize the
	// driver's column metadata before GORM's comparison runs.
	profile modeProfile
}

// Migrator implements gorm.Dialector.
func (d *Dialector) Migrator(db *gorm.DB) gorm.Migrator {
	return Migrator{
		Migrator: migrator.Migrator{Config: migrator.Config{
			DB:        db,
			Dialector: d,
			// PostgreSQL DDL has no inline INDEX clause, so an index tag has to
			// become a separate CREATE INDEX after the table exists.
			CreateIndexAfterCreateTable: true,
		}},
		profile: d.profile,
	}
}

// columnTypeView presents a live column the way this dialect's type spellings are
// compared. Two driver facts make this necessary: the server reports internal
// names (int8, float8, bool) rather than the SQL names DataTypeOf emits, and
// Length reports a byte width (8 for int8 and timestamptz) that the generic
// migrator reads as a character length. Feeding the generic comparison a
// normalized view keeps GORM's nullable, default and comment handling intact
// while removing the false differences.
type columnTypeView struct {
	columnMetadata
	name      string
	useLength bool
}

// columnMetadata mirrors gorm.ColumnType under another name. Embedding
// gorm.ColumnType directly is impossible: its ColumnType() method collides with
// the field name the embedding would create.
type columnMetadata interface {
	Name() string
	DatabaseTypeName() string
	ColumnType() (columnType string, ok bool)
	PrimaryKey() (isPrimaryKey bool, ok bool)
	AutoIncrement() (isAutoIncrement bool, ok bool)
	Length() (length int64, ok bool)
	DecimalSize() (precision int64, scale int64, ok bool)
	Nullable() (nullable bool, ok bool)
	Unique() (unique bool, ok bool)
	ScanType() reflect.Type
	Comment() (value string, ok bool)
	DefaultValue() (value string, ok bool)
}

func (v columnTypeView) DatabaseTypeName() string { return v.name }

func (v columnTypeView) Length() (int64, bool) {
	if !v.useLength {
		return 0, false
	}
	return v.columnMetadata.Length()
}

// columnLengthView reports a character length the driver could not supply.
type columnLengthView struct {
	columnMetadata
	length int64
}

func (v columnLengthView) Length() (int64, bool) { return v.length, true }

// ColumnTypes fills in a character length the driver leaves unreported. The SQL
// Server compatibility mode reports nvarchar without a length, although the
// server keeps it in pg_attribute.atttypmod; without it a size change would be
// invisible to AutoMigrate. One catalog query per table does it for every column
// the driver could not answer for.
func (m Migrator) ColumnTypes(value interface{}) ([]gorm.ColumnType, error) {
	columnTypes, err := m.Migrator.ColumnTypes(value)
	if err != nil {
		return nil, err
	}

	var table string
	if err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		table = stmt.Table
		return nil
	}); err != nil {
		return columnTypes, nil
	}

	needsLength := false
	for _, columnType := range columnTypes {
		if _, ok := columnType.Length(); !ok &&
			isTextBase(baseTypeOf(strings.ToLower(columnType.DatabaseTypeName()))) {
			needsLength = true
			break
		}
	}
	if !needsLength {
		return columnTypes, nil
	}

	lengths, err := m.characterLengths(table)
	if err != nil {
		return columnTypes, nil
	}

	for i, columnType := range columnTypes {
		if _, ok := columnType.Length(); ok {
			continue
		}
		if !isTextBase(baseTypeOf(strings.ToLower(columnType.DatabaseTypeName()))) {
			continue
		}
		if length, ok := lengths[columnType.Name()]; ok {
			columnTypes[i] = columnLengthView{columnMetadata: columnType, length: length}
		}
	}
	return columnTypes, nil
}

// characterLengths reads the declared character length of every column in a
// table. atttypmod stores it as a length plus a fixed header, and a value below
// the header means "no length".
func (m Migrator) characterLengths(table string) (map[string]int64, error) {
	rows, err := m.DB.Raw(`
SELECT a.attname, a.atttypmod
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND n.nspname = current_schema() AND a.attnum > 0 AND a.atttypmod >= 4`,
		truncateIdentifier(table)).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	lengths := make(map[string]int64)
	for rows.Next() {
		var (
			name   string
			typmod int64
		)
		if err := rows.Scan(&name, &typmod); err != nil {
			return nil, err
		}
		lengths[name] = typmod - 4
	}
	return lengths, rows.Err()
}

// MigrateColumn normalizes the column view before the generic comparison runs.
func (m Migrator) MigrateColumn(value interface{}, field *schema.Field, columnType gorm.ColumnType) error {
	if field.IgnoreMigration {
		return nil
	}

	generated := strings.ToLower(m.DataTypeOf(field))
	name := strings.ToLower(strings.TrimSpace(columnType.DatabaseTypeName()))
	if alias, ok := m.profile.typeAliases[name]; ok {
		name = alias
	}
	if baseTypeOf(generated) == "timestamptz" && isZoneLessTime(name) {
		// A zone-less column cannot be converted in place: the server rejects the
		// implicit cast (SQLSTATE 42804), so AutoMigrate would fail on a table it
		// should leave alone. Conversion needs an explicit USING clause, which is
		// a migration decision, not a diff.
		name = "timestamptz"
	}

	return m.Migrator.MigrateColumn(value, field, columnTypeView{
		columnMetadata: columnType,
		name:           name,
		useLength:      isTextBase(baseTypeOf(generated)),
	})
}

// baseTypeOf cuts a generated type at its first modifier, so "varchar(50)",
// "numeric(20,0)" and "bigint GENERATED BY DEFAULT AS IDENTITY" all reduce to
// their base name.
func baseTypeOf(sqlType string) string {
	if i := strings.IndexAny(sqlType, "( "); i >= 0 {
		return sqlType[:i]
	}
	return sqlType
}

// isTextBase reports whether a base type carries a character length GORM can
// compare, which is the only case where Length is meaningful.
func isTextBase(base string) bool {
	switch base {
	case "varchar", "varchar2", "nvarchar", "char", "nchar", "bpchar", "text":
		return true
	default:
		return false
	}
}

// isZoneLessTime reports whether a reported type stores a wall-clock time with no
// zone, which cannot be widened to a zoned column without a USING clause.
func isZoneLessTime(base string) bool {
	switch base {
	case "timestamp", "timestamp without time zone", "datetime", "smalldatetime", "datetime2":
		return true
	default:
		return false
	}
}

// CurrentDatabase returns the current schema, which is the filter the generic
// information_schema queries expect.
func (m Migrator) CurrentDatabase() (name string) {
	m.DB.Raw("SELECT current_schema()").Scan(&name)
	return
}

// GetTables reads the current schema's tables. It is overridden because the
// generic implementation calls the embedded migrator's CurrentDatabase, which is
// MySQL's SELECT DATABASE(), so it would filter on an empty schema.
func (m Migrator) GetTables() ([]string, error) {
	var tables []string
	err := m.DB.Raw(
		"SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema()",
	).Scan(&tables).Error
	return tables, err
}

// HasIndex overrides the generic MySQL information_schema.statistics lookup.
func (m Migrator) HasIndex(value interface{}, name string) bool {
	var count int64
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}

		return m.DB.Raw(
			"SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = ? AND indexname = ?",
			truncateIdentifier(stmt.Table), truncateIdentifier(name),
		).Row().Scan(&count)
	})
	if err != nil {
		return false
	}

	return count > 0
}

// HasTable overrides the generic lookup so the compared name is truncated the way
// the server stores it: the MySQL compatibility mode keeps the untruncated string
// in information_schema, where a longer name would never match.
func (m Migrator) HasTable(value interface{}) bool {
	var count int64
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		return m.DB.Raw(
			"SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ? AND table_type = 'BASE TABLE'",
			truncateIdentifier(stmt.Table),
		).Row().Scan(&count)
	})
	return err == nil && count > 0
}

// DropIndex overrides the generic MySQL "DROP INDEX name ON table" form.
func (m Migrator) DropIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}

		return m.DB.Exec("DROP INDEX IF EXISTS ?", clause.Column{Name: truncateIdentifier(name)}).Error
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
			clause.Column{Name: truncateIdentifier(oldName)},
			clause.Column{Name: truncateIdentifier(newName)}).Error
	})
}

// GetIndexes reads pg_index directly, because the generic implementation
// reports "not supported" and information_schema carries no index columns on
// PostgreSQL. The column list is read as text and mapped through pg_attribute:
// an array cast such as int2[] is rejected by the SQL Server compatibility mode,
// which reads the brackets as a quoted identifier.
func (m Migrator) GetIndexes(dst interface{}) ([]gorm.Index, error) {
	indexes := make([]gorm.Index, 0)

	err := m.RunWithValue(dst, func(stmt *gorm.Statement) error {
		columns, err := m.columnNamesByAttnum(stmt.Table)
		if err != nil {
			return err
		}

		rows, err := m.DB.Raw(`
SELECT i.relname AS index_name,
       ix.indisunique AS is_unique,
       ix.indisprimary AS is_primary,
       ix.indkey::text AS key_attnums
FROM pg_index AS ix
JOIN pg_class AS i ON i.oid = ix.indexrelid
JOIN pg_class AS t ON t.oid = ix.indrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND n.nspname = current_schema()
ORDER BY i.relname`, stmt.Table).Rows()
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var (
				name       string
				unique     bool
				primary    bool
				keyAttnums string
			)
			if err := rows.Scan(&name, &unique, &primary, &keyAttnums); err != nil {
				return err
			}

			index := &migrator.Index{
				TableName:       stmt.Table,
				NameValue:       name,
				PrimaryKeyValue: sql.NullBool{Bool: primary, Valid: true},
				UniqueValue:     sql.NullBool{Bool: unique, Valid: true},
			}
			for _, attnum := range strings.Fields(keyAttnums) {
				// Attnum 0 is an expression column, which has no attribute name.
				if column, ok := columns[attnum]; ok {
					index.ColumnList = append(index.ColumnList, column)
				}
			}
			indexes = append(indexes, index)
		}

		return rows.Err()
	})

	return indexes, err
}

// columnNamesByAttnum maps a table's attribute numbers to their column names, so
// an index's indkey list can be read without an array literal.
func (m Migrator) columnNamesByAttnum(table string) (map[string]string, error) {
	rows, err := m.DB.Raw(`
SELECT a.attnum::text AS attnum, a.attname AS column_name
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND n.nspname = current_schema() AND a.attnum > 0`, table).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	columns := make(map[string]string)
	for rows.Next() {
		var attnum, name string
		if err := rows.Scan(&attnum, &name); err != nil {
			return nil, err
		}
		columns[attnum] = name
	}
	return columns, rows.Err()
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

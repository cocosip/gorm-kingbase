package kingbase

import (
	"database/sql"
	"fmt"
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

// Nullable hides the live nullability from the generic comparison: its only
// branch for it emits ALTER COLUMN … TYPE …, which cannot set or drop a
// constraint (with NOT NULL it is a syntax error in three of the four modes),
// so nullability is applied explicitly in MigrateColumn instead.
func (v columnTypeView) Nullable() (bool, bool) { return false, false }

// columnView reports a catalog answer where the driver's result metadata has
// none: a character length the SQL Server mode omits, plus nullability and
// default values, which no mode can carry in a RowDescription.
type columnView struct {
	columnMetadata
	length        int64
	lengthKnown   bool
	lengthOK      bool
	nullable      bool
	nullableKnown bool
	defaultValue  string
	defaultKnown  bool
}

func (v columnView) Length() (int64, bool) {
	if v.lengthKnown {
		return v.length, v.lengthOK
	}
	return v.columnMetadata.Length()
}

func (v columnView) Nullable() (bool, bool) {
	if v.nullableKnown {
		return v.nullable, true
	}
	return v.columnMetadata.Nullable()
}

func (v columnView) DefaultValue() (string, bool) {
	if v.defaultKnown {
		return v.defaultValue, true
	}
	return v.columnMetadata.DefaultValue()
}

const (
	// characterTypmodHeader is the fixed offset PostgreSQL adds to a declared
	// character length.
	characterTypmodHeader = 4
	// unboundedCharacterTypmod marks a "max" character type in the SQL Server
	// compatibility mode. It is far above every declarable width (4000 there),
	// so it must never be reported as one.
	unboundedCharacterTypmod = 0x20000000
)

// characterLength turns a character type's typmod into its declared length,
// reporting false for "no length", "unbounded" and anything else that is not a
// declarable width.
func characterLength(typmod int64) (int64, bool) {
	if typmod < characterTypmodHeader || typmod >= unboundedCharacterTypmod {
		return 0, false
	}
	return typmod - characterTypmodHeader, true
}

// ColumnTypes fills in what the driver's result metadata cannot supply: a
// character length the SQL Server mode leaves unreported (the server keeps it in
// pg_attribute.atttypmod), plus nullability and default values (a RowDescription
// carries neither). Each catalog query runs once per table, and only when a
// column needs it.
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

	needLength, needCatalog := false, false
	for _, columnType := range columnTypes {
		if _, ok := columnType.Nullable(); !ok {
			needCatalog = true
		}
		if _, ok := columnType.DefaultValue(); !ok {
			needCatalog = true
		}
		if !textColumn(columnType) {
			continue
		}
		if !usableLength(columnType) {
			needLength = true
		}
	}
	if !needLength && !needCatalog {
		return columnTypes, nil
	}

	var (
		lengths     map[string]int64
		nullability map[string]bool
		defaults    map[string]string
	)
	if needLength {
		if lengths, err = m.characterLengths(table); err != nil {
			return columnTypes, nil
		}
	}
	if needCatalog {
		if nullability, defaults, err = m.columnCatalog(table); err != nil {
			return columnTypes, nil
		}
	}

	for i, columnType := range columnTypes {
		view := columnView{columnMetadata: columnType}
		if _, ok := columnType.Nullable(); !ok {
			if nullable, found := nullability[columnType.Name()]; found {
				view.nullable, view.nullableKnown = nullable, true
			}
		}
		if _, ok := columnType.DefaultValue(); !ok {
			if defaultValue, found := defaults[columnType.Name()]; found {
				view.defaultValue, view.defaultKnown = defaultValue, true
			}
		}
		if textColumn(columnType) {
			if !usableLength(columnType) {
				// The catalog answers for a width the driver could not, and the
				// answer for an unbounded type is "unknown" rather than the
				// server's sentinel.
				view.length, view.lengthOK = lengths[columnType.Name()]
				view.lengthKnown = true
			}
		}
		if view.lengthKnown || view.nullableKnown || view.defaultKnown {
			columnTypes[i] = view
		}
	}
	return columnTypes, nil
}

// textColumn reports whether a live column's type carries a character length.
func textColumn(columnType gorm.ColumnType) bool {
	return isTextBase(baseTypeOf(strings.ToLower(columnType.DatabaseTypeName())))
}

// usableLength reports whether the driver supplied a character width, treating
// the unbounded sentinel as unusable: the server's "max" is not a width.
func usableLength(columnType gorm.ColumnType) bool {
	length, ok := columnType.Length()
	return ok && length < unboundedCharacterTypmod-characterTypmodHeader
}

// characterLengths reads the declared character length of every column in a
// table. atttypmod stores it as a length plus a fixed header; characterLength
// filters out "no length" and the unbounded sentinel.
func (m Migrator) characterLengths(table string) (map[string]int64, error) {
	rows, err := m.DB.Raw(`
SELECT a.attname, a.atttypmod
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND n.nspname = current_schema() AND a.attnum > 0 AND a.atttypmod > 0`,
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
		if length, ok := characterLength(typmod); ok {
			lengths[name] = length
		}
	}
	return lengths, rows.Err()
}

// columnNullability reads every column's nullability from the catalog.
// columnCatalog reads nullability and default values for every column of a table
// in one query. A default only enters the map when one is declared, so the
// caller can tell "no default" from "not read".
func (m Migrator) columnCatalog(table string) (nullability map[string]bool, defaults map[string]string, err error) {
	rows, err := m.DB.Raw(`
SELECT column_name, is_nullable, column_default
FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = ?`,
		truncateIdentifier(table)).Rows()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	nullability = make(map[string]bool)
	defaults = make(map[string]string)
	for rows.Next() {
		var (
			name       string
			isNullable string
			defaultVal sql.NullString
		)
		if err := rows.Scan(&name, &isNullable, &defaultVal); err != nil {
			return nil, nil, err
		}
		nullability[name] = strings.EqualFold(isNullable, "YES")
		if defaultVal.Valid {
			defaults[name] = normalizeDefault(defaultVal.String)
		}
	}
	return nullability, defaults, rows.Err()
}

// normalizeDefault reduces a catalog default expression to the value a model
// declares. The server renders it with a type cast ("'alice'::varchar",
// "'alice'::character varying"), which a model tag never repeats. A cast inside
// a function call (nextval('x'::regclass)) is part of the expression and stays.
func normalizeDefault(value string) string {
	if i := strings.LastIndex(value, "::"); i > 0 && !strings.Contains(value[:i], "(") {
		value = value[:i]
	}
	return strings.Trim(strings.TrimSpace(value), "'\"")
}

// MigrateColumn normalizes the column view before the generic comparison runs,
// then applies the model's not-null declaration.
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

	if err := m.Migrator.MigrateColumn(value, field, columnTypeView{
		columnMetadata: columnType,
		name:           name,
		useLength:      isTextBase(baseTypeOf(generated)),
	}); err != nil {
		return err
	}
	return m.migrateColumnNullable(value, field, columnType)
}

// migrateColumnNullable applies the model's not-null declaration to the live
// column, in both directions. It runs after the generic comparison because SQL
// Server mode's ALTER COLUMN … TYPE form drops an existing NOT NULL, and because
// GORM's own branch can neither add nor reliably remove the constraint.
func (m Migrator) migrateColumnNullable(value interface{}, field *schema.Field, columnType gorm.ColumnType) error {
	if field.PrimaryKey {
		return nil
	}
	nullable, known := columnType.Nullable()
	if !known {
		return nil
	}
	// nullable and the model's NOT NULL flag agree only when the column needs the
	// other state: nullable == field.NotNull means one says "nullable" and the
	// other says "not null".
	if nullable == field.NotNull {
		return m.alterNullability(value, field, field.NotNull)
	}
	if !field.NotNull || m.profile.name != sqlserverProfile.name {
		return nil
	}

	// The states agree, but the type comparison above may still have run an ALTER
	// COLUMN … TYPE, which drops the constraint in this mode. Re-read instead of
	// trusting the state from before the call.
	current, err := m.columnNullable(value, field)
	if err != nil || !current {
		return err
	}
	return m.alterNullability(value, field, true)
}

// alterNullability adds or drops the NOT NULL constraint on one column.
func (m Migrator) alterNullability(value interface{}, field *schema.Field, notNull bool) error {
	action := "DROP NOT NULL"
	if notNull {
		action = "SET NOT NULL"
	}
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		return m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? "+action,
			m.CurrentTable(stmt), clause.Column{Name: field.DBName}).Error
	})
}

// columnNullable re-reads one column's nullability from the catalog.
func (m Migrator) columnNullable(value interface{}, field *schema.Field) (bool, error) {
	var isNullable string
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		return m.DB.Raw(`
SELECT is_nullable FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
			truncateIdentifier(stmt.Table), field.DBName).Row().Scan(&isNullable)
	})
	return strings.EqualFold(isNullable, "YES"), err
}

// AlterColumn changes one column's type and default. GORM's generic form puts the
// whole column definition into the ALTER … TYPE clause, which the server rejects
// with a syntax error (SQLSTATE 42601) in three of the four modes, so the
// statements the server accepts are spelled here.
func (m Migrator) AlterColumn(value interface{}, field string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return fmt.Errorf("failed to look up field with name: %s", field)
		}
		schemaField := stmt.Schema.LookUpField(field)
		if schemaField == nil {
			return fmt.Errorf("failed to look up field with name: %s", field)
		}

		table := m.CurrentTable(stmt)
		column := clause.Column{Name: schemaField.DBName}
		// The server revalidates a column's existing default against the new type,
		// and a mode-specific pair (the bit column above a boolean default) makes
		// that impossible, so the default is cleared first and set again below.
		if err := m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? DROP DEFAULT",
			table, column).Error; err != nil {
			return err
		}
		// The type must render inline: a plain string argument would become a
		// bound parameter, which the server cannot read as a type name.
		columnType := clause.Expr{SQL: m.DataTypeOf(schemaField)}
		if err := m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? TYPE ?",
			table, column, columnType).Error; err != nil {
			return err
		}
		if defaultValue := m.defaultClause(schemaField); defaultValue != "" {
			return m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? SET DEFAULT "+defaultValue,
				table, column).Error
		}
		return nil
	})
}

// defaultClause renders a field's declared default the way CreateTable does, or
// "" when the model declares none.
func (m Migrator) defaultClause(field *schema.Field) string {
	if !field.HasDefaultValue || field.DefaultValue == "(-)" ||
		strings.EqualFold(field.DefaultValue, "NULL") {
		return ""
	}
	if field.DefaultValueInterface != nil {
		stmt := &gorm.Statement{Vars: []interface{}{field.DefaultValueInterface}}
		m.BindVarTo(stmt, stmt, field.DefaultValueInterface)
		return m.Explain(stmt.SQL.String(), field.DefaultValueInterface)
	}
	return field.DefaultValue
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

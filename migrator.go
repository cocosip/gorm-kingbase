package kingbase

import (
	"context"
	"database/sql"
	"errors"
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

// tableRef is the schema and table a statement addresses. schema is empty when
// the statement does not name one, in which case current_schema() applies.
// table is the bare, server-truncated table name; full keeps the model's
// spelling (schema.table when qualified) for GORM's constraint naming.
type tableRef struct {
	schema string
	table  string
	full   string
}

// tableRefOf resolves the schema and table of a statement. GORM moves a
// schema-qualified table into TableExpr (`"schema"."table"`) and leaves Table
// bare, so the already-quoted expression is parsed first: it carries pre-quoted
// segments and names with spaces correctly. A qualified value passed as a
// string (Migrator().HasTable("other.users")) keeps the dot in Table.
func tableRefOf(stmt *gorm.Statement) tableRef {
	full := stmt.Table
	if stmt.Schema != nil && stmt.Schema.Table != "" {
		full = stmt.Schema.Table
	}
	schema, table := "", ""
	parsed := false
	if stmt.TableExpr != nil {
		schema, table, parsed = splitQuotedTableExpr(stmt.TableExpr.SQL)
	}
	if !parsed {
		schema, table = splitTableName(full)
	}
	if table == "" {
		table = stmt.Table
	}
	return tableRef{
		schema: truncateIdentifier(schema),
		table:  truncateIdentifier(table),
		full:   full,
	}
}

// splitTableName splits one schema-qualified name. More than one dot is left
// alone: the caller has a name this migrator cannot qualify safely.
func splitTableName(name string) (schema, table string) {
	if s, t, ok := splitQuotedTableExpr(name); ok {
		return s, t
	}
	if strings.Count(name, ".") == 1 {
		if i := strings.IndexByte(name, '.'); i > 0 && i < len(name)-1 {
			return unquoteIdentifier(name[:i]), unquoteIdentifier(name[i+1:])
		}
	}
	return "", unquoteIdentifier(name)
}

// splitQuotedTableExpr extracts the schema and table from the quoted
// `"schema"."table"` expression GORM builds for a schema-qualified model.
func splitQuotedTableExpr(expr string) (schema, table string, ok bool) {
	first, rest, ok := cutQuotedIdentifier(expr)
	if !ok || len(rest) < 2 || rest[0] != '.' {
		return "", "", false
	}
	second, tail, ok := cutQuotedIdentifier(rest[1:])
	if !ok || tail != "" {
		return "", "", false
	}
	return first, second, true
}

func cutQuotedIdentifier(s string) (value, rest string, ok bool) {
	if len(s) < 2 {
		return "", "", false
	}
	closer := s[0]
	if closer == '[' {
		closer = ']'
	} else if closer != '"' && closer != '`' {
		return "", "", false
	}
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] != closer {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == closer {
			b.WriteByte(closer)
			i++
			continue
		}
		return b.String(), s[i+1:], true
	}
	return "", "", false
}

// unquoteIdentifier removes the driver's pre-quoted spelling without changing
// an unquoted name. Catalog values are bare identifiers, never quoted ones.
func unquoteIdentifier(part string) string {
	if value, rest, ok := cutQuotedIdentifier(part); ok && rest == "" {
		return value
	}
	return part
}

// schemaCondition returns the catalog predicate for a schema column and the
// argument it binds, if any. An unqualified table keeps comparing against
// current_schema(); a qualified one compares against the named schema.
func (r tableRef) schemaCondition(column string) (string, []any) {
	if r.schema == "" {
		return column + " = current_schema()", nil
	}
	return column + " = ?", []any{r.schema}
}

// qualifiedName is the table name handed to GORM when the probe statement must
// address an explicit schema.
func (r tableRef) qualifiedName() string {
	if r.schema == "" {
		return r.table
	}
	return r.schema + "." + r.table
}

// quotedName renders the resolved schema and table as quoted SQL. A probe must
// not hand GORM an unquoted dotted string: names with spaces or quotes would
// then be parsed as raw SQL.
func (r tableRef) quotedName() string {
	var b strings.Builder
	if r.schema != "" {
		writeIdentifier(&b, r.schema)
		_ = b.WriteByte('.')
	}
	writeIdentifier(&b, r.table)
	return b.String()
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

// CreateTable creates the table, then applies the column comments. GORM's column
// definition carries none: a comment is a separate COMMENT ON COLUMN statement.
func (m Migrator) CreateTable(values ...interface{}) error {
	if err := m.Migrator.CreateTable(values...); err != nil {
		return err
	}
	m.resetPreparedStmts()
	for _, value := range m.ReorderModels(values, false) {
		if err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
			if stmt.Schema == nil {
				return nil
			}
			for _, name := range stmt.Schema.DBNames {
				field := stmt.Schema.FieldsByDBName[name]
				if field.Comment == "" || field.IgnoreMigration {
					continue
				}
				if err := m.setColumnComment(stmt, field, field.Comment); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// DropTable drops the table with CASCADE, matching GORM's PostgreSQL driver.
// A table referenced by another table's foreign key cannot be dropped without
// it (SQLSTATE 2BP01); CASCADE drops the dependent constraint, not the other
// table.
func (m Migrator) DropTable(values ...interface{}) error {
	values = m.ReorderModels(values, false)
	tx := m.DB.Session(&gorm.Session{})
	for i := len(values) - 1; i >= 0; i-- {
		if err := m.RunWithValue(values[i], func(stmt *gorm.Statement) error {
			return tx.Exec("DROP TABLE IF EXISTS ? CASCADE", m.CurrentTable(stmt)).Error
		}); err != nil {
			return err
		}
	}
	m.resetPreparedStmts()
	return nil
}

// AddColumn adds one column, then applies the comment its model declares.
func (m Migrator) AddColumn(value interface{}, field string) error {
	if err := m.Migrator.AddColumn(value, field); err != nil {
		return err
	}
	m.resetPreparedStmts()
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return nil
		}
		schemaField := stmt.Schema.LookUpField(field)
		if schemaField == nil || schemaField.Comment == "" {
			return nil
		}
		return m.setColumnComment(stmt, schemaField, schemaField.Comment)
	})
}

// CreateIndex creates the index a model's index tag describes. The generic form
// cannot: it appends MySQL's COMMENT clause, which every mode rejects; it drops
// a partial index's WHERE; and it writes USING after the column list instead of
// before it. The index comment is then applied separately.
func (m Migrator) CreateIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return errors.New("failed to get schema")
		}
		ref := tableRefOf(stmt)
		index := stmt.Schema.LookIndex(name)
		if index == nil {
			return fmt.Errorf("failed to create index with name %s", name)
		}

		columns := m.BuildIndexOptions(index.Fields, stmt)
		createIndexSQL := "CREATE "
		if index.Class != "" {
			createIndexSQL += index.Class + " "
		}
		// CONCURRENTLY has to follow CREATE; every other option follows the column
		// list, which is where the server expects it.
		concurrent := strings.EqualFold(strings.TrimSpace(index.Option), "CONCURRENTLY")
		createIndexSQL += "INDEX "
		if concurrent {
			createIndexSQL += "CONCURRENTLY "
		}
		createIndexSQL += "? ON ?"
		values := []interface{}{clause.Column{Name: index.Name}, m.CurrentTable(stmt)}
		if index.Type != "" {
			createIndexSQL += " USING " + index.Type
		}
		createIndexSQL += " ?"
		values = append(values, columns)
		if index.Option != "" && !concurrent {
			createIndexSQL += " " + index.Option
		}
		if index.Where != "" {
			createIndexSQL += " WHERE " + index.Where
		}
		if err := m.DB.Exec(createIndexSQL, values...).Error; err != nil {
			return err
		}
		if index.Comment == "" {
			return nil
		}
		comment := clause.Expr{SQL: m.Explain("?", index.Comment)}
		if ref.schema != "" {
			return m.DB.Exec("COMMENT ON INDEX ?.? IS ?",
				clause.Column{Name: ref.schema},
				clause.Column{Name: index.Name}, comment).Error
		}
		return m.DB.Exec("COMMENT ON INDEX ? IS ?",
			clause.Column{Name: index.Name}, comment).Error
	})
}

// columnTypeView presents a live column the way this dialect's type spellings are
// compared. Two driver facts make this necessary: the server reports internal
// names (int8, float8, bool) rather than the SQL names DataTypeOf emits, and
// Length reports a byte width (8 for int8 and timestamptz) that the generic
// migrator reads as a character length. Feeding the generic comparison a
// normalized view keeps GORM's default handling intact while removing the false
// differences; nullability and comments are applied by this package instead.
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

// Comment hides the live comment from the generic comparison: changing a comment
// needs only COMMENT ON COLUMN, while the generic branch reacts by re-running the
// whole ALTER COLUMN … TYPE sequence, which can reject a narrowing conversion.
func (v columnTypeView) Comment() (string, bool) { return "", false }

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
	comment       string
	commentKnown  bool
	unique        bool
	uniqueKnown   bool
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

func (v columnView) Comment() (string, bool) {
	if v.commentKnown {
		return v.comment, true
	}
	return v.columnMetadata.Comment()
}

func (v columnView) Unique() (bool, bool) {
	if v.uniqueKnown {
		return v.unique, true
	}
	return v.columnMetadata.Unique()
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

// columnCatalogData holds the answers of one table's catalog reads. The boolean
// pair records whether the table-wide query succeeded, which is what makes an
// absent entry mean "no comment" or "not unique" rather than "not read".
type columnCatalogData struct {
	lengths     map[string]int64
	nullability map[string]bool
	defaults    map[string]string
	comments    map[string]string
	uniques     map[string]string
	commentsOK  bool
	uniquesOK   bool
}

// ColumnTypes fills in what the driver's result metadata cannot supply: a
// declared length the SQL Server mode leaves unreported (the server keeps it in
// pg_attribute.atttypmod), plus nullability, default values, comments and
// single-column unique constraints (a RowDescription carries none of them). Each
// catalog query runs once per table, and it answers as much as it can when one of
// them fails: GORM's nullable and default handling stays intact, and the miss is
// logged instead of being mistaken for "no difference".
func (m Migrator) ColumnTypes(value interface{}) ([]gorm.ColumnType, error) {
	columnTypes := make([]gorm.ColumnType, 0)
	var ref tableRef
	execErr := m.RunWithValue(value, func(stmt *gorm.Statement) (err error) {
		ref = tableRefOf(stmt)
		// Address the qualified table explicitly; GORM's generic probe uses the
		// bare stmt.Table and would read the current schema instead.
		rows, err := m.DB.Session(&gorm.Session{}).Table(ref.quotedName()).Limit(1).Rows()
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
		}()
		rawColumnTypes, err := rows.ColumnTypes()
		if err != nil {
			return err
		}
		for _, c := range rawColumnTypes {
			columnTypes = append(columnTypes, migrator.ColumnType{SQLColumnType: c})
		}
		return nil
	})
	if execErr != nil {
		return columnTypes, execErr
	}

	needLength, needCatalog := columnMetadataNeeds(columnTypes)
	if !needLength && !needCatalog {
		return columnTypes, nil
	}

	data := m.readColumnCatalog(ref, needLength, needCatalog)
	for i, columnType := range columnTypes {
		view := m.columnView(columnType, ref, data)
		if view.lengthKnown || view.nullableKnown || view.defaultKnown ||
			view.commentKnown || view.uniqueKnown {
			columnTypes[i] = view
		}
	}
	return columnTypes, nil
}

// columnMetadataNeeds reports which catalog reads the driver's metadata leaves
// necessary: a declared width, and the table-wide answers.
func columnMetadataNeeds(columnTypes []gorm.ColumnType) (needLength, needCatalog bool) {
	for _, columnType := range columnTypes {
		if _, ok := columnType.Nullable(); !ok {
			needCatalog = true
		}
		if _, ok := columnType.DefaultValue(); !ok {
			needCatalog = true
		}
		if _, ok := columnType.Comment(); !ok {
			needCatalog = true
		}
		if _, ok := columnType.Unique(); !ok {
			needCatalog = true
		}
		if lengthColumn(columnType) && !usableLength(columnType) {
			needLength = true
		}
	}
	return needLength, needCatalog
}

// readColumnCatalog runs the catalog queries a table needs. A failed query is
// logged and its answer stays empty; the others still apply.
func (m Migrator) readColumnCatalog(ref tableRef, needLength, needCatalog bool) columnCatalogData {
	var data columnCatalogData
	var err error
	table := ref.qualifiedName()

	if needLength {
		if data.lengths, err = m.characterLengths(ref); err != nil {
			m.warn("read declared lengths of %q: %v", table, err)
			data.lengths = nil
		}
	}
	if !needCatalog {
		return data
	}
	if data.nullability, data.defaults, err = m.columnCatalog(ref); err != nil {
		m.warn("read nullability and defaults of %q: %v", table, err)
		data.nullability, data.defaults = nil, nil
	}
	if data.comments, err = m.columnComments(ref); err != nil {
		m.warn("read comments of %q: %v", table, err)
		data.comments = nil
	} else {
		data.commentsOK = true
	}
	if data.uniques, err = m.uniqueColumns(ref); err != nil {
		m.warn("read unique constraints of %q: %v", table, err)
		data.uniques = nil
	} else {
		data.uniquesOK = true
	}
	return data
}

// columnView overlays one column's catalog answers on the driver metadata.
func (m Migrator) columnView(columnType gorm.ColumnType, ref tableRef, data columnCatalogData) columnView {
	view := columnView{columnMetadata: columnType}
	if _, ok := columnType.Nullable(); !ok {
		if nullable, found := data.nullability[columnType.Name()]; found {
			view.nullable, view.nullableKnown = nullable, true
		}
	}
	if _, ok := columnType.DefaultValue(); !ok {
		if defaultValue, found := data.defaults[columnType.Name()]; found {
			view.defaultValue, view.defaultKnown = defaultValue, true
		}
	}
	if _, ok := columnType.Comment(); !ok && data.commentsOK {
		view.comment, view.commentKnown = data.comments[columnType.Name()], true
	}
	if _, ok := columnType.Unique(); !ok && data.uniquesOK {
		// Only a GORM-named one-column constraint is reported: it is the shape
		// MigrateColumnUnique can drop without touching a caller-made name.
		expected := m.DB.NamingStrategy.UniqueName(ref.full, columnType.Name())
		view.unique = data.uniques[columnType.Name()] == expected
		view.uniqueKnown = true
	}
	if lengthColumn(columnType) && !usableLength(columnType) {
		// The catalog answers for a width the driver could not, and the answer for
		// an unbounded type is "unknown" rather than the server's sentinel.
		view.length, view.lengthOK = data.lengths[columnType.Name()]
		view.lengthKnown = true
	}
	return view
}

// lengthColumn reports whether a live column's type carries a declared width.
func lengthColumn(columnType gorm.ColumnType) bool {
	return isLengthBase(baseTypeOf(strings.ToLower(columnType.DatabaseTypeName())))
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
func (m Migrator) characterLengths(ref tableRef) (map[string]int64, error) {
	schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
	rows, err := m.DB.Raw(`
SELECT a.attname, a.atttypmod
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND `+schemaCondition+` AND a.attnum > 0 AND a.atttypmod > 0`,
		append([]any{ref.table}, schemaArgs...)...).Rows()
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

// columnCatalog reads nullability and default values for every column of a table
// in one query. A default only enters the map when one is declared, so the
// caller can tell "no default" from "not read".
func (m Migrator) columnCatalog(ref tableRef) (nullability map[string]bool, defaults map[string]string, err error) {
	schemaCondition, schemaArgs := ref.schemaCondition("table_schema")
	rows, err := m.DB.Raw(`
SELECT column_name, is_nullable, column_default
FROM information_schema.columns
WHERE `+schemaCondition+` AND table_name = ?`,
		append(schemaArgs, ref.table)...).Rows()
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

// columnComments reads every column's comment from the catalog. A comment is an
// attribute of the column, keyed by its attnum in pg_description; a column
// without one appears with no description, so the map covers every column and an
// absent entry can only mean "not read".
func (m Migrator) columnComments(ref tableRef) (map[string]string, error) {
	schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
	rows, err := m.DB.Raw(`
SELECT a.attname, pd.description
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
LEFT JOIN pg_description AS pd ON pd.objoid = t.oid AND pd.objsubid = a.attnum
WHERE t.relname = ? AND `+schemaCondition+` AND a.attnum > 0`,
		append([]any{ref.table}, schemaArgs...)...).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	comments := make(map[string]string)
	for rows.Next() {
		var (
			name        string
			description sql.NullString
		)
		if err := rows.Scan(&name, &description); err != nil {
			return nil, err
		}
		comments[name] = description.String
	}
	return comments, rows.Err()
}

// uniqueColumns reads the name of the unique constraint covering exactly one
// column, keyed by that column. A constraint spanning several columns is
// skipped: the model's unique tag always builds a one-column constraint, and
// MigrateColumnUnique may only drop the constraint it named.
func (m Migrator) uniqueColumns(ref tableRef) (map[string]string, error) {
	schemaCondition, schemaArgs := ref.schemaCondition("tc.table_schema")
	rows, err := m.DB.Raw(`
SELECT kcu.column_name, kcu.constraint_name
FROM information_schema.table_constraints AS tc
JOIN information_schema.key_column_usage AS kcu
  ON kcu.constraint_schema = tc.constraint_schema
 AND kcu.table_name = tc.table_name
 AND kcu.constraint_name = tc.constraint_name
WHERE tc.constraint_type = 'UNIQUE' AND `+schemaCondition+` AND tc.table_name = ?`,
		append(schemaArgs, ref.table)...).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byConstraint := make(map[string][]string)
	byColumn := make(map[string][]string)
	for rows.Next() {
		var column, constraint string
		if err := rows.Scan(&column, &constraint); err != nil {
			return nil, err
		}
		byConstraint[constraint] = append(byConstraint[constraint], column)
		byColumn[column] = append(byColumn[column], constraint)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	unique := make(map[string]string)
	for column, constraints := range byColumn {
		for _, constraint := range constraints {
			if len(byConstraint[constraint]) == 1 {
				unique[column] = constraint
				break
			}
		}
	}
	return unique, nil
}

// warn reports a tolerated catalog failure through GORM's logger. The columns
// keep the answers that did arrive; the alternative, failing the whole migration,
// would stop a deployment over one unreadable catalog.
func (m Migrator) warn(format string, args ...interface{}) {
	if m.DB == nil || m.DB.Logger == nil {
		return
	}
	ctx := context.Background()
	if m.DB.Statement != nil && m.DB.Statement.Context != nil {
		ctx = m.DB.Statement.Context
	}
	m.DB.Logger.Warn(ctx, "kingbase: "+format, args...)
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
// then applies the model's not-null and comment declarations.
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
		useLength:      isLengthBase(baseTypeOf(generated)),
	}); err != nil {
		return err
	}
	if err := m.migrateColumnNullable(value, field, columnType); err != nil {
		return err
	}
	return m.migrateColumnComment(value, field, columnType)
}

// MigrateColumnUnique uses the model's full table spelling for the constraint
// name. GORM's generic version names it from the bare stmt.Table, which differs
// for a schema-qualified model (uni_schema_table_column vs uni_table_column).
func (m Migrator) MigrateColumnUnique(value interface{}, field *schema.Field, columnType gorm.ColumnType) error {
	unique, ok := columnType.Unique()
	if !ok || field.PrimaryKey {
		return nil
	}
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		ref := tableRefOf(stmt)
		constraint := m.DB.NamingStrategy.UniqueName(ref.full, field.DBName)
		if unique && !field.Unique {
			return m.DB.Migrator().DropConstraint(value, constraint)
		}
		if !unique && field.Unique {
			return m.DB.Migrator().CreateConstraint(value, constraint)
		}
		return nil
	})
}

// migrateColumnComment applies the model's declared comment to the live column.
// A model without a comment is not a request to delete one: a comment added
// directly in the database stays, as it does with GORM's PostgreSQL driver.
func (m Migrator) migrateColumnComment(value interface{}, field *schema.Field, columnType gorm.ColumnType) error {
	if field.Comment == "" {
		return nil
	}
	if current, known := columnType.Comment(); known && current == field.Comment {
		return nil
	}
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		return m.setColumnComment(stmt, field, field.Comment)
	})
}

// setColumnComment writes one column's comment. COMMENT ON COLUMN is a utility
// statement, so the value is inlined as a quoted literal: a bound parameter is
// not accepted there.
func (m Migrator) setColumnComment(stmt *gorm.Statement, field *schema.Field, comment string) error {
	return m.DB.Exec("COMMENT ON COLUMN ?.? IS ?",
		m.CurrentTable(stmt), clause.Column{Name: field.DBName},
		clause.Expr{SQL: m.Dialector.Explain("?", comment)}).Error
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
		ref := tableRefOf(stmt)
		schemaCondition, schemaArgs := ref.schemaCondition("table_schema")
		return m.DB.Raw(`
SELECT is_nullable FROM information_schema.columns
WHERE `+schemaCondition+` AND table_name = ? AND column_name = ?`,
			append(schemaArgs, ref.table, field.DBName)...).Row().Scan(&isNullable)
	})
	return strings.EqualFold(isNullable, "YES"), err
}

// AlterColumn changes one column's type and default. GORM's generic form puts the
// whole column definition into the ALTER … TYPE clause, which the server rejects
// with a syntax error (SQLSTATE 42601) in three of the four modes, so the
// statements the server accepts are spelled here.
func (m Migrator) AlterColumn(value interface{}, field string) error {
	typeChanged := false
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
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
		typeChanged = true
		if defaultValue := m.defaultClause(schemaField); defaultValue != "" {
			return m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? SET DEFAULT "+defaultValue,
				table, column).Error
		}
		return nil
	})
	if typeChanged {
		m.resetPreparedStmts()
	}
	return err
}

// DropColumn drops the column and then resets cached prepared statements, which
// may still describe the removed column.
func (m Migrator) DropColumn(value interface{}, field string) error {
	if err := m.Migrator.DropColumn(value, field); err != nil {
		return err
	}
	m.resetPreparedStmts()
	return nil
}

// RenameColumn renames the column and then resets cached prepared statements,
// whose result columns still carry the old name.
func (m Migrator) RenameColumn(value interface{}, oldName, newName string) error {
	if err := m.Migrator.RenameColumn(value, oldName, newName); err != nil {
		return err
	}
	m.resetPreparedStmts()
	return nil
}

// resetPreparedStmts clears GORM's prepared-statement cache after DDL that
// changes a table's columns. The server-side statements describe the old shape.
func (m Migrator) resetPreparedStmts() {
	if !m.DB.PrepareStmt {
		return
	}
	if pdb, ok := m.DB.ConnPool.(*gorm.PreparedStmtDB); ok {
		pdb.Reset()
	}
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

// isLengthBase reports whether a base type carries a declared character or byte
// width GORM can compare, which is the only case where Length is meaningful.
func isLengthBase(base string) bool {
	switch base {
	case "varchar", "varchar2", "nvarchar", "char", "nchar", "bpchar", "text",
		"varbinary", "blob", "bytea":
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
	err := m.DB.Raw(`
SELECT c.relname
FROM pg_catalog.pg_class AS c
JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p', 'v', 'f')
ORDER BY c.relname`).Scan(&tables).Error
	return tables, err
}

// HasColumn reads information_schema with the statement's schema, so a
// schema-qualified model checks its own schema instead of the current one.
func (m Migrator) HasColumn(value interface{}, field string) bool {
	var count int64
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		ref := tableRefOf(stmt)
		name := field
		if stmt.Schema != nil {
			if f := stmt.Schema.LookUpField(field); f != nil {
				name = f.DBName
			}
		}
		name = truncateIdentifier(name)
		schemaCondition, schemaArgs := ref.schemaCondition("table_schema")
		return m.DB.Raw(
			"SELECT count(*) FROM information_schema.columns WHERE "+schemaCondition+" AND table_name = ? AND column_name = ?",
			append(schemaArgs, ref.table, name)...,
		).Row().Scan(&count)
	})
	return err == nil && count > 0
}

// HasConstraint reads table_constraints with the statement's schema.
func (m Migrator) HasConstraint(value interface{}, name string) bool {
	var count int64
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		ref := tableRefOf(stmt)
		constraint, table := m.GuessConstraintInterfaceAndTable(stmt, name)
		if constraint != nil {
			name = constraint.GetName()
		}
		if table == "" {
			table = ref.table
		} else if schema, bare := splitTableName(table); schema != "" {
			ref.schema = truncateIdentifier(schema)
			table = bare
		}
		table = truncateIdentifier(table)
		schemaCondition, schemaArgs := ref.schemaCondition("constraint_schema")
		return m.DB.Raw(
			"SELECT count(*) FROM INFORMATION_SCHEMA.table_constraints WHERE "+schemaCondition+" AND table_name = ? AND constraint_name = ?",
			append(schemaArgs, table, truncateIdentifier(name))...,
		).Row().Scan(&count)
	})
	return err == nil && count > 0
}

// DropConstraint uses the statement's table expression, so a schema-qualified
// model drops its constraint in the named schema.
func (m Migrator) DropConstraint(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		ref := tableRefOf(stmt)
		constraint, table := m.GuessConstraintInterfaceAndTable(stmt, name)
		if constraint != nil {
			name = constraint.GetName()
		}
		tableSchema, tableName := splitTableName(table)
		tableName = truncateIdentifier(tableName)
		var target interface{}
		if table == "" || (tableName == ref.table &&
			(tableSchema == "" || truncateIdentifier(tableSchema) == ref.schema)) {
			// A constraint on the model's own table keeps its schema-qualified
			// table expression.
			target = m.CurrentTable(stmt)
		} else {
			// GORM reports the child table for a has-one/has-many constraint and
			// the join table for a many-to-many constraint.
			target = clause.Expr{SQL: tableRef{
				schema: truncateIdentifier(tableSchema),
				table:  tableName,
			}.quotedName()}
		}
		return m.DB.Exec("ALTER TABLE ? DROP CONSTRAINT ?",
			target, clause.Column{Name: truncateIdentifier(name)}).Error
	})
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

		ref := tableRefOf(stmt)
		schemaCondition, schemaArgs := ref.schemaCondition("schemaname")
		return m.DB.Raw(
			"SELECT count(*) FROM pg_indexes WHERE "+schemaCondition+" AND tablename = ? AND indexname = ?",
			append(schemaArgs, ref.table, truncateIdentifier(name))...,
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
		ref := tableRefOf(stmt)
		schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
		return m.DB.Raw(
			"SELECT count(*) FROM pg_catalog.pg_class AS c "+
				"JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace "+
				"WHERE "+schemaCondition+" AND c.relname = ? AND c.relkind IN ('r', 'p')",
			append(schemaArgs, ref.table)...,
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

		ref := tableRefOf(stmt)
		if ref.schema != "" {
			return m.DB.Exec("DROP INDEX IF EXISTS ?.?",
				clause.Column{Name: ref.schema},
				clause.Column{Name: truncateIdentifier(name)}).Error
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

		ref := tableRefOf(stmt)
		if ref.schema != "" {
			return m.DB.Exec("ALTER INDEX ?.? RENAME TO ?",
				clause.Column{Name: ref.schema},
				clause.Column{Name: truncateIdentifier(oldName)},
				clause.Column{Name: truncateIdentifier(newName)}).Error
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
		ref := tableRefOf(stmt)
		columns, err := m.columnNamesByAttnum(ref)
		if err != nil {
			return err
		}

		schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
		rows, err := m.DB.Raw(`
SELECT i.relname AS index_name,
       ix.indisunique AS is_unique,
       ix.indisprimary AS is_primary,
       ix.indkey::text AS key_attnums
FROM pg_index AS ix
JOIN pg_class AS i ON i.oid = ix.indexrelid
JOIN pg_class AS t ON t.oid = ix.indrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND `+schemaCondition+`
ORDER BY i.relname`, append([]any{ref.table}, schemaArgs...)...).Rows()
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
				TableName:       ref.table,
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
func (m Migrator) columnNamesByAttnum(ref tableRef) (map[string]string, error) {
	schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
	rows, err := m.DB.Raw(`
SELECT a.attnum::text AS attnum, a.attname AS column_name
FROM pg_attribute AS a
JOIN pg_class AS t ON t.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND `+schemaCondition+` AND a.attnum > 0`,
		append([]any{ref.table}, schemaArgs...)...).Rows()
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

// TableType reads the table kind and its comment from the catalog; the generic
// implementation reports "not supported".
func (m Migrator) TableType(dst interface{}) (gorm.TableType, error) {
	var tableType migrator.TableType

	err := m.RunWithValue(dst, func(stmt *gorm.Statement) error {
		ref := tableRefOf(stmt)
		schemaCondition, schemaArgs := ref.schemaCondition("n.nspname")
		if err := m.DB.Raw(`
SELECT n.nspname AS table_schema, c.relname AS table_name,
       CASE c.relkind::text
         WHEN 'v' THEN 'VIEW'
         WHEN 'f' THEN 'FOREIGN TABLE'
         WHEN 'm' THEN 'MATERIALIZED VIEW'
         ELSE 'BASE TABLE'
       END AS table_type
FROM pg_catalog.pg_class AS c
JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
WHERE `+schemaCondition+` AND c.relname = ? AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`,
			append(schemaArgs, ref.table)...).
			Row().Scan(&tableType.SchemaValue, &tableType.NameValue, &tableType.TypeValue); err != nil {
			return err
		}
		schemaCondition, schemaArgs = ref.schemaCondition("n.nspname")
		return m.DB.Raw(`
SELECT obj_description(t.oid, 'pg_class')
FROM pg_class AS t
JOIN pg_namespace AS n ON n.oid = t.relnamespace
WHERE t.relname = ? AND `+schemaCondition+` `,
			append([]any{ref.table}, schemaArgs...)...).
			Row().Scan(&tableType.CommentValue)
	})

	return tableType, err
}

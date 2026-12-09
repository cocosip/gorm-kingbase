package kingbase

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	gmigrator "gorm.io/gorm/migrator"
)

// catalogUser is the model the catalog and migration tests describe. Its fields
// cover a text column, a non-text column, a NOT NULL column, a timestamp and a
// field excluded from migration.
type catalogUser struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string `gorm:"size:50"`
	Nickname  string `gorm:"size:50;not null"`
	Age       int
	CreatedAt time.Time
	Hidden    string `gorm:"-:migration"`
}

func (catalogUser) TableName() string { return "catalog_users" }

// defaultUser carries every declared-default spelling defaultClause has to
// render or skip.
type defaultUser struct {
	ID     uint64 `gorm:"primaryKey"`
	Status string `gorm:"size:20;default:active"`
	Count  int    `gorm:"default:7"`
	Zero   string `gorm:"default:NULL"`
	Skip   string `gorm:"default:(-)"`
	Token  string `gorm:"default:uuid_generate_v4()"`
}

func (defaultUser) TableName() string { return "default_users" }

// columnTypesAnswer is the SELECT * FROM <table> answer GORM's generic ColumnTypes
// issues. The metadata is deliberately incomplete where a real driver is: no
// length for text, no nullability and no default, so the catalog fills them in.
func columnTypesAnswer(table string) scriptedAnswer {
	return scriptedAnswer{
		match: `SELECT * FROM "` + table + `"`,
		columns: []scriptedColumn{
			{name: "id", typeName: "int8"},
			{name: "name", typeName: "varchar"},
			{name: "age", typeName: "int8"},
		},
	}
}

func TestColumnTypesFillsCatalogGaps(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		columnTypesAnswer("catalog_users"),
		{
			match:   "a.atttypmod",
			columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "atttypmod", typeName: "int4"}},
			rows:    [][]driver.Value{{"name", int64(54)}},
		},
		{
			match: "SELECT column_name, is_nullable, column_default",
			columns: []scriptedColumn{
				{name: "column_name", typeName: "name"},
				{name: "is_nullable", typeName: "text"},
				{name: "column_default", typeName: "text"},
			},
			rows: [][]driver.Value{
				{"id", "NO", nil},
				{"name", "NO", "'bob'::character varying"},
				{"age", "YES", nil},
			},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	columns, err := migrator.ColumnTypes(&catalogUser{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	if len(columns) != 3 {
		t.Fatalf("ColumnTypes returned %d columns, want 3", len(columns))
	}

	byName := map[string]gorm.ColumnType{}
	for _, column := range columns {
		byName[column.Name()] = column
	}

	if length, ok := byName["name"].Length(); !ok || length != 50 {
		t.Fatalf("name length = %d, %v, want 50 from the catalog", length, ok)
	}
	if nullable, ok := byName["name"].Nullable(); !ok || nullable {
		t.Fatalf("name nullable = %v, %v, want not null from the catalog", nullable, ok)
	}
	if value, ok := byName["name"].DefaultValue(); !ok || value != "bob" {
		t.Fatalf("name default = %q, %v, want the cast stripped", value, ok)
	}
	if nullable, ok := byName["age"].Nullable(); !ok || !nullable {
		t.Fatalf("age nullable = %v, %v, want nullable from the catalog", nullable, ok)
	}
	if value, ok := byName["age"].DefaultValue(); ok {
		t.Fatalf("age default = %q, want none", value)
	}
	if nullable, ok := byName["id"].Nullable(); !ok || nullable {
		t.Fatalf("id nullable = %v, %v, want not null from the catalog", nullable, ok)
	}

	queries := strings.Join(pool.executed(), "\n")
	for _, want := range []string{"a.atttypmod", "SELECT column_name, is_nullable, column_default"} {
		if !strings.Contains(queries, want) {
			t.Fatalf("no catalog query %q in:\n%s", want, queries)
		}
	}
}

func TestColumnTypesUsesDriverLengthWithoutReadingAtttypmod(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match: `SELECT * FROM "catalog_users"`,
			columns: []scriptedColumn{
				{name: "id", typeName: "int8"},
				{name: "name", typeName: "varchar", length: 60, lengthOK: true, nullable: true, nullableOK: true},
			},
		},
		{
			match: "SELECT column_name, is_nullable, column_default",
			columns: []scriptedColumn{
				{name: "column_name", typeName: "name"},
				{name: "is_nullable", typeName: "text"},
				{name: "column_default", typeName: "text"},
			},
			rows: [][]driver.Value{{"name", "NO", "'bob'::varchar"}},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	columns, err := migrator.ColumnTypes(&catalogUser{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}

	name := columns[1]
	if length, ok := name.Length(); !ok || length != 60 {
		t.Fatalf("length = %d, %v, want the driver's 60", length, ok)
	}
	// The driver already answered nullability, so the catalog answer must not
	// override it.
	if nullable, ok := name.Nullable(); !ok || !nullable {
		t.Fatalf("nullable = %v, %v, want the driver's answer", nullable, ok)
	}
	if value, ok := name.DefaultValue(); !ok || value != "bob" {
		t.Fatalf("default = %q, %v, want the catalog default", value, ok)
	}

	for _, query := range pool.executed() {
		if strings.Contains(query, "a.atttypmod") {
			t.Fatalf("read atttypmod although the driver reported a length: %s", query)
		}
	}
}

func TestColumnTypesReturnsEarlyWithoutColumns(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: `SELECT * FROM "catalog_users"`,
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	columns, err := migrator.ColumnTypes(&catalogUser{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	if len(columns) != 0 {
		t.Fatalf("ColumnTypes returned %d columns, want none", len(columns))
	}
	if queries := pool.executed(); len(queries) != 1 {
		t.Fatalf("executed %d statements, want only the probe: %v", len(queries), queries)
	}
}

func TestColumnTypesPropagatesProbeError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: `SELECT * FROM "catalog_users"`,
		err:   errors.New("probe failed"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if _, err := migrator.ColumnTypes(&catalogUser{}); err == nil {
		t.Fatal("ColumnTypes succeeded although the probe failed")
	}
}

func TestColumnTypesToleratesCatalogFailure(t *testing.T) {
	lengths := scriptedAnswer{
		match:   "a.atttypmod",
		columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "atttypmod", typeName: "int4"}},
		rows:    [][]driver.Value{{"name", int64(54)}},
	}
	cases := map[string][]scriptedAnswer{
		"atttypmod query": {
			{match: "a.atttypmod", err: errors.New("catalog unavailable")},
		},
		"information_schema query": {
			{match: "SELECT column_name, is_nullable, column_default", err: errors.New("catalog unavailable")},
			lengths,
		},
	}

	for name, answers := range cases {
		t.Run(name, func(t *testing.T) {
			pool := &scriptedPool{answers: append([]scriptedAnswer{columnTypesAnswer("catalog_users")}, answers...)}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			columns, err := migrator.ColumnTypes(&catalogUser{})
			if err != nil {
				t.Fatalf("ColumnTypes returned %v, want the partial result", err)
			}
			if len(columns) != 3 {
				t.Fatalf("ColumnTypes returned %d columns, want the driver's 3", len(columns))
			}
		})
	}
}

func TestColumnTypesToleratesCatalogScanError(t *testing.T) {
	lengths := scriptedAnswer{
		match:   "a.atttypmod",
		columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "atttypmod", typeName: "int4"}},
		rows:    [][]driver.Value{{"name", int64(54)}},
	}
	cases := map[string][]scriptedAnswer{
		"atttypmod value": {
			{
				match:   "a.atttypmod",
				columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "atttypmod", typeName: "int4"}},
				rows:    [][]driver.Value{{"name", "not-a-number"}},
			},
		},
		"nullability value": {
			{
				match: "SELECT column_name, is_nullable, column_default",
				columns: []scriptedColumn{
					{name: "column_name", typeName: "name"},
					{name: "is_nullable", typeName: "text"},
					{name: "column_default", typeName: "text"},
				},
				// A NULL cannot be scanned into the non-nullable string the
				// catalog query reads, which is the failure this case pins.
				rows: [][]driver.Value{{"name", nil, nil}},
			},
			lengths,
		},
	}

	for name, answers := range cases {
		t.Run(name, func(t *testing.T) {
			pool := &scriptedPool{answers: append([]scriptedAnswer{columnTypesAnswer("catalog_users")}, answers...)}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			columns, err := migrator.ColumnTypes(&catalogUser{})
			if err != nil {
				t.Fatalf("ColumnTypes returned %v, want the partial result", err)
			}
			if len(columns) != 3 {
				t.Fatalf("ColumnTypes returned %d columns, want the driver's 3", len(columns))
			}
		})
	}
}

func TestCharacterLengthsFiltersSentinels(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match:   "a.atttypmod",
		columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "atttypmod", typeName: "int4"}},
		rows: [][]driver.Value{
			{"declared", int64(54)},
			{"zero", int64(characterTypmodHeader)},
			{"no length", int64(1)},
			{"unbounded", int64(unboundedCharacterTypmod)},
		},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	lengths, err := migrator.characterLengths("catalog_users")
	if err != nil {
		t.Fatalf("characterLengths: %v", err)
	}
	if lengths["declared"] != 50 || lengths["zero"] != 0 {
		t.Fatalf("lengths = %v, want 50 and 0", lengths)
	}
	if _, ok := lengths["no length"]; ok {
		t.Fatalf("lengths = %v, want no entry below the typmod header", lengths)
	}
	if _, ok := lengths["unbounded"]; ok {
		t.Fatalf("lengths = %v, want no entry for the unbounded sentinel", lengths)
	}
}

func TestColumnCatalogReadsNullabilityAndDefaults(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT column_name, is_nullable, column_default",
		columns: []scriptedColumn{
			{name: "column_name", typeName: "name"},
			{name: "is_nullable", typeName: "text"},
			{name: "column_default", typeName: "text"},
		},
		rows: [][]driver.Value{
			{"name", "YES", "'bob'::varchar"},
			{"age", "NO", nil},
		},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	nullability, defaults, err := migrator.columnCatalog("catalog_users")
	if err != nil {
		t.Fatalf("columnCatalog: %v", err)
	}
	if !nullability["name"] || nullability["age"] {
		t.Fatalf("nullability = %v, want name nullable and age not", nullability)
	}
	if defaults["name"] != "bob" {
		t.Fatalf("defaults = %v, want the cast stripped", defaults)
	}
	if _, ok := defaults["age"]; ok {
		t.Fatalf("defaults = %v, want no entry for a column without one", defaults)
	}
}

func TestCatalogQueriesPropagateErrors(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "a.atttypmod", err: errors.New("catalog unavailable")},
		{match: "SELECT column_name, is_nullable, column_default", err: errors.New("catalog unavailable")},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if _, err := migrator.characterLengths("catalog_users"); err == nil {
		t.Fatal("characterLengths swallowed the query error")
	}
	if _, _, err := migrator.columnCatalog("catalog_users"); err == nil {
		t.Fatal("columnCatalog swallowed the query error")
	}
}

func TestMigrateColumnLeavesMatchingColumn(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Age")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "age", Valid: true},
		DataTypeValue: sql.NullString{String: "bigint", Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("MigrateColumn executed %v, want nothing for a matching column", queries)
	}
}

func TestMigrateColumnAltersMismatchedType(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP DEFAULT"},
		{match: " TYPE "},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Name")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "name", Valid: true},
		DataTypeValue: sql.NullString{String: "varchar(60)", Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}

	queries := strings.Join(pool.executed(), "\n")
	for _, want := range []string{
		`ALTER TABLE "catalog_users" ALTER COLUMN "name" DROP DEFAULT`,
		`ALTER TABLE "catalog_users" ALTER COLUMN "name" TYPE varchar(50)`,
	} {
		if !strings.Contains(queries, want) {
			t.Fatalf("no %q in:\n%s", want, queries)
		}
	}
}

func TestMigrateColumnMapsReportedAlias(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Age")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "age", Valid: true},
		DataTypeValue: sql.NullString{String: "INT8", Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("MigrateColumn executed %v, want the reported alias treated as equal", queries)
	}
}

func TestMigrateColumnAcceptsZoneLessTimestamp(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "CreatedAt")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "created_at", Valid: true},
		DataTypeValue: sql.NullString{String: "timestamp", Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("MigrateColumn executed %v, want a zone-less timestamp left alone", queries)
	}
}

func TestMigrateColumnSkipsIgnoredField(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Hidden")

	if !field.IgnoreMigration {
		t.Fatal("Hidden is not excluded from migration; the tag was not parsed")
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, gmigrator.ColumnType{}); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("MigrateColumn executed %v, want nothing for an ignored field", queries)
	}
}

func TestMigrateColumnLeavesPrimaryKeyNullabilityAlone(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "ID")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "id", Valid: true},
		DataTypeValue: sql.NullString{String: "bigint GENERATED BY DEFAULT AS IDENTITY", Valid: true},
		NullableValue: sql.NullBool{Bool: true, Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("MigrateColumn executed %v, want the primary key left alone", queries)
	}
}

func TestMigrateColumnAppliesNullability(t *testing.T) {
	cases := []struct {
		name      string
		field     string
		nullable  bool
		wantSQL   string
		wantCount int
	}{
		{
			name:      "add not null",
			field:     "Nickname",
			nullable:  true,
			wantSQL:   `ALTER TABLE "catalog_users" ALTER COLUMN "nickname" SET NOT NULL`,
			wantCount: 1,
		},
		{
			name:      "drop not null",
			field:     "Name",
			nullable:  false,
			wantSQL:   `ALTER TABLE "catalog_users" ALTER COLUMN "name" DROP NOT NULL`,
			wantCount: 1,
		},
		{
			name:      "already nullable",
			field:     "Name",
			nullable:  true,
			wantCount: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := &scriptedPool{answers: []scriptedAnswer{
				{match: "SET NOT NULL"},
				{match: "DROP NOT NULL"},
			}}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)
			field := scriptedField(t, migrator.DB, &catalogUser{}, tc.field)

			columnType := gmigrator.ColumnType{
				NameValue:     sql.NullString{String: field.DBName, Valid: true},
				DataTypeValue: sql.NullString{String: "varchar", Valid: true},
				LengthValue:   sql.NullInt64{Int64: 50, Valid: true},
				NullableValue: sql.NullBool{Bool: tc.nullable, Valid: true},
			}
			if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
				t.Fatalf("MigrateColumn: %v", err)
			}

			queries := pool.executed()
			if len(queries) != tc.wantCount {
				t.Fatalf("executed %v, want %d statement(s)", queries, tc.wantCount)
			}
			if tc.wantSQL != "" && !strings.Contains(queries[0], tc.wantSQL) {
				t.Fatalf("statement = %q, want %q", queries[0], tc.wantSQL)
			}
		})
	}
}

func TestMigrateColumnSQLServerRestoresNotNull(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "SELECT is_nullable FROM information_schema.columns",
			columns: []scriptedColumn{{name: "is_nullable", typeName: "text"}},
			rows:    [][]driver.Value{{"YES"}},
		},
		{match: "SET NOT NULL"},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModeSQLServer)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Nickname")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "nickname", Valid: true},
		DataTypeValue: sql.NullString{String: "nvarchar", Valid: true},
		LengthValue:   sql.NullInt64{Int64: 50, Valid: true},
		NullableValue: sql.NullBool{Bool: false, Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}

	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, "SELECT is_nullable FROM information_schema.columns") {
		t.Fatalf("nullability was not re-read in SQL Server mode:\n%s", queries)
	}
	if !strings.Contains(queries, `ALTER COLUMN "nickname" SET NOT NULL`) {
		t.Fatalf("the dropped NOT NULL was not restored:\n%s", queries)
	}
}

func TestMigrateColumnSQLServerPropagatesCatalogError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT is_nullable FROM information_schema.columns",
		err:   errors.New("catalog unavailable"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModeSQLServer)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Nickname")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "nickname", Valid: true},
		DataTypeValue: sql.NullString{String: "nvarchar", Valid: true},
		LengthValue:   sql.NullInt64{Int64: 50, Valid: true},
		NullableValue: sql.NullBool{Bool: false, Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err == nil {
		t.Fatal("MigrateColumn swallowed the catalog error")
	}
}

func TestMigrateColumnPropagatesAlterError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "DROP DEFAULT",
		err:   errors.New("ddl failed"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)
	field := scriptedField(t, migrator.DB, &catalogUser{}, "Name")

	columnType := gmigrator.ColumnType{
		NameValue:     sql.NullString{String: "name", Valid: true},
		DataTypeValue: sql.NullString{String: "varchar(60)", Valid: true},
	}
	if err := migrator.MigrateColumn(&catalogUser{}, field, columnType); err == nil {
		t.Fatal("MigrateColumn swallowed the ALTER error")
	}
}

func TestAlterColumnRendersStatements(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP DEFAULT"},
		{match: " TYPE "},
		{match: "SET DEFAULT"},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.AlterColumn(&defaultUser{}, "Status"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	for _, want := range []string{
		`ALTER TABLE "default_users" ALTER COLUMN "status" DROP DEFAULT`,
		`ALTER TABLE "default_users" ALTER COLUMN "status" TYPE varchar(20)`,
		`ALTER TABLE "default_users" ALTER COLUMN "status" SET DEFAULT 'active'`,
	} {
		if !strings.Contains(queries, want) {
			t.Fatalf("no %q in:\n%s", want, queries)
		}
	}
}

func TestAlterColumnSkipsNullDefault(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP DEFAULT"},
		{match: " TYPE "},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	for _, field := range []string{"Zero", "Skip"} {
		before := len(pool.executed())
		if err := migrator.AlterColumn(&defaultUser{}, field); err != nil {
			t.Fatalf("AlterColumn(%s): %v", field, err)
		}
		queries := strings.Join(pool.executed()[before:], "\n")
		if strings.Contains(queries, "SET DEFAULT") {
			t.Fatalf("AlterColumn(%s) emitted a default clause:\n%s", field, queries)
		}
	}
}

func TestAlterColumnRendersNumericDefault(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP DEFAULT"},
		{match: " TYPE "},
		{match: "SET DEFAULT"},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.AlterColumn(&defaultUser{}, "Count"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, `ALTER COLUMN "count" SET DEFAULT 7`) {
		t.Fatalf("numeric default not rendered inline:\n%s", queries)
	}
}

func TestAlterColumnRendersFunctionDefault(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP DEFAULT"},
		{match: " TYPE "},
		{match: "SET DEFAULT"},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.AlterColumn(&defaultUser{}, "Token"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, `ALTER COLUMN "token" SET DEFAULT uuid_generate_v4()`) {
		t.Fatalf("function default not passed through verbatim:\n%s", queries)
	}
}

func TestAlterColumnRejectsUnknownField(t *testing.T) {
	pool := &scriptedPool{}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	// A bare table name parses without a schema, which the migrator must reject
	// instead of dereferencing it.
	if err := migrator.AlterColumn("default_users", "status"); err == nil {
		t.Fatal("AlterColumn accepted a value without a schema")
	}
	if err := migrator.AlterColumn(&defaultUser{}, "Missing"); err == nil {
		t.Fatal("AlterColumn accepted an unknown field")
	}
	if queries := pool.executed(); len(queries) != 0 {
		t.Fatalf("AlterColumn executed %v, want nothing before the field check", queries)
	}
}

func TestAlterColumnPropagatesStatementErrors(t *testing.T) {
	cases := map[string][]scriptedAnswer{
		"drop default": {
			{match: "DROP DEFAULT", err: errors.New("ddl failed")},
		},
		"alter type": {
			{match: " TYPE ", err: errors.New("ddl failed")},
			{match: "DROP DEFAULT"},
		},
		"set default": {
			{match: "SET DEFAULT", err: errors.New("ddl failed")},
			{match: "DROP DEFAULT"},
			{match: " TYPE "},
		},
	}
	for name, answers := range cases {
		t.Run(name, func(t *testing.T) {
			pool := &scriptedPool{answers: answers}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			if err := migrator.AlterColumn(&defaultUser{}, "Status"); err == nil {
				t.Fatalf("AlterColumn swallowed the %s error", name)
			}
		})
	}
}

func TestCurrentDatabaseReadsCurrentSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match:   "SELECT current_schema()",
		columns: []scriptedColumn{{name: "current_schema", typeName: "name"}},
		rows:    [][]driver.Value{{"public"}},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if got := migrator.CurrentDatabase(); got != "public" {
		t.Fatalf("CurrentDatabase() = %q, want public", got)
	}
}

func TestGetTablesReadsCurrentSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match:   "SELECT table_name FROM information_schema.tables",
		columns: []scriptedColumn{{name: "table_name", typeName: "name"}},
		rows:    [][]driver.Value{{"catalog_users"}, {"default_users"}},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	tables, err := migrator.GetTables()
	if err != nil {
		t.Fatalf("GetTables: %v", err)
	}
	if strings.Join(tables, ",") != "catalog_users,default_users" {
		t.Fatalf("GetTables() = %v", tables)
	}
}

func TestGetTablesPropagatesError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT table_name FROM information_schema.tables",
		err:   errors.New("catalog unavailable"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if _, err := migrator.GetTables(); err == nil {
		t.Fatal("GetTables swallowed the query error")
	}
}

func TestHasTableReadsCatalog(t *testing.T) {
	cases := []struct {
		name  string
		count int64
		err   error
		want  bool
	}{
		{name: "exists", count: 1, want: true},
		{name: "absent", count: 0, want: false},
		{name: "query fails", err: errors.New("catalog unavailable"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := &scriptedPool{answers: []scriptedAnswer{{
				match:   "table_type = 'BASE TABLE'",
				columns: []scriptedColumn{{name: "count", typeName: "int8"}},
				rows:    [][]driver.Value{{tc.count}},
				err:     tc.err,
			}}}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			if got := migrator.HasTable(&catalogUser{}); got != tc.want {
				t.Fatalf("HasTable = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHasIndexResolvesIndexName(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match:   "FROM pg_indexes",
		columns: []scriptedColumn{{name: "count", typeName: "int8"}},
		rows:    [][]driver.Value{{int64(1)}},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if !migrator.HasIndex(&indexedTestUser{}, "idx_indexed_test_users_name") {
		t.Fatal("HasIndex reported a missing index")
	}
}

func TestHasIndexReportsAbsentAndFailure(t *testing.T) {
	cases := []struct {
		name  string
		count int64
		err   error
		want  bool
	}{
		{name: "absent", count: 0, want: false},
		{name: "query fails", err: errors.New("catalog unavailable"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := &scriptedPool{answers: []scriptedAnswer{{
				match:   "FROM pg_indexes",
				columns: []scriptedColumn{{name: "count", typeName: "int8"}},
				rows:    [][]driver.Value{{tc.count}},
				err:     tc.err,
			}}}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			if got := migrator.HasIndex(&indexedTestUser{}, "missing"); got != tc.want {
				t.Fatalf("HasIndex = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDropIndexPropagatesError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "DROP INDEX",
		err:   errors.New("ddl failed"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.DropIndex(&indexedTestUser{}, "idx_indexed_test_users_name"); err == nil {
		t.Fatal("DropIndex swallowed the DDL error")
	}
}

func TestRenameIndexResolvesBothNames(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{match: "ALTER INDEX"}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.RenameIndex(&twoIndexUser{}, "idx_two_a", "idx_two_b"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, `ALTER INDEX "idx_two_a" RENAME TO "idx_two_b"`) {
		t.Fatalf("RENAME INDEX SQL = %q", queries)
	}
}

func TestRenameIndexPropagatesError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "ALTER INDEX",
		err:   errors.New("ddl failed"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.RenameIndex(&twoIndexUser{}, "idx_two_a", "idx_two_b"); err == nil {
		t.Fatal("RenameIndex swallowed the DDL error")
	}
}

// twoIndexUser carries two named indexes so RenameIndex can resolve both ends.
type twoIndexUser struct {
	ID uint64 `gorm:"primaryKey"`
	A  string `gorm:"index:idx_two_a"`
	B  string `gorm:"index:idx_two_b"`
}

func (twoIndexUser) TableName() string { return "two_index_users" }

func TestGetIndexesReadsCatalog(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "a.attnum::text AS attnum",
			columns: []scriptedColumn{{name: "attnum", typeName: "text"}, {name: "column_name", typeName: "name"}},
			rows:    [][]driver.Value{{"1", "id"}, {"2", "name"}},
		},
		{
			match: "SELECT i.relname AS index_name",
			columns: []scriptedColumn{
				{name: "index_name", typeName: "name"},
				{name: "is_unique", typeName: "bool"},
				{name: "is_primary", typeName: "bool"},
				{name: "key_attnums", typeName: "text"},
			},
			rows: [][]driver.Value{
				{"catalog_users_pkey", false, true, "1"},
				{"idx_catalog_users_name", true, false, "2 0"},
			},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	indexes, err := migrator.GetIndexes(&catalogUser{})
	if err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	if len(indexes) != 2 {
		t.Fatalf("GetIndexes returned %d indexes, want 2", len(indexes))
	}

	primary := indexes[0]
	if primary.Name() != "catalog_users_pkey" {
		t.Fatalf("primary index = %+v", primary)
	}
	if isPrimary, ok := primary.PrimaryKey(); !ok || !isPrimary {
		t.Fatalf("primary index PrimaryKey = %v, %v", isPrimary, ok)
	}
	if unique, ok := primary.Unique(); !ok || unique {
		t.Fatalf("primary index Unique = %v, %v", unique, ok)
	}
	if columns := strings.Join(primary.Columns(), ","); columns != "id" {
		t.Fatalf("primary columns = %q, want id", columns)
	}

	secondary := indexes[1]
	if secondary.Name() != "idx_catalog_users_name" {
		t.Fatalf("secondary index = %+v", secondary)
	}
	if isPrimary, ok := secondary.PrimaryKey(); !ok || isPrimary {
		t.Fatalf("secondary index PrimaryKey = %v, %v", isPrimary, ok)
	}
	if unique, ok := secondary.Unique(); !ok || !unique {
		t.Fatalf("secondary index Unique = %v, %v", unique, ok)
	}
	// Attnum 0 is an expression column and must be skipped.
	if columns := strings.Join(secondary.Columns(), ","); columns != "name" {
		t.Fatalf("secondary columns = %q, want name", columns)
	}
}

func TestGetIndexesPropagatesErrors(t *testing.T) {
	cases := map[string]scriptedAnswer{
		"attnum query": {match: "a.attnum::text AS attnum", err: errors.New("catalog unavailable")},
		"index query":  {match: "SELECT i.relname AS index_name", err: errors.New("catalog unavailable")},
		"attnum scan": {
			match:   "a.attnum::text AS attnum",
			columns: []scriptedColumn{{name: "attnum", typeName: "text"}, {name: "column_name", typeName: "name"}},
			rows:    [][]driver.Value{{nil, "id"}},
		},
		"index scan": {
			match: "SELECT i.relname AS index_name",
			columns: []scriptedColumn{
				{name: "index_name", typeName: "name"},
				{name: "is_unique", typeName: "bool"},
				{name: "is_primary", typeName: "bool"},
				{name: "key_attnums", typeName: "text"},
			},
			rows: [][]driver.Value{{"idx", "not-a-bool", false, "1"}},
		},
	}

	for name, failure := range cases {
		t.Run(name, func(t *testing.T) {
			answers := []scriptedAnswer{
				{
					match:   "a.attnum::text AS attnum",
					columns: []scriptedColumn{{name: "attnum", typeName: "text"}, {name: "column_name", typeName: "name"}},
					rows:    [][]driver.Value{{"1", "id"}},
				},
				{
					match: "SELECT i.relname AS index_name",
					columns: []scriptedColumn{
						{name: "index_name", typeName: "name"},
						{name: "is_unique", typeName: "bool"},
						{name: "is_primary", typeName: "bool"},
						{name: "key_attnums", typeName: "text"},
					},
					rows: [][]driver.Value{{"idx", false, false, "1"}},
				},
			}
			// The failing answer comes first so it wins the match.
			pool := &scriptedPool{answers: append([]scriptedAnswer{failure}, answers...)}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)

			if _, err := migrator.GetIndexes(&catalogUser{}); err == nil {
				t.Fatalf("GetIndexes swallowed the %s error", name)
			}
		})
	}
}

func TestTableTypeReadsCatalog(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT table_schema, table_name, table_type",
		columns: []scriptedColumn{
			{name: "table_schema", typeName: "name"},
			{name: "table_name", typeName: "name"},
			{name: "table_type", typeName: "text"},
		},
		rows: [][]driver.Value{{"public", "catalog_users", "BASE TABLE"}},
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	tableType, err := migrator.TableType(&catalogUser{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if tableType.Schema() != "public" || tableType.Name() != "catalog_users" || tableType.Type() != "BASE TABLE" {
		t.Fatalf("TableType = %v/%v/%v", tableType.Schema(), tableType.Name(), tableType.Type())
	}
}

func TestTableTypePropagatesError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT table_schema, table_name, table_type",
		err:   errors.New("catalog unavailable"),
	}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if _, err := migrator.TableType(&catalogUser{}); err == nil {
		t.Fatal("TableType swallowed the query error")
	}
}

func TestIsZoneLessTime(t *testing.T) {
	for _, name := range []string{"timestamp", "timestamp without time zone", "datetime", "smalldatetime", "datetime2"} {
		if !isZoneLessTime(name) {
			t.Errorf("isZoneLessTime(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"timestamptz", "timestamp with time zone", "date", ""} {
		if isZoneLessTime(name) {
			t.Errorf("isZoneLessTime(%q) = true, want false", name)
		}
	}
}

func TestColumnViewsNormalizeMetadata(t *testing.T) {
	base := gmigrator.ColumnType{
		NameValue:         sql.NullString{String: "name", Valid: true},
		DataTypeValue:     sql.NullString{String: "VARCHAR", Valid: true},
		LengthValue:       sql.NullInt64{Int64: 12, Valid: true},
		NullableValue:     sql.NullBool{Bool: true, Valid: true},
		DefaultValueValue: sql.NullString{String: "'x'", Valid: true},
	}

	view := columnTypeView{columnMetadata: base, name: "varchar"}
	if got := view.DatabaseTypeName(); got != "varchar" {
		t.Fatalf("DatabaseTypeName = %q, want the normalized name", got)
	}
	if _, ok := view.Length(); ok {
		t.Fatal("Length was reported although the view hides it")
	}
	if _, ok := view.Nullable(); ok {
		t.Fatal("Nullable was reported although the view hides it")
	}
	view.useLength = true
	if length, ok := view.Length(); !ok || length != 12 {
		t.Fatalf("Length = %d, %v, want the driver's 12", length, ok)
	}

	fallback := columnView{columnMetadata: base}
	if length, ok := fallback.Length(); !ok || length != 12 {
		t.Fatalf("fallback Length = %d, %v, want the driver's 12", length, ok)
	}
	if nullable, ok := fallback.Nullable(); !ok || !nullable {
		t.Fatalf("fallback Nullable = %v, %v, want the driver's answer", nullable, ok)
	}
	if value, ok := fallback.DefaultValue(); !ok || value != "'x'" {
		t.Fatalf("fallback DefaultValue = %q, %v", value, ok)
	}

	known := columnView{
		columnMetadata: base,
		length:         7, lengthKnown: true, lengthOK: true,
		nullable: false, nullableKnown: true,
		defaultValue: "y", defaultKnown: true,
	}
	if length, ok := known.Length(); !ok || length != 7 {
		t.Fatalf("known Length = %d, %v, want the catalog's 7", length, ok)
	}
	if nullable, ok := known.Nullable(); !ok || nullable {
		t.Fatalf("known Nullable = %v, %v, want the catalog's answer", nullable, ok)
	}
	if value, ok := known.DefaultValue(); !ok || value != "y" {
		t.Fatalf("known DefaultValue = %q, %v, want the catalog's value", value, ok)
	}

	unknown := columnView{columnMetadata: base, lengthKnown: true}
	if _, ok := unknown.Length(); ok {
		t.Fatal("Length was reported although the catalog had no answer")
	}
}

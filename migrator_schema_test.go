package kingbase

import (
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gmigrator "gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
)

// schemaUser is a model whose TableName names its schema, the shape GORM turns
// into a TableExpr (`"audit"."schema_users"`).
type schemaUser struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;comment:display name"`
	Email string `gorm:"size:80;unique"`
}

func (schemaUser) TableName() string { return "audit.schema_users" }

// schemaUserNoUnique describes the same table without the unique tag, so
// MigrateColumnUnique must drop the constraint under the schema-qualified name.
type schemaUserNoUnique struct {
	ID    uint64
	Name  string
	Email string
}

func (schemaUserNoUnique) TableName() string { return "audit.schema_users" }

type schemaIndexedUser struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;comment:display name;index:idx_schema_name,comment:index comment"`
	Email string `gorm:"size:80;unique"`
}

func (schemaIndexedUser) TableName() string { return "audit.schema_indexed_users" }

type longTableUser struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (longTableUser) TableName() string { return strings.Repeat("t", 70) }

func TestTableRef(t *testing.T) {
	model := &gorm.Statement{Table: "schema_users"}
	model.Schema = &schema.Schema{Table: "audit.schema_users"}
	ref := tableRefOf(model)
	if ref.schema != "audit" || ref.table != "schema_users" || ref.full != "audit.schema_users" {
		t.Fatalf("model ref = %+v", ref)
	}

	expr := &gorm.Statement{Table: "schema_users", TableExpr: &clause.Expr{SQL: `"audit"."schema_users"`}}
	ref = tableRefOf(expr)
	if ref.schema != "audit" || ref.table != "schema_users" {
		t.Fatalf("TableExpr ref = %+v", ref)
	}

	stringRef := tableRefOf(&gorm.Statement{Table: "other.schema_users"})
	if stringRef.schema != "other" || stringRef.table != "schema_users" {
		t.Fatalf("string ref = %+v", stringRef)
	}

	plain := tableRefOf(&gorm.Statement{Table: "schema_users"})
	if plain.schema != "" || plain.table != "schema_users" || plain.qualifiedName() != "schema_users" {
		t.Fatalf("plain ref = %+v", plain)
	}

	quoted := tableRefOf(&gorm.Statement{
		Table:     `"my users"`,
		TableExpr: &clause.Expr{SQL: `"audit"."my users"`},
	})
	if quoted.schema != "audit" || quoted.table != "my users" {
		t.Fatalf("quoted ref = %+v", quoted)
	}
	if quoted.quotedName() != `"audit"."my users"` {
		t.Fatalf("quotedName = %q", quoted.quotedName())
	}

	backtick := tableRefOf(&gorm.Statement{
		Table:     "users",
		TableExpr: &clause.Expr{SQL: "`audit`.`quoted``users`"},
	})
	if backtick.schema != "audit" || backtick.table != "quoted`users" {
		t.Fatalf("backtick ref = %+v", backtick)
	}

	preQuotedString := tableRefOf(&gorm.Statement{Table: `"audit"."my users"`})
	if preQuotedString.schema != "audit" || preQuotedString.table != "my users" {
		t.Fatalf("pre-quoted string ref = %+v", preQuotedString)
	}
}

type spacedSchemaUser struct {
	ID uint64
}

func (spacedSchemaUser) TableName() string { return `"audit"."my users"` }

func TestQuotedAndSpacedSchemaCatalogQueries(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "c.relkind IN ('r', 'p')",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{
			match:   "SELECT count(*) FROM information_schema.columns WHERE table_schema = ?",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{
			match:   `SELECT * FROM "audit"."my users"`,
			columns: []scriptedColumn{{name: "id", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{
			match: "SELECT column_name, is_nullable, column_default",
			columns: []scriptedColumn{
				{name: "column_name", typeName: "name"},
				{name: "is_nullable", typeName: "text"},
				{name: "column_default", typeName: "text"},
			},
			rows: [][]driver.Value{{"id", "NO", nil}},
		},
		{
			match:   "SELECT a.attname, pd.description",
			columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "description", typeName: "text"}},
			rows:    [][]driver.Value{{"id", nil}},
		},
		{
			match: "SELECT kcu.column_name, kcu.constraint_name",
			columns: []scriptedColumn{
				{name: "column_name", typeName: "name"},
				{name: "constraint_name", typeName: "name"},
			},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if !migrator.HasTable(&spacedSchemaUser{}) {
		t.Fatal("HasTable = false for the quoted and spaced model")
	}
	if !migrator.HasColumn(&spacedSchemaUser{}, "ID") {
		t.Fatal("HasColumn = false for the quoted and spaced model")
	}
	if _, err := migrator.ColumnTypes(&spacedSchemaUser{}); err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}

	statements := pool.recorded()
	if got := statements[0].args; len(got) != 2 || got[0] != "audit" || got[1] != "my users" {
		t.Fatalf("HasTable args = %v, want [audit my users]", got)
	}
	if got := statements[1].args; len(got) != 3 || got[0] != "audit" || got[1] != "my users" || got[2] != "id" {
		t.Fatalf("HasColumn args = %v, want [audit my users id]", got)
	}
	if !strings.Contains(statements[2].query, `SELECT * FROM "audit"."my users"`) {
		t.Fatalf("ColumnTypes probe = %q", statements[2].query)
	}
	for _, statement := range statements[3:] {
		if !hasArg(statement.args, "my users") || !hasArg(statement.args, "audit") {
			t.Fatalf("catalog query %q args = %v, want decoded schema and table", statement.query, statement.args)
		}
	}
}

func TestCatalogQueriesUseQualifiedSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "c.relkind IN ('r', 'p')",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{
			match:   "FROM information_schema.columns WHERE table_schema = ?",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
		{
			match:   "FROM INFORMATION_SCHEMA.table_constraints WHERE constraint_schema = ?",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if !migrator.HasTable(&schemaUser{}) {
		t.Fatal("HasTable = false for the qualified model")
	}
	if !migrator.HasColumn(&schemaUser{}, "Name") {
		t.Fatal("HasColumn = false for the qualified model")
	}
	uniqueName := migrator.DB.NamingStrategy.UniqueName("audit.schema_users", "email")
	if !migrator.HasConstraint(&schemaUser{}, uniqueName) {
		t.Fatal("HasConstraint = false for the qualified model")
	}

	for _, statement := range pool.recorded() {
		if !hasArg(statement.args, "audit") {
			t.Fatalf("query %q args = %v, want the audit schema", statement.query, statement.args)
		}
		if !hasArg(statement.args, "schema_users") {
			t.Fatalf("query %q args = %v, want the bare table", statement.query, statement.args)
		}
	}
}

func TestColumnTypesUsesQualifiedSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match: `SELECT * FROM "audit"."schema_users"`,
			columns: []scriptedColumn{
				{name: "id", typeName: "int8"},
				{name: "name", typeName: "varchar"},
				{name: "email", typeName: "varchar"},
			},
		},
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
			rows: [][]driver.Value{{"id", "NO", nil}, {"name", "YES", nil}, {"email", "YES", nil}},
		},
		{
			match:   "SELECT a.attname, pd.description",
			columns: []scriptedColumn{{name: "attname", typeName: "name"}, {name: "description", typeName: "text"}},
			rows:    [][]driver.Value{{"id", ""}, {"name", "display name"}, {"email", ""}},
		},
		{
			match: "SELECT kcu.column_name, kcu.constraint_name",
			columns: []scriptedColumn{
				{name: "column_name", typeName: "name"},
				{name: "constraint_name", typeName: "name"},
			},
			rows: [][]driver.Value{{"email", "uni_audit_schema_users_email"}},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	columns, err := migrator.ColumnTypes(&schemaUser{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	byName := map[string]gorm.ColumnType{}
	for _, column := range columns {
		byName[column.Name()] = column
	}
	if length, ok := byName["name"].Length(); !ok || length != 50 {
		t.Fatalf("name length = %d, %v, want 50", length, ok)
	}
	if unique, ok := byName["email"].Unique(); !ok || !unique {
		t.Fatalf("email unique = %v, %v, want the schema-qualified constraint", unique, ok)
	}

	probed := false
	for _, statement := range pool.recorded() {
		if strings.Contains(statement.query, `SELECT * FROM "audit"."schema_users"`) {
			probed = true
			continue
		}
		if len(statement.args) > 0 && !hasArg(statement.args, "audit") {
			t.Fatalf("catalog query %q args = %v, want the audit schema", statement.query, statement.args)
		}
	}
	if !probed {
		t.Fatal("ColumnTypes did not probe the qualified table")
	}
}

func TestGetIndexesAndTableTypeUseQualifiedSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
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
			rows: [][]driver.Value{{"schema_users_pkey", false, true, "1"}},
		},
		{
			match: "SELECT n.nspname AS table_schema, c.relname AS table_name",
			columns: []scriptedColumn{
				{name: "table_schema", typeName: "name"},
				{name: "table_name", typeName: "name"},
				{name: "table_type", typeName: "text"},
			},
			rows: [][]driver.Value{{"audit", "schema_users", "BASE TABLE"}},
		},
		{
			match:   "SELECT obj_description(t.oid, 'pg_class')",
			columns: []scriptedColumn{{name: "obj_description", typeName: "text"}},
			rows:    [][]driver.Value{{"the audit table"}},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if _, err := migrator.GetIndexes(&schemaUser{}); err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	tableType, err := migrator.TableType(&schemaUser{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if tableType.Schema() != "audit" || tableType.Name() != "schema_users" {
		t.Fatalf("TableType = %s/%s", tableType.Schema(), tableType.Name())
	}
	if len(pool.recorded()) < 4 {
		t.Fatalf("recorded %d statements, want the index and table metadata queries", len(pool.recorded()))
	}
	for _, statement := range pool.recorded() {
		if !hasArg(statement.args, "audit") || !hasArg(statement.args, "schema_users") {
			t.Fatalf("query %q args = %v, want audit/schema_users", statement.query, statement.args)
		}
	}
}

func TestCreateTableAndIndexUseQualifiedSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "CREATE TABLE"},
		{match: "CREATE INDEX"},
		{match: "COMMENT ON COLUMN"},
		{match: "COMMENT ON INDEX"},
	}}
	db := openScripted(t, pool, kdriver.ModePG)

	if err := db.Migrator().CreateTable(&schemaIndexedUser{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	for _, want := range []string{
		`CREATE TABLE "audit"."schema_indexed_users"`,
		`ON "audit"."schema_indexed_users"`,
		`COMMENT ON COLUMN "audit"."schema_indexed_users"."name"`,
		`COMMENT ON INDEX "audit"."idx_schema_name"`,
		`CONSTRAINT "uni_audit_schema_indexed_users_email" UNIQUE`,
	} {
		if !strings.Contains(queries, want) {
			t.Fatalf("DDL does not contain %q:\n%s", want, queries)
		}
	}
}

func TestDropAndRenameIndexUseQualifiedSchema(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{
		{match: "DROP INDEX"},
		{match: "ALTER INDEX"},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.DropIndex(&schemaUser{}, "idx_schema_name"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if err := migrator.RenameIndex(&schemaUser{}, "idx_old", "idx_new"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	for _, want := range []string{
		`DROP INDEX IF EXISTS "audit"."idx_schema_name"`,
		`ALTER INDEX "audit"."idx_old" RENAME TO "idx_new"`,
	} {
		if !strings.Contains(queries, want) {
			t.Fatalf("index DDL does not contain %q:\n%s", want, queries)
		}
	}
}

func TestDropConstraintUsesQualifiedTable(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{match: "ALTER TABLE"}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.DropConstraint(&schemaUser{}, "uni_audit_schema_users_email"); err != nil {
		t.Fatalf("DropConstraint: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, `ALTER TABLE "audit"."schema_users" DROP CONSTRAINT "uni_audit_schema_users_email"`) {
		t.Fatalf("DROP CONSTRAINT SQL = %q", queries)
	}
}

func TestMigrateColumnUniqueNamesConstraintFromQualifiedTable(t *testing.T) {
	field := func(t *testing.T, db *gorm.DB, model interface{}, name string) *schema.Field {
		t.Helper()
		return scriptedField(t, db, model, name)
	}

	dropPool := &scriptedPool{answers: []scriptedAnswer{{match: "ALTER TABLE"}}}
	dropDB := openScripted(t, dropPool, kdriver.ModePG)
	dropMigrator := dropDB.Migrator().(Migrator)
	dropField := field(t, dropDB, &schemaUserNoUnique{}, "Email")
	existing := gmigrator.ColumnType{
		NameValue:   sql.NullString{String: "email", Valid: true},
		UniqueValue: sql.NullBool{Bool: true, Valid: true},
	}
	if err := dropMigrator.MigrateColumnUnique(&schemaUserNoUnique{}, dropField, existing); err != nil {
		t.Fatalf("MigrateColumnUnique drop: %v", err)
	}
	if queries := strings.Join(dropPool.executed(), "\n"); !strings.Contains(
		queries, `ALTER TABLE "audit"."schema_users" DROP CONSTRAINT "uni_audit_schema_users_email"`) {
		t.Fatalf("drop SQL = %q", queries)
	}

	addPool := &scriptedPool{answers: []scriptedAnswer{{match: "ALTER TABLE"}}}
	addDB := openScripted(t, addPool, kdriver.ModePG)
	addMigrator := addDB.Migrator().(Migrator)
	addField := field(t, addDB, &schemaUser{}, "Email")
	missing := gmigrator.ColumnType{
		NameValue:   sql.NullString{String: "email", Valid: true},
		UniqueValue: sql.NullBool{Bool: false, Valid: true},
	}
	if err := addMigrator.MigrateColumnUnique(&schemaUser{}, addField, missing); err != nil {
		t.Fatalf("MigrateColumnUnique add: %v", err)
	}
	if queries := strings.Join(addPool.executed(), "\n"); !strings.Contains(
		queries, `ALTER TABLE "audit"."schema_users" ADD CONSTRAINT "uni_audit_schema_users_email" UNIQUE ("email")`) {
		t.Fatalf("add SQL = %q", queries)
	}
}

func TestCatalogLookupsTruncateLongTableNames(t *testing.T) {
	long := strings.Repeat("t", 63)
	pool := &scriptedPool{answers: []scriptedAnswer{
		{
			match:   "c.relkind IN ('r', 'p')",
			columns: []scriptedColumn{{name: "count", typeName: "int8"}},
			rows:    [][]driver.Value{{int64(1)}},
		},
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
			rows: [][]driver.Value{{"long_pkey", false, true, "1"}},
		},
		{
			match: "SELECT n.nspname AS table_schema, c.relname AS table_name",
			columns: []scriptedColumn{
				{name: "table_schema", typeName: "name"},
				{name: "table_name", typeName: "name"},
				{name: "table_type", typeName: "text"},
			},
			rows: [][]driver.Value{{"public", long, "BASE TABLE"}},
		},
		{
			match:   "SELECT obj_description(t.oid, 'pg_class')",
			columns: []scriptedColumn{{name: "obj_description", typeName: "text"}},
			rows:    [][]driver.Value{{""}},
		},
	}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if !migrator.HasTable(&longTableUser{}) {
		t.Fatal("HasTable = false for the long table name")
	}
	if _, err := migrator.GetIndexes(&longTableUser{}); err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	if _, err := migrator.TableType(&longTableUser{}); err != nil {
		t.Fatalf("TableType: %v", err)
	}
	for _, statement := range pool.recorded() {
		if !hasArg(statement.args, long) {
			t.Fatalf("query %q args = %v, want the 63-byte name", statement.query, statement.args)
		}
		if hasArg(statement.args, strings.Repeat("t", 70)) {
			t.Fatalf("query %q args = %v, want the truncated name", statement.query, statement.args)
		}
	}
}

func TestDropTableUsesCascadeAndQualifiedTable(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{match: "DROP TABLE"}}}
	migrator := scriptedMigrator(t, pool, kdriver.ModePG)

	if err := migrator.DropTable(&schemaUser{}); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	queries := strings.Join(pool.executed(), "\n")
	if !strings.Contains(queries, `DROP TABLE IF EXISTS "audit"."schema_users" CASCADE`) {
		t.Fatalf("DROP TABLE SQL = %q", queries)
	}
}

type constraintParent struct {
	ID       uint64            `gorm:"primaryKey"`
	Children []constraintChild `gorm:"foreignKey:ParentID"`
}

type constraintChild struct {
	ID       uint64 `gorm:"primaryKey"`
	ParentID uint64
}

type constraintTeam struct {
	ID      uint64             `gorm:"primaryKey"`
	Members []constraintMember `gorm:"many2many:constraint_team_members"`
}

type constraintMember struct {
	ID uint64 `gorm:"primaryKey"`
}

func TestDropConstraintTargetsRelationshipTable(t *testing.T) {
	cases := []struct {
		name      string
		model     interface{}
		relation  string
		wantTable string
	}{
		{name: "has-many", model: &constraintParent{}, relation: "Children", wantTable: "constraint_children"},
		{name: "many-to-many", model: &constraintTeam{}, relation: "Members", wantTable: "constraint_team_members"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := &scriptedPool{answers: []scriptedAnswer{{match: "ALTER TABLE"}}}
			migrator := scriptedMigrator(t, pool, kdriver.ModePG)
			stmt := &gorm.Statement{DB: migrator.DB}
			if err := stmt.Parse(tc.model); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			rel := stmt.Schema.Relationships.Relations[tc.relation]
			if rel == nil {
				t.Fatalf("relationship %s not found", tc.relation)
			}
			constraint := rel.ParseConstraint()
			if constraint == nil {
				t.Fatalf("relationship %s has no constraint", tc.relation)
			}
			if err := migrator.DropConstraint(tc.model, constraint.Name); err != nil {
				t.Fatalf("DropConstraint: %v", err)
			}
			want := `ALTER TABLE "` + tc.wantTable + `" DROP CONSTRAINT "` + constraint.Name + `"`
			if queries := strings.Join(pool.executed(), "\n"); !strings.Contains(queries, want) {
				t.Fatalf("DROP CONSTRAINT SQL = %q, want it to contain %q", queries, want)
			}
		})
	}
}

func hasArg(args []driver.Value, want string) bool {
	for _, arg := range args {
		if value, ok := arg.(string); ok && value == want {
			return true
		}
	}
	return false
}

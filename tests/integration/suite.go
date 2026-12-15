//go:build integration

// Package integration exercises the dialector against real KingbaseES
// deployments. Each compatibility mode reads its own DSN from the environment
// and skips when it is absent, so the suite compiles in CI without a server; a
// skip is never acceptance.
package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	kdriver "github.com/cocosip/go-kingbase"

	"github.com/cocosip/gorm-kingbase"
)

const testTable = "kb_it_users"

const legacyTable = "kb_it_legacy"

// kbUser is the model shared by every mode's cases.
type kbUser struct {
	ID     uint64 `gorm:"primaryKey"`
	Name   string
	Age    int
	Score  float64
	Active bool
	Blob   []byte
	// Count is a plain uint64: integral like the key, so it stops at 2^63-1.
	Count     uint64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (kbUser) TableName() string { return testTable }

// kbUserExtra is the same table with one more column, used to prove that
// incremental DDL adds a missing column without touching existing rows.
type kbUserExtra struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string
	Age       int
	Score     float64
	Active    bool
	Blob      []byte
	Count     uint64
	CreatedAt time.Time
	UpdatedAt time.Time
	Nickname  string
}

func (kbUserExtra) TableName() string { return testTable }

// sqlRecorder keeps the SQL GORM executed, so a test can prove that a repeated
// AutoMigrate issues no DDL at all.
type sqlRecorder struct {
	logger.Interface
	mu    sync.Mutex
	stmts []string
}

func (r *sqlRecorder) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	sql, _ := fc()
	r.mu.Lock()
	r.stmts = append(r.stmts, sql)
	r.mu.Unlock()
	if r.Interface != nil {
		r.Interface.Trace(ctx, begin, fc, err)
	}
}

func (r *sqlRecorder) countPrefix(prefix string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, stmt := range r.stmts {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), prefix) {
			count++
		}
	}
	return count
}

// open connects using the DSN for one mode and skips when it is unset.
func open(t *testing.T, env string) *gorm.DB {
	t.Helper()
	return openWith(t, env, logger.Discard)
}

func openWith(t *testing.T, env string, log logger.Interface) *gorm.DB {
	t.Helper()

	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("%s is not set; live acceptance requires a real deployment", env)
	}

	db, err := gorm.Open(kingbase.Open(dsn), &gorm.Config{
		TranslateError: true,
		Logger:         log,
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	if d, ok := db.Dialector.(*kingbase.Dialector); ok {
		t.Logf("target: mode=%s verified=%v server_version=%q", d.Mode(), d.ModeVerified(), d.ServerVersion())
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(4)

	if err := db.Migrator().DropTable(testTable); err != nil {
		t.Fatalf("drop test table: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Migrator().DropTable(testTable); err != nil {
			t.Logf("cleanup: drop test table: %v", err)
		}
		if err := sqlDB.Close(); err != nil {
			t.Logf("cleanup: close pool: %v", err)
		}
	})

	return db
}

func mustCreate(t *testing.T, db *gorm.DB, users ...*kbUser) {
	t.Helper()
	for _, user := range users {
		if err := db.Create(user).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
}

func runCRUD(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	now := time.Now().Truncate(time.Microsecond)
	user := &kbUser{
		Name:      "alice",
		Age:       30,
		Score:     1.5,
		Active:    true,
		Blob:      []byte{1, 2, 3},
		CreatedAt: now,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if user.ID == 0 {
		t.Fatal("Create did not populate the generated primary key")
	}

	var loaded kbUser
	if err := db.First(&loaded, "id = ?", user.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Name != "alice" || loaded.Age != 30 || !loaded.Active {
		t.Fatalf("read back %+v, want the stored values", loaded)
	}
	if !loaded.CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %s, want %s", loaded.CreatedAt, now)
	}

	if err := db.Model(&loaded).Update("age", 31).Error; err != nil {
		t.Fatalf("Update: %v", err)
	}
	if err := db.First(&loaded, loaded.ID).Error; err != nil {
		t.Fatalf("First after update: %v", err)
	}
	if loaded.Age != 31 {
		t.Fatalf("Age = %d, want 31", loaded.Age)
	}

	if err := db.Delete(&loaded).Error; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var count int64
	if err := db.Model(&kbUser{}).Count(&count).Error; err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 0 {
		t.Fatalf("count = %d after delete, want 0", count)
	}
}

func runGeneratedKeys(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	users := []kbUser{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	if err := db.Create(&users).Error; err != nil {
		t.Fatalf("batch Create: %v", err)
	}
	for i, user := range users {
		if user.ID == 0 {
			t.Fatalf("row %d has no generated key after a batch insert", i)
		}
	}
	if users[0].ID >= users[1].ID || users[1].ID >= users[2].ID {
		t.Fatalf("generated keys %d,%d,%d are not increasing in input order",
			users[0].ID, users[1].ID, users[2].ID)
	}
}

func runUpsert(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	user := kbUser{ID: 42, Name: "first", Age: 1}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	updated := kbUser{ID: 42, Name: "second", Age: 2}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "age"}),
	}).Create(&updated).Error; err != nil {
		t.Fatalf("upsert: %v", err)
	}

	var loaded kbUser
	if err := db.First(&loaded, 42).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Name != "second" || loaded.Age != 2 {
		t.Fatalf("row after upsert = %+v, want the updated values", loaded)
	}

	ignored := kbUser{ID: 42, Name: "third", Age: 3}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ignored).Error; err != nil {
		t.Fatalf("upsert do nothing: %v", err)
	}
	if err := db.First(&loaded, 42).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Name != "second" {
		t.Fatalf("row after DO NOTHING = %+v, want it unchanged", loaded)
	}
}

func runPaginationAndLocking(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	mustCreate(t, db,
		&kbUser{Name: "a", Age: 1},
		&kbUser{Name: "b", Age: 2},
		&kbUser{Name: "c", Age: 3},
	)

	var page []kbUser
	if err := db.Order("age asc").Limit(1).Offset(1).Find(&page).Error; err != nil {
		t.Fatalf("paged Find: %v", err)
	}
	if len(page) != 1 || page[0].Name != "b" {
		t.Fatalf("page = %+v, want the second row by age", page)
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		var locked kbUser
		return tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "name = ?", "a").Error
	})
	if err != nil {
		t.Fatalf("locking read: %v", err)
	}
}

func runSavepoint(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("Begin: %v", tx.Error)
	}
	if err := tx.Create(&kbUser{Name: "kept"}).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	tx = tx.SavePoint("before_second")
	if tx.Error != nil {
		t.Fatalf("SavePoint: %v", tx.Error)
	}
	if err := tx.Create(&kbUser{Name: "rolled back"}).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	tx = tx.RollbackTo("before_second")
	if tx.Error != nil {
		t.Fatalf("RollbackTo: %v", tx.Error)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("Commit: %v", err)
	}

	var names []string
	if err := db.Model(&kbUser{}).Order("id asc").Pluck("name", &names).Error; err != nil {
		t.Fatalf("Pluck: %v", err)
	}
	if len(names) != 1 || names[0] != "kept" {
		t.Fatalf("names = %v, want only the row before the savepoint", names)
	}
}

func runErrorTranslation(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	mustCreate(t, db, &kbUser{ID: 7, Name: "unique"})

	err := db.Create(&kbUser{ID: 7, Name: "duplicate"}).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate insert error = %v, want gorm.ErrDuplicatedKey", err)
	}

	err = db.Exec("SELECT no_such_column FROM " + testTable).Error
	if !errors.Is(err, gorm.ErrInvalidField) {
		t.Fatalf("undefined column error = %v, want gorm.ErrInvalidField", err)
	}

	dropCheck := func() { _ = db.Migrator().DropTable(checkTableName) }
	dropCheck()
	t.Cleanup(dropCheck)
	if err := db.AutoMigrate(&kbCheckRow{}); err != nil {
		t.Fatalf("AutoMigrate check table: %v", err)
	}
	if err := db.Create(&kbCheckRow{Name: "invalid", Age: -1}).Error; !errors.Is(err, gorm.ErrCheckConstraintViolated) {
		t.Fatalf("check violation error = %v, want gorm.ErrCheckConstraintViolated", err)
	}
}

const checkTableName = "kb_it_error_check"

type kbCheckRow struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20"`
	Age  int    `gorm:"check:kb_it_error_check_name,age >= 0"`
}

func (kbCheckRow) TableName() string { return checkTableName }

func runTypes(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	now := time.Now().Truncate(time.Microsecond)
	user := &kbUser{
		ID:     math.MaxInt64 - 1, // the largest identity value an integral key holds
		Name:   "上限 with unicode",
		Age:    -42,
		Score:  -1.25,
		Active: false,
		// Not valid UTF-8: the driver must encode binary parameters as bytes, not
		// as text (fixed in go-kingbase v0.1.1).
		Blob:      []byte{0x00, 0xff, 0xfe, 'b', 0x00},
		Count:     math.MaxInt64, // largest value the integral uint64 column stores
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("Create with the integer boundary: %v", err)
	}

	var loaded kbUser
	if err := db.First(&loaded, "id = ?", user.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.ID != user.ID {
		t.Fatalf("ID = %d, want %d", loaded.ID, user.ID)
	}
	if loaded.Name != user.Name {
		t.Fatalf("Name = %q, want %q", loaded.Name, user.Name)
	}
	if string(loaded.Blob) != string(user.Blob) {
		t.Fatalf("Blob = %q, want %q", loaded.Blob, user.Blob)
	}
	if loaded.Count != math.MaxInt64 {
		t.Fatalf("Count = %d, want %d", loaded.Count, int64(math.MaxInt64))
	}
	if !loaded.CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %s, want %s", loaded.CreatedAt, now)
	}

	// A uint64 above 2^63-1 must be rejected by the server rather than stored;
	// silently truncating or rounding it would corrupt the value.
	overflow := &kbUser{ID: math.MaxInt64, Count: math.MaxUint64}
	if err := db.Create(overflow).Error; err == nil {
		t.Fatal("Create accepted a uint64 above 2^63-1")
	}
}

func runAutoMigrateIncremental(t *testing.T, env string) {
	t.Helper()
	recorder := &sqlRecorder{Interface: logger.Discard}
	db := openWith(t, env, recorder)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("first AutoMigrate: %v", err)
	}
	recorder.mu.Lock()
	recorder.stmts = nil
	recorder.mu.Unlock()

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
	// A driver column report that does not match the generated spelling makes
	// GORM emit an ALTER on every run. The normalized column view must prevent
	// that; this assertion is the regression guard.
	if alters := recorder.countPrefix("ALTER TABLE"); alters != 0 {
		t.Fatalf("second AutoMigrate issued %d ALTER TABLE statements, want 0", alters)
	}

	mustCreate(t, db, &kbUser{Name: "before"})

	if !db.Migrator().HasTable(&kbUser{}) {
		t.Fatal("HasTable = false after AutoMigrate")
	}
	if !db.Migrator().HasColumn(&kbUser{}, "Name") {
		t.Fatal("HasColumn(Name) = false after AutoMigrate")
	}

	if db.Migrator().HasColumn(&kbUserExtra{}, "Nickname") {
		t.Fatal("Nickname exists before the incremental migration")
	}
	if err := db.AutoMigrate(&kbUserExtra{}); err != nil {
		t.Fatalf("incremental AutoMigrate: %v", err)
	}
	if !db.Migrator().HasColumn(&kbUserExtra{}, "Nickname") {
		t.Fatal("AutoMigrate did not add the missing column")
	}

	var count int64
	if err := db.Model(&kbUser{}).Count(&count).Error; err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 1 {
		t.Fatalf("count = %d, want the existing row preserved", count)
	}
}

func runConcurrentWrites(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := db.Create(&kbUser{Name: fmt.Sprintf("w%d", i)}).Error; err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent create: %v", err)
	}

	var count int64
	if err := db.Model(&kbUser{}).Count(&count).Error; err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != workers {
		t.Fatalf("count = %d, want %d", count, workers)
	}
}

// runIndexDDL exercises the index overrides. The generic migrator spells the
// catalog and DDL for MySQL, and pg_index's column list must be read without an
// array literal because the SQL Server compatibility mode rejects `[]`.
func runIndexDDL(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	if err := db.AutoMigrate(&kbUser{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Exec("CREATE INDEX kb_it_idx_name ON " + testTable + " (name, age)").Error; err != nil {
		t.Fatalf("CREATE INDEX: %v", err)
	}
	if !db.Migrator().HasIndex(&kbUser{}, "kb_it_idx_name") {
		t.Fatal("HasIndex = false after CREATE INDEX")
	}

	indexes, err := db.Migrator().GetIndexes(&kbUser{})
	if err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	var (
		named gorm.Index
		hasPK bool
	)
	for _, index := range indexes {
		if index.Name() == "kb_it_idx_name" {
			named = index
		}
		if primary, ok := index.PrimaryKey(); ok && primary {
			hasPK = true
		}
	}
	if named == nil {
		t.Fatalf("GetIndexes = %v, want kb_it_idx_name", indexes)
	}
	if columns := named.Columns(); len(columns) != 2 || columns[0] != "name" || columns[1] != "age" {
		t.Fatalf("index columns = %v, want [name age]", columns)
	}
	if !hasPK {
		t.Fatalf("GetIndexes %v does not report the primary-key index", indexes)
	}

	if err := db.Migrator().RenameIndex(&kbUser{}, "kb_it_idx_name", "kb_it_idx_renamed"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	if !db.Migrator().HasIndex(&kbUser{}, "kb_it_idx_renamed") {
		t.Fatal("renamed index is missing")
	}
	if db.Migrator().HasIndex(&kbUser{}, "kb_it_idx_name") {
		t.Fatal("old index name still exists after RenameIndex")
	}

	if err := db.Migrator().DropIndex(&kbUser{}, "kb_it_idx_renamed"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if db.Migrator().HasIndex(&kbUser{}, "kb_it_idx_renamed") {
		t.Fatal("index still exists after DropIndex")
	}
}

// kbLegacyUser is migrated towards a table that already holds a zone-less time
// column. AutoMigrate must leave that column alone: the server rejects the
// implicit cast (SQLSTATE 42804), and converting it is a USING-clause decision
// the caller owns.
type kbLegacyUser struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string `gorm:"size:50"`
	CreatedAt time.Time
}

func (kbLegacyUser) TableName() string { return legacyTable }

func runLegacyTimeColumn(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	zoneLess := "timestamp"
	if d, ok := db.Dialector.(*kingbase.Dialector); ok && d.Mode() == kdriver.ModeSQLServer {
		zoneLess = "datetime"
	}

	_ = db.Migrator().DropTable(legacyTable)
	t.Cleanup(func() { _ = db.Migrator().DropTable(legacyTable) })

	create := fmt.Sprintf(
		"CREATE TABLE %s (id bigint PRIMARY KEY, name varchar(50), created_at %s)", legacyTable, zoneLess)
	if err := db.Exec(create).Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if err := db.AutoMigrate(&kbLegacyUser{}); err != nil {
		t.Fatalf("AutoMigrate over a zone-less column: %v", err)
	}

	types, err := db.Migrator().ColumnTypes(legacyTable)
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	for _, column := range types {
		if column.Name() != "created_at" {
			continue
		}
		if got := strings.ToUpper(column.DatabaseTypeName()); !strings.Contains(got, "TIMESTAMP") && got != "DATETIME" {
			t.Fatalf("created_at type = %s, want it left zone-less", got)
		}
		return
	}
	t.Fatal("created_at column missing after AutoMigrate")
}

const (
	parentTable = "kb_it_parents"
	childTable  = "kb_it_children"
)

// kbParent and kbChild use uint keys, the shape GORM's own gorm.Model produces.
// Their primary and foreign keys must share one column type, or the server
// refuses to create the constraint.
type kbParent struct {
	ID        uint           `gorm:"primaryKey"`
	Name      string         `gorm:"size:50"`
	Children  []kbChild      `gorm:"foreignKey:ParentID"`
	DeletedAt gorm.DeletedAt `gorm:"index"`
}

func (kbParent) TableName() string { return parentTable }

type kbChild struct {
	ID       uint `gorm:"primaryKey"`
	ParentID uint
	Amount   int
}

func (kbChild) TableName() string { return childTable }

func runAssociations(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	// DropTable reverses the given order, so list the parent first and the child
	// last; otherwise the constraint blocks the drop and rows survive the run.
	drop := func() { _ = db.Migrator().DropTable(parentTable, childTable) }
	drop()
	t.Cleanup(drop)

	if err := db.AutoMigrate(&kbParent{}, &kbChild{}); err != nil {
		t.Fatalf("AutoMigrate with an association: %v", err)
	}

	fkName := fmt.Sprintf("fk_%s_children", parentTable)
	if !db.Migrator().HasConstraint(&kbChild{}, fkName) {
		t.Fatalf("foreign key %s missing after AutoMigrate", fkName)
	}
	// gorm.DeletedAt carries an index tag, so CreateTable must follow up with a
	// separate CREATE INDEX (PostgreSQL DDL has no inline INDEX clause).
	if !db.Migrator().HasIndex(&kbParent{}, fmt.Sprintf("idx_%s_deleted_at", parentTable)) {
		t.Fatal("soft-delete index missing after AutoMigrate")
	}

	parent := &kbParent{Name: "parent", Children: []kbChild{{Amount: 1}, {Amount: 2}}}
	if err := db.Create(parent).Error; err != nil {
		t.Fatalf("create with associations: %v", err)
	}

	var loaded kbParent
	if err := db.Preload("Children").First(&loaded, "name = ?", "parent").Error; err != nil {
		t.Fatalf("preload: %v", err)
	}
	if len(loaded.Children) != 2 {
		t.Fatalf("preloaded %d children, want 2", len(loaded.Children))
	}

	orphan := db.Create(&kbChild{ParentID: 999999, Amount: 3}).Error
	if !errors.Is(orphan, gorm.ErrForeignKeyViolated) {
		t.Fatalf("orphan insert error = %v, want gorm.ErrForeignKeyViolated", orphan)
	}

	if err := db.Delete(&loaded).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	var visible, all int64
	if err := db.Model(&kbParent{}).Count(&visible).Error; err != nil {
		t.Fatalf("count visible: %v", err)
	}
	if err := db.Unscoped().Model(&kbParent{}).Count(&all).Error; err != nil {
		t.Fatalf("count unscoped: %v", err)
	}
	if visible != 0 || all != 1 {
		t.Fatalf("counts visible=%d all=%d, want 0 and 1", visible, all)
	}
}

const ddlTable = "kb_it_ddl"

// kbDDL models drive the migrator surface the shared CRUD cases do not touch.
type kbDDL struct {
	ID       uint64 `gorm:"primaryKey"`
	Name     string `gorm:"size:50;index:kb_it_ddl_name_idx"`
	Email    string `gorm:"size:80;unique"`
	Nickname string `gorm:"size:20"`
}

func (kbDDL) TableName() string { return ddlTable }

type kbDDLNoNickname struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;index:kb_it_ddl_name_idx"`
	Email string `gorm:"size:80;unique"`
}

func (kbDDLNoNickname) TableName() string { return ddlTable }

type kbDDLRenamed struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;index:kb_it_ddl_name_idx"`
	Email string `gorm:"size:80;unique"`
	Alias string `gorm:"size:20"`
}

func (kbDDLRenamed) TableName() string { return ddlTable }

type kbDDLBig struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:120;index:kb_it_ddl_name_idx"`
	Email string `gorm:"size:80;unique"`
}

func (kbDDLBig) TableName() string { return ddlTable }

const ddlShapedTable = "kb_it_ddl_shaped"

// kbDDLShaped exercises the migrator forms the generic implementation cannot
// spell: column comments, a unique constraint, a check constraint, a partial
// index and the index comment.
type kbDDLShaped struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;comment:display name;check:kb_it_name_checker,name <> ''"`
	Email string `gorm:"size:80;unique;comment:contact address"`
	Tag   string `gorm:"size:20;index:kb_it_ddl_partial,where:tag <> '',comment:index comment"`
}

func (kbDDLShaped) TableName() string { return ddlShapedTable }

// kbDDLShapedUpdated drops the unique tag and renames a comment, so the drop and
// comment-update paths run against a table that already exists.
type kbDDLShapedUpdated struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:50;comment:renamed display name;check:kb_it_name_checker,name <> ''"`
	Email string `gorm:"size:80;comment:contact address"`
	Tag   string `gorm:"size:20;index:kb_it_ddl_partial,where:tag <> '',comment:index comment"`
}

func (kbDDLShapedUpdated) TableName() string { return ddlShapedTable }

func runMigratorDDL(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(ddlTable, ddlTable+"_renamed", ddlShapedTable) }
	drop()
	t.Cleanup(drop)

	if err := db.Migrator().CreateTable(&kbDDLNoNickname{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if !db.Migrator().HasTable(&kbDDLNoNickname{}) {
		t.Fatal("HasTable = false after CreateTable")
	}

	tables, err := db.Migrator().GetTables()
	if err != nil {
		t.Fatalf("GetTables: %v", err)
	}
	if !slices.Contains(tables, ddlTable) {
		t.Fatalf("GetTables = %v, want it to contain %s", tables, ddlTable)
	}
	tableType, err := db.Migrator().TableType(&kbDDLNoNickname{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if !strings.EqualFold(tableType.Type(), "BASE TABLE") {
		t.Fatalf("TableType = %q, want BASE TABLE", tableType.Type())
	}

	// The index tag must have become a real index.
	if !db.Migrator().HasIndex(&kbDDLNoNickname{}, "kb_it_ddl_name_idx") {
		t.Fatal("index from the model tag is missing")
	}

	uniqueName := db.NamingStrategy.UniqueName(ddlTable, "email")
	if !db.Migrator().HasConstraint(&kbDDLNoNickname{}, uniqueName) {
		t.Fatalf("unique constraint %s missing", uniqueName)
	}
	if err := db.Migrator().DropConstraint(&kbDDLNoNickname{}, uniqueName); err != nil {
		t.Fatalf("DropConstraint: %v", err)
	}
	if db.Migrator().HasConstraint(&kbDDLNoNickname{}, uniqueName) {
		t.Fatal("constraint still exists after DropConstraint")
	}
	if err := db.Migrator().CreateConstraint(&kbDDLNoNickname{}, uniqueName); err != nil {
		t.Fatalf("CreateConstraint: %v", err)
	}

	if err := db.Migrator().AddColumn(&kbDDL{}, "Nickname"); err != nil {
		t.Fatalf("AddColumn: %v", err)
	}
	if !db.Migrator().HasColumn(&kbDDL{}, "Nickname") {
		t.Fatal("column missing after AddColumn")
	}
	if err := db.Migrator().RenameColumn(&kbDDLRenamed{}, "nickname", "Alias"); err != nil {
		t.Fatalf("RenameColumn: %v", err)
	}
	if !db.Migrator().HasColumn(&kbDDLRenamed{}, "Alias") {
		t.Fatal("column missing after RenameColumn")
	}
	if err := db.Migrator().DropColumn(&kbDDLRenamed{}, "Alias"); err != nil {
		t.Fatalf("DropColumn: %v", err)
	}
	if err := db.Migrator().AlterColumn(&kbDDLBig{}, "Name"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	assertColumnLength(t, db, ddlTable, "name", 120)

	if err := db.Migrator().CreateView("kb_it_ddl_view", gorm.ViewOption{
		Query: db.Table(ddlTable).Select("id, name"),
	}); err != nil {
		t.Fatalf("CreateView: %v", err)
	}
	var viewRows int64
	if err := db.Table("kb_it_ddl_view").Count(&viewRows).Error; err != nil {
		t.Fatalf("query view: %v", err)
	}
	if err := db.Migrator().DropView("kb_it_ddl_view"); err != nil {
		t.Fatalf("DropView: %v", err)
	}

	if err := db.Migrator().RenameTable(&kbDDLNoNickname{}, ddlTable+"_renamed"); err != nil {
		t.Fatalf("RenameTable: %v", err)
	}
	if !db.Migrator().HasTable(ddlTable + "_renamed") {
		t.Fatal("renamed table missing")
	}

	runShapedMigratorDDL(t, env, db)
}

// runShapedMigratorDDL covers the forms the generic migrator cannot spell:
// column comments, unique and check constraints, and a partial index.
func runShapedMigratorDDL(t *testing.T, env string, db *gorm.DB) {
	t.Helper()

	if err := db.Migrator().CreateTable(&kbDDLShaped{}); err != nil {
		t.Fatalf("CreateTable shaped: %v", err)
	}
	assertColumnComment(t, db, ddlShapedTable, "name", "display name")
	assertColumnComment(t, db, ddlShapedTable, "email", "contact address")
	assertIndexComment(t, db, "kb_it_ddl_partial", "index comment")
	if predicate := indexPredicate(t, db, "kb_it_ddl_partial"); !strings.Contains(predicate, "tag") {
		t.Fatalf("partial index predicate = %q, want the WHERE clause recorded", predicate)
	}
	uniqueEmail := db.NamingStrategy.UniqueName(ddlShapedTable, "email")
	if !db.Migrator().HasConstraint(&kbDDLShaped{}, uniqueEmail) {
		t.Fatalf("unique constraint %s missing", uniqueEmail)
	}
	if !db.Migrator().HasConstraint(&kbDDLShaped{}, "kb_it_name_checker") {
		t.Fatal("check constraint missing")
	}

	if err := db.AutoMigrate(&kbDDLShapedUpdated{}); err != nil {
		t.Fatalf("AutoMigrate shaped update: %v", err)
	}
	assertColumnComment(t, db, ddlShapedTable, "name", "renamed display name")
	if db.Migrator().HasConstraint(&kbDDLShapedUpdated{}, uniqueEmail) {
		t.Fatal("unique constraint still exists after the tag was removed")
	}

	// The comment statements must not repeat once the catalog agrees.
	recorder := &sqlRecorder{}
	stable := openConfig(t, env, nil, gorm.Config{Logger: recorder})
	if err := stable.AutoMigrate(&kbDDLShapedUpdated{}); err != nil {
		t.Fatalf("repeated AutoMigrate shaped: %v", err)
	}
	for _, stmt := range recorder.stmts {
		upper := strings.ToUpper(strings.TrimSpace(stmt))
		if strings.HasPrefix(upper, "COMMENT") || strings.HasPrefix(upper, "ALTER") {
			t.Fatalf("repeated AutoMigrate issued %q", stmt)
		}
	}
}

func assertColumnLength(t *testing.T, db *gorm.DB, table, column string, want int64) {
	t.Helper()
	types, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	for _, columnType := range types {
		if columnType.Name() != column {
			continue
		}
		length, ok := columnType.Length()
		if !ok || length != want {
			t.Fatalf("column %s length = %d (ok=%v), want %d", column, length, ok, want)
		}
		return
	}
	t.Fatalf("column %s missing", column)
}

func assertColumnComment(t *testing.T, db *gorm.DB, table, column, want string) {
	t.Helper()
	types, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	for _, columnType := range types {
		if columnType.Name() != column {
			continue
		}
		comment, ok := columnType.Comment()
		if !ok || comment != want {
			t.Fatalf("column %s comment = %q (ok=%v), want %q", column, comment, ok, want)
		}
		return
	}
	t.Fatalf("column %s missing", column)
}

func indexPredicate(t *testing.T, db *gorm.DB, index string) string {
	t.Helper()
	var predicate sql.NullString
	if err := db.Raw(`
SELECT COALESCE(pg_get_expr(ix.indpred, ix.indrelid), '')
FROM pg_index AS ix
JOIN pg_class AS i ON i.oid = ix.indexrelid
WHERE i.relname = ?`, index).Scan(&predicate).Error; err != nil {
		t.Fatalf("read index predicate: %v", err)
	}
	return predicate.String
}

func assertIndexComment(t *testing.T, db *gorm.DB, index, want string) {
	t.Helper()
	var comment sql.NullString
	if err := db.Raw(`
SELECT COALESCE(obj_description(c.oid, 'pg_class'), '')
FROM pg_class AS c
WHERE c.relname = ?`, index).Scan(&comment).Error; err != nil {
		t.Fatalf("read index comment: %v", err)
	}
	if comment.String != want {
		t.Fatalf("index %s comment = %q, want %q", index, comment.String, want)
	}
}

func modeOf(db *gorm.DB) kdriver.CompatibilityMode {
	if d, ok := db.Dialector.(*kingbase.Dialector); ok {
		return d.Mode()
	}
	return kdriver.ModeAuto
}

func assertNullable(t *testing.T, db *gorm.DB, table, column string, want bool) {
	t.Helper()
	types, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	for _, columnType := range types {
		if columnType.Name() != column {
			continue
		}
		nullable, ok := columnType.Nullable()
		if !ok || nullable != want {
			t.Fatalf("column %s nullable = %v (ok=%v), want %v", column, nullable, ok, want)
		}
		return
	}
	t.Fatalf("column %s missing", column)
}

func assertDefault(t *testing.T, db *gorm.DB, table, column, want string) {
	t.Helper()
	types, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	for _, columnType := range types {
		if columnType.Name() != column {
			continue
		}
		value, ok := columnType.DefaultValue()
		if want == "" {
			if ok {
				t.Fatalf("column %s default = %q, want none", column, value)
			}
			return
		}
		if !ok || value != want {
			t.Fatalf("column %s default = %q (ok=%v), want %q", column, value, ok, want)
		}
		return
	}
	t.Fatalf("column %s missing", column)
}

// openConfig opens a second pool with dialector options and a GORM config, and
// closes it when the test ends.
func openConfig(t *testing.T, env string, configure func(*kingbase.Config), gormConfig gorm.Config) *gorm.DB {
	t.Helper()

	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("%s is not set; live acceptance requires a real deployment", env)
	}

	cfg := kingbase.Config{DSN: dsn}
	if configure != nil {
		configure(&cfg)
	}
	gormConfig.TranslateError = true
	if gormConfig.Logger == nil {
		gormConfig.Logger = logger.Discard
	}

	db, err := gorm.Open(kingbase.New(cfg), &gormConfig)
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func countRows(t *testing.T, db *gorm.DB, table string, query string, args ...any) int64 {
	t.Helper()

	var count int64
	if err := db.Table(table).Where(query, args...).Count(&count).Error; err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

const transactionTable = "kb_it_transactions"

type kbTransaction struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (kbTransaction) TableName() string { return transactionTable }

// runTransaction covers commit, rollback on error, a nested transaction that
// rolls back to its savepoint, and a panic that must not leave the row behind.
func runTransaction(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(transactionTable) }
	drop()
	t.Cleanup(drop)
	if err := db.Migrator().CreateTable(&kbTransaction{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		return tx.Create(&kbTransaction{Name: "commit"}).Error
	}); err != nil {
		t.Fatalf("commit transaction: %v", err)
	}
	if got := countRows(t, db, transactionTable, "name = ?", "commit"); got != 1 {
		t.Fatalf("committed rows = %d, want 1", got)
	}

	rolledBack := errors.New("rollback")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&kbTransaction{Name: "rollback"}).Error; err != nil {
			return err
		}
		return rolledBack
	}); !errors.Is(err, rolledBack) {
		t.Fatalf("rollback transaction error = %v, want the returned error", err)
	}
	if got := countRows(t, db, transactionTable, "name = ?", "rollback"); got != 0 {
		t.Fatalf("rolled-back rows = %d, want 0", got)
	}

	innerErr := errors.New("inner")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&kbTransaction{Name: "outer"}).Error; err != nil {
			return err
		}
		if err := tx.Transaction(func(inner *gorm.DB) error {
			if err := inner.Create(&kbTransaction{Name: "inner"}).Error; err != nil {
				return err
			}
			return innerErr
		}); !errors.Is(err, innerErr) {
			return fmt.Errorf("nested error = %v, want the inner error", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("outer transaction: %v", err)
	}
	if got := countRows(t, db, transactionTable, "name = ?", "outer"); got != 1 {
		t.Fatalf("outer rows = %d, want 1", got)
	}
	if got := countRows(t, db, transactionTable, "name = ?", "inner"); got != 0 {
		t.Fatalf("inner rows = %d after its savepoint rolled back, want 0", got)
	}

	func() {
		defer func() { _ = recover() }()
		_ = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&kbTransaction{Name: "panic"}).Error; err != nil {
				return err
			}
			panic("boom")
		})
	}()
	if got := countRows(t, db, transactionTable, "name = ?", "panic"); got != 0 {
		t.Fatalf("panic rows = %d, want 0", got)
	}

	if modeOf(db) != kdriver.ModeSQLServer {
		// A failed statement aborts the transaction; COMMIT must report the
		// server's ROLLBACK completion instead of pretending the work is durable.
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatalf("Begin for the aborted transaction: %v", tx.Error)
		}
		if err := tx.Create(&kbTransaction{ID: 9001, Name: "aborted-first"}).Error; err != nil {
			_ = tx.Rollback()
			t.Fatalf("first insert: %v", err)
		}
		if err := tx.Create(&kbTransaction{ID: 9001, Name: "aborted-second"}).Error; err == nil {
			_ = tx.Rollback()
			t.Fatal("duplicate primary key was accepted in the transaction")
		}
		if err := tx.Commit().Error; !errors.Is(err, kdriver.ErrTransactionRolledBack) {
			t.Fatalf("Commit after the failed statement = %T %v, want ErrTransactionRolledBack", err, err)
		}
		if got := countRows(t, db, transactionTable, "name = ?", "aborted-first"); got != 0 {
			t.Fatalf("aborted transaction rows = %d, want 0", got)
		}
	}
}

const preparedTable = "kb_it_prepared"

type kbPrepared struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string
	Score int
}

func (kbPrepared) TableName() string { return preparedTable }

// runPrepareStmt pins the production configuration that caches statements.
func runPrepareStmt(t *testing.T, env string) {
	t.Helper()
	db := openConfig(t, env, nil, gorm.Config{PrepareStmt: true})

	drop := func() { _ = db.Migrator().DropTable(preparedTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbPrepared{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	row := &kbPrepared{Name: "prepared", Score: 1}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if row.ID == 0 {
		t.Fatal("Create with PrepareStmt did not populate the key")
	}
	if err := db.Model(row).Update("score", 2).Error; err != nil {
		t.Fatalf("Update: %v", err)
	}
	var loaded kbPrepared
	if err := db.First(&loaded, row.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Score != 2 {
		t.Fatalf("Score = %d, want 2", loaded.Score)
	}
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).
		Create(&kbPrepared{ID: row.ID, Name: "prepared", Score: 3}).Error; err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := db.Delete(row).Error; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := countRows(t, db, preparedTable, "1 = 1"); got != 0 {
		t.Fatalf("rows after delete = %d, want 0", got)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		if _, err := kingbase.WithConn(tx, func(context.Context, *sql.Conn) (struct{}, error) {
			return struct{}{}, nil
		}); !errors.Is(err, kingbase.ErrTransactionConnection) {
			return fmt.Errorf("WithConn inside a PrepareStmt transaction = %v, want ErrTransactionConnection", err)
		}
		sqlTx, err := kingbase.TxConn(tx)
		if err != nil {
			return err
		}
		if sqlTx == nil {
			return errors.New("TxConn returned a nil *sql.Tx")
		}
		return nil
	}); err != nil {
		t.Fatalf("PrepareStmt transaction bridge: %v", err)
	}
}

const noReturningTable = "kb_it_noreturning"

type kbNoReturning struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (kbNoReturning) TableName() string { return noReturningTable }

// runWithoutReturning pins what a proxy that rejects RETURNING can rely on: no
// statement carries RETURNING, and the driver's get_last_insert_id recovers the
// generated key on the same connection in every mode. Without that opt-in no key
// can be read, so GORM reports the missing key and rolls the create back.
func runWithoutReturning(t *testing.T, env string) {
	t.Helper()

	if env == "" {
		t.Skip("KINGBASE DSN is not set; live acceptance requires a real deployment")
	}
	driverCfg, err := kdriver.ParseConfig(os.Getenv(env))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	driverCfg.GetLastInsertID = true

	recorder := &sqlRecorder{}
	db := openConfig(t, env, func(cfg *kingbase.Config) {
		cfg.DSN = ""
		cfg.DriverConfig = driverCfg
		cfg.WithoutReturning = true
	}, gorm.Config{Logger: recorder})

	drop := func() { _ = db.Migrator().DropTable(noReturningTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbNoReturning{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	explicit := &kbNoReturning{ID: 7, Name: "explicit"}
	if err := db.Create(explicit).Error; err != nil {
		t.Fatalf("Create with an explicit key: %v", err)
	}
	var loaded kbNoReturning
	if err := db.First(&loaded, 7).Error; err != nil {
		t.Fatalf("First after an explicit-key insert: %v", err)
	}
	for _, stmt := range recorder.stmts {
		if strings.Contains(strings.ToUpper(stmt), " RETURNING ") {
			t.Fatalf("statement %q uses RETURNING while WithoutReturning is set", stmt)
		}
	}

	generated := &kbNoReturning{Name: "captured"}
	captureErr := db.Create(generated).Error
	if captureErr != nil || generated.ID == 0 {
		t.Fatalf("capture error = %v, key = %d, want the key read back from the session", captureErr, generated.ID)
	}
	var captured kbNoReturning
	if err := db.First(&captured, generated.ID).Error; err != nil {
		t.Fatalf("First with the captured key: %v", err)
	}

	// The capture handles one generated key per statement, so a batch create fails
	// closed: GORM reports the driver's error and rolls the whole statement back.
	before := countRows(t, db, noReturningTable, "1 = 1")
	batch := []kbNoReturning{{Name: "batch-a"}, {Name: "batch-b"}}
	batchErr := db.Create(&batch).Error
	if batchErr == nil || !strings.Contains(batchErr.Error(), "LastInsertId is unavailable") {
		t.Fatalf("batch Create error = %v, want the LastInsertId error", batchErr)
	}
	if after := countRows(t, db, noReturningTable, "1 = 1"); after != before {
		t.Fatalf("rows = %d after the failed batch, want the %d from before it", after, before)
	}

	// Without the capture no key can be read, so GORM fails the create and its
	// default transaction rolls the insert back.
	plain := openConfig(t, env, func(cfg *kingbase.Config) {
		cfg.WithoutReturning = true
	}, gorm.Config{})
	uncaptured := &kbNoReturning{Name: "uncaptured"}
	createErr := plain.Create(uncaptured).Error
	if createErr == nil || !strings.Contains(createErr.Error(), "LastInsertId is unavailable") {
		t.Fatalf("Create without capture error = %v, want the LastInsertId error", createErr)
	}
	if got := countRows(t, plain, noReturningTable, "name = ?", "uncaptured"); got != 0 {
		t.Fatalf("rows = %d, want the failed create rolled back", got)
	}
}

const (
	extUserTable    = "kb_it_ext_users"
	extProfileTable = "kb_it_ext_profiles"
	extTeamTable    = "kb_it_ext_teams"
	extJoinTable    = "kb_it_ext_team_members"
	extAssetTable   = "kb_it_ext_assets"
)

type kbExtProfile struct {
	ID     uint `gorm:"primaryKey"`
	UserID uint
	Bio    string
}

func (kbExtProfile) TableName() string { return extProfileTable }

type kbExtAsset struct {
	ID        uint `gorm:"primaryKey"`
	URL       string
	OwnerID   uint
	OwnerType string
}

func (kbExtAsset) TableName() string { return extAssetTable }

type kbExtTeam struct {
	ID      uint `gorm:"primaryKey"`
	Name    string
	Members []kbExtUser `gorm:"many2many:kb_it_ext_team_members"`
}

func (kbExtTeam) TableName() string { return extTeamTable }

type kbExtUser struct {
	ID      uint `gorm:"primaryKey"`
	Name    string
	Profile kbExtProfile `gorm:"foreignKey:UserID"`
	TeamID  *uint
	Team    *kbExtTeam `gorm:"foreignKey:TeamID;references:ID"`
	// Distinct polymorphic values keep the has-one and has-many apart: both write
	// the owner id and type, so the type is what identifies the relation.
	Avatar *kbExtAsset  `gorm:"polymorphic:Owner;polymorphicValue:avatar"`
	Posts  []kbExtAsset `gorm:"polymorphic:Owner;polymorphicValue:post"`
}

func (kbExtUser) TableName() string { return extUserTable }

// runAssociationsExtended covers has-one, belongs-to, many2many and both
// polymorphic directions, which the has-many case does not reach.
func runAssociationsExtended(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() {
		_ = db.Migrator().DropTable(extTeamTable, extUserTable, extProfileTable, extAssetTable, extJoinTable)
	}
	drop()
	t.Cleanup(drop)

	if err := db.AutoMigrate(&kbExtUser{}, &kbExtProfile{}, &kbExtTeam{}, &kbExtAsset{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	user := &kbExtUser{
		Name:    "assoc",
		Profile: kbExtProfile{Bio: "bio"},
		Posts:   []kbExtAsset{{URL: "post"}},
		Avatar:  &kbExtAsset{URL: "avatar"},
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("create with associations: %v", err)
	}

	var loaded kbExtUser
	if err := db.Preload("Profile").Preload("Posts").Preload("Avatar").
		Where("name = ?", "assoc").First(&loaded).Error; err != nil {
		t.Fatalf("preload: %v", err)
	}
	if loaded.Profile.Bio != "bio" {
		t.Fatalf("has-one bio = %q, want bio", loaded.Profile.Bio)
	}
	if len(loaded.Posts) != 1 {
		t.Fatalf("polymorphic has-many posts = %d, want 1", len(loaded.Posts))
	}
	if loaded.Avatar == nil || loaded.Avatar.URL != "avatar" {
		t.Fatalf("polymorphic has-one avatar = %+v, want the avatar", loaded.Avatar)
	}

	team := &kbExtTeam{Name: "team", Members: []kbExtUser{{Name: "m1"}, {Name: "m2"}}}
	if err := db.Create(team).Error; err != nil {
		t.Fatalf("create many2many: %v", err)
	}
	var teamLoaded kbExtTeam
	if err := db.Preload("Members").First(&teamLoaded, team.ID).Error; err != nil {
		t.Fatalf("preload many2many: %v", err)
	}
	if len(teamLoaded.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(teamLoaded.Members))
	}
	if got := countRows(t, db, extJoinTable, "1 = 1"); got != 2 {
		t.Fatalf("join rows = %d, want 2", got)
	}

	owner := &kbExtTeam{Name: "owner"}
	if err := db.Create(owner).Error; err != nil {
		t.Fatalf("create belongs-to target: %v", err)
	}
	member := &kbExtUser{Name: "member", TeamID: &owner.ID}
	if err := db.Create(member).Error; err != nil {
		t.Fatalf("create belongs-to: %v", err)
	}
	var memberLoaded kbExtUser
	if err := db.Preload("Team").First(&memberLoaded, member.ID).Error; err != nil {
		t.Fatalf("preload belongs-to: %v", err)
	}
	if memberLoaded.Team == nil || memberLoaded.Team.Name != "owner" {
		t.Fatalf("belongs-to team = %+v, want the owner", memberLoaded.Team)
	}
}

const boundaryTable = "kb_it_boundary"

type kbBoundary struct {
	ID     uint64 `gorm:"primaryKey"`
	I8     int8
	U8     uint8
	I16    int16
	U16    uint16
	I32    int32
	U32    uint32
	Early  time.Time
	Late   time.Time
	Amount string `gorm:"type:decimal(30,10)"`
}

func (kbBoundary) TableName() string { return boundaryTable }

// runTypeBoundaries pins the integer edges, the outermost calendar instants and
// an exact decimal scanned into a string. The last instant of year 9999 is
// included: a UTC+8 session renders it with a year-10000 wall clock, which the
// driver accepts and maps back to the same instant.
func runTypeBoundaries(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(boundaryTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbBoundary{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	const amount = "12345678901234567890.1234567890"
	boundary := &kbBoundary{
		I8:     math.MinInt8,
		U8:     math.MaxUint8,
		I16:    math.MinInt16,
		U16:    math.MaxUint16,
		I32:    math.MinInt32,
		U32:    math.MaxUint32,
		Early:  time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		Late:   time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC),
		Amount: amount,
	}
	if err := db.Create(boundary).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	var loaded kbBoundary
	if err := db.First(&loaded, boundary.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.I8 != boundary.I8 || loaded.U8 != boundary.U8 ||
		loaded.I16 != boundary.I16 || loaded.U16 != boundary.U16 ||
		loaded.I32 != boundary.I32 || loaded.U32 != boundary.U32 {
		t.Fatalf("integers round-tripped as %+v, want %+v", loaded, boundary)
	}
	if !loaded.Early.Equal(boundary.Early) {
		t.Fatalf("Early = %s, want %s", loaded.Early, boundary.Early)
	}
	if !loaded.Late.Equal(boundary.Late) {
		t.Fatalf("Late = %s, want %s", loaded.Late, boundary.Late)
	}
	if loaded.Amount != amount {
		t.Fatalf("Amount = %q, want %q", loaded.Amount, amount)
	}

	// The SQL Server mode encodes nvarchar(max) as a sentinel typmod, not as -1.
	// The column must stay lengthless through the dialect's view, or a migration
	// would try to size an unbounded column.
	if modeOf(db) == kdriver.ModeSQLServer {
		const unboundedTable = "kb_it_unbounded"
		dropUnbounded := func() { _ = db.Migrator().DropTable(unboundedTable) }
		dropUnbounded()
		t.Cleanup(dropUnbounded)
		if err := db.Exec("CREATE TABLE " + unboundedTable + " (id bigint, body nvarchar(max))").Error; err != nil {
			t.Fatalf("create an unbounded column: %v", err)
		}
		unboundedTypes, err := db.Migrator().ColumnTypes(unboundedTable)
		if err != nil {
			t.Fatalf("ColumnTypes for an unbounded column: %v", err)
		}
		for _, columnType := range unboundedTypes {
			if columnType.Name() != "body" {
				continue
			}
			if length, ok := columnType.Length(); ok {
				t.Fatalf("nvarchar(max) length = %d, want unknown", length)
			}
		}
	}
}

// kbLongName names its table with more than the 63 bytes the server keeps, so the
// dialect's truncation must match the server's.
type kbLongName struct {
	ID uint64 `gorm:"primaryKey"`
}

func (kbLongName) TableName() string {
	return "kb_it_" + strings.Repeat("namingident", 6)
}

type kbPrefixed struct {
	ID uint64 `gorm:"primaryKey"`
}

type kbDefaults struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
	At   time.Time
}

func (kbDefaults) TableName() string { return "kb_it_defaults" }

// runNamingAndOptions pins identifier truncation, a custom naming strategy and the
// two sizing options: DefaultStringSize and DisableDatetimePrecision.
func runNamingAndOptions(t *testing.T, env string) {
	t.Helper()

	naming := openConfig(t, env, nil, gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true, TablePrefix: "kb_it_prefix_"},
	})

	drop := func() {
		_ = naming.Migrator().DropTable(&kbLongName{}, &kbPrefixed{}, "kb_it_defaults")
	}
	drop()
	t.Cleanup(drop)

	if err := naming.AutoMigrate(&kbLongName{}); err != nil {
		t.Fatalf("AutoMigrate a long table name: %v", err)
	}
	if !naming.Migrator().HasTable(&kbLongName{}) {
		t.Fatal("HasTable = false for a table named with more than 63 bytes")
	}
	tables, err := naming.Migrator().GetTables()
	if err != nil {
		t.Fatalf("GetTables: %v", err)
	}
	truncated := ""
	for _, table := range tables {
		if strings.HasPrefix(table, "kb_it_namingident") {
			truncated = table
			break
		}
	}
	if len(truncated) != 63 {
		t.Fatalf("stored identifier %q has %d bytes, want the server's 63", truncated, len(truncated))
	}

	if err := naming.AutoMigrate(&kbPrefixed{}); err != nil {
		t.Fatalf("AutoMigrate with a custom naming strategy: %v", err)
	}
	if !naming.Migrator().HasTable("kb_it_prefix_kb_prefixed") {
		t.Fatal("custom TablePrefix and SingularTable were not applied")
	}

	recorder := &sqlRecorder{}
	options := openConfig(t, env, func(cfg *kingbase.Config) {
		cfg.DefaultStringSize = 191
		cfg.DisableDatetimePrecision = true
	}, gorm.Config{Logger: recorder})
	t.Cleanup(func() { _ = options.Migrator().DropTable("kb_it_defaults") })
	if err := options.AutoMigrate(&kbDefaults{}); err != nil {
		t.Fatalf("AutoMigrate with sizing options: %v", err)
	}
	ddl := ""
	for _, stmt := range recorder.stmts {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "CREATE TABLE") {
			ddl = stmt
			break
		}
	}
	if !strings.Contains(ddl, "191") {
		t.Fatalf("CREATE TABLE %q does not use DefaultStringSize 191", ddl)
	}
	if strings.Contains(ddl, "timestamptz(6)") {
		t.Fatalf("CREATE TABLE %q keeps the precision while DisableDatetimePrecision is set", ddl)
	}
}

const queryTable = "kb_it_queries"

type kbQuery struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string
	Score int
}

func (kbQuery) TableName() string { return queryTable }

// runQuerySurface covers the API entry points the release notes promise beyond
// plain CRUD: batching, first-or-create, conditional update and the aggregate
// selectors.
func runQuerySurface(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(queryTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbQuery{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	batch := make([]kbQuery, 0, 25)
	for i := range 25 {
		batch = append(batch, kbQuery{Name: fmt.Sprintf("batch-%02d", i), Score: 1})
	}
	if err := db.CreateInBatches(batch, 10).Error; err != nil {
		t.Fatalf("CreateInBatches: %v", err)
	}
	if got := countRows(t, db, queryTable, "1 = 1"); got != 25 {
		t.Fatalf("rows after CreateInBatches = %d, want 25", got)
	}

	var existing kbQuery
	if err := db.Where("name = ?", "batch-00").First(&existing).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	found := kbQuery{Name: "batch-00", Score: 7}
	if err := db.Where("name = ?", "batch-00").FirstOrCreate(&found).Error; err != nil {
		t.Fatalf("FirstOrCreate: %v", err)
	}
	if found.ID != existing.ID || found.Score != 1 {
		t.Fatalf("FirstOrCreate returned %+v, want the existing row %+v", found, existing)
	}

	update := db.Model(&kbQuery{}).Where("name LIKE ?", "batch-%").Update("score", 9)
	if update.Error != nil {
		t.Fatalf("conditional Update: %v", update.Error)
	}
	if update.RowsAffected != 25 {
		t.Fatalf("RowsAffected = %d, want 25", update.RowsAffected)
	}
	if got := countRows(t, db, queryTable, "score = ?", 9); got != 25 {
		t.Fatalf("updated rows = %d, want 25", got)
	}

	var names []string
	if err := db.Model(&kbQuery{}).Order("name").Pluck("name", &names).Error; err != nil {
		t.Fatalf("Pluck: %v", err)
	}
	if len(names) != 25 || names[0] != "batch-00" {
		t.Fatalf("Pluck returned %d names starting with %q", len(names), names[0])
	}

	var scores []int
	if err := db.Model(&kbQuery{}).Distinct("score").Pluck("score", &scores).Error; err != nil {
		t.Fatalf("Distinct: %v", err)
	}
	if len(scores) != 1 || scores[0] != 9 {
		t.Fatalf("Distinct scores = %v, want [9]", scores)
	}

	var groups []struct {
		Score int
		Total int
	}
	if err := db.Model(&kbQuery{}).
		Select("score, count(*) as total").
		Group("score").
		Having("count(*) >= ?", 25).
		Scan(&groups).Error; err != nil {
		t.Fatalf("Group/Having: %v", err)
	}
	if len(groups) != 1 || groups[0].Total != 25 {
		t.Fatalf("Group/Having = %+v, want one group of 25", groups)
	}
}

const lockingTable = "kb_it_locking"

type kbLocking struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (kbLocking) TableName() string { return lockingTable }

// runLockingModes pins the locking options on a real second session: a row locked
// for update must reject NOWAIT and be skipped by SKIP LOCKED, then be free after
// the transaction ends.
func runLockingModes(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(lockingTable) }
	drop()
	t.Cleanup(drop)
	if err := db.Migrator().CreateTable(&kbLocking{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if err := db.Create(&kbLocking{ID: 1, Name: "locked"}).Error; err != nil {
		t.Fatalf("seed row: %v", err)
	}

	other := openConfig(t, env, nil, gorm.Config{})

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("Begin: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()

	var held kbLocking
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&held, 1).Error; err != nil {
		t.Fatalf("lock the row: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var blocked kbLocking
	nowaitErr := other.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		First(&blocked, 1).Error
	if nowaitErr == nil {
		t.Fatal("NOWAIT read a row another session has locked for update")
	}
	if ctx.Err() != nil {
		t.Fatalf("NOWAIT blocked until the context expired instead of failing: %v", nowaitErr)
	}

	skipCtx, skipCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer skipCancel()
	var skipped kbLocking
	skipErr := other.WithContext(skipCtx).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		First(&skipped, 1).Error
	if !errors.Is(skipErr, gorm.ErrRecordNotFound) {
		t.Fatalf("SKIP LOCKED error = %v, want the locked row to be skipped", skipErr)
	}

	if err := tx.Rollback().Error; err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	var free kbLocking
	if err := other.First(&free, 1).Error; err != nil {
		t.Fatalf("read after release: %v", err)
	}
}

const conflictTable = "kb_it_conflict"

type kbConflictSmall struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20"`
}

func (kbConflictSmall) TableName() string { return conflictTable }

type kbConflictBig struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:60"`
}

func (kbConflictBig) TableName() string { return conflictTable }

type kbConflictNotNull struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:60;not null"`
}

func (kbConflictNotNull) TableName() string { return conflictTable }

type kbConflictNotNullBig struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:80;not null"`
}

func (kbConflictNotNullBig) TableName() string { return conflictTable }

type kbConflictDefault struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:60;default:alice"`
	Count int    `gorm:"default:7"`
	On    bool   `gorm:"default:true"`
}

func (kbConflictDefault) TableName() string { return conflictTable }

type kbConflictDefaultChanged struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:60;default:bob"`
	Count int    `gorm:"default:9"`
	On    bool   `gorm:"default:false"`
}

func (kbConflictDefaultChanged) TableName() string { return conflictTable }

// runMigrationConflicts pins what a migration must get right on an existing table:
// a wider column, a not-null change and a default change are applied once and then
// stable, a view cannot take a table's name, and a rename onto an existing table
// is refused.
func runMigrationConflicts(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() {
		_ = db.Migrator().DropTable(conflictTable, conflictTable+"_renamed", conflictTable+"_other")
	}
	drop()
	t.Cleanup(drop)

	if err := db.AutoMigrate(&kbConflictSmall{}); err != nil {
		t.Fatalf("AutoMigrate the narrow model: %v", err)
	}
	if err := db.AutoMigrate(&kbConflictBig{}); err != nil {
		t.Fatalf("AutoMigrate the wider model: %v", err)
	}
	// Every mode must detect the wider column, including SQL Server mode, whose
	// driver reports no length and relies on the catalog fallback.
	assertColumnLength(t, db, conflictTable, "name", 60)

	recorder := &sqlRecorder{}
	stable := openConfig(t, env, nil, gorm.Config{Logger: recorder})
	if err := stable.AutoMigrate(&kbConflictBig{}); err != nil {
		t.Fatalf("repeated AutoMigrate: %v", err)
	}
	for _, stmt := range recorder.stmts {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "ALTER") {
			t.Fatalf("repeated AutoMigrate issued %q", stmt)
		}
	}

	// Nullability is applied in both directions. The driver's result metadata has
	// none (a RowDescription cannot), so ColumnTypes reads information_schema and
	// MigrateColumn emits SET/DROP NOT NULL itself.
	if err := db.AutoMigrate(&kbConflictNotNull{}); err != nil {
		t.Fatalf("AutoMigrate the not-null model: %v", err)
	}
	assertNullable(t, db, conflictTable, "name", false)
	if err := db.AutoMigrate(&kbConflictBig{}); err != nil {
		t.Fatalf("AutoMigrate the nullable model: %v", err)
	}
	assertNullable(t, db, conflictTable, "name", true)
	// A width change on a NOT NULL column must keep the constraint. SQL Server
	// mode's ALTER COLUMN … TYPE drops it, so the migrator re-reads and restores it.
	if err := db.AutoMigrate(&kbConflictNotNullBig{}); err != nil {
		t.Fatalf("AutoMigrate the wider not-null model: %v", err)
	}
	assertColumnLength(t, db, conflictTable, "name", 80)
	assertNullable(t, db, conflictTable, "name", false)

	// Defaults are applied, changed and removed, each step stable. The driver
	// cannot report a default either, so ColumnTypes reads the catalog and
	// AlterColumn spells SET/DROP DEFAULT itself.
	if err := db.AutoMigrate(&kbConflictDefault{}); err != nil {
		t.Fatalf("AutoMigrate the default model: %v", err)
	}
	assertDefault(t, db, conflictTable, "name", "alice")
	assertDefault(t, db, conflictTable, "count", "7")
	assertDefault(t, db, conflictTable, "on", "true")
	if err := db.AutoMigrate(&kbConflictDefaultChanged{}); err != nil {
		t.Fatalf("AutoMigrate the changed-default model: %v", err)
	}
	assertDefault(t, db, conflictTable, "name", "bob")
	assertDefault(t, db, conflictTable, "count", "9")
	assertDefault(t, db, conflictTable, "on", "false")
	defaultRecorder := &sqlRecorder{}
	defaultStable := openConfig(t, env, nil, gorm.Config{Logger: defaultRecorder})
	if err := defaultStable.AutoMigrate(&kbConflictDefaultChanged{}); err != nil {
		t.Fatalf("repeated AutoMigrate with a default: %v", err)
	}
	for _, stmt := range defaultRecorder.stmts {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "ALTER") {
			t.Fatalf("repeated AutoMigrate with a default issued %q", stmt)
		}
	}
	if err := db.AutoMigrate(&kbConflictBig{}); err != nil {
		t.Fatalf("AutoMigrate the model without a default: %v", err)
	}
	assertDefault(t, db, conflictTable, "name", "")

	viewErr := db.Migrator().CreateView(conflictTable, gorm.ViewOption{
		Query: db.Model(&kbConflictBig{}).Select("id, name"),
	})
	if viewErr == nil {
		t.Fatal("CreateView accepted the name of an existing table")
	}

	if err := db.Migrator().RenameTable(&kbConflictBig{}, conflictTable+"_renamed"); err != nil {
		t.Fatalf("RenameTable: %v", err)
	}
	if err := db.Migrator().CreateTable(&kbConflictSmall{}); err != nil {
		t.Fatalf("CreateTable for a rename target: %v", err)
	}
	if err := db.Migrator().RenameTable(conflictTable+"_renamed", conflictTable); err == nil {
		t.Fatal("RenameTable overwrote an existing table")
	}
}

// runDropTableCascade proves DropTable matches GORM's PostgreSQL driver: a
// referenced parent table is dropped with CASCADE and the referencing child
// table remains.
func runDropTableCascade(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)
	const parent = "kb_it_cascade_parent"
	const child = "kb_it_cascade_child"
	quotedParent := kdriver.QuoteIdentifier(parent)
	quotedChild := kdriver.QuoteIdentifier(child)
	cleanup := func() {
		_ = db.Exec("DROP TABLE IF EXISTS " + quotedChild).Error
		_ = db.Exec("DROP TABLE IF EXISTS " + quotedParent + " CASCADE").Error
	}
	cleanup()
	t.Cleanup(cleanup)

	if err := db.Exec("CREATE TABLE " + quotedParent + " (id bigint PRIMARY KEY)").Error; err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := db.Exec("CREATE TABLE " + quotedChild +
		" (id bigint PRIMARY KEY, parent_id bigint REFERENCES " + quotedParent + "(id))").Error; err != nil {
		t.Fatalf("create child: %v", err)
	}
	if err := db.Migrator().DropTable(parent); err != nil {
		t.Fatalf("DropTable with a dependent foreign key: %v", err)
	}
	if db.Migrator().HasTable(parent) {
		t.Fatal("parent table still exists after DropTable")
	}
	if !db.Migrator().HasTable(child) {
		t.Fatal("DropTable CASCADE also dropped the referencing child table")
	}
}

var schemaTestName = "kb_it_schema"

const schemaTestTable = "kb_schema_users"

type kbSchemaUser struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:40;index:kb_it_schema_name_idx"`
	Email string `gorm:"size:80;unique"`
}

func (kbSchemaUser) TableName() string { return schemaTestName + "." + schemaTestTable }

// runSchemaQualified proves every migrator path addresses the schema named by
// TableName instead of the current schema.
func runSchemaQualified(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	schemaTestName = fmt.Sprintf("kb_it_schema_%d", time.Now().UnixNano())
	schema := schemaTestName
	qualifiedTable := schema + "." + schemaTestTable
	quotedSchema := kdriver.QuoteIdentifier(schema)
	if err := db.Exec("CREATE SCHEMA " + quotedSchema).Error; err != nil {
		t.Fatalf("CREATE SCHEMA %s: %v", schema, err)
	}
	t.Cleanup(func() {
		if err := db.Migrator().DropTable(qualifiedTable); err != nil {
			t.Logf("cleanup: drop schema table: %v", err)
		}
		if err := db.Exec("DROP SCHEMA " + quotedSchema).Error; err != nil {
			t.Logf("cleanup: drop schema: %v", err)
		}
	})

	if err := db.AutoMigrate(&kbSchemaUser{}); err != nil {
		t.Fatalf("AutoMigrate schema-qualified model: %v", err)
	}
	if !db.Migrator().HasTable(&kbSchemaUser{}) {
		t.Fatal("HasTable = false for the schema-qualified model")
	}
	if !db.Migrator().HasColumn(&kbSchemaUser{}, "Name") {
		t.Fatal("HasColumn = false for the schema-qualified model")
	}
	if !db.Migrator().HasIndex(&kbSchemaUser{}, "kb_it_schema_name_idx") {
		t.Fatal("HasIndex = false for the schema-qualified model")
	}
	unique := db.NamingStrategy.UniqueName(schema+"."+schemaTestTable, "email")
	if !db.Migrator().HasConstraint(&kbSchemaUser{}, unique) {
		t.Fatalf("HasConstraint(%s) = false", unique)
	}

	columns, err := db.Migrator().ColumnTypes(&kbSchemaUser{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	if len(columns) != 3 {
		t.Fatalf("ColumnTypes returned %d columns, want 3", len(columns))
	}
	indexes, err := db.Migrator().GetIndexes(&kbSchemaUser{})
	if err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	foundIndex := false
	for _, index := range indexes {
		if index.Name() == "kb_it_schema_name_idx" {
			foundIndex = true
			break
		}
	}
	if !foundIndex {
		t.Fatalf("GetIndexes = %v, want kb_it_schema_name_idx", indexes)
	}
	tableType, err := db.Migrator().TableType(&kbSchemaUser{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if tableType.Schema() != schema || tableType.Name() != schemaTestTable {
		t.Fatalf("TableType = %s/%s, want %s/%s", tableType.Schema(), tableType.Name(), schema, schemaTestTable)
	}

	row := &kbSchemaUser{Name: "alice", Email: "alice@example.com"}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("Create in schema %s: %v", schema, err)
	}
	var loaded kbSchemaUser
	if err := db.First(&loaded, row.ID).Error; err != nil {
		t.Fatalf("First in schema %s: %v", schema, err)
	}
	if loaded.Name != "alice" || loaded.Email != "alice@example.com" {
		t.Fatalf("row in schema = %+v, want the inserted values", loaded)
	}

	recorder := &sqlRecorder{}
	stable := openConfig(t, env, nil, gorm.Config{Logger: recorder})
	if err := stable.AutoMigrate(&kbSchemaUser{}); err != nil {
		t.Fatalf("repeated schema AutoMigrate: %v", err)
	}
	for _, stmt := range recorder.stmts {
		upper := strings.ToUpper(strings.TrimSpace(stmt))
		if strings.HasPrefix(upper, "ALTER") || strings.HasPrefix(upper, "CREATE") || strings.HasPrefix(upper, "COMMENT") {
			t.Fatalf("repeated schema AutoMigrate issued %q", stmt)
		}
	}
}

const preparedMigrateTable = "kb_it_prepared_migrate"

type kbPreparedMigrate struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (kbPreparedMigrate) TableName() string { return preparedMigrateTable }

type kbPreparedMigrateExtra struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string
	Extra string `gorm:"size:30"`
}

func (kbPreparedMigrateExtra) TableName() string { return preparedMigrateTable }

// runPreparedMigration proves a cached prepared statement is discarded after a
// column is added, so the next query sees the new table shape.
func runPreparedMigration(t *testing.T, env string) {
	t.Helper()
	db := openConfig(t, env, nil, gorm.Config{PrepareStmt: true})

	drop := func() { _ = db.Migrator().DropTable(preparedMigrateTable) }
	drop()
	t.Cleanup(drop)

	if err := db.AutoMigrate(&kbPreparedMigrate{}); err != nil {
		t.Fatalf("AutoMigrate initial model: %v", err)
	}
	row := &kbPreparedMigrate{Name: "before"}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	var warm kbPreparedMigrate
	if err := db.First(&warm, row.ID).Error; err != nil {
		t.Fatalf("First before migration: %v", err)
	}

	if err := db.AutoMigrate(&kbPreparedMigrateExtra{}); err != nil {
		t.Fatalf("AutoMigrate added column: %v", err)
	}
	if !db.Migrator().HasColumn(&kbPreparedMigrateExtra{}, "Extra") {
		t.Fatal("new column missing after prepared-statement migration")
	}
	var after kbPreparedMigrateExtra
	if err := db.First(&after, row.ID).Error; err != nil {
		t.Fatalf("First after prepared-statement migration: %v", err)
	}
	if after.Name != "before" || after.Extra != "" {
		t.Fatalf("row after migration = %+v, want the old row", after)
	}
	inserted := &kbPreparedMigrateExtra{Name: "after", Extra: "value"}
	if err := db.Create(inserted).Error; err != nil {
		t.Fatalf("Create after migration: %v", err)
	}
	var reread kbPreparedMigrateExtra
	if err := db.First(&reread, inserted.ID).Error; err != nil {
		t.Fatalf("First after insert: %v", err)
	}
	if reread.Extra != "value" {
		t.Fatalf("Extra = %q, want value", reread.Extra)
	}
}

const reprepareTable = "kb_it_reprepare"

type kbReprepare struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string
}

func (kbReprepare) TableName() string { return reprepareTable }

// runPreparedReprepare proves a GORM prepared statement survives the server
// dropping all prepared statements (go-kingbase v0.2.0 re-prepares the handle).
func runPreparedReprepare(t *testing.T, env string) {
	t.Helper()
	db := openConfig(t, env, nil, gorm.Config{PrepareStmt: true})
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	drop := func() { _ = db.Migrator().DropTable(reprepareTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbReprepare{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	row := &kbReprepare{Name: "cached"}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	var warm kbReprepare
	if err := db.First(&warm, row.ID).Error; err != nil {
		t.Fatalf("First before DEALLOCATE: %v", err)
	}

	if _, err := kingbase.WithConn(db, func(ctx context.Context, conn *sql.Conn) (struct{}, error) {
		_, err := conn.ExecContext(ctx, "DEALLOCATE ALL")
		return struct{}{}, err
	}); err != nil {
		t.Fatalf("DEALLOCATE ALL: %v", err)
	}
	var again kbReprepare
	if err := db.First(&again, row.ID).Error; err != nil {
		t.Fatalf("First after DEALLOCATE ALL: %v", err)
	}
	if again.Name != "cached" {
		t.Fatalf("row after DEALLOCATE ALL = %+v, want cached", again)
	}
}

// runSessionReset proves a pooled SET is reset before the next checkout, so one
// GORM caller cannot leak session state into another (go-kingbase v0.2.0).
func runSessionReset(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	if err := db.Exec("SET search_path TO pg_catalog").Error; err != nil {
		t.Skipf("SET search_path is not available in this mode: %v", err)
	}
	var path string
	if err := db.Raw("SHOW search_path").Row().Scan(&path); err != nil {
		t.Fatalf("SHOW search_path: %v", err)
	}
	if strings.Contains(strings.ToLower(path), "pg_catalog") {
		t.Fatalf("search_path = %q after checkout, want the session baseline", path)
	}
}

const bridgeTable = "kb_it_bridge"

type kbBridge struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:40"`
}

func (kbBridge) TableName() string { return bridgeTable }

// runExtensionBridge exercises the options.go bridge against a real server:
// per-connection metadata, COPY OUT on a borrowed connection, COPY IN text and
// binary through TxConn, and a cursor on the transaction.
func runExtensionBridge(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)

	drop := func() { _ = db.Migrator().DropTable(bridgeTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbBridge{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	meta, err := kingbase.WithConn(db, func(_ context.Context, conn *sql.Conn) (kdriver.ServerMetadata, error) {
		return kdriver.ConnectionMetadata(conn)
	})
	if err != nil {
		t.Fatalf("WithConn metadata: %v", err)
	}
	if meta.Mode != modeOf(db) {
		t.Fatalf("ConnectionMetadata mode = %s, want %s", meta.Mode, modeOf(db))
	}

	if err := bridgeCopyIn(db, false, 1001, "copy-in"); err != nil {
		t.Fatalf("COPY IN text: %v", err)
	}
	if err := bridgeCopyIn(db, true, 1002, ""); err != nil {
		t.Fatalf("COPY IN binary: %v", err)
	}
	var textRow, binaryRow kbBridge
	if err := db.First(&textRow, 1001).Error; err != nil {
		t.Fatalf("read COPY IN text row: %v", err)
	}
	if textRow.Name != "copy-in" {
		t.Fatalf("COPY IN text row = %+v, want copy-in", textRow)
	}
	if err := db.First(&binaryRow, 1002).Error; err != nil {
		t.Fatalf("read COPY IN binary row: %v", err)
	}
	if binaryRow.ID != 1002 {
		t.Fatalf("COPY IN binary row = %+v, want id 1002", binaryRow)
	}

	payload, err := bridgeCopyOut(db)
	if err != nil {
		t.Fatalf("COPY OUT: %v", err)
	}
	for _, want := range []string{"copy-in", "1002"} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("COPY OUT payload %q does not contain %q", payload, want)
		}
	}

	count, err := bridgeCursorCount(db)
	if err != nil {
		t.Fatalf("cursor through TxConn: %v", err)
	}
	if count != 2 {
		t.Fatalf("cursor returned %d rows, want 2", count)
	}
}

func bridgeCopyIn(db *gorm.DB, binary bool, id int64, name string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		sqlTx, err := kingbase.TxConn(tx)
		if err != nil {
			return err
		}
		statement, values := kdriver.CopyIn(bridgeTable, "id", "name"), []any{id, name}
		if binary {
			statement, values = kdriver.CopyInBinary(bridgeTable, "id"), []any{id}
		}
		stmt, err := sqlTx.Prepare(statement)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(values...); err != nil {
			_ = stmt.Close()
			return err
		}
		if _, err := stmt.Exec(); err != nil {
			_ = stmt.Close()
			return err
		}
		return stmt.Close()
	})
}

func bridgeCopyOut(db *gorm.DB) ([]byte, error) {
	return kingbase.WithConn(db, func(ctx context.Context, conn *sql.Conn) ([]byte, error) {
		rows, err := conn.QueryContext(ctx,
			"COPY (SELECT id, name FROM "+kdriver.QuoteIdentifier(bridgeTable)+" ORDER BY id) TO STDOUT")
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var out []byte
		for rows.Next() {
			var chunk []byte
			if err := rows.Scan(&chunk); err != nil {
				return nil, err
			}
			out = append(out, chunk...)
		}
		return out, rows.Err()
	})
}

func bridgeCursorCount(db *gorm.DB) (int, error) {
	var count int
	err := db.Transaction(func(tx *gorm.DB) error {
		sqlTx, err := kingbase.TxConn(tx)
		if err != nil {
			return err
		}
		ctx := context.Background()
		const cursorName = "kb_it_bridge_cursor"
		if _, err := sqlTx.ExecContext(ctx, "DECLARE "+kdriver.QuoteIdentifier(cursorName)+
			" CURSOR FOR SELECT id, name FROM "+kdriver.QuoteIdentifier(bridgeTable)+" ORDER BY id"); err != nil {
			return err
		}
		cursor, err := kdriver.NewCursor(sqlTx, cursorName)
		if err != nil {
			return err
		}
		defer func() { _ = cursor.Close(ctx) }()
		rows, err := cursor.Fetch(ctx, 10)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			count++
		}
		return rows.Err()
	})
	return count, err
}

const arrayTable = "kb_it_arrays"

type kbArray struct {
	ID   uint64                `gorm:"primaryKey"`
	Tags kdriver.Array[string] `gorm:"type:text[]"`
}

func (kbArray) TableName() string { return arrayTable }

// runArrays pins the documented array contract: the driver's value type plus an
// explicit SQL type round-trips in the three modes that accept the [] syntax.
func runArrays(t *testing.T, env string) {
	t.Helper()
	db := open(t, env)
	if modeOf(db) == kdriver.ModeSQLServer {
		t.Skip("SQL Server mode rejects the [] array syntax")
	}

	drop := func() { _ = db.Migrator().DropTable(arrayTable) }
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&kbArray{}); err != nil {
		t.Fatalf("AutoMigrate array table: %v", err)
	}
	row := &kbArray{Tags: kdriver.Array[string]{
		Elements: []string{"alpha", "b,c", `d"e`},
		Valid:    true,
	}}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("Create array row: %v", err)
	}
	var loaded kbArray
	if err := db.First(&loaded, row.ID).Error; err != nil {
		t.Fatalf("First array row: %v", err)
	}
	if !loaded.Tags.Valid || !slices.Equal(loaded.Tags.Elements, row.Tags.Elements) {
		t.Fatalf("Tags = %+v, want %+v", loaded.Tags, row.Tags)
	}
}

//go:build integration

// Package integration exercises the dialector against real KingbaseES
// deployments. Each compatibility mode reads its own DSN from the environment
// and skips when it is absent, so the suite compiles in CI without a server; a
// skip is never acceptance.
package integration

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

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
	// Count is a plain uint64: a non-identity column keeps the full unsigned
	// range through an exact 20-digit numeric.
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
}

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
		Count:     math.MaxUint64, // upper edge of the exact 20-digit numeric
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("Create with uint64 boundary: %v", err)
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
	if loaded.Count != math.MaxUint64 {
		t.Fatalf("Count = %d, want %d through the exact decimal path", loaded.Count, uint64(math.MaxUint64))
	}
	if !loaded.CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %s, want %s", loaded.CreatedAt, now)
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

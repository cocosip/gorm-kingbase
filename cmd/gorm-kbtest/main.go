// Command gorm-kbtest runs one shared case list against every configured
// KingbaseES compatibility mode and writes a JSON report, so mode parity is
// measured instead of asserted.
//
// Each mode reads its own DSN from the environment:
//
//	KINGBASE_PG_DSN, KINGBASE_ORACLE_DSN, KINGBASE_MYSQL_DSN, KINGBASE_SQLSERVER_DSN
//
// A missing DSN marks that mode's cases as skipped; it is never a pass. The
// command exits non-zero when any case fails.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	kdriver "github.com/cocosip/go-kingbase"

	"github.com/cocosip/gorm-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const tableName = "kb_matrix_users"

const (
	parentTable = "kb_matrix_parents"
	childTable  = "kb_matrix_children"
)

// user is the model every case uses. Its types cover the documented mapping:
// identity key, sized text, integers, float, bool, binary and the exact
// 20-digit uint64.
type user struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string `gorm:"size:50"`
	Age       int
	Score     float64
	Active    bool
	Blob      []byte
	Count     uint64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (user) TableName() string { return tableName }

// userWithNickname adds one column so the incremental DDL case has something to
// migrate. It repeats the fields instead of embedding user: GORM does not
// promote fields of an embedded unexported type.
type userWithNickname struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string `gorm:"size:50"`
	Age       int
	Score     float64
	Active    bool
	Blob      []byte
	Count     uint64
	CreatedAt time.Time
	UpdatedAt time.Time
	Nickname  string `gorm:"size:20"`
}

func (userWithNickname) TableName() string { return tableName }

// parent and child use uint keys, the shape gorm.Model produces. Their key
// types must match or the server refuses the foreign key.
type parent struct {
	ID        uint           `gorm:"primaryKey"`
	Name      string         `gorm:"size:50"`
	Children  []child        `gorm:"foreignKey:ParentID"`
	DeletedAt gorm.DeletedAt `gorm:"index"`
}

func (parent) TableName() string { return parentTable }

type child struct {
	ID       uint `gorm:"primaryKey"`
	ParentID uint
	Amount   int
}

func (child) TableName() string { return childTable }

// Status is the outcome of one case in one mode.
type Status string

const (
	statusPass Status = "pass"
	statusFail Status = "fail"
	statusSkip Status = "skip"
)

// CaseResult is one case's outcome.
type CaseResult struct {
	Name       string  `json:"name"`
	Status     Status  `json:"status"`
	Detail     string  `json:"detail,omitempty"`
	DurationMS float64 `json:"duration_ms"`
}

// Counts summarizes a target's or the whole run's outcomes.
type Counts struct {
	Pass int `json:"pass"`
	Fail int `json:"fail"`
	Skip int `json:"skip"`
}

// TargetReport is one mode's report.
type TargetReport struct {
	Mode          string       `json:"mode"`
	DSNEnv        string       `json:"dsn_env"`
	DSNConfigured bool         `json:"dsn_configured"`
	ServerVersion string       `json:"server_version,omitempty"`
	ModeVerified  bool         `json:"mode_verified"`
	Cases         []CaseResult `json:"cases"`
	Counts        Counts       `json:"counts"`
}

// Report is the JSON document the runner writes.
type Report struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Targets     []TargetReport `json:"targets"`
	Summary     Counts         `json:"summary"`
}

type testCase struct {
	name string
	run  func(*gorm.DB) error
}

var modes = []struct {
	name string
	env  string
}{
	{"pg", "KINGBASE_PG_DSN"},
	{"oracle", "KINGBASE_ORACLE_DSN"},
	{"mysql", "KINGBASE_MYSQL_DSN"},
	{"sqlserver", "KINGBASE_SQLSERVER_DSN"},
}

func main() {
	outPath := flag.String("out", "gorm-kbtest-report.json", "path of the JSON report")
	modeFilter := flag.String("modes", "", "comma-separated subset of modes to run (default: all)")
	flag.Parse()

	selected := modes
	if *modeFilter != "" {
		selected = nil
		for _, want := range strings.Split(*modeFilter, ",") {
			found := false
			for _, m := range modes {
				if m.name == strings.TrimSpace(want) {
					selected = append(selected, m)
					found = true
				}
			}
			if !found {
				fatalf("unknown mode %q", want)
			}
		}
	}

	report := Report{GeneratedAt: time.Now().UTC()}
	for _, target := range selected {
		report.Targets = append(report.Targets, runTarget(target.name, target.env))
	}
	for _, target := range report.Targets {
		report.Summary.Pass += target.Counts.Pass
		report.Summary.Fail += target.Counts.Fail
		report.Summary.Skip += target.Counts.Skip
	}

	if err := writeReport(*outPath, report); err != nil {
		fatalf("write report: %v", err)
	}

	printSummary(report)
	if report.Summary.Fail > 0 {
		os.Exit(1)
	}
}

func runTarget(mode, env string) TargetReport {
	report := TargetReport{Mode: mode, DSNEnv: env}
	dsn := os.Getenv(env)
	if dsn == "" {
		for _, tc := range cases() {
			report.Cases = append(report.Cases, CaseResult{
				Name:   tc.name,
				Status: statusSkip,
				Detail: env + " is not set",
			})
			report.Counts.Skip++
		}
		return report
	}
	report.DSNConfigured = true

	db, err := gorm.Open(kingbase.Open(dsn), &gorm.Config{TranslateError: true, Logger: logger.Discard})
	if err != nil {
		report.Cases = append(report.Cases, CaseResult{Name: "connect", Status: statusFail, Detail: err.Error()})
		report.Counts.Fail++
		return report
	}
	if d, ok := db.Dialector.(*kingbase.Dialector); ok {
		report.ServerVersion = d.ServerVersion()
		report.ModeVerified = d.ModeVerified()
	}
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(2)
		defer func() { _ = sqlDB.Close() }()
	}

	for _, tc := range cases() {
		start := time.Now()
		_ = db.Exec("DROP TABLE IF EXISTS " + tableName).Error
		err := tc.run(db)
		_ = db.Exec("DROP TABLE IF EXISTS " + tableName).Error

		result := CaseResult{Name: tc.name, Status: statusPass, DurationMS: durationMS(start)}
		switch {
		case err != nil:
			result.Status = statusFail
			result.Detail = err.Error()
			report.Counts.Fail++
		default:
			report.Counts.Pass++
		}
		report.Cases = append(report.Cases, result)
	}
	return report
}

func cases() []testCase {
	return []testCase{
		{"mode-metadata", runModeMetadata},
		{"automigrate", runAutoMigrate},
		{"crud", runCRUD},
		{"generated-keys", runGeneratedKeys},
		{"upsert", runUpsert},
		{"pagination", runPagination},
		{"locking", runLocking},
		{"savepoint", runSavepoint},
		{"types", runTypes},
		{"associations", runAssociations},
		{"error-translation", runErrorTranslation},
		{"incremental-ddl", runIncrementalDDL},
	}
}

func runModeMetadata(db *gorm.DB) error {
	d, ok := db.Dialector.(*kingbase.Dialector)
	if !ok {
		return errors.New("dialector is not kingbase")
	}
	if d.Mode() == kdriver.ModeAuto {
		return errors.New("mode is still auto after initialize")
	}
	if !d.ModeVerified() && d.ServerVersion() == "" {
		return errors.New("neither mode nor version was reported by the server")
	}
	return nil
}

func runAutoMigrate(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	return db.AutoMigrate(&user{})
}

func runCRUD(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	now := time.Now().Truncate(time.Microsecond)
	row := &user{Name: "alice", Age: 30, Score: 1.5, Active: true, Blob: []byte{1, 2, 3}, CreatedAt: now}
	if err := db.Create(row).Error; err != nil {
		return err
	}
	if row.ID == 0 {
		return errors.New("create did not populate the generated key")
	}
	var loaded user
	if err := db.First(&loaded, "id = ?", row.ID).Error; err != nil {
		return err
	}
	if loaded.Name != "alice" || loaded.Age != 30 || !loaded.Active {
		return fmt.Errorf("read back %+v, want the stored values", loaded)
	}
	if !loaded.CreatedAt.Equal(now) {
		return fmt.Errorf("created_at = %s, want %s", loaded.CreatedAt, now)
	}
	if err := db.Model(&loaded).Update("age", 31).Error; err != nil {
		return err
	}
	if err := db.Delete(&loaded).Error; err != nil {
		return err
	}
	var count int64
	if err := db.Model(&user{}).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("count = %d after delete, want 0", count)
	}
	return nil
}

func runGeneratedKeys(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	rows := []user{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	if err := db.Create(&rows).Error; err != nil {
		return err
	}
	for i, row := range rows {
		if row.ID == 0 {
			return fmt.Errorf("row %d has no generated key after a batch insert", i)
		}
	}
	if rows[0].ID >= rows[1].ID || rows[1].ID >= rows[2].ID {
		return fmt.Errorf("generated keys %d,%d,%d are not increasing", rows[0].ID, rows[1].ID, rows[2].ID)
	}
	return nil
}

func runUpsert(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	if err := db.Create(&user{ID: 42, Name: "first", Age: 1}).Error; err != nil {
		return err
	}
	const updatedName = "second"
	updated := user{ID: 42, Name: updatedName, Age: 2}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "age"}),
	}).Create(&updated).Error; err != nil {
		return err
	}
	var loaded user
	if err := db.First(&loaded, 42).Error; err != nil {
		return err
	}
	if loaded.Name != updatedName || loaded.Age != 2 {
		return fmt.Errorf("row after upsert = %+v, want the updated values", loaded)
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&user{ID: 42, Name: "third"}).Error; err != nil {
		return err
	}
	if err := db.First(&loaded, 42).Error; err != nil {
		return err
	}
	if loaded.Name != updatedName {
		return fmt.Errorf("row after DO NOTHING = %+v, want it unchanged", loaded)
	}
	return nil
}

func runPagination(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	for _, name := range []string{"a", "b", "c"} {
		if err := db.Create(&user{Name: name}).Error; err != nil {
			return err
		}
	}
	var page []user
	if err := db.Order("id asc").Limit(1).Offset(1).Find(&page).Error; err != nil {
		return err
	}
	if len(page) != 1 || page[0].Name != "b" {
		return fmt.Errorf("page = %+v, want the second row", page)
	}
	return nil
}

func runLocking(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	if err := db.Create(&user{Name: "locked"}).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var row user
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&row, "name = ?", "locked").Error; err != nil {
			return err
		}
		var shared user
		return tx.Clauses(clause.Locking{Strength: "SHARE"}).
			First(&shared, "name = ?", "locked").Error
	})
}

func runSavepoint(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	if err := tx.Create(&user{Name: "kept"}).Error; err != nil {
		return err
	}
	tx = tx.SavePoint("before_second")
	if tx.Error != nil {
		return tx.Error
	}
	if err := tx.Create(&user{Name: "rolled back"}).Error; err != nil {
		return err
	}
	tx = tx.RollbackTo("before_second")
	if tx.Error != nil {
		return tx.Error
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	var names []string
	if err := db.Model(&user{}).Pluck("name", &names).Error; err != nil {
		return err
	}
	if len(names) != 1 || names[0] != "kept" {
		return fmt.Errorf("names = %v, want only the row before the savepoint", names)
	}
	return nil
}

func runTypes(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	now := time.Now().Truncate(time.Microsecond)
	row := &user{
		ID:        1, // explicit key: sqlserver mode uses a sequence-backed key
		Name:      "上限 with unicode",
		Age:       -42,
		Score:     -1.25,
		Blob:      []byte{0x00, 0xff, 0xfe, 'b', 0x00},
		Count:     math.MaxInt64, // largest value the integral uint64 column stores
		CreatedAt: now,
	}
	if err := db.Create(row).Error; err != nil {
		return err
	}
	var loaded user
	if err := db.First(&loaded, "id = ?", row.ID).Error; err != nil {
		return err
	}
	if loaded.Count != math.MaxInt64 {
		return fmt.Errorf("count = %d, want %d", loaded.Count, int64(math.MaxInt64))
	}
	if string(loaded.Blob) != string(row.Blob) {
		return fmt.Errorf("blob = %v, want %v", loaded.Blob, row.Blob)
	}
	if !loaded.CreatedAt.Equal(now) {
		return fmt.Errorf("created_at = %s, want %s", loaded.CreatedAt, now)
	}
	return nil
}

func runAssociations(db *gorm.DB) error {
	drop := func() { _ = db.Migrator().DropTable(parentTable, childTable) }
	drop()
	defer drop()

	if err := db.AutoMigrate(&parent{}, &child{}); err != nil {
		return err
	}
	if !db.Migrator().HasConstraint(&child{}, "fk_"+parentTable+"_children") {
		return errors.New("foreign key constraint missing")
	}
	if !db.Migrator().HasIndex(&parent{}, "idx_"+parentTable+"_deleted_at") {
		return errors.New("soft-delete index missing")
	}

	row := &parent{Name: "parent", Children: []child{{Amount: 1}, {Amount: 2}}}
	if err := db.Create(row).Error; err != nil {
		return err
	}
	var loaded parent
	if err := db.Preload("Children").First(&loaded, "name = ?", "parent").Error; err != nil {
		return err
	}
	if len(loaded.Children) != 2 {
		return fmt.Errorf("preloaded %d children, want 2", len(loaded.Children))
	}

	if err := db.Create(&child{ParentID: 999999, Amount: 3}).Error; !errors.Is(err, gorm.ErrForeignKeyViolated) {
		return fmt.Errorf("orphan insert error = %v, want gorm.ErrForeignKeyViolated", err)
	}

	if err := db.Delete(&loaded).Error; err != nil {
		return err
	}
	var visible int64
	if err := db.Model(&parent{}).Count(&visible).Error; err != nil {
		return err
	}
	if visible != 0 {
		return fmt.Errorf("visible parents = %d after a soft delete, want 0", visible)
	}
	return nil
}

func runErrorTranslation(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	if err := db.Create(&user{ID: 7, Name: "unique"}).Error; err != nil {
		return err
	}
	err := db.Create(&user{ID: 7, Name: "duplicate"}).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("duplicate insert error = %v, want gorm.ErrDuplicatedKey", err)
	}
	err = db.Exec("SELECT no_such_column FROM " + tableName).Error
	if !errors.Is(err, gorm.ErrInvalidField) {
		return fmt.Errorf("undefined column error = %v, want gorm.ErrInvalidField", err)
	}
	return nil
}

func runIncrementalDDL(db *gorm.DB) error {
	if err := db.AutoMigrate(&user{}); err != nil {
		return err
	}
	if err := db.Create(&user{Name: "before"}).Error; err != nil {
		return err
	}
	if db.Migrator().HasColumn(&userWithNickname{}, "Nickname") {
		return errors.New("nickname exists before the incremental migration")
	}
	if err := db.AutoMigrate(&userWithNickname{}); err != nil {
		return err
	}
	if !db.Migrator().HasColumn(&userWithNickname{}, "Nickname") {
		return errors.New("AutoMigrate did not add the missing column")
	}
	var count int64
	if err := db.Model(&user{}).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("count = %d, want the existing row preserved", count)
	}
	return nil
}

func writeReport(path string, report Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func printSummary(report Report) {
	fmt.Printf("%-10s %-8s %-6s %s\n", "MODE", "VERIFIED", "RESULT", "COUNTS")
	for _, target := range report.Targets {
		result := "pass"
		if target.Counts.Fail > 0 {
			result = "fail"
		} else if !target.DSNConfigured {
			result = "skip"
		}
		fmt.Printf("%-10s %-8v %-6s pass=%d fail=%d skip=%d\n",
			target.Mode, target.ModeVerified, result,
			target.Counts.Pass, target.Counts.Fail, target.Counts.Skip)
		for _, c := range target.Cases {
			if c.Status == statusFail {
				fmt.Printf("  %-22s FAIL %s\n", c.Name, c.Detail)
			}
		}
	}
	fmt.Printf("summary: pass=%d fail=%d skip=%d\n",
		report.Summary.Pass, report.Summary.Fail, report.Summary.Skip)
}

func durationMS(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000
}

func fatalf(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}

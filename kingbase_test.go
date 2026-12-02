package kingbase

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// testUser is the model used by the offline SQL assertions.
type testUser struct {
	ID        uint64 `gorm:"primaryKey"`
	Name      string
	Age       int
	CreatedAt time.Time
}

// stubConnPool satisfies gorm.ConnPool without a database. It deliberately does
// not implement Ping, so gorm.Open never pings.
type stubConnPool struct{}

func (stubConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, errors.New("stub: no database")
}

func (stubConnPool) ExecContext(context.Context, string, ...interface{}) (sql.Result, error) {
	return nil, errors.New("stub: no database")
}

func (stubConnPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, errors.New("stub: no database")
}

func (stubConnPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return nil
}

// recordingConnPool records the SQL gorm asks the pool to execute, so DDL can be
// asserted without a server.
type recordingConnPool struct {
	stubConnPool
	queries []string
}

func (p *recordingConnPool) ExecContext(_ context.Context, query string, _ ...interface{}) (sql.Result, error) {
	p.queries = append(p.queries, query)
	return stubResult{}, nil
}

type stubResult struct{}

func (stubResult) LastInsertId() (int64, error) { return 0, errors.New("stub: no last insert id") }
func (stubResult) RowsAffected() (int64, error) { return 0, nil }

// offlineConfig is a configuration that initializes without a server: an
// external pool needs a concrete mode, and skipping the version query keeps the
// startup path free of round trips.
func offlineConfig() Config {
	return Config{
		Conn:                      stubConnPool{},
		Mode:                      kdriver.ModePG,
		SkipInitializeWithVersion: true,
	}
}

func openOffline(t *testing.T, cfg Config) (*gorm.DB, *Dialector) {
	t.Helper()

	dialector := &Dialector{Config: &cfg}
	db, err := gorm.Open(dialector, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db, dialector
}

func TestOpenAndNewPerformNoNetworking(t *testing.T) {
	// A DSN that cannot resolve still only fails at Initialize, not at Open.
	dialector := Open("host=unreachable.invalid port=1 sslmode=disable")
	if dialector.Name() != DriverName {
		t.Fatalf("Name() = %q, want %q", dialector.Name(), DriverName)
	}

	created := New(offlineConfig())
	if created.Name() != DriverName {
		t.Fatalf("Name() = %q, want %q", created.Name(), DriverName)
	}
}

func TestInitializeRejectsInvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "dsn and driver config",
			cfg:  Config{DSN: "host=x", DriverConfig: &kdriver.Config{}},
			want: "mutually exclusive",
		},
		{
			name: "conn and dsn",
			cfg:  Config{DSN: "host=x", Conn: stubConnPool{}, Mode: kdriver.ModePG},
			want: "cannot be combined",
		},
		{
			name: "nothing set",
			cfg:  Config{},
			want: "is required",
		},
		{
			name: "external conn without mode",
			cfg:  Config{Conn: stubConnPool{}},
			want: "must be concrete",
		},
		{
			name: "unparsable dsn",
			cfg:  Config{DSN: "host=x unknown_parameter=1"},
			want: "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			_, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
			if err == nil {
				t.Fatalf("gorm.Open succeeded, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestResolveProfile(t *testing.T) {
	for _, mode := range []kdriver.CompatibilityMode{
		kdriver.ModePG, kdriver.ModeOracle, kdriver.ModeMySQL, kdriver.ModeSQLServer,
	} {
		profile, err := resolveProfile(mode)
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if profile.name != mode.String() {
			t.Fatalf("mode %s resolved to profile %q", mode, profile.name)
		}
	}

	if _, err := resolveProfile(kdriver.ModeAuto); err == nil {
		t.Fatal("auto mode resolved without a server report")
	}

	if _, err := resolveProfile(kdriver.CompatibilityMode(99)); err == nil {
		t.Fatal("unknown mode resolved to a profile")
	}
}

// TestInitializeRejectsUnknownMode proves the fail-closed path for a mode that
// has no profile.
func TestInitializeRejectsUnknownMode(t *testing.T) {
	cfg := offlineConfig()
	cfg.Mode = kdriver.CompatibilityMode(99)

	db, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err == nil {
		t.Fatal("gorm.Open succeeded for an unknown mode, want a fail-closed error")
	}
	if !strings.Contains(err.Error(), "unknown compatibility mode") {
		t.Fatalf("error = %q, want a fail-closed error", err)
	}

	// gorm.Open closes whatever db.DB() returns when Initialize fails, so a pool
	// attached before the failure would be closed behind the caller's back.
	if db != nil && db.ConnPool != nil {
		t.Fatalf("failed gorm.Open attached a pool of type %T", db.ConnPool)
	}
}

// TestInitializeAllModesOffline proves every supported mode initializes without
// a server when a mode is declared and the version read is skipped.
func TestInitializeAllModesOffline(t *testing.T) {
	for _, mode := range []kdriver.CompatibilityMode{
		kdriver.ModePG, kdriver.ModeOracle, kdriver.ModeMySQL, kdriver.ModeSQLServer,
	} {
		t.Run(mode.String(), func(t *testing.T) {
			db, dialector := openOffline(t, offlineConfigFor(mode))
			if got := dialector.Mode(); got != mode {
				t.Fatalf("Mode() = %s, want %s", got, mode)
			}
			if db == nil {
				t.Fatal("gorm.Open returned a nil DB")
			}
		})
	}
}

// TestFailedOpenLeavesCallerPoolUsable proves the ownership contract from design
// §5.2: gorm.Open closes whatever db.DB() reports after a failed Initialize, so a
// caller-supplied pool must not be attached before the failure, and it stays
// usable afterwards.
func TestFailedOpenLeavesCallerPoolUsable(t *testing.T) {
	sqlDB := fakeSQLDB(t)

	cfg := Config{Conn: sqlDB, Mode: kdriver.CompatibilityMode(99), SkipInitializeWithVersion: true}
	if _, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{DryRun: true, DisableAutomaticPing: true}); err == nil {
		t.Fatal("gorm.Open succeeded for an unknown mode")
	}

	if err := sqlDB.Ping(); err != nil {
		t.Fatalf("caller pool was closed by the failed gorm.Open: %v", err)
	}
	tx, err := sqlDB.Begin()
	if err != nil {
		t.Fatalf("caller pool cannot begin a transaction: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("caller transaction rollback: %v", err)
	}
}
func TestApplyInstallsIdentifierLimitOnlyWhenUnset(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	config := &gorm.Config{}
	if err := dialector.Apply(config); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if config.NamingStrategy == nil {
		t.Fatal("Apply left NamingStrategy nil")
	}
	naming, ok := config.NamingStrategy.(schema.NamingStrategy)
	if !ok {
		t.Fatalf("Apply installed %T, want schema.NamingStrategy", config.NamingStrategy)
	}
	if naming.IdentifierMaxLength != 63 {
		t.Fatalf("identifier limit = %d, want 63", naming.IdentifierMaxLength)
	}

	custom := &gorm.Config{NamingStrategy: schema.NamingStrategy{IdentifierMaxLength: 200}}
	if err := dialector.Apply(custom); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if kept, ok := custom.NamingStrategy.(schema.NamingStrategy); !ok || kept.IdentifierMaxLength != 200 {
		t.Fatalf("Apply replaced the caller's naming strategy: %#v", custom.NamingStrategy)
	}
}

func TestApplyRecordsCallerNowFunc(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	withFunc := &gorm.Config{NowFunc: func() time.Time { return time.Time{} }}
	if err := dialector.Apply(withFunc); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !dialector.Config.nowFuncSet {
		t.Fatal("Apply did not record the caller's NowFunc")
	}

	withoutFunc := &gorm.Config{}
	dialector.Config.nowFuncSet = false
	if err := dialector.Apply(withoutFunc); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if dialector.Config.nowFuncSet {
		t.Fatal("Apply reported a NowFunc the caller did not set")
	}
}

func TestInitializeSkipsReturningWhenDisabled(t *testing.T) {
	cfg := offlineConfig()
	cfg.WithoutReturning = true

	db, _ := openOffline(t, cfg)
	stmt := db.Session(&gorm.Session{DryRun: true}).Create(&testUser{Name: "a"}).Statement
	if strings.Contains(stmt.SQL.String(), "RETURNING") {
		t.Fatalf("WithoutReturning still produced RETURNING: %s", stmt.SQL.String())
	}
}

func TestCreateUsesReturningForGeneratedKeys(t *testing.T) {
	db, dialector := openOffline(t, offlineConfig())

	stmt := db.Session(&gorm.Session{DryRun: true}).Create(&testUser{Name: "a"}).Statement
	sql := stmt.SQL.String()
	t.Logf("INSERT: %s", sql)

	if !strings.HasPrefix(sql, `INSERT INTO "test_users"`) {
		t.Fatalf("create SQL = %q, want an INSERT into the quoted table", sql)
	}
	if !strings.Contains(sql, `RETURNING "id"`) {
		t.Fatalf("create SQL = %q, want RETURNING id for the generated key", sql)
	}
	if strings.Contains(sql, "$") {
		t.Fatalf("create SQL = %q, want ? placeholders only", sql)
	}
	if dialector.Mode() != kdriver.ModePG {
		t.Fatalf("Mode() = %s, want pg", dialector.Mode())
	}
}

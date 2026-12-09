package kingbase

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
)

// The fake driver below lets the bridge be tested without a server: it hands out
// real *sql.Conn and *sql.Tx values whose driver connection is inert.
const fakeDriverName = "kingbase-bridge-fake"

var registerFakeDriver sync.Once

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return &fakeConn{}, nil }

type fakeConn struct{}

func (c *fakeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("fake: prepare is not supported")
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) Begin() (driver.Tx, error) { return fakeTx{}, nil }

func (c *fakeConn) Ping(context.Context) error { return nil }

type fakeTx struct{}

func (fakeTx) Commit() error   { return nil }
func (fakeTx) Rollback() error { return nil }

func fakeSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	registerFakeDriver.Do(func() { sql.Register(fakeDriverName, fakeDriver{}) })
	db, err := sql.Open(fakeDriverName, "")
	if err != nil {
		t.Fatalf("sql.Open fake driver: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openWithPool(t *testing.T, pool gorm.ConnPool) *gorm.DB {
	t.Helper()
	cfg := Config{Conn: pool, Mode: kdriver.ModePG, SkipInitializeWithVersion: true}
	db, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

func TestWithConnBorrowsFromPlainPool(t *testing.T) {
	db := openWithPool(t, fakeSQLDB(t))

	got, err := WithConn(db, func(_ context.Context, conn *sql.Conn) (int, error) {
		if conn == nil {
			t.Fatal("WithConn passed a nil connection")
		}
		return 7, nil
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if got != 7 {
		t.Fatalf("WithConn value = %d, want 7", got)
	}
}

func TestWithConnReusesPinnedConnection(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	db := openWithPool(t, sqlDB)
	db.Statement.ConnPool = conn

	var seen *sql.Conn
	_, err = WithConn(db, func(_ context.Context, c *sql.Conn) (int, error) {
		seen = c
		return 0, nil
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if seen != conn {
		t.Fatalf("WithConn handed %p, want the pinned connection %p", seen, conn)
	}
	if err := conn.PingContext(context.Background()); err != nil {
		t.Fatalf("pinned connection was closed by WithConn: %v", err)
	}
}

func TestWithConnRejectsTransaction(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	tx, err := sqlDB.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	db := openWithPool(t, sqlDB)
	db.Statement.ConnPool = tx

	if _, err := WithConn(db, func(context.Context, *sql.Conn) (int, error) {
		t.Fatal("WithConn ran inside a transaction")
		return 0, nil
	}); !errors.Is(err, ErrTransactionConnection) {
		t.Fatalf("error = %v, want ErrTransactionConnection", err)
	}
}

func TestWithConnRejectsMissingPool(t *testing.T) {
	if _, err := WithConn[int](nil, func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("nil DB error = %v, want ErrNoConnection", err)
	}

	db := openWithPool(t, fakeSQLDB(t))
	db.Statement.ConnPool = nil
	if _, err := WithConn(db, func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("nil pool error = %v, want ErrNoConnection", err)
	}

	// A statement that was never bound to a connection has no pool either.
	if _, err := WithConn(&gorm.DB{}, func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("missing statement error = %v, want ErrNoConnection", err)
	}
}

func TestWithConnFallsBackToBackgroundContext(t *testing.T) {
	db := openWithPool(t, fakeSQLDB(t))
	db.Statement.Context = nil

	got, err := WithConn(db, func(ctx context.Context, _ *sql.Conn) (string, error) {
		if ctx == nil {
			t.Error("WithConn passed a nil context to the handle")
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if got != "ok" {
		t.Fatalf("WithConn value = %q, want ok", got)
	}
}

func TestWithConnRejectsUnsupportedPool(t *testing.T) {
	db := openWithPool(t, fakeSQLDB(t))
	db.Statement.ConnPool = stubConnPool{}
	if _, err := WithConn(db, func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); err == nil || !strings.Contains(err.Error(), "unsupported connection pool") {
		t.Fatalf("error = %v, want an unsupported-pool error", err)
	}
}

func TestWithConnPropagatesError(t *testing.T) {
	db := openWithPool(t, fakeSQLDB(t))
	sentinel := errors.New("handle failed")

	got, err := WithConn(db, func(context.Context, *sql.Conn) (int, error) {
		return 42, sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want the handle's error", err)
	}
	if got != 42 {
		t.Fatalf("value = %d, want the handle's value alongside its error", got)
	}
}

func TestWithConnHonoursCancelledContext(t *testing.T) {
	db := openWithPool(t, fakeSQLDB(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db.Statement.Context = ctx

	if _, err := WithConn(db, func(context.Context, *sql.Conn) (int, error) {
		t.Fatal("WithConn ran with a cancelled context")
		return 0, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestWithConnUnwrapsPreparedStatements(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	db := openWithPool(t, sqlDB)
	db.Statement.ConnPool = gorm.NewPreparedStmtDB(sqlDB, 10, time.Minute)

	got, err := WithConn(db, func(context.Context, *sql.Conn) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if got != "ok" {
		t.Fatalf("value = %q, want ok", got)
	}
}

func TestWithConnRejectsPreparedStatementTransaction(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	cfg := Config{Conn: sqlDB, Mode: kdriver.ModePG, SkipInitializeWithVersion: true}
	db, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{
		PrepareStmt:          true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("Begin: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()

	if _, err := WithConn(tx, func(context.Context, *sql.Conn) (int, error) {
		t.Fatal("WithConn borrowed a connection inside a prepared-statement transaction")
		return 0, nil
	}); !errors.Is(err, ErrTransactionConnection) {
		t.Fatalf("error = %v, want ErrTransactionConnection", err)
	}
}

func TestTxConnReturnsTransaction(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	db := openWithPool(t, sqlDB)
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("Begin: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()

	got, err := TxConn(tx)
	if err != nil {
		t.Fatalf("TxConn: %v", err)
	}
	if got == nil {
		t.Fatal("TxConn returned a nil transaction")
	}
}

func TestTxConnUnwrapsPreparedStatementTransaction(t *testing.T) {
	sqlDB := fakeSQLDB(t)
	cfg := Config{Conn: sqlDB, Mode: kdriver.ModePG, SkipInitializeWithVersion: true}
	db, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{
		PrepareStmt:          true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("Begin: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	if _, ok := tx.Statement.ConnPool.(*gorm.PreparedStmtTX); !ok {
		t.Fatalf("transaction pool = %T, want *gorm.PreparedStmtTX", tx.Statement.ConnPool)
	}

	got, err := TxConn(tx)
	if err != nil {
		t.Fatalf("TxConn: %v", err)
	}
	if got == nil {
		t.Fatal("TxConn returned a nil transaction")
	}
}

func TestTxConnRejectsNonTransaction(t *testing.T) {
	if _, err := TxConn(nil); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("nil DB error = %v, want ErrNoConnection", err)
	}

	db := openWithPool(t, fakeSQLDB(t))
	if _, err := TxConn(db); !errors.Is(err, ErrNoTransaction) {
		t.Fatalf("plain pool error = %v, want ErrNoTransaction", err)
	}

	db.Statement.ConnPool = stubConnPool{}
	if _, err := TxConn(db); !errors.Is(err, ErrNoTransaction) {
		t.Fatalf("unsupported pool error = %v, want ErrNoTransaction", err)
	}
}

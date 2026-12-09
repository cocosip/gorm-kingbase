package kingbase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// Errors reported by the connection bridge.
var (
	// ErrNoConnection means the DB has no usable connection pool.
	ErrNoConnection = errors.New("kingbase: no connection pool available")
	// ErrTransactionConnection means WithConn was called inside a transaction. The
	// caller must use the transaction's *sql.Tx instead of borrowing a second
	// connection, which would escape the transaction boundary.
	ErrTransactionConnection = errors.New(
		"kingbase: WithConn does not borrow a connection inside a transaction; pass the current *sql.Tx instead")
	// ErrNoTransaction means TxConn was called on a statement that is not pinned
	// to a transaction.
	ErrNoTransaction = errors.New("kingbase: the current statement is not pinned to a transaction")
)

// WithConn runs fn on the connection the current statement is pinned to, or on a
// connection borrowed from a plain pool and returned afterwards.
//
// It exists for driver features a Dialector interface cannot express: COPY,
// cursors, listeners and sql.Out routine arguments operate on a concrete
// connection. The handle fn receives must not outlive the call (or, for a
// cursor, the transaction that owns it); copy or read whatever is needed.
//
// Inside a transaction the owner passes the current *sql.Tx; WithConn refuses to
// borrow a second connection there. A caller that only needs driver diagnostics
// can read kingbase.ConnectionMetadata from the borrowed connection.
//
// It returns fn's value alongside fn's error; only a failed borrow substitutes
// the zero value.
func WithConn[T any](db *gorm.DB, fn func(ctx context.Context, conn *sql.Conn) (T, error)) (T, error) {
	var zero T
	if db == nil || db.Statement == nil || db.Statement.ConnPool == nil {
		return zero, ErrNoConnection
	}
	ctx := db.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return withConn(ctx, db.Statement.ConnPool, fn)
}

// TxConn returns the *sql.Tx the current statement is pinned to, unwrapping a
// prepared-statement transaction. It is the handle a caller needs inside a
// transaction, where WithConn refuses to borrow a second connection: COPY ...
// FROM STDIN needs the transaction's Prepare, and a server-side cursor belongs to
// the transaction that opened it.
func TxConn(db *gorm.DB) (*sql.Tx, error) {
	if db == nil || db.Statement == nil || db.Statement.ConnPool == nil {
		return nil, ErrNoConnection
	}
	switch pool := db.Statement.ConnPool.(type) {
	case *sql.Tx:
		return pool, nil
	case *gorm.PreparedStmtTX:
		if tx, ok := pool.Tx.(*sql.Tx); ok {
			return tx, nil
		}
	}
	return nil, ErrNoTransaction
}

func withConn[T any](
	ctx context.Context,
	pool gorm.ConnPool,
	fn func(context.Context, *sql.Conn) (T, error),
) (T, error) {
	var zero T

	switch p := pool.(type) {
	case *sql.Conn:
		return fn(ctx, p)
	case *sql.DB:
		conn, err := p.Conn(ctx)
		if err != nil {
			return zero, err
		}
		defer func() { _ = conn.Close() }()
		return fn(ctx, conn)
	case *sql.Tx:
		return zero, ErrTransactionConnection
	case *gorm.PreparedStmtTX:
		// A prepared-statement transaction wraps the *sql.Tx; borrowing would still
		// escape the transaction boundary.
		return zero, ErrTransactionConnection
	case *gorm.PreparedStmtDB:
		// A prepared-statement session wraps the real pool; unwrap it, because the
		// statement cache is irrelevant to a raw driver handle.
		return withConn(ctx, p.ConnPool, fn)
	default:
		return zero, fmt.Errorf("kingbase: unsupported connection pool %T", pool)
	}
}

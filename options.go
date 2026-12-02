package kingbase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// Errors reported by WithConn.
var (
	// ErrNoConnection means the DB has no usable connection pool.
	ErrNoConnection = errors.New("kingbase: no connection pool available")
	// ErrTransactionConnection means WithConn was called inside a transaction. The
	// caller must use the transaction's *sql.Tx instead of borrowing a second
	// connection, which would escape the transaction boundary.
	ErrTransactionConnection = errors.New(
		"kingbase: WithConn does not borrow a connection inside a transaction; pass the current *sql.Tx instead")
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
	case *gorm.PreparedStmtDB:
		// A prepared-statement session wraps the real pool; unwrap it, because the
		// statement cache is irrelevant to a raw driver handle.
		return withConn(ctx, p.ConnPool, fn)
	default:
		return zero, fmt.Errorf("kingbase: unsupported connection pool %T", pool)
	}
}

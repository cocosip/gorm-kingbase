package kingbase_test

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"

	"github.com/cocosip/gorm-kingbase"
)

// The examples below are compile-checked only: they need a live deployment, so
// they deliberately carry no output comment.

// ExampleWithConn reads a COPY ... TO STDOUT stream through a borrowed
// connection. The driver serves COPY OUT through QueryContext on a connection.
func ExampleWithConn() {
	db := new(gorm.DB) // an initialized *gorm.DB

	rows, err := kingbase.WithConn(db, func(ctx context.Context, conn *sql.Conn) (*sql.Rows, error) {
		return conn.QueryContext(ctx, `COPY (SELECT id, name FROM users) TO STDOUT`)
	})
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	var payload []byte
	for rows.Next() {
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			return
		}
		payload = append(payload, chunk...)
	}
	_ = payload
}

// ExampleWithConn_metadata reads the driver's per-connection diagnostics instead
// of issuing a probe query.
func ExampleWithConn_metadata() {
	db := new(gorm.DB)

	meta, err := kingbase.WithConn(db, func(_ context.Context, conn *sql.Conn) (kdriver.ServerMetadata, error) {
		return kdriver.ConnectionMetadata(conn)
	})
	if err != nil {
		return
	}
	fmt.Println(meta.Mode, meta.ServerVersion, meta.ModeVerified)
}

// ExampleWithConn_copyIn imports rows inside a transaction. COPY ... FROM STDIN
// belongs to a transaction, so the owner passes the current *sql.Tx; WithConn
// refuses to borrow a second connection there.
func ExampleWithConn_copyIn() {
	db := new(gorm.DB)
	rows := [][2]any{{1, "alice"}, {2, "bob"}}

	_ = db.Transaction(func(tx *gorm.DB) error {
		sqlTx, err := kingbase.TxConn(tx)
		if err != nil {
			return err
		}
		stmt, err := sqlTx.Prepare(kdriver.CopyIn("users", "id", "name"))
		if err != nil {
			return err
		}
		for _, row := range rows {
			if _, err := stmt.Exec(row[0], row[1]); err != nil {
				return err
			}
		}
		// A zero-argument Exec flushes and finishes the stream.
		if _, err := stmt.Exec(); err != nil {
			return err
		}
		return stmt.Close()
	})
}

// ExampleWithConn_cursor walks a server-side cursor. The cursor belongs to the
// transaction that opened it, so it is closed before the transaction commits.
func ExampleWithConn_cursor() {
	db := new(gorm.DB)

	_ = db.Transaction(func(tx *gorm.DB) error {
		sqlTx, err := kingbase.TxConn(tx)
		if err != nil {
			return err
		}
		ctx := context.Background()
		if _, err := sqlTx.ExecContext(ctx,
			`DECLARE users_cursor CURSOR FOR SELECT id FROM users`); err != nil {
			return err
		}
		cursor, err := kdriver.NewCursor(sqlTx, "users_cursor")
		if err != nil {
			return err
		}
		defer func() { _ = cursor.Close(ctx) }()

		rows, err := cursor.Fetch(ctx, 100)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		return rows.Err()
	})
}

// ExampleListener follows LISTEN/NOTIFY on its own connection; the listener is
// not part of the GORM pool.
func ExampleWithConn_listener() {
	cfg := new(kdriver.Config) // parsed from a DSN with kdriver.ParseConfig
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	listener, err := kdriver.NewListener(ctx, cfg, "user_events")
	if err != nil {
		return
	}
	defer func() { _ = listener.Close() }()

	notification, err := listener.Next(ctx)
	if err != nil {
		return
	}
	fmt.Println(notification.Channel, notification.Payload)
}

// ExampleOutArgument collects a routine OUT parameter through sql.Out.
func ExampleWithConn_outArgument() {
	db := new(gorm.DB)

	var in, out int
	if err := db.Raw(`CALL add_one(?, ?)`, in, sql.Out{Dest: &out}).Scan(&out).Error; err != nil {
		return
	}
	fmt.Println(out)
}

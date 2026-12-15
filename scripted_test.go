package kingbase

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// The scripted driver below answers SQL without a server. The migrator's catalog
// queries, DDL and counts can then be exercised end to end: database/sql, GORM's
// statement builder and this package's SQL all run for real, only the wire is
// replaced by canned rows.

const scriptedDriverName = "kingbase-scripted"

var registerScriptedDriver sync.Once

// scriptedColumn is one column a scripted result reports. The flags are the
// optional driver metadata: when they are false, database/sql reports the length
// or nullability as unknown, which is the case the migrator fills in from the
// catalog.
type scriptedColumn struct {
	name       string
	typeName   string
	length     int64
	lengthOK   bool
	nullable   bool
	nullableOK bool
}

// scriptedAnswer is one canned response, matched by a substring of the SQL.
type scriptedAnswer struct {
	match   string
	columns []scriptedColumn
	rows    [][]driver.Value
	err     error
	// rowErr is returned by the result set once its rows are exhausted, so a test
	// can exercise the iteration-error path (rows.Err) rather than only a query
	// error.
	rowErr error
}

// scriptedPool is both the driver's state and the query log.
type scriptedPool struct {
	mu         sync.Mutex
	answers    []scriptedAnswer
	queries    []string
	statements []scriptedStatement
}

// scriptedStatement is one recorded statement with the arguments it was given,
// so a test can assert the schema and table a catalog query addresses.
type scriptedStatement struct {
	query string
	args  []driver.Value
}

func (p *scriptedPool) record(query string, args []driver.NamedValue) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queries = append(p.queries, query)
	values := make([]driver.Value, len(args))
	for i := range args {
		values[i] = args[i].Value
	}
	p.statements = append(p.statements, scriptedStatement{query: query, args: values})
}

func (p *scriptedPool) answer(query string) (scriptedAnswer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, answer := range p.answers {
		if strings.Contains(query, answer.match) {
			return answer, true
		}
	}
	return scriptedAnswer{}, false
}

// executed reports the recorded statements, in order.
func (p *scriptedPool) executed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.queries...)
}

// recorded returns the statements and their arguments, in order.
func (p *scriptedPool) recorded() []scriptedStatement {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]scriptedStatement, len(p.statements))
	for i, statement := range p.statements {
		out[i] = scriptedStatement{
			query: statement.query,
			args:  append([]driver.Value(nil), statement.args...),
		}
	}
	return out
}

// The driver is registered once and holds no state of its own: sql.Open is given
// a DSN that names the pool the connection should answer from.
var (
	scriptedPoolsMu sync.Mutex
	scriptedPools   = map[string]*scriptedPool{}
	scriptedIDs     int
)

type scriptedDriver struct{}

func (scriptedDriver) Open(dsn string) (driver.Conn, error) {
	scriptedPoolsMu.Lock()
	pool := scriptedPools[dsn]
	scriptedPoolsMu.Unlock()
	if pool == nil {
		return nil, fmt.Errorf("scripted: no pool for dsn %q", dsn)
	}
	return &scriptedConn{pool: pool}, nil
}

type scriptedConn struct{ pool *scriptedPool }

func (c *scriptedConn) Prepare(query string) (driver.Stmt, error) {
	return &scriptedStmt{pool: c.pool, query: query}, nil
}

func (c *scriptedConn) Close() error { return nil }

func (c *scriptedConn) Begin() (driver.Tx, error) { return scriptedTx{}, nil }

func (c *scriptedConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.pool.exec(query, args)
}

func (c *scriptedConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.pool.query(query, args)
}

func (p *scriptedPool) exec(query string, args []driver.NamedValue) (driver.Result, error) {
	p.record(query, args)
	answer, ok := p.answer(query)
	if !ok {
		return nil, fmt.Errorf("scripted: no answer for exec %q", query)
	}
	if answer.err != nil {
		return nil, answer.err
	}
	return scriptedResult{}, nil
}

func (p *scriptedPool) query(query string, args []driver.NamedValue) (driver.Rows, error) {
	p.record(query, args)
	answer, ok := p.answer(query)
	if !ok {
		return nil, fmt.Errorf("scripted: no answer for query %q", query)
	}
	if answer.err != nil {
		return nil, answer.err
	}
	return &scriptedRows{columns: answer.columns, values: answer.rows, rowErr: answer.rowErr}, nil
}

// scriptedStmt lets a test exercise GORM's PrepareStmt cache against the same
// scripted answers.
type scriptedStmt struct {
	pool  *scriptedPool
	query string
}

func (s *scriptedStmt) Close() error  { return nil }
func (s *scriptedStmt) NumInput() int { return -1 }

func (s *scriptedStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.pool.exec(s.query, namedValues(args))
}

func (s *scriptedStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.pool.query(s.query, namedValues(args))
}

func namedValues(args []driver.Value) []driver.NamedValue {
	values := make([]driver.NamedValue, len(args))
	for i, value := range args {
		values[i] = driver.NamedValue{Ordinal: i + 1, Value: value}
	}
	return values
}

type scriptedTx struct{}

func (scriptedTx) Commit() error   { return nil }
func (scriptedTx) Rollback() error { return nil }

type scriptedResult struct{}

func (scriptedResult) LastInsertId() (int64, error) {
	return 0, errors.New("scripted: no last insert id")
}
func (scriptedResult) RowsAffected() (int64, error) { return 1, nil }

type scriptedRows struct {
	columns []scriptedColumn
	values  [][]driver.Value
	next    int
	rowErr  error
}

func (r *scriptedRows) Columns() []string {
	names := make([]string, len(r.columns))
	for i, column := range r.columns {
		names[i] = column.name
	}
	return names
}

func (r *scriptedRows) Close() error { return nil }

func (r *scriptedRows) Next(dest []driver.Value) error {
	if r.next >= len(r.values) {
		if r.rowErr != nil {
			return r.rowErr
		}
		return io.EOF
	}
	copy(dest, r.values[r.next])
	r.next++
	return nil
}

func (r *scriptedRows) ColumnTypeDatabaseTypeName(index int) string {
	return r.columns[index].typeName
}

func (r *scriptedRows) ColumnTypeLength(index int) (int64, bool) {
	return r.columns[index].length, r.columns[index].lengthOK
}

func (r *scriptedRows) ColumnTypeNullable(index int) (bool, bool) {
	return r.columns[index].nullable, r.columns[index].nullableOK
}

// scriptedDB returns a pool whose connections answer from the scripted answers.
func scriptedDB(t *testing.T, pool *scriptedPool) *sql.DB {
	t.Helper()

	registerScriptedDriver.Do(func() {
		sql.Register(scriptedDriverName, scriptedDriver{})
	})
	scriptedPoolsMu.Lock()
	scriptedIDs++
	id := fmt.Sprintf("pool-%d", scriptedIDs)
	scriptedPools[id] = pool
	scriptedPoolsMu.Unlock()
	// Registered before the pool's Close so LIFO cleanup drops the entry after
	// the pool is closed.
	t.Cleanup(func() {
		scriptedPoolsMu.Lock()
		delete(scriptedPools, id)
		scriptedPoolsMu.Unlock()
	})

	db, err := sql.Open(scriptedDriverName, id)
	if err != nil {
		t.Fatalf("sql.Open scripted driver: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// openScripted opens a DB that really executes statements against the scripted
// answers. The mode is concrete and the version read is skipped, so no server is
// needed.
func openScripted(t *testing.T, pool *scriptedPool, mode kdriver.CompatibilityMode) *gorm.DB {
	t.Helper()
	return openScriptedWithConfig(t, pool, mode, gorm.Config{})
}

// openScriptedWithConfig is openScripted with extra GORM configuration, for a
// test that needs its own logger.
func openScriptedWithConfig(
	t *testing.T,
	pool *scriptedPool,
	mode kdriver.CompatibilityMode,
	config gorm.Config,
) *gorm.DB {
	t.Helper()

	cfg := Config{Conn: scriptedDB(t, pool), Mode: mode, SkipInitializeWithVersion: true}
	config.DisableAutomaticPing = true
	if config.Logger == nil {
		config.Logger = logger.Discard
	}
	db, err := gorm.Open(&Dialector{Config: &cfg}, &config)
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

// recordingLogger collects warnings so a test can prove a tolerated failure was
// reported rather than swallowed.
type recordingLogger struct {
	logger.Interface
	mu       sync.Mutex
	warnings []string
}

func newRecordingLogger() *recordingLogger {
	return &recordingLogger{Interface: logger.Discard}
}

func (l *recordingLogger) Warn(_ context.Context, msg string, data ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(msg, data...))
}

func (l *recordingLogger) warningText() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.warnings, "\n")
}

// scriptedMigrator returns this dialect's concrete migrator over the scripted
// pool, so the unexported helpers can be called directly.
func scriptedMigrator(t *testing.T, pool *scriptedPool, mode kdriver.CompatibilityMode) Migrator {
	t.Helper()

	db := openScripted(t, pool, mode)
	migrator, ok := db.Migrator().(Migrator)
	if !ok {
		t.Fatalf("Migrator() = %T, want this package's Migrator", db.Migrator())
	}
	return migrator
}

// scriptedField parses model and returns the field with the given Go name.
func scriptedField(t *testing.T, db *gorm.DB, model interface{}, name string) *schema.Field {
	t.Helper()

	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(model); err != nil {
		t.Fatalf("parse %T: %v", model, err)
	}
	field := stmt.Schema.LookUpField(name)
	if field == nil {
		t.Fatalf("%T has no field %s", model, name)
	}
	return field
}

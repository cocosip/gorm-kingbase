package kingbase

import (
	"errors"
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestQuoteTo(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	cases := []struct{ in, want string }{
		{"users", `"users"`},
		{"user_name", `"user_name"`},
		{"public.users", `"public"."users"`},
		{"users.*", `"users".*`},
		{"*", `*`},
		{"", ``},
		{`weird"name`, `"weird""name"`},
		{`"already_quoted"`, `"already_quoted"`},
		// A doubled quote inside a quoted name is its escape form, so the name is
		// already quoted and passed through untouched.
		{`"a""b"`, `"a""b"`},
		{"`backtick`", "`backtick`"},
		{"[bracket]", "[bracket]"},
		// A pre-quoted segment that is not well formed falls back to escaping, so
		// the emitted identifier never carries a lone quote.
		{`"broken"name"`, `"""broken""name"""`},
		// The server keeps 63 bytes, so the dialect writes the same truncated name.
		{strings.Repeat("a", 70), `"` + strings.Repeat("a", 63) + `"`},
		// A pre-quoted segment keeps its quote style but is truncated to the same
		// byte limit.
		{`"` + strings.Repeat("b", 70) + `"`, `"` + strings.Repeat("b", 63) + `"`},
		{"`" + strings.Repeat("c", 70) + "`", "`" + strings.Repeat("c", 63) + "`"},
		{"[" + strings.Repeat("d", 70) + "]", "[" + strings.Repeat("d", 63) + "]"},
		// Truncation keeps UTF-8 intact: 21 three-byte runes fit in 63 bytes.
		{strings.Repeat("中", 30), `"` + strings.Repeat("中", 21) + `"`},
	}

	for _, tc := range cases {
		var b strings.Builder
		dialector.QuoteTo(&b, tc.in)
		if got := b.String(); got != tc.want {
			t.Errorf("QuoteTo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsQuotedIdentifier(t *testing.T) {
	cases := map[string]bool{
		`"users"`: true,
		`"a""b"`:  true,
		"`users`": true,
		"`a``b`":  true,
		"[users]": true,
		"[a]]b]":  true,
		`"a"b"`:   false,
		"`a`b`":   false,
		"[a]b]":   false,
		`users`:   false,
		`"`:       false,
		`""`:      true,
	}
	for name, want := range cases {
		if got := isQuotedIdentifier(name); got != want {
			t.Errorf("isQuotedIdentifier(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestBindVarToWritesQuestionMark(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	var b strings.Builder
	dialector.BindVarTo(&b, nil, 1)
	if got := b.String(); got != "?" {
		t.Fatalf("BindVarTo wrote %q, want %q", got, "?")
	}
}

func TestDefaultValueOf(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	got, ok := dialector.DefaultValueOf(nil).(clause.Expr)
	if !ok {
		t.Fatalf("DefaultValueOf returned %T, want clause.Expr", dialector.DefaultValueOf(nil))
	}
	if got.SQL != "DEFAULT" {
		t.Fatalf("DefaultValueOf SQL = %q, want DEFAULT", got.SQL)
	}
}

func TestExplainRendersQuestionMarks(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	got := dialector.Explain("SELECT * FROM t WHERE name = ? AND age = ?", "a", 30)
	if !strings.Contains(got, "'a'") || !strings.Contains(got, "30") {
		t.Fatalf("Explain = %q, want the values rendered inline", got)
	}
	if strings.Contains(got, "?") {
		t.Fatalf("Explain = %q, want no placeholders left", got)
	}
}

func TestSavePointAndRollbackToSQL(t *testing.T) {
	cfg := recordingConfig()
	db, pool := openExecuting(t, cfg)
	dialector := &Dialector{Config: &cfg}

	if err := dialector.SavePoint(db, "sp_one"); err != nil {
		t.Fatalf("SavePoint: %v", err)
	}
	if err := dialector.RollbackTo(db, "sp_one"); err != nil {
		t.Fatalf("RollbackTo: %v", err)
	}

	queries := strings.Join(pool.queries, "\n")
	for _, want := range []string{`SAVEPOINT "sp_one"`, `ROLLBACK TO SAVEPOINT "sp_one"`} {
		if !strings.Contains(queries, want) {
			t.Fatalf("no %q in:\n%s", want, queries)
		}
	}
}

func TestSavePointHelpersPropagateError(t *testing.T) {
	// The savepoint helpers are called with the transaction's DB, which is the
	// only form where gorm reports the statement's error back on it.
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SAVEPOINT",
		err:   errors.New("exec failed"),
	}}}
	db := openScripted(t, pool, kdriver.ModePG)
	dialector := &Dialector{Config: &Config{}}

	calls := map[string]func(*gorm.DB) error{
		"SavePoint":  func(tx *gorm.DB) error { return dialector.SavePoint(tx, "sp_one") },
		"RollbackTo": func(tx *gorm.DB) error { return dialector.RollbackTo(tx, "sp_one") },
	}
	for name, call := range calls {
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatalf("%s: Begin: %v", name, tx.Error)
		}
		if err := call(tx); err == nil {
			t.Fatalf("%s swallowed the exec error", name)
		}
		_ = tx.Rollback()
	}
}

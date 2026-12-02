package kingbase

import (
	"strings"
	"testing"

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
		{"`backtick`", "`backtick`"},
		{"[bracket]", "[bracket]"},
		// A pre-quoted segment that is not well formed falls back to escaping, so
		// the emitted identifier never carries a lone quote.
		{`"broken"name"`, `"""broken""name"""`},
		// The server keeps 63 bytes, so the dialect writes the same truncated name.
		{strings.Repeat("a", 70), `"` + strings.Repeat("a", 63) + `"`},
	}

	for _, tc := range cases {
		var b strings.Builder
		dialector.QuoteTo(&b, tc.in)
		if got := b.String(); got != tc.want {
			t.Errorf("QuoteTo(%q) = %q, want %q", tc.in, got, tc.want)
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

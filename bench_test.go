package kingbase

import (
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm/schema"
)

func newBenchDialector() *Dialector {
	return &Dialector{Config: &Config{Mode: kdriver.ModePG}, profile: pgProfile}
}

func BenchmarkQuoteTo(b *testing.B) {
	dialector := newBenchDialector()

	var out strings.Builder
	for b.Loop() {
		out.Reset()
		dialector.QuoteTo(&out, `public."user table"`)
	}
}

func BenchmarkDataTypeOf(b *testing.B) {
	dialector := newBenchDialector()
	field := &schema.Field{Name: "name", DBName: "name", DataType: schema.String, Size: 191}

	for b.Loop() {
		_ = dialector.DataTypeOf(field)
	}
}

// FuzzQuoteTo keeps quoting total and deterministic for any name, including the
// short and already-quoted forms that take the early-return paths.
func FuzzQuoteTo(f *testing.F) {
	for _, seed := range []string{"users", `a"b`, "public.users", `"quoted"`, "", "a.b.c", "长名字", `"a"b"`} {
		f.Add(seed)
	}

	dialector := newBenchDialector()
	f.Fuzz(func(t *testing.T, name string) {
		quote := func() string {
			var out strings.Builder
			dialector.QuoteTo(&out, name)
			return out.String()
		}

		first, second := quote(), quote()
		if first != second {
			t.Fatalf("QuoteTo(%q) is not deterministic: %q then %q", name, first, second)
		}
		if name == "" && first != "" {
			t.Fatalf("QuoteTo(\"\") = %q, want an empty result", first)
		}
	})
}

// FuzzExplain keeps the logged SQL formatter total and deterministic.
func FuzzExplain(f *testing.F) {
	for _, seed := range []string{"", "SELECT ?", "SELECT '?' AS literal", "SELECT ?::text, ?"} {
		f.Add(seed)
	}

	dialector := newBenchDialector()
	f.Fuzz(func(t *testing.T, sql string) {
		first := dialector.Explain(sql, 42)
		second := dialector.Explain(sql, 42)
		if first != second {
			t.Fatalf("Explain(%q) is not deterministic: %q then %q", sql, first, second)
		}
	})
}

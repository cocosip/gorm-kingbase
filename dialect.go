package kingbase

import (
	"errors"
	"fmt"
	"strings"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// modeProfile holds everything that differs between KingbaseES compatibility
// modes. It is selected once during Initialize, so SQL generation never has to
// ask the server again.
type modeProfile struct {
	// name is the mode name used in errors.
	name string
	// nowPrecision truncates NowFunc values, matching the mode's timestamp
	// resolution.
	nowPrecision time.Duration
	// returning reports whether INSERT ... RETURNING is usable, which decides
	// whether generated keys come from RETURNING or from LastInsertId.
	returning bool
}

// pgProfile is the PostgreSQL compatibility mode: the first fully verified
// target.
var pgProfile = modeProfile{
	name:         "pg",
	nowPrecision: time.Microsecond,
	returning:    true,
}

// resolveProfile maps an effective compatibility mode to its profile. Modes
// without a profile fail closed instead of borrowing PostgreSQL semantics.
func resolveProfile(mode kdriver.CompatibilityMode) (modeProfile, error) {
	switch mode {
	case kdriver.ModePG:
		return pgProfile, nil
	case kdriver.ModeAuto:
		return modeProfile{}, errors.New(
			"kingbase: the server did not report a compatibility mode; set Config.Mode explicitly")
	default:
		return modeProfile{}, fmt.Errorf(
			"kingbase: compatibility mode %q is not supported yet; only pg mode is implemented", mode)
	}
}

// QuoteTo implements gorm.Dialector. Identifiers are always double quoted: the
// driver scans `"` in every compatibility mode, and quoting keeps the exact
// lower-case name GORM's naming strategy produces instead of relying on the
// mode's folding rules.
func (d *Dialector) QuoteTo(writer clause.Writer, str string) {
	if str == "" {
		return
	}
	for i, part := range strings.Split(str, ".") {
		if i > 0 {
			_ = writer.WriteByte('.')
		}
		writeIdentifier(writer, part)
	}
}

func writeIdentifier(writer clause.Writer, part string) {
	if part == "" || part == "*" || isQuotedIdentifier(part) {
		_, _ = writer.WriteString(part)
		return
	}
	_ = writer.WriteByte('"')
	_, _ = writer.WriteString(strings.ReplaceAll(part, `"`, `""`))
	_ = writer.WriteByte('"')
}

// isQuotedIdentifier reports whether the segment is already quoted in a form the
// driver accepts: PostgreSQL double quotes, MySQL backticks or SQL Server
// brackets.
func isQuotedIdentifier(s string) bool {
	if len(s) < 2 {
		return false
	}
	switch {
	case s[0] == '"' && s[len(s)-1] == '"':
		return true
	case s[0] == '`' && s[len(s)-1] == '`':
		return true
	case s[0] == '[' && s[len(s)-1] == ']':
		return true
	}
	return false
}

// BindVarTo implements gorm.Dialector. The driver rewrites ? to $n per
// statement in every compatibility mode, so generated SQL never contains $n or
// a bare :name.
func (d *Dialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ interface{}) {
	_ = writer.WriteByte('?')
}

// DefaultValueOf implements gorm.Dialector.
func (d *Dialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "DEFAULT"}
}

// Explain implements gorm.Dialector.
func (d *Dialector) Explain(sql string, vars ...interface{}) string {
	return logger.ExplainSQL(sql, nil, "'", vars...)
}

// SavePoint implements gorm.SavePointerDialectorInterface.
func (d *Dialector) SavePoint(tx *gorm.DB, name string) error {
	tx.Exec("SAVEPOINT " + kdriver.QuoteIdentifier(name))
	return tx.Error
}

// RollbackTo implements gorm.SavePointerDialectorInterface.
func (d *Dialector) RollbackTo(tx *gorm.DB, name string) error {
	tx.Exec("ROLLBACK TO SAVEPOINT " + kdriver.QuoteIdentifier(name))
	return tx.Error
}

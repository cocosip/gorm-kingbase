package kingbase

import (
	"errors"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
)

// Server error codes translated to GORM sentinels. These are SQLSTATE values
// reported by the PG wire; a compatibility mode that reports a different code
// for the same condition needs its own verified mapping before it is added
// here.
const (
	sqlStateUniqueViolation     = "23505"
	sqlStateForeignKeyViolation = "23503"
	sqlStateCheckViolation      = "23514"
	sqlStateUndefinedColumn     = "42703"
)

// Translate implements gorm.ErrorTranslator. It maps unique, foreign-key, check
// and undefined-column SQLSTATEs to the matching GORM sentinels. Unmatched and
// non-driver errors are returned unchanged; an uncertain execution is never
// rewritten into a retry-friendly error.
func (d *Dialector) Translate(err error) error {
	if err == nil {
		return nil
	}

	var uncertain *kdriver.UncertainError
	if errors.As(err, &uncertain) {
		// The command may have executed; a sentinel would invite a retry.
		return err
	}

	var serverErr *kdriver.Error
	if errors.As(err, &serverErr) {
		switch serverErr.Code {
		case sqlStateUniqueViolation:
			return gorm.ErrDuplicatedKey
		case sqlStateForeignKeyViolation:
			return gorm.ErrForeignKeyViolated
		case sqlStateCheckViolation:
			return gorm.ErrCheckConstraintViolated
		case sqlStateUndefinedColumn:
			return gorm.ErrInvalidField
		}
	}

	return err
}

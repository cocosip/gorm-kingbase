package kingbase

import (
	"errors"
	"fmt"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
)

func TestTranslate(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	duplicate := &kdriver.Error{Code: sqlStateUniqueViolation, Message: "duplicate key"}
	if got := dialector.Translate(duplicate); got != gorm.ErrDuplicatedKey {
		t.Fatalf("unique violation translated to %v, want gorm.ErrDuplicatedKey", got)
	}

	foreignKey := &kdriver.Error{Code: sqlStateForeignKeyViolation, Message: "fk"}
	if got := dialector.Translate(foreignKey); got != gorm.ErrForeignKeyViolated {
		t.Fatalf("foreign key violation translated to %v, want gorm.ErrForeignKeyViolated", got)
	}

	check := &kdriver.Error{Code: sqlStateCheckViolation, Message: "check"}
	if got := dialector.Translate(check); got != gorm.ErrCheckConstraintViolated {
		t.Fatalf("check violation translated to %v, want gorm.ErrCheckConstraintViolated", got)
	}

	undefinedColumn := &kdriver.Error{Code: sqlStateUndefinedColumn, Message: "column does not exist"}
	if got := dialector.Translate(undefinedColumn); got != gorm.ErrInvalidField {
		t.Fatalf("undefined column translated to %v, want gorm.ErrInvalidField", got)
	}

	wrapped := fmt.Errorf("create user: %w", duplicate)
	if got := dialector.Translate(wrapped); got != gorm.ErrDuplicatedKey {
		t.Fatalf("wrapped unique violation translated to %v, want gorm.ErrDuplicatedKey", got)
	}

	other := &kdriver.Error{Code: "42P01", Message: "undefined table"}
	if got := dialector.Translate(other); got != other {
		t.Fatalf("unmatched server error was rewritten to %v", got)
	}

	plain := errors.New("boom")
	if got := dialector.Translate(plain); got != plain {
		t.Fatalf("non-driver error was rewritten to %v", got)
	}

	if got := dialector.Translate(nil); got != nil {
		t.Fatalf("Translate(nil) = %v, want nil", got)
	}
}

func TestTranslateNeverRewritesUncertainExecution(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	uncertain := &kdriver.UncertainError{Err: &kdriver.Error{Code: sqlStateUniqueViolation}}
	if got := dialector.Translate(uncertain); got != uncertain {
		t.Fatalf("uncertain execution translated to %v; it must not invite a retry", got)
	}
}

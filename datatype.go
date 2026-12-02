package kingbase

import (
	"gorm.io/gorm/schema"
)

// dataTypes holds the SQL spelling of every logical GORM type for one
// compatibility mode. Each spelling is accepted by the live KingbaseES V9
// deployment in that mode; the accepted forms are recorded in
// docs/compatibility.md.
type dataTypes struct {
	boolean string
	// ints and uints are indexed by Go width in bits: 8, 16, 32 and 64.
	ints  [4]string
	uints [4]string

	floatExact func(precision, scale int) string
	float32    string
	float64    string

	varchar func(size uint) string
	text    string

	timestamp            func(precision int) string
	timestampNoPrecision string

	// bytes maps a binary column; size is the tag size, or 0 for the long form.
	bytes func(size uint) string
}

// DataTypeOf implements gorm.Dialector for the effective compatibility mode. A
// gorm:"type:..." tag always wins: the driver passes explicit SQL type names
// through, and this mapping must not second-guess them.
func (d *Dialector) DataTypeOf(field *schema.Field) string {
	types := d.profile.types

	switch field.DataType {
	case schema.Bool:
		return types.boolean
	case schema.Int:
		if field.AutoIncrement {
			return d.identityType(field)
		}
		return types.ints[widthIndex(field.Size)]
	case schema.Uint:
		if field.AutoIncrement {
			return d.identityType(field)
		}
		return types.uints[widthIndex(field.Size)]
	case schema.Float:
		return d.floatTypeOf(field)
	case schema.String:
		return d.stringTypeOf(field)
	case schema.Time:
		return d.timeTypeOf(field)
	case schema.Bytes:
		return types.bytes(uint(field.Size))
	default:
		return string(field.DataType)
	}
}

// widthIndex maps a Go width in bits to the index of the per-mode type table.
func widthIndex(size int) int {
	switch {
	case size <= 8:
		return 0
	case size <= 16:
		return 1
	case size <= 32:
		return 2
	default:
		return 3
	}
}

// identityType builds the column type of an auto-increment key. The server only
// accepts an integral identity column, and a mode may spell the key differently
// (SQL Server mode uses serial), so the base type and the clause both come from
// the profile.
func (d *Dialector) identityType(field *schema.Field) string {
	return d.profile.identity[widthIndex(field.Size)] + d.profile.identitySuffix
}

func (d *Dialector) floatTypeOf(field *schema.Field) string {
	types := d.profile.types
	if field.Precision > 0 {
		return types.floatExact(field.Precision, field.Scale)
	}
	if field.Size <= 32 {
		return types.float32
	}
	return types.float64
}

// stringTypeOf applies the documented precedence: an explicit size, then
// DefaultStringSize, then the mode's long-text type. There is no universal 191
// limit.
func (d *Dialector) stringTypeOf(field *schema.Field) string {
	types := d.profile.types
	if field.Size > 0 {
		return types.varchar(uint(field.Size))
	}
	if d.Config.DefaultStringSize > 0 {
		return types.varchar(d.Config.DefaultStringSize)
	}
	return types.text
}

func (d *Dialector) timeTypeOf(field *schema.Field) string {
	types := d.profile.types
	if d.Config.DisableDatetimePrecision {
		return types.timestampNoPrecision
	}
	precision := 6
	if d.Config.DefaultDatetimePrecision != nil {
		precision = *d.Config.DefaultDatetimePrecision
	}
	if field.Precision > 0 {
		precision = field.Precision
	}
	return types.timestamp(precision)
}

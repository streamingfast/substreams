package rows

import (
	"errors"
	"fmt"
	"strings"
)

// ErrUnsupportedColumn is returned when a codec cannot encode a column, see [RowEncoder.Supports].
var ErrUnsupportedColumn = errors.New("unsupported column")

// Int64Mode tells how int64 and uint64 columns are written by a [JSONCodec].
type Int64Mode uint8

const (
	// Int64String writes them as JSON strings, which no JavaScript consumer can corrupt. It is the default and what protobuf JSON does.
	Int64String Int64Mode = iota
	// Int64Number writes them as JSON numbers, for consumers that parse integers exactly.
	Int64Number
	// Int64Safe writes a JSON number when the value is within the JavaScript safe integer range (±(2^53-1)) and a string
	// otherwise. The type of a column then depends on the value, which typed consumers dislike: use with care.
	Int64Safe
)

func (m Int64Mode) String() string {
	switch m {
	case Int64String:
		return "string"
	case Int64Number:
		return "number"
	case Int64Safe:
		return "safe"
	default:
		return fmt.Sprintf("Int64Mode(%d)", uint8(m))
	}
}

// ParseInt64Mode parses the output of [Int64Mode.String].
func ParseInt64Mode(s string) (Int64Mode, error) {
	switch strings.ToLower(s) {
	case "string":
		return Int64String, nil
	case "number":
		return Int64Number, nil
	case "safe":
		return Int64Safe, nil
	default:
		return 0, fmt.Errorf("invalid int64 mode %q, expected string, number or safe", s)
	}
}

// FloatMode tells how NaN and ±Infinity, which JSON cannot represent, are written by a [JSONCodec].
type FloatMode uint8

const (
	// FloatSpecialString writes "NaN", "Infinity" and "-Infinity" strings, as protobuf JSON does. It is the default.
	FloatSpecialString FloatMode = iota
	// FloatSpecialNull writes null, which loses which special value it was.
	FloatSpecialNull
	// FloatSpecialError fails the row.
	FloatSpecialError
)

func (m FloatMode) String() string {
	switch m {
	case FloatSpecialString:
		return "string"
	case FloatSpecialNull:
		return "null"
	case FloatSpecialError:
		return "error"
	default:
		return fmt.Sprintf("FloatMode(%d)", uint8(m))
	}
}

// ParseFloatMode parses the output of [FloatMode.String].
func ParseFloatMode(s string) (FloatMode, error) {
	switch strings.ToLower(s) {
	case "string":
		return FloatSpecialString, nil
	case "null":
		return FloatSpecialNull, nil
	case "error":
		return FloatSpecialError, nil
	default:
		return 0, fmt.Errorf("invalid float mode %q, expected string, null or error", s)
	}
}

// EnumMode tells how enum columns are written by a [JSONCodec].
type EnumMode uint8

const (
	// EnumName writes the value name, and the number for a number unknown to the descriptor. It is the default.
	EnumName EnumMode = iota
	// EnumNumber always writes the number.
	EnumNumber
)

func (m EnumMode) String() string {
	switch m {
	case EnumName:
		return "name"
	case EnumNumber:
		return "number"
	default:
		return fmt.Sprintf("EnumMode(%d)", uint8(m))
	}
}

// ParseEnumMode parses the output of [EnumMode.String].
func ParseEnumMode(s string) (EnumMode, error) {
	switch strings.ToLower(s) {
	case "name":
		return EnumName, nil
	case "number":
		return EnumNumber, nil
	default:
		return 0, fmt.Errorf("invalid enum mode %q, expected name or number", s)
	}
}

// DecimalMode tells how the fractional part of a decimal column is written by a [JSONCodec].
type DecimalMode uint8

const (
	// DecimalMinimal strips trailing fractional zeros (and the point when nothing is left), so a value has a single text:
	// "12.3400" is "12.34" and "12.00" is "12". It is the default.
	DecimalMinimal DecimalMode = iota
	// DecimalPadScale pads the fraction to exactly the scale of the column: "12.3" is "12.3000" for a scale of 4. It is what
	// a SQL numeric(p,s) prints.
	DecimalPadScale
)

func (m DecimalMode) String() string {
	switch m {
	case DecimalMinimal:
		return "minimal"
	case DecimalPadScale:
		return "pad-scale"
	default:
		return fmt.Sprintf("DecimalMode(%d)", uint8(m))
	}
}

// ParseDecimalMode parses the output of [DecimalMode.String].
func ParseDecimalMode(s string) (DecimalMode, error) {
	switch strings.ToLower(s) {
	case "minimal":
		return DecimalMinimal, nil
	case "pad-scale":
		return DecimalPadScale, nil
	default:
		return 0, fmt.Errorf("invalid decimal mode %q, expected minimal or pad-scale", s)
	}
}

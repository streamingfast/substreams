package rows

import "errors"

// ErrUnsupportedColumn is returned when a codec cannot encode a column, see [RowEncoder.Supports].
var ErrUnsupportedColumn = errors.New("unsupported column")

//go:generate go-enum -f=$GOFILE --marshal --names

// Int64Mode tells how int64 and uint64 columns are written by a [JSONCodec].
//
//   - string: a JSON string, which no JavaScript consumer can corrupt. It is the default and what protobuf JSON does.
//   - number: a JSON number, for consumers that parse integers exactly.
//   - safe: a JSON number when the value is within the JavaScript safe integer range (±(2^53-1)) and a string otherwise.
//     The type of a column then depends on the value, which typed consumers dislike: use with care.
//
// ENUM(string, number, safe)
type Int64Mode uint8

// FloatMode tells how NaN and ±Infinity, which JSON cannot represent, are written by a [JSONCodec].
//
//   - string: "NaN", "Infinity" and "-Infinity" strings, as protobuf JSON does. It is the default.
//   - null: null, which loses which special value it was.
//   - error: fails the row.
//
// ENUM(string, null, error)
type FloatMode uint8

// EnumMode tells how enum columns are written by a [JSONCodec].
//
//   - name: the value name, and the number for a number unknown to the descriptor. It is the default.
//   - number: always the number.
//
// ENUM(name, number)
type EnumMode uint8

// DecimalMode tells how the fraction of a decimal column is written by a [JSONCodec].
//
//   - minimal: strips trailing fractional zeros (and the point when nothing is left), so a value has a single text: "12.3400" is
//     "12.34" and "12.00" is "12". It is the default.
//   - padScale: pads the fraction to exactly the scale of the column, "12.3" is "12.3000" for a scale of 4, which is what a SQL
//     numeric(p,s) prints.
//
// ENUM(minimal, padScale)
type DecimalMode uint8

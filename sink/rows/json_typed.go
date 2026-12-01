package rows

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/btcsuite/btcutil/base58"
	"google.golang.org/protobuf/reflect/protoreflect"

	sqlbytes "github.com/streamingfast/substreams/sink/sql/bytes"
)

// JSONOptions configures the typed JSON mapping of a [JSONCodec]. The zero value is valid and gives the defaults.
//
// Mapping: bigint and decimal are canonical strings, bytes are strings in the chosen encoding, timestamps are RFC3339Nano strings
// in UTC, enums are names, lists are arrays, a column without a value is null. int64 and uint64 follow [Int64Mode].
// Struct columns are not supported, use [ProtoJSONOptions] for schemas that have some.
type JSONOptions struct {
	// Bytes is the encoding of bytes columns: hex, 0xhex, base64 or base58. The zero value, [sqlbytes.EncodingRaw], stands for
	// the default (base64), raw bytes cannot be written in JSON.
	Bytes sqlbytes.Encoding
	// Int64 is how int64 and uint64 are written, a string by default.
	Int64 Int64Mode
	// Float is how NaN and ±Infinity are written, strings by default.
	Float FloatMode
	// Enum is how enums are written, by name by default.
	Enum EnumMode
	// Decimal is how the fraction of a decimal is written, without trailing zeros by default.
	Decimal DecimalMode
	// OmitAbsent leaves out the members of columns without a value instead of writing null.
	OmitAbsent bool
}

// JSONCodec is the compiled form of [JSONOptions]: validated once, immutable and safe for concurrent use.
type JSONCodec struct {
	opts       JSONOptions
	appendByte func(dst, b []byte) []byte
	names      nameCache
}

// Compile validates the options and returns the codec.
func (o JSONOptions) Compile() (*JSONCodec, error) {
	c := &JSONCodec{opts: o}
	c.names.name = func(column *Column) string { return column.Name }

	switch o.Bytes {
	case sqlbytes.EncodingRaw, sqlbytes.EncodingBase64:
		c.opts.Bytes = sqlbytes.EncodingBase64
		c.appendByte = appendBase64
	case sqlbytes.EncodingHex:
		c.appendByte = appendHexBytes
	case sqlbytes.EncodingHexWith0x:
		c.appendByte = appendHex0xBytes
	case sqlbytes.EncodingBase58:
		c.appendByte = appendBase58
	default:
		return nil, fmt.Errorf("unsupported bytes encoding %s", o.Bytes)
	}

	if o.Int64 > Int64Safe {
		return nil, fmt.Errorf("invalid %s", o.Int64)
	}
	if o.Float > FloatSpecialError {
		return nil, fmt.Errorf("invalid %s", o.Float)
	}
	if o.Enum > EnumNumber {
		return nil, fmt.Errorf("invalid %s", o.Enum)
	}
	if o.Decimal > DecimalPadScale {
		return nil, fmt.Errorf("invalid %s", o.Decimal)
	}

	return c, nil
}

func appendBase64(dst, b []byte) []byte     { return base64.StdEncoding.AppendEncode(dst, b) }
func appendHexBytes(dst, b []byte) []byte   { return hex.AppendEncode(dst, b) }
func appendHex0xBytes(dst, b []byte) []byte { return hex.AppendEncode(append(dst, '0', 'x'), b) }
func appendBase58(dst, b []byte) []byte     { return append(dst, base58.Encode(b)...) }

// Options returns the options the codec was compiled from, with the defaults resolved.
func (c *JSONCodec) Options() JSONOptions { return c.opts }

// Supports implements [RowEncoder].
func (c *JSONCodec) Supports(s *Schema) error {
	for i := range s.Tables {
		table := &s.Tables[i]
		for j := range table.Columns {
			column := &table.Columns[j]
			if column.Type.Kind == KindStruct || (column.Type.Kind == KindList && column.Type.Elem == KindStruct) {
				return fmt.Errorf("%w: %s.%s is a struct, JSON does not support them yet, use the protojson format", ErrUnsupportedColumn, table.Name, column.Name)
			}
		}
	}
	return nil
}

// WriteRow implements [RowEncoder].
func (c *JSONCodec) WriteRow(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, c.appendRow)
}

// WriteKey implements [RowEncoder].
func (c *JSONCodec) WriteKey(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, c.appendKey)
}

// AppendRow implements [RowEncoder].
func (c *JSONCodec) AppendRow(dst []byte, r *Row) ([]byte, error) {
	return appendObject(dst, r, c.appendRow)
}

// MarshalOptions implements [RowEncoder].
func (c *JSONCodec) MarshalOptions() json.Options { return marshalOptions(c.WriteRow) }

func (c *JSONCodec) appendRow(dst []byte, r *Row) ([]byte, error) {
	names, err := c.names.prefixes(r.Table)
	if err != nil {
		return dst, err
	}

	dst = append(dst, '{')
	first := true
	for i := range r.Table.Columns {
		var err error
		if dst, first, err = c.appendColumn(dst, first, r, &r.Table.Columns[i], names[i]); err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

func (c *JSONCodec) appendKey(dst []byte, r *Row) ([]byte, error) {
	names, err := c.names.prefixes(r.Table)
	if err != nil {
		return dst, err
	}

	dst = append(dst, '{')
	first := true
	key := r.Key()
	for i := range key.Len() {
		column := key.Column(i)
		var err error
		if dst, first, err = c.appendColumn(dst, first, r, column, names[column.ID]); err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

func (c *JSONCodec) appendColumn(dst []byte, first bool, r *Row, column *Column, name []byte) ([]byte, bool, error) {
	present := r.Present.Has(column.ID)
	if !present && c.opts.OmitAbsent {
		return dst, first, nil
	}

	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, name...)
	if !present {
		return append(dst, "null"...), false, nil
	}

	dst, err := c.appendValue(dst, r, column, column.Type, r.Values[column.ID])
	if err != nil {
		var validation *ValidationError
		if errors.As(err, &validation) {
			return dst, false, err
		}
		return dst, false, columnError(r, column, err)
	}
	return dst, false, nil
}

func (c *JSONCodec) appendValue(dst []byte, r *Row, column *Column, t LogicalType, v protoreflect.Value) ([]byte, error) {
	switch t.Kind {
	case KindString:
		return jsontext.AppendQuote(dst, v.String())
	case KindBool:
		return strconv.AppendBool(dst, v.Bool()), nil
	case KindInt32:
		return strconv.AppendInt(dst, v.Int(), 10), nil
	case KindUint32:
		return strconv.AppendUint(dst, v.Uint(), 10), nil
	case KindInt64:
		n := v.Int()
		if c.opts.Int64 == Int64Number || (c.opts.Int64 == Int64Safe && n >= -maxSafeInteger && n <= maxSafeInteger) {
			return strconv.AppendInt(dst, n, 10), nil
		}
		return append(strconv.AppendInt(append(dst, '"'), n, 10), '"'), nil
	case KindUint64:
		n := v.Uint()
		if c.opts.Int64 == Int64Number || (c.opts.Int64 == Int64Safe && n <= maxSafeInteger) {
			return strconv.AppendUint(dst, n, 10), nil
		}
		return append(strconv.AppendUint(append(dst, '"'), n, 10), '"'), nil
	case KindFloat32:
		return appendFloat(dst, c.opts.Float, v.Float(), 32)
	case KindFloat64:
		return appendFloat(dst, c.opts.Float, v.Float(), 64)
	case KindBytes:
		return append(c.appendByte(append(dst, '"'), v.Bytes()), '"'), nil
	case KindTimestamp:
		seconds, nanos := timestampParts(v.Message())
		dst, err := appendTimestampRFC3339Nano(append(dst, '"'), seconds, nanos)
		return append(dst, '"'), err
	case KindEnum:
		if c.opts.Enum == EnumName && t.Enum != nil {
			if value := t.Enum.Values().ByNumber(v.Enum()); value != nil {
				return jsontext.AppendQuote(dst, string(value.Name()))
			}
		}
		return strconv.AppendInt(dst, int64(v.Enum()), 10), nil
	case KindBigint:
		text := v.String()
		dst, err := appendCanonicalBigInt(append(dst, '"'), text, t.Signed, t.Bits)
		if err != nil {
			return dst, checkError(r, column, text, err)
		}
		return append(dst, '"'), nil
	case KindDecimal:
		text := v.String()
		dst, err := appendCanonicalDecimal(append(dst, '"'), text, t.Bits, t.Scale, c.opts.Decimal)
		if err != nil {
			return dst, checkError(r, column, text, err)
		}
		return append(dst, '"'), nil
	case KindList:
		dst = append(dst, '[')
		elemType := t.ElemType()
		list := v.List()
		for i := range list.Len() {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			if dst, err = c.appendValue(dst, r, column, elemType, list.Get(i)); err != nil {
				return dst, fmt.Errorf("element %d: %w", i, err)
			}
		}
		return append(dst, ']'), nil
	default:
		return dst, fmt.Errorf("%w: %s kind", ErrUnsupportedColumn, t.Kind)
	}
}

// maxSafeInteger is 2^53-1, the largest integer a JavaScript number holds exactly.
const maxSafeInteger = 1<<53 - 1

// appendFloat appends a JSON number, a float32 with its own shortest representation (0.1 and not 0.10000000149011612).
// NaN and ±Infinity follow mode.
func appendFloat(dst []byte, mode FloatMode, f float64, bits int) ([]byte, error) {
	switch {
	case math.IsNaN(f):
		return appendSpecialFloat(dst, mode, "NaN")
	case math.IsInf(f, 1):
		return appendSpecialFloat(dst, mode, "Infinity")
	case math.IsInf(f, -1):
		return appendSpecialFloat(dst, mode, "-Infinity")
	}
	return jsontext.AppendFloat(dst, f, bits), nil
}

func appendSpecialFloat(dst []byte, mode FloatMode, name string) ([]byte, error) {
	switch mode {
	case FloatSpecialNull:
		return append(dst, "null"...), nil
	case FloatSpecialError:
		return dst, fmt.Errorf("cannot write %s in JSON", name)
	default:
		return append(append(append(dst, '"'), name...), '"'), nil
	}
}

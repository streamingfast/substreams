package rows

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strconv"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ProtoJSONOptions configures a [ProtoJSONCodec]. There is almost nothing to set on purpose: the format is the protobuf JSON
// mapping, so that the object can be parsed back by the protobuf runtime of any language (protojson.Unmarshal into the table
// message), and the `(schema.field)` annotations checked on the parsed message if needed.
type ProtoJSONOptions struct {
	// UseProtoNames names the members after the proto field names instead of their lowerCamel JSON names. Parsers accept both.
	UseProtoNames bool
}

// ProtoJSONCodec writes rows as protobuf JSON: int64 and uint64 are strings, bytes are base64, enums are names, a Timestamp is
// RFC3339 with 0, 3, 6 or 9 fraction digits, NaN and ±Infinity are strings. bigint and decimal columns are plain string
// fields in protobuf, they are written as they are in the message, not canonicalized. A column without a value is omitted.
// Member names are the proto JSON names of the fields, the `(field).name` override does not apply. Struct columns are the nested
// message as protobuf JSON.
//
// It needs [Column.Field], so it cannot encode hand-built tables without descriptors.
type ProtoJSONCodec struct {
	opts      ProtoJSONOptions
	protojson protojson.MarshalOptions
	names     nameCache
}

// Compile returns the codec.
func (o ProtoJSONOptions) Compile() (*ProtoJSONCodec, error) {
	c := &ProtoJSONCodec{
		opts:      o,
		protojson: protojson.MarshalOptions{UseProtoNames: o.UseProtoNames, EmitDefaultValues: true},
	}
	c.names.name = func(column *Column) string {
		if column.Field == nil {
			return column.Name
		}
		if o.UseProtoNames {
			return string(column.Field.Name())
		}
		return column.Field.JSONName()
	}
	return c, nil
}

// Supports implements [RowEncoder].
func (c *ProtoJSONCodec) Supports(s *Schema) error {
	for i := range s.Tables {
		table := &s.Tables[i]
		for j := range table.Columns {
			if table.Columns[j].Field == nil {
				return fmt.Errorf("%w: %s.%s has no field descriptor", ErrUnsupportedColumn, table.Name, table.Columns[j].Name)
			}
		}
	}
	return nil
}

// WriteRow implements [RowEncoder].
func (c *ProtoJSONCodec) WriteRow(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, c.appendRow)
}

// WriteKey implements [RowEncoder].
func (c *ProtoJSONCodec) WriteKey(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, c.appendKey)
}

// AppendRow implements [RowEncoder].
func (c *ProtoJSONCodec) AppendRow(dst []byte, r *Row) ([]byte, error) {
	return appendObject(dst, r, c.appendRow)
}

// MarshalOptions implements [RowEncoder].
func (c *ProtoJSONCodec) MarshalOptions() json.Options { return marshalOptions(c.WriteRow) }

func (c *ProtoJSONCodec) appendRow(dst []byte, r *Row) ([]byte, error) {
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

func (c *ProtoJSONCodec) appendKey(dst []byte, r *Row) ([]byte, error) {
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

func (c *ProtoJSONCodec) appendColumn(dst []byte, first bool, r *Row, column *Column, name []byte) ([]byte, bool, error) {
	if !r.Present.Has(column.ID) {
		return dst, first, nil
	}
	if column.Field == nil {
		return dst, first, columnError(r, column, fmt.Errorf("%w: no field descriptor", ErrUnsupportedColumn))
	}

	if !first {
		dst = append(dst, ',')
	}

	dst = append(dst, name...)

	value := r.Values[column.ID]
	var err error
	if column.Field.IsList() {
		dst, err = c.appendList(dst, column.Field, value.List())
	} else {
		dst, err = c.appendValue(dst, column.Field, value)
	}
	if err != nil {
		return dst, false, columnError(r, column, err)
	}
	return dst, false, nil
}

func (c *ProtoJSONCodec) appendList(dst []byte, fd protoreflect.FieldDescriptor, list protoreflect.List) ([]byte, error) {
	dst = append(dst, '[')
	for i := range list.Len() {
		if i > 0 {
			dst = append(dst, ',')
		}
		var err error
		if dst, err = c.appendValue(dst, fd, list.Get(i)); err != nil {
			return dst, fmt.Errorf("element %d: %w", i, err)
		}
	}
	return append(dst, ']'), nil
}

func (c *ProtoJSONCodec) appendValue(dst []byte, fd protoreflect.FieldDescriptor, v protoreflect.Value) ([]byte, error) {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return jsontext.AppendQuote(dst, v.String())
	case protoreflect.BoolKind:
		return strconv.AppendBool(dst, v.Bool()), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return strconv.AppendInt(dst, v.Int(), 10), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return strconv.AppendUint(dst, v.Uint(), 10), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return append(strconv.AppendInt(append(dst, '"'), v.Int(), 10), '"'), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return append(strconv.AppendUint(append(dst, '"'), v.Uint(), 10), '"'), nil
	case protoreflect.FloatKind:
		return appendFloat(dst, FloatSpecialString, v.Float(), 32)
	case protoreflect.DoubleKind:
		return appendFloat(dst, FloatSpecialString, v.Float(), 64)
	case protoreflect.BytesKind:
		return append(base64.StdEncoding.AppendEncode(append(dst, '"'), v.Bytes()), '"'), nil
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == "google.protobuf.NullValue" {
			return append(dst, "null"...), nil
		}
		if value := fd.Enum().Values().ByNumber(v.Enum()); value != nil {
			return jsontext.AppendQuote(dst, string(value.Name()))
		}
		return strconv.AppendInt(dst, int64(v.Enum()), 10), nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		message := v.Message()
		if fd.Message().FullName() == timestampFullName {
			seconds, nanos := timestampParts(message)
			dst, err := appendTimestampProto(append(dst, '"'), seconds, nanos)
			return append(dst, '"'), err
		}

		// protojson spreads random insignificant whitespace on purpose: compact it, the object stays one valid value.
		sc := getScratch()
		defer putScratch(sc)

		var err error
		if sc.buf, err = c.protojson.MarshalAppend(sc.buf[:0], message.Interface()); err != nil {
			return dst, err
		}
		return jsontext.AppendFormat(dst, sc.buf, jsontext.AllowDuplicateNames(true))
	default:
		return dst, fmt.Errorf("%w: %s kind", ErrUnsupportedColumn, fd.Kind())
	}
}

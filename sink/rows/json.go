package rows

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sync"
)

// RowEncoder writes a [Row] as a JSON object, member by member and straight from [Row.Values]: no intermediate map, no
// boxing. Both [JSONCodec] and [ProtoJSONCodec] are one, so a sink or an event envelope can hold either.
//
// An encoder is immutable and safe for concurrent use. When a method returns an error the output may hold a partial
// object: drop the whole event.
type RowEncoder interface {
	// Supports fails with [ErrUnsupportedColumn] when the schema has a column this encoder cannot write, so a sink can fail at
	// startup instead of on the first row.
	Supports(s *Schema) error
	// WriteRow writes the row as one JSON object {column: value} on enc.
	WriteRow(enc *jsontext.Encoder, r *Row) error
	// WriteKey writes the primary key columns of the row as one JSON object.
	WriteKey(enc *jsontext.Encoder, r *Row) error
	// AppendRow marshals the row as one compact JSON object, appends it to dst and returns the extended slice.
	AppendRow(dst []byte, r *Row) ([]byte, error)
	// MarshalOptions returns the options that make json.Marshal and friends use this encoder for every *Row, in place of the
	// default one of [Row.MarshalJSONTo].
	MarshalOptions() json.Options
}

var (
	_ RowEncoder = (*JSONCodec)(nil)
	_ RowEncoder = (*ProtoJSONCodec)(nil)

	_ json.MarshalerTo = (*Row)(nil)
)

// defaultJSONCodec is the codec behind [Row.MarshalJSONTo], the zero [JSONOptions].
var defaultJSONCodec = sync.OnceValue(func() *JSONCodec {
	codec, err := JSONOptions{}.Compile()
	if err != nil {
		panic(fmt.Errorf("default JSON options are valid: %w", err))
	}
	return codec
})

// MarshalJSONTo implements [json.MarshalerTo] with the default [JSONOptions]. json/v2 has no way to hand custom options to this
// method: use [JSONOptions.Compile] and [RowEncoder.MarshalOptions] (or call [RowEncoder.WriteRow]) to change them.
// There is no MarshalJSON for encoding/json (v1) on purpose, it would only reflect the struct.
func (r *Row) MarshalJSONTo(enc *jsontext.Encoder) error {
	return defaultJSONCodec().WriteRow(enc, r)
}

// scratch is a reusable buffer to format a value before it is handed to the encoder.
type scratch struct{ buf []byte }

var scratchPool = sync.Pool{New: func() any { return &scratch{buf: make([]byte, 0, 256)} }}

func getScratch() *scratch { return scratchPool.Get().(*scratch) }
func putScratch(s *scratch) {
	// A pathological row (a huge bytes column) must not pin its buffer in the pool.
	if cap(s.buf) > maxPooledScratch {
		return
	}
	s.buf = s.buf[:0]
	scratchPool.Put(s)
}

const maxPooledScratch = 64 << 10

// writeObject builds the object with build into a pooled scratch and hands it to enc as one value, which validates it and
// formats it as enc is configured (compact, or indented in a Multiline encoder).
func writeObject(enc *jsontext.Encoder, r *Row, build func(dst []byte, r *Row) ([]byte, error)) error {
	sc := getScratch()
	defer putScratch(sc)

	buf, err := build(sc.buf[:0], r)
	sc.buf = buf
	if err != nil {
		return err
	}
	return enc.WriteValue(sc.buf)
}

// appendObject runs build and gives dst back untouched when it fails.
func appendObject(dst []byte, r *Row, build func(dst []byte, r *Row) ([]byte, error)) ([]byte, error) {
	out, err := build(dst, r)
	if err != nil {
		return dst, err
	}
	return out, nil
}

func marshalOptions(write func(*jsontext.Encoder, *Row) error) json.Options {
	return json.WithMarshalers(json.MarshalToFunc(write))
}

// columnError adds the table and column to an error.
func columnError(r *Row, c *Column, err error) error {
	if r.Table == nil {
		return fmt.Errorf("column %s: %w", c.Name, err)
	}
	return fmt.Errorf("column %s.%s: %w", r.Table.Name, c.Name, err)
}

// checkError makes a ValidationError out of a bigint or decimal check failure.
func checkError(r *Row, c *Column, value string, err error) error {
	out := &ValidationError{Column: c.Name, Value: truncate(value), Reason: err.Error()}
	if r.Table != nil {
		out.Table = r.Table.Name
	}
	if r.Block != nil {
		out.Block = *r.Block
	}
	return out
}

// nameCache holds, per table, the `"name":` member prefix of every column, quoted once. A table is identified by its
// pointer, which is stable for the life of a schema: entries are never evicted, so build a codec per schema lifetime and do not
// encode rows of short-lived hand-made tables through a long-lived codec.
type nameCache struct {
	byTable sync.Map // *Table -> [][]byte
	name    func(*Column) string
}

// prefixes returns the quoted names of the table columns, indexed by [ColumnID].
func (n *nameCache) prefixes(t *Table) ([][]byte, error) {
	if cached, ok := n.byTable.Load(t); ok {
		return cached.([][]byte), nil
	}

	out := make([][]byte, len(t.Columns))
	for i := range t.Columns {
		prefix, err := appendName(nil, n.name(&t.Columns[i]))
		if err != nil {
			return nil, fmt.Errorf("column %s.%s: %w", t.Name, t.Columns[i].Name, err)
		}
		out[i] = prefix
	}

	n.byTable.Store(t, out)
	return out, nil
}

// appendName appends `"name":`.
func appendName(dst []byte, name string) ([]byte, error) {
	dst, err := jsontext.AppendQuote(dst, name)
	return append(dst, ':'), err
}

// columnAppender is the part of a row object that differs between the codecs: one member.
type columnAppender interface {
	// appendColumn appends the member of the column (with a leading comma unless first), name being its quoted `"name":` prefix. It
	// returns the new value of first.
	appendColumn(dst []byte, first bool, r *Row, column *Column, name []byte) ([]byte, bool, error)
}

// objectCodec is what the codecs have in common: the object around the members and the [RowEncoder] methods that only
// depend on it. A codec embeds it and points columns at itself.
type objectCodec struct {
	names   nameCache
	columns columnAppender
}

// WriteRow implements [RowEncoder].
func (o *objectCodec) WriteRow(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, o.appendRow)
}

// WriteKey implements [RowEncoder].
func (o *objectCodec) WriteKey(enc *jsontext.Encoder, r *Row) error {
	return writeObject(enc, r, o.appendKey)
}

// AppendRow implements [RowEncoder].
func (o *objectCodec) AppendRow(dst []byte, r *Row) ([]byte, error) {
	return appendObject(dst, r, o.appendRow)
}

// MarshalOptions implements [RowEncoder].
func (o *objectCodec) MarshalOptions() json.Options { return marshalOptions(o.WriteRow) }

func (o *objectCodec) appendRow(dst []byte, r *Row) ([]byte, error) {
	names, err := o.names.prefixes(r.Table)
	if err != nil {
		return dst, err
	}

	dst = append(dst, '{')
	first := true
	for i := range r.Table.Columns {
		if dst, first, err = o.columns.appendColumn(dst, first, r, &r.Table.Columns[i], names[i]); err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

func (o *objectCodec) appendKey(dst []byte, r *Row) ([]byte, error) {
	names, err := o.names.prefixes(r.Table)
	if err != nil {
		return dst, err
	}

	dst = append(dst, '{')
	first := true
	key := r.Key()
	for i := range key.Len() {
		column := key.Column(i)
		if dst, first, err = o.columns.appendColumn(dst, first, r, column, names[column.ID]); err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

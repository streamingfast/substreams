package rows

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/streamingfast/substreams/sink/sql/tests/relations"
)

func BenchmarkJSONEncode(b *testing.B) {
	messages := scalarTypesTests()
	rows := detachedRows(b, messages)

	jsonCodec, err := JSONOptions{}.Compile()
	require.NoError(b, err)
	protoCodec, err := ProtoJSONOptions{}.Compile()
	require.NoError(b, err)

	// reportPerRow makes the numbers per row, not per 1000 rows.
	run := func(b *testing.B, fn func()) {
		b.ReportAllocs()
		for b.Loop() {
			fn()
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(rows)), "ns/row")
	}

	b.Run("json/AppendRow", func(b *testing.B) {
		buf := make([]byte, 0, 4096)
		run(b, func() {
			for _, row := range rows {
				var err error
				if buf, err = jsonCodec.AppendRow(buf[:0], row); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("json/WriteRow", func(b *testing.B) {
		var out bytes.Buffer
		enc := jsontext.NewEncoder(&out, jsontext.AllowDuplicateNames(true))
		run(b, func() {
			for _, row := range rows {
				out.Reset()
				if err := jsonCodec.WriteRow(enc, row); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("json/Marshal", func(b *testing.B) {
		run(b, func() {
			for _, row := range rows {
				if _, err := json.Marshal(row); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("protojson/AppendRow", func(b *testing.B) {
		buf := make([]byte, 0, 4096)
		run(b, func() {
			for _, row := range rows {
				var err error
				if buf, err = protoCodec.AppendRow(buf[:0], row); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	// Baselines: what the row would cost through the source message.
	b.Run("baseline/protojson.Marshal", func(b *testing.B) {
		run(b, func() {
			for _, m := range messages {
				if _, err := protojson.Marshal(m); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("baseline/map+json.Marshal", func(b *testing.B) {
		run(b, func() {
			for _, row := range rows {
				values := make(map[string]any, len(row.Values))
				for i := range row.Table.Columns {
					column := &row.Table.Columns[i]
					if value, ok := row.Value(column.ID); ok {
						if column.Type.Kind == KindBytes {
							values[column.Name] = base64.StdEncoding.EncodeToString(value.Bytes())
							continue
						}
						values[column.Name] = plain(column.Type, value)
					}
				}
				if _, err := json.Marshal(values); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
}

// scalarTypesTests are 1000 scalar heavy types_tests messages, without the struct columns the typed JSON cannot write.
func scalarTypesTests() []*relations.TypesTest {
	out := make([]*relations.TypesTest, 1000)
	for i := range out {
		m := jsonTypesTest()
		m.Id = uint64(i)
		m.DoubleField, m.RepeatedDoubleField = 1.5, []float64{0.5, 2.5}
		m.Int64Field = int64(i)
		m.StringField = "hello"
		m.Str_2Int128, m.Str_2Int256, m.Str_2Uint256 = "123456789012345678901234567890", "-42", "123456789012345678901234567890"
		m.Str_2Decimal128 = "12.3456"
		out[i] = m
	}
	return out
}

// detachedRows returns the types_tests rows of the messages, detached so the benchmark times the encoding only.
func detachedRows(b *testing.B, messages []*relations.TypesTest) []*Row {
	b.Helper()

	out := &relations.Output{}
	for _, m := range messages {
		out.Entities = append(out.Entities, &relations.Entity{Entity: &relations.Entity_TypesTest{TypesTest: m}})
	}
	payload, err := proto.Marshal(out)
	require.NoError(b, err)

	dynamic := dynamicpb.NewMessage(relationsDescriptor())
	require.NoError(b, proto.Unmarshal(payload, dynamic))

	p, err := NewSchemaRowProducer(relationsDescriptor())
	require.NoError(b, err)

	var rows []*Row
	for row, err := range p.Rows(testBlock, protoreflect.Message(dynamic)) {
		require.NoError(b, err)
		rows = append(rows, row.Detach())
	}
	return rows
}

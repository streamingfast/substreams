package rows

import (
	"encoding/json/jsontext"
	"flag"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/streamingfast/substreams/sink/rows/bytesenc"
	"github.com/streamingfast/substreams/sink/sql/tests/relations"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const maxUint256 = "115792089237316195423570985008687907853269984665640564039457584007913129639935"

func TestJSON_Golden(t *testing.T) {
	cases := []struct {
		name  string
		codec RowEncoder
		in    *relations.TypesTest
	}{
		{"default", compile(t, JSONOptions{}), fullTypesTest()},
		{"hex_number_pad_enumnumber_omit", compile(t, JSONOptions{
			Bytes: bytesenc.EncodingHexWith0x, Int64: Int64ModeNumber, Decimal: DecimalModePadScale, Enum: EnumModeNumber, OmitAbsent: true,
		}), fullTypesTest()},
		{"base58_safe", compile(t, JSONOptions{Bytes: bytesenc.EncodingBase58, Int64: Int64ModeSafe}), fullTypesTest()},
		{"hex_float_null", compile(t, JSONOptions{Bytes: bytesenc.EncodingHex, Float: FloatModeNull}), func() *relations.TypesTest {
			m := fullTypesTest()
			m.DoubleField, m.FloatField = math.NaN(), float32(math.Inf(-1))
			return m
		}()},
		{"protojson", compileProto(t, ProtoJSONOptions{}), fullTypesTest()},
		{"protojson_proto_names", compileProto(t, ProtoJSONOptions{UseProtoNames: true}), fullTypesTest()},
		{"empty", compile(t, JSONOptions{}), &relations.TypesTest{}},
		{"empty_protojson", compileProto(t, ProtoJSONOptions{}), &relations.TypesTest{}},
	}

	for _, c := range cases {
		for _, f := range factories() {
			t.Run(c.name+"/"+f.name, func(t *testing.T) {
				got := encodeTable(t, c.codec, f.make(t, typesOutput(c.in)), "types_tests")
				require.Len(t, got, 1)
				golden(t, c.name, got[0])
			})
		}
	}
}

// fullTypesTest sets every column of the types_tests table that the typed JSON can write (no struct).
func fullTypesTest() *relations.TypesTest {
	return &relations.TypesTest{
		Id:                    18446744073709551615,
		DoubleField:           -1.5e300,
		FloatField:            0.1,
		Int32Field:            -5,
		Int64Field:            -9007199254740993,
		Uint32Field:           4294967295,
		Uint64Field:           9007199254740991,
		Sint32Field:           -2147483648,
		Sint64Field:           9007199254740992,
		Fixed32Field:          7,
		Fixed64Field:          8,
		Sfixed32Field:         -9,
		Sfixed64Field:         -10,
		BoolField:             true,
		StringField:           "héllo \"q\" <a&b>\n ",
		BytesField:            []byte{0xde, 0xad, 0xbe, 0xef, 0x00},
		OptionalStringSet:     ptr("set"),
		OptionalInt32FieldSet: ptr(int32(0)),
		TimestampField:        timestamppb.New(time.Unix(1700000000, 123000000)),
		RepeatedInt32Field:    []int32{1, -2},
		RepeatedInt64Field:    []int64{1, 1 << 60},
		RepeatedUint64Field:   []uint64{0, 1 << 63},
		RepeatedDoubleField:   []float64{0.5, math.Inf(1)},
		RepeatedFloatField:    []float32{0.1, 3},
		RepeatedBoolField:     []bool{true, false},
		RepeatedStringField:   []string{"a", ""},
		Str_2Int128:           "-000123",
		Str_2Uint128:          "",
		Str_2Int256:           "-0",
		Str_2Uint256:          maxUint256,
		Str_2Decimal128:       "-0012.3400",
		Str_2Decimal256:       "0.5000",
		OptionalStr_2Uint256:  ptr("007"),
	}
}

func typesOutput(m *relations.TypesTest) *relations.Output {
	return &relations.Output{Entities: []*relations.Entity{{Entity: &relations.Entity_TypesTest{TypesTest: m}}}}
}

// encodeTable runs the producer over the message and encodes every row of the table with enc.
func encodeTable(t *testing.T, enc RowEncoder, msg protoreflect.Message, table string) []string {
	t.Helper()

	p := newRelationsProducer(t)
	var out []string
	for row, err := range p.Rows(testBlock, msg) {
		require.NoError(t, err)
		if row.Table.Name != table {
			continue
		}

		appended, err := enc.AppendRow(nil, row)
		require.NoError(t, err)
		out = append(out, string(appended))
	}
	return out
}

func compile(t *testing.T, o JSONOptions) *JSONCodec {
	t.Helper()
	c, err := o.Compile()
	require.NoError(t, err)
	return c
}

func compileProto(t *testing.T, o ProtoJSONOptions) *ProtoJSONCodec {
	t.Helper()
	c, err := o.Compile()
	require.NoError(t, err)
	return c
}

func golden(t *testing.T, name string, got string) {
	t.Helper()

	pretty := jsontext.Value(got)
	require.NoError(t, pretty.Indent(jsontext.WithIndent("  ")))

	path := filepath.Join("testdata", "json", name+".golden.json")
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, append(pretty, '\n'), 0o644))
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err, "run with -update to create the golden file")
	assert.Equal(t, string(want), string(pretty)+"\n")
}

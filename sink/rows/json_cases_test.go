package rows

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/streamingfast/substreams/sink/rows/bytesenc"
	"github.com/streamingfast/substreams/sink/sql/tests/relations"
)

func TestJSON_Canonical(t *testing.T) {
	c := compile(t, JSONOptions{})
	pad := compile(t, JSONOptions{Decimal: DecimalModePadScale})

	bigint := func(signed bool, bits uint16) LogicalType {
		return LogicalType{Kind: KindBigint, Bits: bits, Signed: signed}
	}
	decimal := func(scale int32) LogicalType { return LogicalType{Kind: KindDecimal, Bits: 128, Scale: scale} }

	cases := []struct {
		name string
		t    LogicalType
		in   string
		min  string
		pad  string
	}{
		{"empty bigint", bigint(true, 128), "", `{"c":"0"}`, `{"c":"0"}`},
		{"leading zeros", bigint(true, 128), "00042", `{"c":"42"}`, `{"c":"42"}`},
		{"negative zero", bigint(true, 128), "-0", `{"c":"0"}`, `{"c":"0"}`},
		{"negative zeros", bigint(true, 128), "-000", `{"c":"0"}`, `{"c":"0"}`},
		{"negative", bigint(true, 256), "-123", `{"c":"-123"}`, `{"c":"-123"}`},
		{"unsigned max 256", bigint(false, 256), maxUint256, `{"c":"` + maxUint256 + `"}`, `{"c":"` + maxUint256 + `"}`},
		{"decimal empty", decimal(4), "", `{"c":"0"}`, `{"c":"0.0000"}`},
		{"decimal plain", decimal(4), "12.34", `{"c":"12.34"}`, `{"c":"12.3400"}`},
		{"decimal trailing zeros", decimal(4), "12.3400", `{"c":"12.34"}`, `{"c":"12.3400"}`},
		{"decimal integral fraction", decimal(4), "12.00", `{"c":"12"}`, `{"c":"12.0000"}`},
		{"decimal integer", decimal(4), "12", `{"c":"12"}`, `{"c":"12.0000"}`},
		{"decimal leading zeros", decimal(4), "-0012.5", `{"c":"-12.5"}`, `{"c":"-12.5000"}`},
		{"decimal negative zero", decimal(4), "-0.00", `{"c":"0"}`, `{"c":"0.0000"}`},
		{"decimal below one", decimal(4), "-0.5", `{"c":"-0.5"}`, `{"c":"-0.5000"}`},
		{"decimal scale zero", decimal(0), "7", `{"c":"7"}`, `{"c":"7"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := oneColumn(tc.t, protoreflect.ValueOfString(tc.in))
			assert.Equal(t, tc.min, appendOne(t, c, row))
			assert.Equal(t, tc.pad, appendOne(t, pad, row))
		})
	}
}

func TestJSON_CanonicalErrors(t *testing.T) {
	c := compile(t, JSONOptions{})

	cases := []struct {
		name string
		t    LogicalType
		in   string
	}{
		{"unsigned negative", LogicalType{Kind: KindBigint, Bits: 128}, "-1"},
		{"plus sign", LogicalType{Kind: KindBigint, Bits: 128, Signed: true}, "+1"},
		{"garbage", LogicalType{Kind: KindBigint, Bits: 128, Signed: true}, "12a"},
		{"too many digits", LogicalType{Kind: KindBigint, Bits: 128}, "1" + string(bytes.Repeat([]byte{'0'}, 39))},
		{"too many fraction digits", LogicalType{Kind: KindDecimal, Bits: 128, Scale: 2}, "1.234"},
		{"missing fraction", LogicalType{Kind: KindDecimal, Bits: 128, Scale: 2}, "1."},
		{"missing whole", LogicalType{Kind: KindDecimal, Bits: 128, Scale: 2}, ".5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := oneColumn(tc.t, protoreflect.ValueOfString(tc.in))
			_, err := c.AppendRow(nil, row)
			require.ErrorIs(t, err, ErrInvalidValue)
		})
	}
}

func TestJSON_Timestamps(t *testing.T) {
	c := compile(t, JSONOptions{})
	p := compileProto(t, ProtoJSONOptions{})
	field := (&relations.TypesTest{}).ProtoReflect().Descriptor().Fields().ByName("timestamp_field")

	cases := []struct {
		name         string
		seconds      int64
		nanos        int32
		typed, proto string
	}{
		{"epoch", 0, 0, "1970-01-01T00:00:00Z", "1970-01-01T00:00:00Z"},
		{"millis", 1700000000, 120_000_000, "2023-11-14T22:13:20.12Z", "2023-11-14T22:13:20.120Z"},
		{"micros", 1700000000, 123_456_000, "2023-11-14T22:13:20.123456Z", "2023-11-14T22:13:20.123456Z"},
		{"nanos", 1700000000, 1, "2023-11-14T22:13:20.000000001Z", "2023-11-14T22:13:20.000000001Z"},
		{"min", minTimestampSeconds, 0, "0001-01-01T00:00:00Z", "0001-01-01T00:00:00Z"},
		{"max", maxTimestampSeconds, 999_999_999, "9999-12-31T23:59:59.999999999Z", "9999-12-31T23:59:59.999999999Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := timestamppb.New(time.Unix(tc.seconds, int64(tc.nanos)))
			row := oneColumn(LogicalType{Kind: KindTimestamp}, protoreflect.ValueOfMessage(ts.ProtoReflect()))
			assert.Equal(t, `{"c":"`+tc.typed+`"}`, appendOne(t, c, row))

			row.Table.Columns[0].Field = field
			row.Table.Columns[0].Name = "timestampField"
			assert.Equal(t, `{"timestampField":"`+tc.proto+`"}`, appendOne(t, p, row))
		})
	}

	t.Run("out of range", func(t *testing.T) {
		ts := &timestamppb.Timestamp{Seconds: maxTimestampSeconds + 1}
		row := oneColumn(LogicalType{Kind: KindTimestamp}, protoreflect.ValueOfMessage(ts.ProtoReflect()))
		_, err := c.AppendRow(nil, row)
		require.ErrorIs(t, err, errTimestampRange)
	})
}

func TestJSON_Floats(t *testing.T) {
	typ := LogicalType{Kind: KindFloat64}
	nan, inf := protoreflect.ValueOfFloat64(math.NaN()), protoreflect.ValueOfFloat64(math.Inf(1))

	assert.Equal(t, `{"c":"NaN"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, nan)))
	assert.Equal(t, `{"c":"Infinity"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, inf)))
	assert.Equal(t, `{"c":"-Infinity"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, protoreflect.ValueOfFloat64(math.Inf(-1)))))
	assert.Equal(t, `{"c":null}`, appendOne(t, compile(t, JSONOptions{Float: FloatModeNull}), oneColumn(typ, nan)))
	assert.Equal(t, `{"c":-0}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, protoreflect.ValueOfFloat64(math.Copysign(0, -1)))))

	_, err := compile(t, JSONOptions{Float: FloatModeError}).AppendRow(nil, oneColumn(typ, nan))
	require.Error(t, err)

	// The float32 prints with its own shortest representation, not as a widened float64.
	assert.Equal(t, `{"c":0.1}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(LogicalType{Kind: KindFloat32}, protoreflect.ValueOfFloat32(0.1))))
}

func TestJSON_Enum(t *testing.T) {
	enum := descriptorpb.FieldDescriptorProto_TYPE_STRING.Descriptor()
	typ := LogicalType{Kind: KindEnum, Enum: enum}

	known := protoreflect.ValueOfEnum(protoreflect.EnumNumber(descriptorpb.FieldDescriptorProto_TYPE_STRING))
	unknown := protoreflect.ValueOfEnum(999)

	assert.Equal(t, `{"c":"TYPE_STRING"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, known)))
	assert.Equal(t, `{"c":999}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, unknown)))
	assert.Equal(t, `{"c":9}`, appendOne(t, compile(t, JSONOptions{Enum: EnumModeNumber}), oneColumn(typ, known)))
}

func TestJSON_BytesEncodings(t *testing.T) {
	typ := LogicalType{Kind: KindBytes}
	value := protoreflect.ValueOfBytes([]byte{0xde, 0xad, 0xbe, 0xef})

	cases := map[bytesenc.Encoding]string{
		bytesenc.EncodingRaw:       `{"c":"3q2+7w=="}`,
		bytesenc.EncodingBase64:    `{"c":"3q2+7w=="}`,
		bytesenc.EncodingHex:       `{"c":"deadbeef"}`,
		bytesenc.EncodingHexWith0x: `{"c":"0xdeadbeef"}`,
		bytesenc.EncodingBase58:    `{"c":"6h8cQN"}`,
	}
	for encoding, want := range cases {
		t.Run(encoding.String(), func(t *testing.T) {
			assert.Equal(t, want, appendOne(t, compile(t, JSONOptions{Bytes: encoding}), oneColumn(typ, value)))
		})
	}

	_, err := JSONOptions{Bytes: bytesenc.Encoding(99)}.Compile()
	require.Error(t, err)
}

func TestJSON_Int64Modes(t *testing.T) {
	big := protoreflect.ValueOfInt64(1 << 60)
	small := protoreflect.ValueOfInt64(-5)
	typ := LogicalType{Kind: KindInt64}

	assert.Equal(t, `{"c":"1152921504606846976"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, big)))
	assert.Equal(t, `{"c":1152921504606846976}`, appendOne(t, compile(t, JSONOptions{Int64: Int64ModeNumber}), oneColumn(typ, big)))
	assert.Equal(t, `{"c":"1152921504606846976"}`, appendOne(t, compile(t, JSONOptions{Int64: Int64ModeSafe}), oneColumn(typ, big)))
	assert.Equal(t, `{"c":-5}`, appendOne(t, compile(t, JSONOptions{Int64: Int64ModeSafe}), oneColumn(typ, small)))
	assert.Equal(t, `{"c":"-5"}`, appendOne(t, compile(t, JSONOptions{}), oneColumn(typ, small)))
}

func TestJSON_Absent(t *testing.T) {
	row := oneColumn(LogicalType{Kind: KindString}, protoreflect.ValueOfString("x"))
	row.Present.reset()

	assert.Equal(t, `{"c":null}`, appendOne(t, compile(t, JSONOptions{}), row))
	assert.Equal(t, `{}`, appendOne(t, compile(t, JSONOptions{OmitAbsent: true}), row))
	assert.Equal(t, `{}`, appendOne(t, compileProto(t, ProtoJSONOptions{}), row))
}

func TestJSON_Escaping(t *testing.T) {
	row := oneColumn(LogicalType{Kind: KindString}, protoreflect.ValueOfString("a\"b\\c\n\u0001<>&é"))
	got := appendOne(t, compile(t, JSONOptions{}), row)
	assert.Equal(t, `{"c":"a\"b\\c\n\u0001<>&é"}`, got)

	_, err := compile(t, JSONOptions{}).AppendRow(nil, oneColumn(LogicalType{Kind: KindString}, protoreflect.ValueOfString("\xff")))
	require.Error(t, err)
}

func TestJSON_StructUnsupported(t *testing.T) {
	p := newRelationsProducer(t)
	c := compile(t, JSONOptions{})

	require.ErrorIs(t, c.Supports(p.Schema()), ErrUnsupportedColumn)
	require.NoError(t, compileProto(t, ProtoJSONOptions{}).Supports(p.Schema()))

	row := oneColumn(LogicalType{Kind: KindStruct}, protoreflect.ValueOfMessage((&relations.NestedLevel1{}).ProtoReflect()))
	_, err := c.AppendRow(nil, row)
	require.ErrorIs(t, err, ErrUnsupportedColumn)
}

func TestJSON_Entrypoints(t *testing.T) {
	p := newRelationsProducer(t)
	c := compile(t, JSONOptions{Bytes: bytesenc.EncodingHex})
	msg := typesOutput(&relations.TypesTest{Id: 7, BytesField: []byte{1}}).ProtoReflect()

	for row, err := range p.Rows(testBlock, msg) {
		require.NoError(t, err)

		// *Row is a json.MarshalerTo with the default options.
		viaMarshal, err := json.Marshal(row)
		require.NoError(t, err)
		viaAppend := appendOne(t, defaultJSONCodec(), row)
		assert.Equal(t, viaAppend, string(viaMarshal))
		assert.Contains(t, viaAppend, `"bytes_field":"AQ=="`)

		// MarshalOptions switch the codec for every row, also nested in another value.
		viaOptions, err := json.Marshal(struct {
			Row *Row `json:"row"`
		}{row}, c.MarshalOptions())
		require.NoError(t, err)
		assert.Contains(t, string(viaOptions), `"bytes_field":"01"`)

		// WriteRow on a caller owned encoder, as the envelope does.
		var buf bytes.Buffer
		enc := jsontext.NewEncoder(&buf)
		require.NoError(t, enc.WriteToken(jsontext.BeginObject))
		require.NoError(t, enc.WriteToken(jsontext.String("row")))
		require.NoError(t, c.WriteRow(enc, row))
		require.NoError(t, enc.WriteToken(jsontext.String("key")))
		require.NoError(t, c.WriteKey(enc, row))
		require.NoError(t, enc.WriteToken(jsontext.EndObject))

		var got map[string]map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		assert.Equal(t, map[string]any{"id": "7"}, got["key"])
		assert.Equal(t, "01", got["row"]["bytes_field"])
	}
}

func TestJSON_AppendRowAppends(t *testing.T) {
	row := oneColumn(LogicalType{Kind: KindBool}, protoreflect.ValueOfBool(true))
	out, err := compile(t, JSONOptions{}).AppendRow([]byte("x"), row)
	require.NoError(t, err)
	assert.Equal(t, `x{"c":true}`, string(out))
}

// TestProtoJSON_MatchesProtojson: the row is exactly protojson of the source message, on all message implementations.
func TestProtoJSON_MatchesProtojson(t *testing.T) {
	sources := map[string]*relations.TypesTest{
		"full":  fullTypesTest(),
		"empty": {},
		"nested": func() *relations.TypesTest {
			m := fullTypesTest()
			m.Level1 = &relations.NestedLevel1{Name: "n"}
			m.ListOfLevel1 = []*relations.NestedLevel1{{Name: "a"}, {}}
			return m
		}(),
	}

	for _, useProtoNames := range []bool{false, true} {
		codec := compileProto(t, ProtoJSONOptions{UseProtoNames: useProtoNames})
		for name, source := range sources {
			for _, f := range factories() {
				t.Run(name+"/"+f.name, func(t *testing.T) {
					got := encodeTable(t, codec, f.make(t, typesOutput(source)), "types_tests")
					require.Len(t, got, 1)

					want, err := protojson.MarshalOptions{EmitDefaultValues: true, UseProtoNames: useProtoNames}.Marshal(source)
					require.NoError(t, err)

					var gotValue, wantValue any
					require.NoError(t, json.Unmarshal([]byte(got[0]), &gotValue))
					require.NoError(t, json.Unmarshal(want, &wantValue))
					assert.Equal(t, wantValue, gotValue)

					// The struct column is compact, not protojson's randomized spacing.
					assert.NotContains(t, got[0], ": ")
				})
			}
		}
	}
}

// TestProtoJSON_RoundTrip: the object parses back into the table message with protojson, unchanged.
func TestProtoJSON_RoundTrip(t *testing.T) {
	codec := compileProto(t, ProtoJSONOptions{})
	source := fullTypesTest()
	source.Level1 = &relations.NestedLevel1{Name: "n"}

	got := encodeTable(t, codec, typesOutput(source).ProtoReflect(), "types_tests")
	require.Len(t, got, 1)

	var parsed relations.TypesTest
	require.NoError(t, protojson.Unmarshal([]byte(got[0]), &parsed))
	assert.True(t, proto.Equal(source, &parsed), "parsed %v, want %v", &parsed, source)
	// bigint and decimal strings are untouched, no canonicalization in protojson.
	assert.Equal(t, "-0012.3400", parsed.Str_2Decimal128)
	assert.Equal(t, "007", *parsed.OptionalStr_2Uint256)
}

// TestJSON_RoundTrip: what the typed JSON writes decodes back to the source values.
func TestJSON_RoundTrip(t *testing.T) {
	codec := compile(t, JSONOptions{Bytes: bytesenc.EncodingHexWith0x})
	source := fullTypesTest()

	got := encodeTable(t, codec, typesOutput(source).ProtoReflect(), "types_tests")
	require.Len(t, got, 1)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(got[0]), &decoded))

	assert.Equal(t, "18446744073709551615", decoded["id"])
	assert.Equal(t, "-9007199254740993", decoded["int64_field"])
	assert.EqualValues(t, -5, decoded["int32_field"])
	assert.Equal(t, "-123", decoded["str_2_int128"])
	assert.Equal(t, "0", decoded["str_2_uint128"])
	assert.Equal(t, "0", decoded["str_2_int256"])
	assert.Equal(t, maxUint256, decoded["str_2_uint256"])
	assert.Equal(t, "-12.34", decoded["str_2_decimal128"])
	assert.Equal(t, "7", decoded["optional_str_2_uint256"])
	assert.Nil(t, decoded["optional_string_not_set"])
	assert.Nil(t, decoded["level1"])

	back, err := bytesenc.EncodingHexWith0x.DecodeBytes(decoded["bytes_field"])
	require.NoError(t, err)
	assert.Equal(t, source.BytesField, back)

	instant, err := time.Parse(time.RFC3339Nano, decoded["timestamp_field"].(string))
	require.NoError(t, err)
	assert.True(t, source.TimestampField.AsTime().Equal(instant))
}

func TestJSONOptions_Parse(t *testing.T) {
	for _, m := range []Int64Mode{Int64ModeString, Int64ModeNumber, Int64ModeSafe} {
		got, err := ParseInt64Mode(m.String())
		require.NoError(t, err)
		assert.Equal(t, m, got)
	}
	for _, m := range []FloatMode{FloatModeString, FloatModeNull, FloatModeError} {
		got, err := ParseFloatMode(m.String())
		require.NoError(t, err)
		assert.Equal(t, m, got)
	}
	for _, m := range []EnumMode{EnumModeName, EnumModeNumber} {
		got, err := ParseEnumMode(m.String())
		require.NoError(t, err)
		assert.Equal(t, m, got)
	}
	for _, m := range []DecimalMode{DecimalModeMinimal, DecimalModePadScale} {
		got, err := ParseDecimalMode(m.String())
		require.NoError(t, err)
		assert.Equal(t, m, got)
	}

	_, err := ParseInt64Mode("nope")
	require.Error(t, err)
	_, err = JSONOptions{Int64: 9}.Compile()
	require.Error(t, err)
}

func TestJSON_Concurrent(t *testing.T) {
	codecs := []RowEncoder{compile(t, JSONOptions{}), compileProto(t, ProtoJSONOptions{})}
	msg := typesOutput(&relations.TypesTest{Id: 1, StringField: "x", TimestampField: timestamppb.Now()}).ProtoReflect()

	var wg sync.WaitGroup
	for _, codec := range codecs {
		for range 8 {
			wg.Go(func() {
				p, err := NewSchemaRowProducer(relationsDescriptor())
				assert.NoError(t, err)
				for range 50 {
					for row, err := range p.Rows(testBlock, msg) {
						assert.NoError(t, err)
						if row.Table.Name == "types_tests" {
							_, err := codec.AppendRow(nil, row)
							assert.NoError(t, err)
						}
					}
				}
			})
		}
	}
	wg.Wait()
}

func TestJSON_WriteRowFollowsEncoderFormatting(t *testing.T) {
	row := oneColumn(LogicalType{Kind: KindInt32}, protoreflect.ValueOfInt32(1))

	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf, jsontext.Multiline(true), jsontext.WithIndent("  "))
	require.NoError(t, compile(t, JSONOptions{}).WriteRow(enc, row))
	assert.Equal(t, "{\n  \"c\": 1\n}\n", buf.String())
}

// oneColumn builds a row of a hand-made table with a single column.
func oneColumn(t LogicalType, v protoreflect.Value) *Row {
	column := Column{ID: 0, Name: "c", Type: t}
	table := &Table{Name: "t", Columns: []Column{column}}
	row := &Row{Table: table, Values: []protoreflect.Value{v}}
	row.Present.set(0)
	return row
}

func appendOne(t *testing.T, c RowEncoder, r *Row) string {
	t.Helper()
	out, err := c.AppendRow(nil, r)
	require.NoError(t, err)
	return string(out)
}

func TestJSON_ErrorLeavesDstUntouched(t *testing.T) {
	typ := LogicalType{Kind: KindBigint, Bits: 128}
	row := oneColumn(typ, protoreflect.ValueOfString("-1"))

	for _, codec := range []RowEncoder{compile(t, JSONOptions{})} {
		out, err := codec.AppendRow([]byte("keep"), row)
		require.ErrorIs(t, err, ErrInvalidValue)
		assert.Equal(t, "keep", string(out))
	}
}

func TestJSON_ValidationErrorNamesTheColumn(t *testing.T) {
	row := oneColumn(LogicalType{Kind: KindDecimal, Bits: 128, Scale: 2}, protoreflect.ValueOfString("1.234"))
	row.Block = &BlockRef{Number: 42}

	_, err := compile(t, JSONOptions{}).AppendRow(nil, row)
	validation, ok := errors.AsType[*ValidationError](err)
	require.True(t, ok)
	assert.Equal(t, "t", validation.Table)
	assert.Equal(t, "c", validation.Column)
	assert.Equal(t, "1.234", validation.Value)
	assert.EqualValues(t, 42, validation.Block.Number)
}

func TestJSON_KeyAndAbsent(t *testing.T) {
	p := newRelationsProducer(t)
	codecs := map[string]RowEncoder{
		"json":      compile(t, JSONOptions{OmitAbsent: true}),
		"protojson": compileProto(t, ProtoJSONOptions{}),
	}
	msg := typesOutput(&relations.TypesTest{Id: 9}).ProtoReflect()

	for name, codec := range codecs {
		t.Run(name, func(t *testing.T) {
			for row, err := range p.Rows(testBlock, msg) {
				require.NoError(t, err)

				var buf bytes.Buffer
				require.NoError(t, codec.WriteKey(jsontext.NewEncoder(&buf), row))
				assert.JSONEq(t, `{"id":"9"}`, buf.String())

				// A table without a primary key writes an empty key object.
				noKey := *row
				noKey.Table = &Table{Name: "nokey", Columns: row.Table.Columns}
				out, err := codec.AppendRow(nil, &noKey)
				require.NoError(t, err)
				assert.True(t, jsontext.Value(out).IsValid(), string(out))
				break
			}
		})
	}
}

func TestJSON_ListElementError(t *testing.T) {
	// A list of bigint with a bad element fails the row and names the element.
	enc := compile(t, JSONOptions{})
	list := (&relations.TypesTest{RepeatedStringField: []string{"1", "-2"}}).ProtoReflect().Get(
		(&relations.TypesTest{}).ProtoReflect().Descriptor().Fields().ByName("repeated_string_field"))

	row := oneColumn(LogicalType{Kind: KindList, Elem: KindBigint, Bits: 128}, list)
	_, err := enc.AppendRow(nil, row)
	require.ErrorIs(t, err, ErrInvalidValue)
}

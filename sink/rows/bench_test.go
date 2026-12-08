package rows

import (
	"fmt"
	"testing"
	"time"

	"buf.build/go/hyperpb"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbsql "github.com/streamingfast/substreams/sink/sql/db_proto/sql"
	dbschema "github.com/streamingfast/substreams/sink/sql/db_proto/sql/schema"
	"github.com/streamingfast/substreams/sink/sql/tests/relations"
)

// wideOutput: 1000 types_tests rows, scalar heavy.
func wideOutput() *relations.Output {
	out := &relations.Output{}
	for i := range 1000 {
		out.Entities = append(out.Entities, &relations.Entity{Entity: &relations.Entity_TypesTest{TypesTest: &relations.TypesTest{
			Id: uint64(i), DoubleField: 1.5, Int32Field: int32(i), StringField: "hello", BytesField: []byte{1, 2, 3},
			OptionalStringSet: ptr("x"), RepeatedInt32Field: []int32{1, 2, 3}, Str_2Uint256: "123456789012345678901234567890",
			Str_2Decimal128: "12.3456", Level1: &relations.NestedLevel1{Name: "n"},
		}}})
	}
	return out
}

// treeOutput: 100 orders with 100 items each (10k child rows).
func treeOutput() *relations.Output {
	out := &relations.Output{}
	for i := range 100 {
		order := &relations.Order{OrderId: fmt.Sprintf("o%d", i), CustomerRefId: "c", Extension: &relations.OrderExtension{Description: "d"}}
		for j := range 100 {
			order.Items = append(order.Items, &relations.OrderItem{ItemId: fmt.Sprintf("i%d", j), Quantity: int64(j)})
		}
		out.Entities = append(out.Entities, &relations.Entity{Entity: &relations.Entity_Order{Order: order}})
	}
	return out
}

// fullOutput: n types_tests rows with every scalar, every inline list, bigint/decimal columns, an optional set,
// a timestamp and nested messages populated.
func fullOutput(n int) *relations.Output {
	out := &relations.Output{}
	for i := range n {
		out.Entities = append(out.Entities, &relations.Entity{Entity: &relations.Entity_TypesTest{TypesTest: fullTypesTest(i)}})
	}
	return out
}

func fullTypesTest(i int) *relations.TypesTest {
	return &relations.TypesTest{
		Id: uint64(i + 1000), DoubleField: 1.5, FloatField: 2.5, Int32Field: int32(i + 1), Int64Field: int64(i + 1), Uint32Field: uint32(i + 1), Uint64Field: uint64(i + 1),
		Sint32Field: -int32(i + 1), Sint64Field: -int64(i + 1), Fixed32Field: 7, Fixed64Field: 8, Sfixed32Field: -9, Sfixed64Field: -10, BoolField: true,
		StringField: "hello world", BytesField: []byte{1, 2, 3, 4}, OptionalStringSet: ptr("x"), OptionalInt32FieldSet: ptr(int32(5)),
		TimestampField:     timestamppb.New(time.Unix(1700000000+int64(i), 0)),
		RepeatedInt32Field: []int32{1, 2, 3}, RepeatedInt64Field: []int64{1, 2, 3}, RepeatedUint32Field: []uint32{1, 2, 3}, RepeatedUint64Field: []uint64{1, 2, 3},
		RepeatedSint32Field: []int32{-1, 2}, RepeatedSint64Field: []int64{-1, 2}, RepeatedFixed32Field: []uint32{1}, RepeatedFixed64Field: []uint64{1},
		RepeatedSfixed32Field: []int32{1}, RepeatedSfixed64Field: []int64{1}, RepeatedDoubleField: []float64{1.5, 2.5}, RepeatedFloatField: []float32{1.5},
		RepeatedBoolField: []bool{true, false}, RepeatedStringField: []string{"a", "bb", "ccc"},
		Str_2Int128: "-170141183460469231731687303715884105728", Str_2Uint128: "340282366920938463463374607431768211455",
		Str_2Int256: "-57896044618658097711785492504343953926634992332820282019728792003956564819968", Str_2Uint256: "115792089237316195423570985008687907853269984665640564039457584007913129639935",
		Str_2Decimal128: "12345.6789", Str_2Decimal256: "98765.4321", OptionalStr_2Uint256: ptr("42"),
		Level1: &relations.NestedLevel1{Name: "n"}, ListOfLevel1: []*relations.NestedLevel1{{Name: "a"}, {Name: "b"}},
	}
}

// mixedOutput: a block the way a real module emits it, a bit of everything interleaved.
func mixedOutput() *relations.Output {
	out := &relations.Output{}
	for i := range 200 {
		out.Entities = append(out.Entities,
			&relations.Entity{Entity: &relations.Entity_Customer{Customer: &relations.Customer{CustomerId: fmt.Sprintf("c%d", i), Name: "Alice"}}},
			&relations.Entity{Entity: &relations.Entity_Item{Item: &relations.Item{ItemId: fmt.Sprintf("i%d", i), Name: "Widget", Price: 9.5}}},
			&relations.Entity{Entity: &relations.Entity_TypesTest{TypesTest: fullTypesTest(i)}},
		)

		order := &relations.Order{OrderId: fmt.Sprintf("o%d", i), CustomerRefId: "c", Extension: &relations.OrderExtension{Description: "d"}}
		for j := range 5 {
			order.Items = append(order.Items, &relations.OrderItem{ItemId: fmt.Sprintf("i%d", j), Quantity: int64(j)})
		}
		out.Entities = append(out.Entities, &relations.Entity{Entity: &relations.Entity_Order{Order: order}})
	}
	return out
}

type benchInput struct {
	name string
	out  *relations.Output
}

var benchInputs = []benchInput{{"wide", wideOutput()}, {"tree", treeOutput()}, {"full", fullOutput(1000)}, {"mixed", mixedOutput()}, {"large", fullOutput(10000)}}

func benchProducer(b *testing.B, opts ...Option) *SchemaRowProducer {
	b.Helper()

	p, err := NewSchemaRowProducer(relationsDescriptor(), opts...)
	if err != nil {
		b.Fatal(err)
	}
	return p
}

func parsed(b *testing.B, in *relations.Output) map[string]protoreflect.Message {
	b.Helper()

	payload, err := proto.Marshal(in)
	if err != nil {
		b.Fatal(err)
	}

	dynamic := dynamicpb.NewMessage(relationsDescriptor())
	if err := proto.Unmarshal(payload, dynamic); err != nil {
		b.Fatal(err)
	}

	hyper := new(hyperpb.Shared).NewMessage(hyperpb.CompileMessageDescriptor(relationsDescriptor()))
	if err := hyper.Unmarshal(payload); err != nil {
		b.Fatal(err)
	}

	return map[string]protoreflect.Message{"generated": in.ProtoReflect(), "dynamicpb": dynamic, "hyperpb": hyper.ProtoReflect()}
}

func BenchmarkWalk(b *testing.B) {
	for _, input := range benchInputs {
		messages := parsed(b, input.out)
		for _, impl := range []string{"generated", "dynamicpb", "hyperpb"} {
			for _, check := range []bool{false, true} {
				name := fmt.Sprintf("%s/%s/check=%t", input.name, impl, check)
				b.Run(name, func(b *testing.B) {
					var opts []Option
					if check {
						opts = append(opts, WithCheck())
					}
					p := benchProducer(b, opts...)
					msg := messages[impl]

					rowsPerBlock := 0
					for _, err := range p.Rows(testBlock, msg) {
						require.NoError(b, err)
						rowsPerBlock++
					}

					b.ReportAllocs()
					for b.Loop() {
						for _, err := range p.Rows(testBlock, msg) {
							if err != nil {
								b.Fatal(err)
							}
						}
					}
					b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(rowsPerBlock), "ns/row")
					b.ReportMetric(float64(rowsPerBlock), "rows/op")
				})
			}
		}
	}
}

type discardInserter struct{ rows int }

func (d *discardInserter) Insert(string, []any) error { d.rows++; return nil }

// BenchmarkBaselineDBProtoWalk is the existing db_proto walk with a discarding inserter, on the same messages.
func BenchmarkBaselineDBProtoWalk(b *testing.B) {
	schema, err := dbschema.NewSchema("bench", relationsDescriptor(), true, zap.NewNop())
	if err != nil {
		b.Fatal(err)
	}
	database, err := dbsql.NewBaseDatabase("bench", relationsDescriptor(), true, zap.NewNop())
	if err != nil {
		b.Fatal(err)
	}
	dialect := registryDialect{tables: schema.TableRegistry}

	for _, input := range benchInputs {
		messages := parsed(b, input.out)
		for _, impl := range []string{"dynamicpb", "hyperpb"} {
			b.Run(input.name+"/"+impl, func(b *testing.B) {
				msg := messages[impl]
				inserter := &discardInserter{}

				b.ReportAllocs()
				for b.Loop() {
					if _, err := database.WalkMessageDescriptorAndInsertWithDialect(msg, 100, time.Unix(0, 0), nil, dialect, inserter); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkCheck(b *testing.B) {
	b.Run("bigint256", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = CheckBigInt("115792089237316195423570985008687907853269984665640564039457584007913129639935", false, 256)
		}
	})
	b.Run("decimal128", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = CheckDecimal("12345.6789", 128, 4)
		}
	})
}

package rows

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/streamingfast/substreams/sink/sql/tests/relations"
)

// An optional scalar explicitly set to its zero value is present, an unset one is not, whatever the implementation.
func TestWalk_OptionalSetToZero(t *testing.T) {
	p := newRelationsProducer(t)
	out := &relations.Output{Entities: []*relations.Entity{
		{Entity: &relations.Entity_TypesTest{TypesTest: &relations.TypesTest{Id: 1, OptionalStringSet: ptr(""), OptionalInt32FieldSet: ptr(int32(0))}}},
	}}

	for _, f := range factories() {
		t.Run(f.name, func(t *testing.T) {
			rows := collect(t, p, testBlock, f.make(t, out))
			require.Len(t, rows, 1)

			assert.Equal(t, "", rows[0].Values["optional_string_set"])
			assert.EqualValues(t, 0, rows[0].Values["optional_int32_field_set"])
			assert.NotContains(t, rows[0].Values, "optional_string_not_set")
			assert.NotContains(t, rows[0].Values, "optional_int32_field_not_set")
		})
	}
}

// Unset repeated columns are present and empty, and a populated row followed by an empty one leaves nothing behind
// in the reused frame.
func TestWalk_UnsetListsAndNoLeakBetweenRows(t *testing.T) {
	p := newRelationsProducer(t)
	out := &relations.Output{Entities: []*relations.Entity{
		{Entity: &relations.Entity_TypesTest{TypesTest: &relations.TypesTest{
			Id: 1, StringField: "full", OptionalStringSet: ptr("x"), RepeatedInt32Field: []int32{1, 2}, Str_2Uint256: "5",
		}}},
		{Entity: &relations.Entity_TypesTest{TypesTest: &relations.TypesTest{Id: 2}}},
	}}

	for _, f := range factories() {
		t.Run(f.name, func(t *testing.T) {
			rows := collect(t, p, testBlock, f.make(t, out))
			require.Len(t, rows, 2)

			assert.Equal(t, []any{int64(1), int64(2)}, rows[0].Values["repeated_int32_field"])

			assert.Equal(t, []any{}, rows[1].Values["repeated_int32_field"], "unset list is present and empty")
			assert.Equal(t, []any{}, rows[1].Values["repeated_string_field"])
			assert.Equal(t, "", rows[1].Values["string_field"], "implicit zero is present")
			assert.NotContains(t, rows[1].Values, "optional_string_set", "no value left over from the previous row")
			assert.NotContains(t, rows[1].Values, "timestamp_field")
		})
	}
}

// A walker returned to the pool after an error or an early break must not leak state into the next block.
func TestWalk_PooledWalkerAfterErrorAndBreak(t *testing.T) {
	p := newRelationsProducer(t, WithCheck())
	bad := &relations.Output{Entities: []*relations.Entity{
		{Entity: &relations.Entity_Order{Order: &relations.Order{OrderId: "o", Items: []*relations.OrderItem{{ItemId: "i"}}}}},
		{Entity: &relations.Entity_TypesTest{TypesTest: &relations.TypesTest{Id: 1, Str_2Uint256: "not a number"}}},
	}}

	for _, f := range factories() {
		t.Run(f.name, func(t *testing.T) {
			var gotErr error
			for _, err := range p.Rows(testBlock, f.make(t, bad)) {
				if err != nil {
					gotErr = err
				}
			}
			require.ErrorIs(t, gotErr, ErrInvalidValue)

			for range p.Rows(testBlock, f.make(t, bad)) {
				break
			}

			rows := collect(t, p, testBlock, f.make(t, sampleOutput()))
			require.Len(t, rows, 7)
			assert.EqualValues(t, 0, rows[0].SeqBlock)
			assert.Equal(t, "customers", rows[0].Table)
		})
	}
}

func TestPresent_Assign(t *testing.T) {
	template := Present{}
	template.set(3)
	template.set(70)
	template.set(130)

	var p Present
	p.set(5)
	p.set(200)
	p.assign(&template)

	for _, c := range []ColumnID{3, 70, 130} {
		assert.True(t, p.Has(c), "column %d", c)
	}
	for _, c := range []ColumnID{5, 69, 200} {
		assert.False(t, p.Has(c), "column %d", c)
	}

	p.set(300)
	assert.False(t, template.Has(300), "assign must not alias the template")
}

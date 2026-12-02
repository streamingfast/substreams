package store

import (
	"path/filepath"
	"testing"

	"go.uber.org/zap"

	"github.com/stretchr/testify/require"

	"github.com/streamingfast/substreams/manifest"

	"github.com/stretchr/testify/assert"

	pbssinternal "github.com/streamingfast/substreams/pb/sf/substreams/intern/v2"
	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
)

func TestStore_Merge(t *testing.T) {
	tests := []struct {
		name          string
		latest        *PartialKV
		prev          *FullKV
		expectedError bool
		expectedKV    map[string][]byte
	}{
		{
			name:          "incompatible merge strategies",
			latest:        newPartialStore(map[string][]byte{}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS, manifest.OutputValueTypeString, nil),
			prev:          newStore(map[string][]byte{}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET, manifest.OutputValueTypeString),
			expectedError: true,
		},
		{
			name:          "incompatible value types",
			latest:        newPartialStore(map[string][]byte{}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS, manifest.OutputValueTypeString, nil),
			prev:          newStore(map[string][]byte{}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS, manifest.OutputValueTypeBigDecimal),
			expectedError: true,
		},
		{
			name: "replace (latest wins)",
			latest: newPartialStore(
				map[string][]byte{
					"one": []byte("foo"),
					"two": []byte("bar"),
				},
				pbsubstreams.Module_KindStore_UPDATE_POLICY_SET,
				manifest.OutputValueTypeString,
				nil,
			),
			prev: newStore(
				map[string][]byte{
					"one":   []byte("baz"),
					"three": []byte("lol"),
				},
				pbsubstreams.Module_KindStore_UPDATE_POLICY_SET,
				manifest.OutputValueTypeString,
			),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("foo"),
				"two":   []byte("bar"),
				"three": []byte("lol"),
			},
		},
		{
			name: "ignore (previous wins)",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("foo"),
				"two": []byte("bar"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS, manifest.OutputValueTypeString, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("baz"),
				"three": []byte("lol"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS, manifest.OutputValueTypeString),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("baz"),
				"two":   []byte("bar"),
				"three": []byte("lol"),
			},
		},
		{
			name: "append",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("foo;"),
				"two": []byte("bar;"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND, manifest.OutputValueTypeString, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("baz;"),
				"three": []byte("lol;"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND, manifest.OutputValueTypeString),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("baz;foo;"),
				"two":   []byte("bar;"),
				"three": []byte("lol;"),
			},
		},
		{
			name: "append exceeds limit",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("foo;"),
				"two": []byte("bar;"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND, manifest.OutputValueTypeString, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("baz;supercalifrastilisticexpialidocious;"),
				"three": []byte("lol;"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND, manifest.OutputValueTypeString),
			expectedError: true,
			expectedKV: map[string][]byte{
				"one":   []byte("baz;foo;"),
				"two":   []byte("bar;"),
				"three": []byte("lol;"),
			},
		},
		{
			name: "sum_int",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("1"),
				"two": []byte("2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeInt64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("1"),
				"three": []byte("3"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeInt64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("2"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "set_sum_int",
			latest: newPartialStore(map[string][]byte{
				"one":  []byte("set:1"),
				"two":  []byte("sum:2"),
				"four": []byte("sum:2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeInt64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("sum:1"),
				"three": []byte("sum:3"),
				"four":  []byte("sum:2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeInt64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("sum:1"),
				"two":   []byte("sum:2"),
				"three": []byte("sum:3"),
				"four":  []byte("sum:4"),
			},
		},
		{
			name: "set_sum_float",
			latest: newPartialStore(map[string][]byte{
				"one":  []byte("set:1.1"),
				"two":  []byte("sum:2.2"),
				"four": []byte("sum:2.2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeFloat64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("sum:1.1"),
				"three": []byte("sum:3.3"),
				"four":  []byte("sum:2.2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeFloat64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("sum:1.1"),
				"two":   []byte("sum:2.2"),
				"three": []byte("sum:3.3"),
				"four":  []byte("sum:4.4"),
			},
		},
		{
			name: "set_sum_big_int",
			latest: newPartialStore(map[string][]byte{
				"one":  []byte("set:1"),
				"two":  []byte("sum:2"),
				"four": []byte("sum:2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeBigInt, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("sum:1"),
				"three": []byte("sum:3"),
				"four":  []byte("sum:2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeBigInt),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("sum:1"),
				"two":   []byte("sum:2"),
				"three": []byte("sum:3"),
				"four":  []byte("sum:4"),
			},
		},
		{
			name: "set_sum_big_decimal",
			latest: newPartialStore(map[string][]byte{
				"one":  []byte("set:1.1"),
				"two":  []byte("sum:2.2"),
				"four": []byte("sum:2.2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeBigDecimal, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("sum:1.1"),
				"three": []byte("sum:3.3"),
				"four":  []byte("sum:2.2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM, manifest.OutputValueTypeBigDecimal),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("sum:1.1"),
				"two":   []byte("sum:2.2"),
				"three": []byte("sum:3.3"),
				"four":  []byte("sum:4.4"),
			},
		},
		{
			name: "sum_big_int",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("1"),
				"two": []byte("2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeBigInt, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("1"),
				"three": []byte("3"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeBigInt),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("2"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "min_int",
			latest: newPartialStore(
				map[string][]byte{
					"one": []byte("1"),
					"two": []byte("2"),
				}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeInt64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("2"),
				"three": []byte("3"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeInt64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("1"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "min_big_int",
			latest: newPartialStore(
				map[string][]byte{
					"one": []byte("1"),
					"two": []byte("2"),
				}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeBigInt, nil),
			prev: newStore(
				map[string][]byte{
					"one":   []byte("2"),
					"three": []byte("3"),
				}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeBigInt),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("1"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "max_int",
			latest: newPartialStore(
				map[string][]byte{
					"one": []byte("1"),
					"two": []byte("2"),
				}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeInt64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("2"),
				"three": []byte("3"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeInt64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("2"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "max_big_int",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("1"),
				"two": []byte("2"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeBigInt, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("2"),
				"three": []byte("3"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeBigInt),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("2"),
				"two":   []byte("2"),
				"three": []byte("3"),
			},
		},
		{
			name: "sum_float",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeFloat64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("10.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeFloat64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("20.2"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "sum_big_decimal",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeBigDecimal, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("10.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD, manifest.OutputValueTypeBigDecimal),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("20.2"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "min_float",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeFloat64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("20.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeFloat64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("10.1"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "min_big_decimal",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeBigDecimal, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("20.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN, manifest.OutputValueTypeBigDecimal),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("10.1"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "max_float",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeFloat64, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("20.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeFloat64),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("20.1"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "max_big_decimal",
			latest: newPartialStore(map[string][]byte{
				"one": []byte("10.1"),
				"two": []byte("20.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeBigDecimal, nil),
			prev: newStore(map[string][]byte{
				"one":   []byte("20.1"),
				"three": []byte("30.1"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX, manifest.OutputValueTypeBigDecimal),
			expectedError: false,
			expectedKV: map[string][]byte{
				"one":   []byte("20.1"),
				"two":   []byte("20.1"),
				"three": []byte("30.1"),
			},
		},
		{
			name: "delete key prefixes",
			latest: newPartialStore(
				map[string][]byte{
					"t:1": []byte("bar"),
				}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET, manifest.OutputValueTypeString, []string{"p:"}),
			prev: newStore(map[string][]byte{
				"t:1": []byte("baz"),
				"p:3": []byte("lol"),
			}, pbsubstreams.Module_KindStore_UPDATE_POLICY_SET, manifest.OutputValueTypeString),
			expectedError: false,
			expectedKV: map[string][]byte{
				"t:1": []byte("bar"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.latest.updatePolicy == pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND {
				test.latest.appendLimit = 20
				test.prev.appendLimit = 20
			}

			err := test.prev.Merge(test.latest)
			if test.expectedError {
				require.Error(t, err)
				return
			} else {
				require.NoError(t, err)
			}

			prevSnapshot, err := saveToMap(test.prev.kvImpl.Save())
			require.NoError(t, err)
			for k, v := range prevSnapshot {
				if test.latest.valueType == manifest.OutputValueTypeBigDecimal {
					var actual, expected float64
					if test.prev.UpdatePolicy() == pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM {
						actual = foundOrZeroPrefixedFloat(v, true)
						expected = foundOrZeroPrefixedFloat(test.expectedKV[k], true)
					} else {
						actual, _ = foundOrZeroBigFloat(v, true).Float64()
						expected, _ = foundOrZeroBigFloat(test.expectedKV[k], true).Float64()
					}

					assert.InDelta(t, actual, expected, 0.01)
				} else {
					expected := string(test.expectedKV[k])
					actual := string(v)
					assert.Equal(t, expected, actual)
				}
			}

			for k, v := range test.expectedKV {
				if test.latest.valueType == manifest.OutputValueTypeBigDecimal {
					var actual, expected float64
					if test.prev.UpdatePolicy() == pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM {
						actual = foundOrZeroPrefixedFloat(v, true)
						expected = foundOrZeroPrefixedFloat(test.expectedKV[k], true)
					} else {
						actual, _ = foundOrZeroBigFloat(v, true).Float64()
						expected, _ = foundOrZeroBigFloat(test.expectedKV[k], true).Float64()
					}

					assert.InDelta(t, actual, expected, 0.01)
				} else {
					expected := string(prevSnapshot[k])
					actual := string(v)
					assert.Equal(t, expected, actual)
				}
				assert.Nil(t, test.prev.deltas, "merge sh   ould not keep leftover deltas")
				assert.Zero(t, test.prev.lastOrdinal, "merge should not keep non-zero lastOrdinal")
			}
		})
	}
}

func kvSizeBytes(kv KVImpl) (size uint64) {
	_ = kv.Iter(func(key string, value []byte) error {
		size += uint64(len(key) + len(value))
		return nil
	})
	return size
}

func TestStore_Merge_TotalSizeBytes(t *testing.T) {
	for _, policy := range []pbsubstreams.Module_KindStore_UpdatePolicy{
		pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX,
		pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN,
	} {
		t.Run(policy.String(), func(t *testing.T) {
			prev := newStore(map[string][]byte{
				"a": []byte("100.1"),
			}, policy, manifest.OutputValueTypeBigDecimal)
			prev.totalSizeBytes = kvSizeBytes(prev.kvImpl)

			// first merge: "a" already exists, "b" is new
			require.NoError(t, prev.Merge(newPartialStore(map[string][]byte{
				"a": []byte("200.5"),
				"b": []byte("50.2"),
			}, policy, manifest.OutputValueTypeBigDecimal, nil)))
			assert.Equal(t, kvSizeBytes(prev.kvImpl), prev.totalSizeBytes,
				"totalSizeBytes must match actual content size after first merge")

			// second merge: both keys already exist, values keep the same size
			require.NoError(t, prev.Merge(newPartialStore(map[string][]byte{
				"a": []byte("150.3"),
				"b": []byte("70.4"),
			}, policy, manifest.OutputValueTypeBigDecimal, nil)))
			assert.Equal(t, kvSizeBytes(prev.kvImpl), prev.totalSizeBytes,
				"totalSizeBytes must not grow when merged values do not change size")
		})
	}
}

func TestStore_Merge_DeletedKeys(t *testing.T) {
	tests := []struct {
		name        string
		policy      pbsubstreams.Module_KindStore_UpdatePolicy
		valueType   string
		prev        map[string][]byte
		partial     map[string][]byte
		deletedKeys []string
		expectedKV  map[string][]byte
	}{
		{
			name:      "set: only the exact keys go, and a key set again in the segment keeps its new value",
			policy:    pbsubstreams.Module_KindStore_UPDATE_POLICY_SET,
			valueType: manifest.OutputValueTypeString,
			prev: map[string][]byte{
				"p:3":  []byte("lol"),
				"p:30": []byte("kept"),
				"t:1":  []byte("baz"),
			},
			partial: map[string][]byte{
				"t:1": []byte("bar"),
			},
			deletedKeys: []string{"p:3", "t:1", "absent"},
			expectedKV: map[string][]byte{
				"p:30": []byte("kept"),
				"t:1":  []byte("bar"),
			},
		},
		{
			name:      "add: a key deleted then added to in the segment restarts from the segment's sum",
			policy:    pbsubstreams.Module_KindStore_UPDATE_POLICY_ADD,
			valueType: manifest.OutputValueTypeInt64,
			prev: map[string][]byte{
				"c": []byte("10"),
				"d": []byte("10"),
			},
			partial: map[string][]byte{
				"c": []byte("5"),
				"d": []byte("5"),
			},
			deletedKeys: []string{"c"},
			expectedKV: map[string][]byte{
				"c": []byte("5"),
				"d": []byte("15"),
			},
		},
		{
			name:        "set_sum: a key deleted then summed in the segment restarts from the segment's sum",
			policy:      pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_SUM,
			valueType:   manifest.OutputValueTypeInt64,
			prev:        map[string][]byte{"c": []byte("sum:10"), "d": []byte("sum:10")},
			partial:     map[string][]byte{"c": []byte("sum:5"), "d": []byte("sum:5")},
			deletedKeys: []string{"c"},
			expectedKV:  map[string][]byte{"c": []byte("sum:5"), "d": []byte("sum:15")},
		},
		{
			name:        "min: a key deleted then set in the segment keeps the segment's min",
			policy:      pbsubstreams.Module_KindStore_UPDATE_POLICY_MIN,
			valueType:   manifest.OutputValueTypeInt64,
			prev:        map[string][]byte{"c": []byte("1"), "d": []byte("1")},
			partial:     map[string][]byte{"c": []byte("5"), "d": []byte("5")},
			deletedKeys: []string{"c"},
			expectedKV:  map[string][]byte{"c": []byte("5"), "d": []byte("1")},
		},
		{
			name:        "max: a key deleted then set in the segment keeps the segment's max",
			policy:      pbsubstreams.Module_KindStore_UPDATE_POLICY_MAX,
			valueType:   manifest.OutputValueTypeInt64,
			prev:        map[string][]byte{"c": []byte("10"), "d": []byte("10")},
			partial:     map[string][]byte{"c": []byte("5"), "d": []byte("5")},
			deletedKeys: []string{"c"},
			expectedKV:  map[string][]byte{"c": []byte("5"), "d": []byte("10")},
		},
		{
			name:        "append: a key deleted then appended to in the segment holds only the segment's appends",
			policy:      pbsubstreams.Module_KindStore_UPDATE_POLICY_APPEND,
			valueType:   manifest.OutputValueTypeString,
			prev:        map[string][]byte{"c": []byte("a;"), "d": []byte("a;")},
			partial:     map[string][]byte{"c": []byte("b;"), "d": []byte("b;")},
			deletedKeys: []string{"c"},
			expectedKV:  map[string][]byte{"c": []byte("b;"), "d": []byte("a;b;")},
		},
		{
			name:        "set_if_not_exists: a key deleted then set in the segment takes the segment's value",
			policy:      pbsubstreams.Module_KindStore_UPDATE_POLICY_SET_IF_NOT_EXISTS,
			valueType:   manifest.OutputValueTypeString,
			prev:        map[string][]byte{"c": []byte("old"), "d": []byte("old")},
			partial:     map[string][]byte{"c": []byte("new"), "d": []byte("new")},
			deletedKeys: []string{"c"},
			expectedKV:  map[string][]byte{"c": []byte("new"), "d": []byte("old")},
		},
	}

	for _, backend := range []string{"memory", "mmap"} {
		t.Run(backend, func(t *testing.T) {
			for _, test := range tests {
				t.Run(test.name, func(t *testing.T) {
					prev := newStore(nil, test.policy, test.valueType)
					prev.kvImpl = newTestKVImpl(t, backend)
					_, err := prev.kvImpl.Load(mapToIter(test.prev))
					require.NoError(t, err)
					prev.totalSizeBytes = kvSizeBytes(prev.kvImpl)
					partial := newPartialStore(test.partial, test.policy, test.valueType, nil)
					partial.DeletedKeys = test.deletedKeys

					require.NoError(t, prev.Merge(partial))

					got, err := saveToMap(prev.kvImpl.Save())
					require.NoError(t, err)
					assert.Equal(t, test.expectedKV, got)
					assert.Equal(t, kvSizeBytes(prev.kvImpl), prev.totalSizeBytes)
					assert.Equal(t, len(test.expectedKV), prev.kvImpl.KeyCount())
				})
			}
		})
	}
}

func newTestKVImpl(t *testing.T, backend string) KVImpl {
	t.Helper()
	if backend == "memory" {
		return newMemoryKVImpl()
	}

	kv, err := newMmapKVImplNoSync(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { kv.Close() })
	return kv
}

func newPartialStore(kv map[string][]byte, updatePolicy pbsubstreams.Module_KindStore_UpdatePolicy, valueType string, deletedPrefixes []string) *PartialKV {
	kvImpl := newMemoryKVImpl()
	kvImpl.Load(mapToIter(kv))
	
	b := &baseStore{
		kvImpl: kvImpl,
		Config: &Config{
			updatePolicy: updatePolicy,
			valueType:    valueType,
		},
		recentlyDeletedPrefixes: make(map[string]struct{}),
	}

	return &PartialKV{baseStore: b, DeletedPrefixes: deletedPrefixes, seenPrefixes: make(map[string]bool), seenKeys: make(map[string]bool)}
}

func newStore(kv map[string][]byte, updatePolicy pbsubstreams.Module_KindStore_UpdatePolicy, valueType string) *FullKV {
	kvImpl := newMemoryKVImpl()
	kvImpl.Load(mapToIter(kv))
	
	b := &baseStore{
		kvImpl: kvImpl,
		kvOps:  &pbssinternal.Operations{},
		Config: &Config{
			updatePolicy: updatePolicy,
			valueType:    valueType,
		},
		logger:                  zap.NewNop(),
		recentlyDeletedPrefixes: make(DeletedPrefixes),
	}
	return &FullKV{baseStore: b}
}

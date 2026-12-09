package wasm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
)

func TestDecodeDeleteKeys(t *testing.T) {
	tests := []struct {
		name        string
		payload     []byte
		expected    []string
		expectedErr string
	}{
		{"empty", nil, nil, ""},
		{"one key", EncodeDeleteKeys("a:1"), []string{"a:1"}, ""},
		{"many keys", EncodeDeleteKeys("a:1", "b", "a:1"), []string{"a:1", "b", "a:1"}, ""},
		{"empty key", EncodeDeleteKeys("", "b"), []string{"", "b"}, ""},
		{"truncated length", []byte{1, 0, 0}, nil, "truncated key length at offset 0: 3 bytes left, need 4"},
		{"truncated key", []byte{3, 0, 0, 0, 'a', 'b'}, nil, "truncated key at offset 4: 2 bytes left, need 3"},
		{"trailing bytes", append(EncodeDeleteKeys("a"), 0), nil, "truncated key length at offset 5: 1 bytes left, need 4"},
		{"huge length", []byte{0xff, 0xff, 0xff, 0xff, 'a'}, nil, "truncated key at offset 4: 1 bytes left, need 4294967295"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := DecodeDeleteKeys(tt.payload)
			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.expected, keys)
		})
	}
}

func TestDecodeDeleteKeys_CopiesKeys(t *testing.T) {
	payload := EncodeDeleteKeys("abc")
	keys, err := DecodeDeleteKeys(payload)
	require.NoError(t, err)

	payload[4] = 'z'
	assert.Equal(t, []string{"abc"}, keys)
}

func TestCall_DoDeleteKeys(t *testing.T) {
	newCall := func(t *testing.T) *Call {
		c := newTestCall(pbsubstreams.Module_KindStore_UPDATE_POLICY_SET, "string")
		c.DoSet(0, "a", []byte("1"))
		c.DoSet(0, "b", []byte("2"))
		c.DoSet(0, "c", []byte("3"))
		require.NoError(t, c.outputStore.Flush())
		return c
	}

	t.Run("deletes every key", func(t *testing.T) {
		c := newCall(t)
		c.DoDeleteKeys(1, EncodeDeleteKeys("a", "c", "absent"))
		require.NoError(t, c.outputStore.Flush())

		assert.Equal(t, uint64(1), c.outputStore.Length())
		_, found := c.outputStore.GetLast("b")
		assert.True(t, found)
	})

	t.Run("malformed payload deletes nothing", func(t *testing.T) {
		c := newCall(t)
		payload := append(EncodeDeleteKeys("a"), 9, 0, 0, 0, 'b')

		err := recoverError(func() { c.DoDeleteKeys(1, payload) })
		require.ErrorIs(t, err, ErrWasmDeterministicExec)
		assert.ErrorContains(t, err, "delete_keys: invalid payload: truncated key at offset 9")

		require.NoError(t, c.outputStore.Flush())
		assert.Equal(t, uint64(3), c.outputStore.Length())
	})

	t.Run("non-store module fails deterministically", func(t *testing.T) {
		c := newCall(t)
		c.outputStore = nil

		for name, f := range map[string]func(){
			"delete_keys":   func() { c.DoDeleteKeys(1, EncodeDeleteKeys("a")) },
			"delete_key":    func() { c.DoDeleteKey(1, "a") },
			"delete_prefix": func() { c.DoDeletePrefix(1, "a") },
		} {
			err := recoverError(f)
			require.ErrorIs(t, err, ErrWasmDeterministicExec, name)
			assert.ErrorContains(t, err, `"`+name+`" failed: only store modules can call it`)
		}
	})
}

func recoverError(f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err, _ = r.(error)
		}
	}()
	f()
	return nil
}

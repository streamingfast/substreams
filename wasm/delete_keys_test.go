package wasm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

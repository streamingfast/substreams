package bytesenc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEncoding_AppendEncode(t *testing.T) {
	data := []byte{0xde, 0xad, 0xbe, 0xef}

	cases := map[Encoding]string{
		EncodingHex:       "deadbeef",
		EncodingHexWith0x: "0xdeadbeef",
		EncodingBase64:    "3q2+7w==",
		EncodingBase58:    "6h8cQN",
	}
	for encoding, want := range cases {
		t.Run(encoding.String(), func(t *testing.T) {
			got, err := encoding.AppendEncode([]byte("x:"), data)
			require.NoError(t, err)
			assert.Equal(t, "x:"+want, string(got))

			// Same text as EncodeBytes, and it decodes back.
			encoded, err := encoding.EncodeBytes(data)
			require.NoError(t, err)
			assert.Equal(t, want, encoded)

			back, err := encoding.DecodeBytes(want)
			require.NoError(t, err)
			assert.Equal(t, data, back)
		})
	}

	_, err := EncodingRaw.AppendEncode(nil, data)
	require.Error(t, err)
}

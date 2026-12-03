package wasm

import (
	"encoding/binary"
	"fmt"
)

// DecodeDeleteKeys decodes the payload of the `delete_keys` host function: a
// concatenation of entries, each a little-endian u32 key length followed by
// that many key bytes, read until the end of the payload. An empty payload
// holds no key. Keys are copied out of payload, which may alias WASM memory.
func DecodeDeleteKeys(payload []byte) ([]string, error) {
	var keys []string
	for pos := 0; pos < len(payload); {
		if len(payload)-pos < 4 {
			return nil, fmt.Errorf("truncated key length at offset %d: %d bytes left, need 4", pos, len(payload)-pos)
		}
		keyLen := uint64(binary.LittleEndian.Uint32(payload[pos:]))
		pos += 4

		if uint64(len(payload)-pos) < keyLen {
			return nil, fmt.Errorf("truncated key at offset %d: %d bytes left, need %d", pos, len(payload)-pos, keyLen)
		}
		keys = append(keys, string(payload[pos:pos+int(keyLen)]))
		pos += int(keyLen)
	}
	return keys, nil
}

// EncodeDeleteKeys is the inverse of [DecodeDeleteKeys].
func EncodeDeleteKeys(keys ...string) []byte {
	size := 0
	for _, key := range keys {
		size += 4 + len(key)
	}

	out := make([]byte, 0, size)
	for _, key := range keys {
		out = binary.LittleEndian.AppendUint32(out, uint32(len(key)))
		out = append(out, key...)
	}
	return out
}

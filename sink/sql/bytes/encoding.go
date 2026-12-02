// Package bytes is the encoding of protobuf bytes fields for the SQL sinks. The type lives in
// sink/rows/bytesenc, the generic layer, and is aliased here so existing code keeps compiling.
package bytes

import "github.com/streamingfast/substreams/sink/rows/bytesenc"

// Encoding represents the different encoding types for protobuf bytes fields.
type Encoding = bytesenc.Encoding

const (
	// EncodingRaw keeps bytes as raw binary data (default)
	EncodingRaw = bytesenc.EncodingRaw
	// EncodingHex encodes bytes as hexadecimal string
	EncodingHex = bytesenc.EncodingHex
	// EncodingHexWith0x encodes bytes as hexadecimal string with 0x prefix
	EncodingHexWith0x = bytesenc.EncodingHexWith0x
	// EncodingBase64 encodes bytes as base64 string
	EncodingBase64 = bytesenc.EncodingBase64
	// EncodingBase58 encodes bytes as base58 string
	EncodingBase58 = bytesenc.EncodingBase58
)

// ParseEncoding parses a string into an Encoding type
func ParseEncoding(s string) (Encoding, error) { return bytesenc.ParseEncoding(s) }

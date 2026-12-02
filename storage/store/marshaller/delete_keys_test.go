package marshaller

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStoreData_DeleteKeys_RoundTrip(t *testing.T) {
	data := &StoreData{
		Kv:             map[string][]byte{"a": []byte("1"), "b": []byte("2")},
		DeletePrefixes: []string{"p:", "q:"},
		DeleteKeys:     []string{"k:1", "k:2"},
	}

	vt := &VTproto{}
	readAll := func(r io.ReadCloser) []byte {
		defer r.Close()
		out, err := io.ReadAll(r)
		require.NoError(t, err)
		return out
	}
	marshal := func(f func(*StoreData) ([]byte, error)) []byte {
		out, err := f(data)
		require.NoError(t, err)
		return out
	}

	encoders := map[string][]byte{
		"vtproto":                 marshal(vt.Marshal),
		"vtproto stream":          readAll(vt.MarshalStream(data, 0)),
		"vtproto stream unsorted": readAll(vt.MarshalStreamUnsorted(data)),
		"proto":                   marshal((&Proto{}).Marshal),
		"protoing fast":           marshal((&ProtoingFast{}).Marshal),
	}

	decoders := map[string]func([]byte) (*StoreData, error){
		"vtproto": func(in []byte) (*StoreData, error) { d, _, err := vt.Unmarshal(in); return d, err },
		"vtproto stream": func(in []byte) (*StoreData, error) {
			d, _, err := vt.UnmarshalStream(bytes.NewReader(in), 0)
			return d, err
		},
		"vtproto stream fast": func(in []byte) (*StoreData, error) {
			d, _, err := vt.UnmarshalStreamFast(bytes.NewReader(in), int64(len(in)))
			return d, err
		},
		"vtproto iter": func(in []byte) (*StoreData, error) {
			out := &StoreData{Kv: map[string][]byte{}}
			for entry, err := range vt.UnmarshalIter(bytes.NewReader(in), int64(len(in))) {
				if err != nil {
					return nil, err
				}
				if trailer := entry.Trailer(); trailer != nil {
					out.DeletePrefixes = append(out.DeletePrefixes, trailer.DeletePrefixes...)
					out.DeleteKeys = append(out.DeleteKeys, trailer.DeleteKeys...)
					continue
				}
				// Entries alias the reader's buffers, valid only until the next one.
				out.Kv[strings.Clone(entry.KV().Key)] = bytes.Clone(entry.KV().Value)
			}
			return out, nil
		},
		"proto":         func(in []byte) (*StoreData, error) { d, _, err := (&Proto{}).Unmarshal(in); return d, err },
		"protoing fast": func(in []byte) (*StoreData, error) { d, _, err := (&ProtoingFast{}).Unmarshal(in); return d, err },
	}

	for encName, encoded := range encoders {
		for decName, decode := range decoders {
			t.Run(encName+" to "+decName, func(t *testing.T) {
				got, err := decode(encoded)
				require.NoError(t, err)
				assert.Equal(t, data.Kv, got.Kv)
				assert.Equal(t, data.DeletePrefixes, got.DeletePrefixes)
				assert.Equal(t, data.DeleteKeys, got.DeleteKeys)
			})
		}
	}
}

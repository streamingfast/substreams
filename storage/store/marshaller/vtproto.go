package marshaller

import (
	"bufio"
	"fmt"
	"io"
	"iter"
	"sync"

	pbstore "github.com/streamingfast/substreams/storage/store/marshaller/pb"
)

type VTproto struct{}

// Unmarshal takes the whole data bytes
func (p *VTproto) Unmarshal(in []byte) (*StoreData, uint64, error) {
	stateData := &pbstore.StoreData{}
	dataSize, err := unmarshalVT(stateData, in)
	if err != nil {
		return nil, 0, fmt.Errorf("unmarshal store: %w", err)
	}
	return &StoreData{
		Kv:             stateData.GetKv(),
		DeletePrefixes: stateData.GetDeletePrefixes(),
		DeleteKeys:     stateData.GetDeleteKeys(),
	}, dataSize, nil
}

// UnmarshalStreamFast is an optimized version for high-performance scenarios
// It pre-allocates larger buffers and uses optimized read patterns
func (p *VTproto) UnmarshalStreamFast(reader io.Reader, estimatedSize int64) (*StoreData, uint64, error) {
	stateData := &pbstore.StoreData{}
	dataSize, err := unmarshalVTStreamFast(stateData, reader, estimatedSize)
	if err != nil {
		return nil, 0, fmt.Errorf("unmarshal store stream fast: %w", err)
	}
	return &StoreData{
		Kv:             stateData.GetKv(),
		DeletePrefixes: stateData.GetDeletePrefixes(),
		DeleteKeys:     stateData.GetDeleteKeys(),
	}, dataSize, nil
}

// UnmarshalStream reads and unmarshals data from a stream.
// The caller is responsible for closing the reader if it implements io.Closer.
// All internal pooled resources are automatically cleaned up on error or success.
func (p *VTproto) UnmarshalStream(reader io.Reader, estimatedSize int64) (*StoreData, uint64, error) {
	stateData := &pbstore.StoreData{}
	var dataSize uint64
	var err error

	// Use the fast version if we have a good size estimate
	if estimatedSize > 0 {
		dataSize, err = unmarshalVTStreamFast(stateData, reader, estimatedSize)
	} else {
		dataSize, err = unmarshalVTStream(stateData, reader)
	}

	if err != nil {
		return nil, 0, fmt.Errorf("unmarshal store stream: %w", err)
	}
	return &StoreData{
		Kv:             stateData.GetKv(),
		DeletePrefixes: stateData.GetDeletePrefixes(),
		DeleteKeys:     stateData.GetDeleteKeys(),
	}, dataSize, nil
}

func (p *VTproto) Marshal(data *StoreData) ([]byte, error) {
	stateData := &pbstore.StoreData{
		Kv:             data.Kv,
		DeletePrefixes: data.DeletePrefixes,
		DeleteKeys:     data.DeleteKeys,
	}

	return stateData.MarshalVT()
}

// MarshalStream returns an io.ReadCloser that streams the marshaled data.
// The data is assumed to not change until the returned ReadCloser is closed.
// estimatedSize is used for buffer optimization; use 0 for auto-sizing.
// IMPORTANT: The caller MUST call Close() on the returned ReadCloser to prevent resource leaks.
func (p *VTproto) MarshalStream(data *StoreData, estimatedSize int64) io.ReadCloser {
	return newFastStreamingMarshaler(data, estimatedSize)
}

// UnmarshalIter streams entries from reader one at a time, yielding each KV pair
// without materializing the full map. This is the production load path for mmap:
// bytes → UnmarshalIter → LoadFromStream → bbolt, with no intermediate map allocation.
func (p *VTproto) UnmarshalIter(reader io.Reader, estimatedSize int64) iter.Seq2[StoreDataEntry, error] {
	return func(yield func(StoreDataEntry, error) bool) {
		bufferSize := int64(32768)
		if estimatedSize > 0 {
			proposed := estimatedSize / 16
			if proposed > 1048576 {
				proposed = 1048576
			}
			if proposed < 32768 {
				proposed = 32768
			}
			bufferSize = proposed
		}

		br := bufio.NewReaderSize(reader, int(bufferSize))

		workBuf := make([]byte, max(65536, int(estimatedSize/8)))

		readVarint := func() (uint64, error) {
			var value uint64
			var shift uint
			for {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				b, err := br.ReadByte()
				if err != nil {
					return 0, err
				}
				value |= uint64(b&0x7F) << shift
				if b < 0x80 {
					break
				}
				shift += 7
			}
			return value, nil
		}

		readExact := func(n int) ([]byte, error) {
			if n > len(workBuf) {
				workBuf = make([]byte, n*2)
			}
			_, err := io.ReadFull(br, workBuf[:n])
			return workBuf[:n], err
		}

		var totalSizeBytes uint64

		for {
			wire, err := readVarint()
			if err != nil {
				if err == io.EOF {
					break
				}
				yield(StoreDataEntry{}, err)
				return
			}

			fieldNum := int32(wire >> 3)
			wireType := int(wire & 0x7)

			if wireType == 4 {
				yield(StoreDataEntry{}, fmt.Errorf("proto: StoreData: wiretype end group for non-group"))
				return
			}
			if fieldNum <= 0 {
				yield(StoreDataEntry{}, fmt.Errorf("proto: StoreData: illegal tag %d (wire type %d)", fieldNum, wire))
				return
			}

			switch fieldNum {
			case 1: // kv entry
				if wireType != 2 {
					yield(StoreDataEntry{}, fmt.Errorf("proto: wrong wireType = %d for field Kv", wireType))
					return
				}
				msglen, err := readVarint()
				if err != nil {
					yield(StoreDataEntry{}, err)
					return
				}
				entryData, err := readExact(int(msglen))
				if err != nil {
					yield(StoreDataEntry{}, err)
					return
				}

				var mapkey string
				var mapvalue []byte
				iNdEx := 0
				l := int(msglen)
				for iNdEx < l {
					var w uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							yield(StoreDataEntry{}, pbstore.ErrIntOverflow)
							return
						}
						if iNdEx >= l {
							yield(StoreDataEntry{}, io.ErrUnexpectedEOF)
							return
						}
						b := entryData[iNdEx]
						iNdEx++
						w |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					fn := int32(w >> 3)
					if fn == 1 {
						var slen uint64
						for shift := uint(0); ; shift += 7 {
							if shift >= 64 {
								yield(StoreDataEntry{}, pbstore.ErrIntOverflow)
								return
							}
							if iNdEx >= l {
								yield(StoreDataEntry{}, io.ErrUnexpectedEOF)
								return
							}
							b := entryData[iNdEx]
							iNdEx++
							slen |= uint64(b&0x7F) << shift
							if b < 0x80 {
								break
							}
						}
						end := iNdEx + int(slen)
						if end > l {
							yield(StoreDataEntry{}, io.ErrUnexpectedEOF)
							return
						}
						mapkey = unsafeGetString(entryData[iNdEx:end])
						iNdEx = end
					} else if fn == 2 {
						var vlen uint64
						for shift := uint(0); ; shift += 7 {
							if shift >= 64 {
								yield(StoreDataEntry{}, pbstore.ErrIntOverflow)
								return
							}
							if iNdEx >= l {
								yield(StoreDataEntry{}, io.ErrUnexpectedEOF)
								return
							}
							b := entryData[iNdEx]
							iNdEx++
							vlen |= uint64(b&0x7F) << shift
							if b < 0x80 {
								break
							}
						}
						end := iNdEx + int(vlen)
						if end > l {
							yield(StoreDataEntry{}, io.ErrUnexpectedEOF)
							return
						}
						// copy value — entryData is a shared workBuf slice
						mapvalue = make([]byte, int(vlen))
						copy(mapvalue, entryData[iNdEx:end])
						iNdEx = end
					} else {
						skippy, err := skipInBuffer(entryData[iNdEx:])
						if err != nil {
							yield(StoreDataEntry{}, err)
							return
						}
						iNdEx += skippy
					}
				}

				totalSizeBytes += uint64(len(mapkey) + len(mapvalue))
				if !yield(StoreDataEntry{kv: KeyValue{Key: mapkey, Value: mapvalue}}, nil) {
					return
				}

			case 2, 3: // delete_prefixes and delete_keys — emit as trailer at end, collect for now
				if wireType != 2 {
					yield(StoreDataEntry{}, fmt.Errorf("proto: wrong wireType = %d for field %d", wireType, fieldNum))
					return
				}
				slen, err := readVarint()
				if err != nil {
					yield(StoreDataEntry{}, err)
					return
				}
				data, err := readExact(int(slen))
				if err != nil {
					yield(StoreDataEntry{}, err)
					return
				}
				var trailer StoreDataTrailer
				switch fieldNum {
				case 2:
					trailer.DeletePrefixes = []string{string(data)}
				case 3:
					trailer.DeleteKeys = []string{string(data)}
				}
				if !yield(StoreDataEntry{sdt: &trailer}, nil) {
					return
				}

			default:
				if err := skipFieldFromBufferedReader(br, wireType); err != nil {
					yield(StoreDataEntry{}, err)
					return
				}
			}
		}

		// Emit final trailer with total size
		yield(StoreDataEntry{sdt: &StoreDataTrailer{TotalSizeBytes: totalSizeBytes}}, nil)
	}
}

// MarshalStreamSnapshot lazily serializes entries pulled from a KV snapshot
// iterator (lexicographic key order), encoding one entry at a time as Read()
// consumes it. Peak memory stays proportional to the largest single entry
// plus the snapshot's internal page buffer, instead of the whole serialized
// store.
// IMPORTANT: The caller MUST call Close() on the returned ReadCloser — it
// closes the underlying snapshot, releasing its resources (locks, transactions).
func (p *VTproto) MarshalStreamSnapshot(snap KVSnapshotIter, deletePrefixes, deleteKeys []string) io.ReadCloser {
	return &lazySnapshotMarshaler{snap: snap, deletePrefixes: deletePrefixes, deleteKeys: deleteKeys}
}

// lazySnapshotMarshaler streams the protobuf wire format from a pull-based
// snapshot iterator. It is the KVImpl counterpart of fastStreamingMarshaler:
// entries are encoded one at a time as Read() drains them, so the whole
// serialized store is never buffered in memory.
type lazySnapshotMarshaler struct {
	snap           KVSnapshotIter
	deletePrefixes []string
	deleteKeys     []string

	kvDone    bool // snapshot exhausted, move on to delete prefixes
	prefixIdx int  // index of the next delete-prefix to encode
	keyIdx    int  // index of the next delete-key to encode

	entry     []byte // current encoded entry awaiting readout (reused across entries)
	entryPos  int    // read position within entry
	varintBuf [10]byte
	enc       fastStreamingMarshaler // stateless encoding helpers
	closed    bool
}

// encodeNextEntry pulls the next KV entry from the snapshot (then delete
// prefixes, then delete keys) and serializes it into l.entry, reusing its
// backing array.
// Returns false once everything has been encoded.
func (l *lazySnapshotMarshaler) encodeNextEntry() (bool, error) {
	l.entry = l.entry[:0]
	l.entryPos = 0

	if !l.kvDone {
		key, value, ok, err := l.snap.Next()
		if err != nil {
			return false, err
		}
		if ok {
			l.entry = l.enc.appendKVField(l.entry, key, value, l.varintBuf[:])
			return true, nil
		}
		l.kvDone = true
	}

	if l.prefixIdx < len(l.deletePrefixes) {
		prefix := l.deletePrefixes[l.prefixIdx]
		l.prefixIdx++
		l.entry = l.enc.appendDeletePrefixField(l.entry, prefix, l.varintBuf[:])
		return true, nil
	}

	if l.keyIdx < len(l.deleteKeys) {
		key := l.deleteKeys[l.keyIdx]
		l.keyIdx++
		l.entry = l.enc.appendDeleteKeyField(l.entry, key, l.varintBuf[:])
		return true, nil
	}

	return false, nil
}

func (l *lazySnapshotMarshaler) Read(p []byte) (n int, err error) {
	if l.closed {
		return 0, io.EOF
	}

	for n < len(p) {
		if l.entryPos >= len(l.entry) {
			more, err := l.encodeNextEntry()
			if err != nil {
				return n, err
			}
			if !more {
				break // everything has been encoded and read
			}
		}

		copied := copy(p[n:], l.entry[l.entryPos:])
		n += copied
		l.entryPos += copied
	}

	if n == 0 {
		return 0, io.EOF
	}

	return n, nil
}

func (l *lazySnapshotMarshaler) Close() error {
	if l.closed {
		return nil
	}
	l.closed = true
	l.entry = nil
	return l.snap.Close()
}

// MarshalStreamUnsorted streams the StoreData in protobuf wire format without
// sorting keys, ranging the map directly from a producer goroutine. It avoids
// both the O(n log n) key sort and the O(n) key-slice allocation that
// MarshalStream needs, at the cost of nondeterministic entry order. Only one
// entry plus a small write buffer is held in memory at a time.
//
// The caller MUST Close() the returned reader; doing so unblocks the producer
// goroutine if it is still writing.
func (p *VTproto) MarshalStreamUnsorted(data *StoreData) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		var enc fastStreamingMarshaler
		var varintBuf [10]byte
		var entry []byte
		bw := bufio.NewWriterSize(pw, 128*1024)

		for key, value := range data.Kv {
			entry = enc.appendKVField(entry[:0], key, value, varintBuf[:])
			if _, err := bw.Write(entry); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		for _, prefix := range data.DeletePrefixes {
			entry = enc.appendDeletePrefixField(entry[:0], prefix, varintBuf[:])
			if _, err := bw.Write(entry); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		for _, key := range data.DeleteKeys {
			entry = enc.appendDeleteKeyField(entry[:0], key, varintBuf[:])
			if _, err := bw.Write(entry); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(bw.Flush())
	}()
	return pr
}

// fastStreamingMarshaler lazily serializes a StoreData into the standard
// protobuf wire format, encoding a single entry at a time as Read() consumes
// it. Peak memory stays proportional to the largest single entry plus the
// (values-free) sorted key slice, instead of buffering the whole serialized
// store like an eager marshal would.
type fastStreamingMarshaler struct {
	kv             map[string][]byte
	sortedKeys     []string // stable iteration order for KV entries
	deletePrefixes []string
	deleteKeys     []string

	keyIdx       int // index of the next KV entry to encode
	prefixIdx    int // index of the next delete-prefix to encode
	deleteKeyIdx int // index of the next delete-key to encode

	entry     []byte // current encoded entry awaiting readout (reused across entries)
	entryPos  int    // read position within entry
	varintBuf [10]byte
	closed    bool
}

func newFastStreamingMarshaler(data *StoreData, _ int64) *fastStreamingMarshaler {
	f := &fastStreamingMarshaler{
		kv:             data.Kv,
		deletePrefixes: data.DeletePrefixes,
		deleteKeys:     data.DeleteKeys,
	}
	f.sortedKeys = f.getSortedKeys(data.Kv)
	return f
}

// encodeNextEntry serializes the next KV entry (then delete prefixes, then
// delete keys) into f.entry, reusing its backing array. Returns false once everything has been
// encoded.
func (f *fastStreamingMarshaler) encodeNextEntry() bool {
	f.entry = f.entry[:0]
	f.entryPos = 0

	if f.keyIdx < len(f.sortedKeys) {
		key := f.sortedKeys[f.keyIdx]
		f.keyIdx++
		f.entry = f.appendKVField(f.entry, key, f.kv[key], f.varintBuf[:])
		return true
	}

	if f.prefixIdx < len(f.deletePrefixes) {
		prefix := f.deletePrefixes[f.prefixIdx]
		f.prefixIdx++
		f.entry = f.appendDeletePrefixField(f.entry, prefix, f.varintBuf[:])
		return true
	}

	if f.deleteKeyIdx < len(f.deleteKeys) {
		key := f.deleteKeys[f.deleteKeyIdx]
		f.deleteKeyIdx++
		f.entry = f.appendDeleteKeyField(f.entry, key, f.varintBuf[:])
		return true
	}

	return false
}

// getSortedKeys returns sorted keys with minimal allocations
func (f *fastStreamingMarshaler) getSortedKeys(kv map[string][]byte) []string {
	if len(kv) == 0 {
		return nil
	}

	keys := make([]string, 0, len(kv))
	for key := range kv {
		keys = append(keys, key)
	}

	// Use optimized sorting for small slices
	n := len(keys)
	if n <= 20 {
		// Insertion sort for small arrays
		for i := 1; i < n; i++ {
			key := keys[i]
			j := i - 1
			for j >= 0 && keys[j] > key {
				keys[j+1] = keys[j]
				j--
			}
			keys[j+1] = key
		}
	} else {
		// Quick sort for larger arrays
		f.quickSort(keys, 0, n-1)
	}

	return keys
}

// quickSort implements efficient in-place sorting
func (f *fastStreamingMarshaler) quickSort(keys []string, low, high int) {
	if low < high {
		pi := f.partition(keys, low, high)
		f.quickSort(keys, low, pi-1)
		f.quickSort(keys, pi+1, high)
	}
}

func (f *fastStreamingMarshaler) partition(keys []string, low, high int) int {
	pivot := keys[high]
	i := low - 1

	for j := low; j < high; j++ {
		if keys[j] <= pivot {
			i++
			keys[i], keys[j] = keys[j], keys[i]
		}
	}
	keys[i+1], keys[high] = keys[high], keys[i+1]
	return i + 1
}

// appendKVField appends a complete KV field to the buffer
func (f *fastStreamingMarshaler) appendKVField(buf []byte, key string, value []byte, varintBuf []byte) []byte {
	keyLen := len(key)
	valueLen := len(value)
	keyFieldSize := varintSize(1<<3|2) + varintSize(uint64(keyLen)) + keyLen
	valueFieldSize := varintSize(2<<3|2) + varintSize(uint64(valueLen)) + valueLen
	mapEntrySize := keyFieldSize + valueFieldSize

	// Field header and length
	buf = appendVarint(buf, 1<<3|2, varintBuf)
	buf = appendVarint(buf, uint64(mapEntrySize), varintBuf)

	// Key field
	buf = appendVarint(buf, 1<<3|2, varintBuf)
	buf = appendVarint(buf, uint64(keyLen), varintBuf)
	buf = append(buf, key...)

	// Value field
	buf = appendVarint(buf, 2<<3|2, varintBuf)
	buf = appendVarint(buf, uint64(valueLen), varintBuf)
	buf = append(buf, value...)

	return buf
}

// appendDeletePrefixField appends a delete prefix field to the buffer
func (f *fastStreamingMarshaler) appendDeletePrefixField(buf []byte, prefix string, varintBuf []byte) []byte {
	buf = appendVarint(buf, 2<<3|2, varintBuf)
	buf = appendVarint(buf, uint64(len(prefix)), varintBuf)
	return append(buf, prefix...)
}

// appendDeleteKeyField appends a delete key field to the buffer
func (f *fastStreamingMarshaler) appendDeleteKeyField(buf []byte, key string, varintBuf []byte) []byte {
	buf = appendVarint(buf, 3<<3|2, varintBuf)
	buf = appendVarint(buf, uint64(len(key)), varintBuf)
	return append(buf, key...)
}

func (f *fastStreamingMarshaler) Read(p []byte) (n int, err error) {
	if f.closed {
		return 0, io.EOF
	}

	for n < len(p) {
		if f.entryPos >= len(f.entry) {
			if !f.encodeNextEntry() {
				break // everything has been encoded and read
			}
		}

		copied := copy(p[n:], f.entry[f.entryPos:])
		n += copied
		f.entryPos += copied
	}

	if n == 0 {
		return 0, io.EOF
	}

	return n, nil
}

func (f *fastStreamingMarshaler) Close() error {
	f.closed = true
	f.entry = nil
	f.sortedKeys = nil
	f.kv = nil
	return nil
}

// Fast varint encoding that reuses a buffer
func appendVarint(dst []byte, x uint64, buf []byte) []byte {
	i := 0
	for x >= 0x80 {
		buf[i] = byte(x) | 0x80
		x >>= 7
		i++
	}
	buf[i] = byte(x)
	return append(dst, buf[:i+1]...)
}

// Fast varint size calculation
func varintSize(x uint64) int {
	switch {
	case x < 1<<7:
		return 1
	case x < 1<<14:
		return 2
	case x < 1<<21:
		return 3
	case x < 1<<28:
		return 4
	case x < 1<<35:
		return 5
	case x < 1<<42:
		return 6
	case x < 1<<49:
		return 7
	case x < 1<<56:
		return 8
	case x < 1<<63:
		return 9
	default:
		return 10
	}
}

// The function `func (m *StoreData) UnmarshalVT(dAtA []byte) error` that is generated
// by the vtprotobuf protobuf plugin is ok, but we can greatly improve the allocation and
// speed with a few optimizations. This function is a 98% copy of the function in
// ./pb/store_vtproto.pb.go
// we've added byte counter too
// appendDeleteEntry appends a delete_prefixes (field 2) or delete_keys (field 3)
// entry to m.
func appendDeleteEntry(m *pbstore.StoreData, fieldNum int32, value string) {
	switch fieldNum {
	case 2:
		m.DeletePrefixes = append(m.DeletePrefixes, value)
	case 3:
		m.DeleteKeys = append(m.DeleteKeys, value)
	}
}

func unmarshalVT(m *pbstore.StoreData, dAtA []byte) (dataSize uint64, err error) {
	l := len(dAtA)
	iNdEx := 0
	for iNdEx < l {
		preIndex := iNdEx
		var wire uint64
		for shift := uint(0); ; shift += 7 {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			if iNdEx >= l {
				return 0, io.ErrUnexpectedEOF
			}
			b := dAtA[iNdEx]
			iNdEx++
			wire |= uint64(b&0x7F) << shift
			if b < 0x80 {
				break
			}
		}
		fieldNum := int32(wire >> 3)
		wireType := int(wire & 0x7)
		if wireType == 4 {
			return 0, fmt.Errorf("proto: StoreData: wiretype end group for non-group")
		}
		if fieldNum <= 0 {
			return 0, fmt.Errorf("proto: StoreData: illegal tag %d (wire type %d)", fieldNum, wire)
		}
		switch fieldNum {
		case 1:
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field Kv", wireType)
			}
			var msglen int
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				b := dAtA[iNdEx]
				iNdEx++
				msglen |= int(b&0x7F) << shift
				if b < 0x80 {
					break
				}
			}
			if msglen < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			postIndex := iNdEx + msglen
			if postIndex < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			if postIndex > l {
				return 0, io.ErrUnexpectedEOF
			}
			if m.Kv == nil {
				m.Kv = make(map[string][]byte)
			}
			var mapkey string
			var mapvalue []byte
			for iNdEx < postIndex {
				entryPreIndex := iNdEx
				var wire uint64
				for shift := uint(0); ; shift += 7 {
					if shift >= 64 {
						return 0, pbstore.ErrIntOverflow
					}
					if iNdEx >= l {
						return 0, io.ErrUnexpectedEOF
					}
					b := dAtA[iNdEx]
					iNdEx++
					wire |= uint64(b&0x7F) << shift
					if b < 0x80 {
						break
					}
				}
				fieldNum := int32(wire >> 3)
				if fieldNum == 1 {
					var stringLenmapkey uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := dAtA[iNdEx]
						iNdEx++
						stringLenmapkey |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intStringLenmapkey := int(stringLenmapkey)
					if intStringLenmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postStringIndexmapkey := iNdEx + intStringLenmapkey
					if postStringIndexmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postStringIndexmapkey > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					//mapkey = string(dAtA[iNdEx:postStringIndexmapkey])
					mapkey = unsafeGetString(dAtA[iNdEx:postStringIndexmapkey])

					iNdEx = postStringIndexmapkey
				} else if fieldNum == 2 {
					var mapbyteLen uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := dAtA[iNdEx]
						iNdEx++
						mapbyteLen |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intMapbyteLen := int(mapbyteLen)
					if intMapbyteLen < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postbytesIndex := iNdEx + intMapbyteLen
					if postbytesIndex < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postbytesIndex > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					//mapvalue = make([]byte, mapbyteLen)
					//copy(mapvalue, dAtA[iNdEx:postbytesIndex])
					mapvalue = dAtA[iNdEx:postbytesIndex]
					iNdEx = postbytesIndex

				} else {
					iNdEx = entryPreIndex
					skippy, err := skip(dAtA[iNdEx:])
					if err != nil {
						return 0, err
					}
					if (skippy < 0) || (iNdEx+skippy) < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if (iNdEx + skippy) > postIndex {
						return 0, io.ErrUnexpectedEOF
					}
					iNdEx += skippy
				}
			}
			m.Kv[mapkey] = mapvalue
			dataSize += uint64(len(mapkey) + len(mapvalue))
			iNdEx = postIndex
		case 2, 3: // delete_prefixes and delete_keys
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field %d", wireType, fieldNum)
			}
			var stringLen uint64
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				b := dAtA[iNdEx]
				iNdEx++
				stringLen |= uint64(b&0x7F) << shift
				if b < 0x80 {
					break
				}
			}
			intStringLen := int(stringLen)
			if intStringLen < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			postIndex := iNdEx + intStringLen
			if postIndex < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			if postIndex > l {
				return 0, io.ErrUnexpectedEOF
			}

			// @julien do not waste time allocating here
			//m.DeletePrefixes = append(m.DeletePrefixes, string(dAtA[iNdEx:postIndex]))
			appendDeleteEntry(m, fieldNum, unsafeGetString(dAtA[iNdEx:postIndex]))
			iNdEx = postIndex
		default:
			iNdEx = preIndex
			skippy, err := skip(dAtA[iNdEx:])
			if err != nil {
				return 0, err
			}
			if (skippy < 0) || (iNdEx+skippy) < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			if (iNdEx + skippy) > l {
				return 0, io.ErrUnexpectedEOF
			}
			//m.unknownFields = append(m.unknownFields, dAtA[iNdEx:iNdEx+skippy]...)
			iNdEx += skippy
		}
	}

	if iNdEx > l {
		return 0, io.ErrUnexpectedEOF
	}
	return
}

// Buffer pool for reusing byte slices to reduce allocations
var bufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 8192) // 8KB initial buffer
		return &buf
	},
}

// Optimized buffered reader pool
var bufferedReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 32768) // 32KB buffer
	},
}

// Large buffer pool for high-performance operations
var largeBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 65536) // 64KB buffer
		return &buf
	},
}

// unmarshalVTStreamFast is an ultra-optimized version that pre-allocates larger buffers
// and uses bulk reading strategies for better performance on large datasets
func unmarshalVTStreamFast(m *pbstore.StoreData, reader io.Reader, estimatedSize int64) (dataSize uint64, err error) {
	// Use larger buffer for better performance
	bufPtr := largeBufPool.Get().(*[]byte)
	defer func() {
		// Ensure buffer is always returned to pool, even on panic
		largeBufPool.Put(bufPtr)
	}()

	// Create larger buffered reader based on estimated size
	bufferSize := int64(32768) // Default 32KB
	if estimatedSize > 0 {
		// Use 1/16 of estimated size for buffer, capped at 1MB
		proposed := estimatedSize / 16
		if proposed > 1048576 {
			proposed = 1048576
		}
		if proposed < 32768 {
			proposed = 32768
		}
		bufferSize = proposed
	}

	br := bufio.NewReaderSize(reader, int(bufferSize))
	workBuf := *bufPtr

	// Expand working buffer if needed for large entries
	if estimatedSize > 65536 {
		if int64(len(workBuf)) < estimatedSize/8 {
			workBuf = make([]byte, estimatedSize/8)
			*bufPtr = workBuf
		}
	}

	// Fast varint reading
	readVarint := func() (uint64, error) {
		var value uint64
		var shift uint
		for {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			b, err := br.ReadByte()
			if err != nil {
				return 0, err
			}
			value |= uint64(b&0x7F) << shift
			if b < 0x80 {
				break
			}
			shift += 7
		}
		return value, nil
	}

	// High-performance exact read with buffer growth, returns copy for persistent data
	readExactFast := func(n int) ([]byte, error) {
		if n > len(workBuf) {
			// Exponential growth for large allocations
			newSize := max(len(workBuf)*2, n)
			workBuf = make([]byte, newSize)
			*bufPtr = workBuf
		}
		_, err := io.ReadFull(br, workBuf[:n])
		if err != nil {
			return nil, err
		}
		// Return a copy since the working buffer will be reused
		result := make([]byte, n)
		copy(result, workBuf[:n])
		return result, nil
	}

	for {
		wire, err := readVarint()
		if err != nil {
			if err == io.EOF {
				break
			}
			return 0, err
		}

		fieldNum := int32(wire >> 3)
		wireType := int(wire & 0x7)

		if wireType == 4 {
			return 0, fmt.Errorf("proto: StoreData: wiretype end group for non-group")
		}
		if fieldNum <= 0 {
			return 0, fmt.Errorf("proto: StoreData: illegal tag %d (wire type %d)", fieldNum, wire)
		}

		switch fieldNum {
		case 1: // kv field
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field Kv", wireType)
			}

			msglen, err := readVarint()
			if err != nil {
				return 0, err
			}

			entryData, err := readExactFast(int(msglen))
			if err != nil {
				return 0, err
			}

			if m.Kv == nil {
				m.Kv = make(map[string][]byte)
			}

			var mapkey string
			var mapvalue []byte

			// Fast parse map entry
			iNdEx := 0
			l := int(msglen)
			for iNdEx < l {
				var wire uint64
				for shift := uint(0); ; shift += 7 {
					if shift >= 64 {
						return 0, pbstore.ErrIntOverflow
					}
					if iNdEx >= l {
						return 0, io.ErrUnexpectedEOF
					}
					b := entryData[iNdEx]
					iNdEx++
					wire |= uint64(b&0x7F) << shift
					if b < 0x80 {
						break
					}
				}
				fieldNum := int32(wire >> 3)

				if fieldNum == 1 { // key
					var stringLenmapkey uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := entryData[iNdEx]
						iNdEx++
						stringLenmapkey |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intStringLenmapkey := int(stringLenmapkey)
					if intStringLenmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postStringIndexmapkey := iNdEx + intStringLenmapkey
					if postStringIndexmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postStringIndexmapkey > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					mapkey = unsafeGetString(entryData[iNdEx:postStringIndexmapkey])
					iNdEx = postStringIndexmapkey

				} else if fieldNum == 2 { // value
					var mapbyteLen uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := entryData[iNdEx]
						iNdEx++
						mapbyteLen |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intMapbyteLen := int(mapbyteLen)
					if intMapbyteLen < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postbytesIndex := iNdEx + intMapbyteLen
					if postbytesIndex < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postbytesIndex > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					mapvalue = entryData[iNdEx:postbytesIndex]
					iNdEx = postbytesIndex
				} else {
					skippy, err := skipInBuffer(entryData[iNdEx:])
					if err != nil {
						return 0, err
					}
					if skippy < 0 || iNdEx+skippy < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if iNdEx+skippy > l {
						return 0, io.ErrUnexpectedEOF
					}
					iNdEx += skippy
				}
			}

			m.Kv[mapkey] = mapvalue
			dataSize += uint64(len(mapkey) + len(mapvalue))

		case 2, 3: // delete_prefixes and delete_keys
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field %d", wireType, fieldNum)
			}

			stringLen, err := readVarint()
			if err != nil {
				return 0, err
			}

			stringData, err := readExactFast(int(stringLen))
			if err != nil {
				return 0, err
			}

			// Create a copy for persistent storage since stringData will be reused
			prefixCopy := make([]byte, len(stringData))
			copy(prefixCopy, stringData)
			// @julien do not waste time allocating here
			appendDeleteEntry(m, fieldNum, unsafeGetString(prefixCopy))

		default:
			if err := skipFieldFromBufferedReader(br, wireType); err != nil {
				return 0, err
			}
		}
	}

	return dataSize, nil
}

// unmarshalVTStream unmarshals data from a stream using standard buffer sizes
func unmarshalVTStream(m *pbstore.StoreData, reader io.Reader) (dataSize uint64, err error) {
	// Get pooled buffer and buffered reader
	bufPtr := bufferPool.Get().(*[]byte)
	defer func() {
		// Ensure buffer is always returned to pool, even on panic
		bufferPool.Put(bufPtr)
	}()

	br := bufferedReaderPool.Get().(*bufio.Reader)
	br.Reset(reader)
	defer func() {
		// Ensure buffered reader is always returned to pool, even on panic
		bufferedReaderPool.Put(br)
	}()

	workBuf := *bufPtr

	// Fast varint reading using buffered reader
	readVarint := func() (uint64, error) {
		var value uint64
		var shift uint
		for {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			b, err := br.ReadByte()
			if err != nil {
				return 0, err
			}
			value |= uint64(b&0x7F) << shift
			if b < 0x80 {
				break
			}
			shift += 7
		}
		return value, nil
	}

	// Optimized function to read exact bytes, returning a copy for persistent data
	readExactOptimized := func(n int) ([]byte, error) {
		if n > len(workBuf) {
			// Grow buffer if needed
			workBuf = make([]byte, n*2)
			*bufPtr = workBuf
		}
		_, err := io.ReadFull(br, workBuf[:n])
		if err != nil {
			return nil, err
		}
		// Return a copy since the working buffer will be reused
		result := make([]byte, n)
		copy(result, workBuf[:n])
		return result, nil
	}

	for {
		// Read wire type and field number
		wire, err := readVarint()
		if err != nil {
			if err == io.EOF {
				break
			}
			return 0, err
		}

		fieldNum := int32(wire >> 3)
		wireType := int(wire & 0x7)

		if wireType == 4 {
			return 0, fmt.Errorf("proto: StoreData: wiretype end group for non-group")
		}
		if fieldNum <= 0 {
			return 0, fmt.Errorf("proto: StoreData: illegal tag %d (wire type %d)", fieldNum, wire)
		}

		switch fieldNum {
		case 1: // kv field
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field Kv", wireType)
			}

			// Read message length
			msglen, err := readVarint()
			if err != nil {
				return 0, err
			}

			// Read the entire map entry using optimized buffer
			entryData, err := readExactOptimized(int(msglen))
			if err != nil {
				return 0, err
			}

			if m.Kv == nil {
				m.Kv = make(map[string][]byte)
			}

			var mapkey string
			var mapvalue []byte

			// Parse the map entry from the buffer
			iNdEx := 0
			l := int(msglen)
			for iNdEx < l {
				// Read field wire
				var wire uint64
				for shift := uint(0); ; shift += 7 {
					if shift >= 64 {
						return 0, pbstore.ErrIntOverflow
					}
					if iNdEx >= l {
						return 0, io.ErrUnexpectedEOF
					}
					b := entryData[iNdEx]
					iNdEx++
					wire |= uint64(b&0x7F) << shift
					if b < 0x80 {
						break
					}
				}
				fieldNum := int32(wire >> 3)

				if fieldNum == 1 { // key
					var stringLenmapkey uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := entryData[iNdEx]
						iNdEx++
						stringLenmapkey |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intStringLenmapkey := int(stringLenmapkey)
					if intStringLenmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postStringIndexmapkey := iNdEx + intStringLenmapkey
					if postStringIndexmapkey < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postStringIndexmapkey > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					mapkey = unsafeGetString(entryData[iNdEx:postStringIndexmapkey])
					iNdEx = postStringIndexmapkey

				} else if fieldNum == 2 { // value
					var mapbyteLen uint64
					for shift := uint(0); ; shift += 7 {
						if shift >= 64 {
							return 0, pbstore.ErrIntOverflow
						}
						if iNdEx >= l {
							return 0, io.ErrUnexpectedEOF
						}
						b := entryData[iNdEx]
						iNdEx++
						mapbyteLen |= uint64(b&0x7F) << shift
						if b < 0x80 {
							break
						}
					}
					intMapbyteLen := int(mapbyteLen)
					if intMapbyteLen < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					postbytesIndex := iNdEx + intMapbyteLen
					if postbytesIndex < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if postbytesIndex > l {
						return 0, io.ErrUnexpectedEOF
					}

					// @julien do not waste time allocating here
					mapvalue = entryData[iNdEx:postbytesIndex]
					iNdEx = postbytesIndex
				} else {
					// Skip unknown field
					skippy, err := skipInBuffer(entryData[iNdEx:])
					if err != nil {
						return 0, err
					}
					if skippy < 0 || iNdEx+skippy < 0 {
						return 0, pbstore.ErrInvalidLength
					}
					if iNdEx+skippy > l {
						return 0, io.ErrUnexpectedEOF
					}
					iNdEx += skippy
				}
			}

			m.Kv[mapkey] = mapvalue
			dataSize += uint64(len(mapkey) + len(mapvalue))

		case 2, 3: // delete_prefixes and delete_keys
			if wireType != 2 {
				return 0, fmt.Errorf("proto: wrong wireType = %d for field %d", wireType, fieldNum)
			}

			// Read string length
			stringLen, err := readVarint()
			if err != nil {
				return 0, err
			}

			// Read string data using optimized buffer
			stringData, err := readExactOptimized(int(stringLen))
			if err != nil {
				return 0, err
			}

			// Create a copy for persistent storage since stringData will be reused
			prefixCopy := make([]byte, len(stringData))
			copy(prefixCopy, stringData)
			// @julien do not waste time allocating here
			appendDeleteEntry(m, fieldNum, unsafeGetString(prefixCopy))

		default:
			// Skip unknown field using buffered reader
			if err := skipFieldFromBufferedReader(br, wireType); err != nil {
				return 0, err
			}
		}
	}

	return dataSize, nil
}

// skipFieldFromBufferedReader skips a field by reading from the buffered stream
func skipFieldFromBufferedReader(br *bufio.Reader, wireType int) error {
	readVarint := func() (uint64, error) {
		var value uint64
		var shift uint
		for {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			b, err := br.ReadByte()
			if err != nil {
				return 0, err
			}
			value |= uint64(b&0x7F) << shift
			if b < 0x80 {
				break
			}
			shift += 7
		}
		return value, nil
	}

	switch wireType {
	case 0: // Varint
		_, err := readVarint()
		return err
	case 1: // Fixed64
		_, err := br.Discard(8)
		return err
	case 2: // Length-delimited
		length, err := readVarint()
		if err != nil {
			return err
		}
		// Skip the data efficiently
		_, err = br.Discard(int(length))
		return err
	case 5: // Fixed32
		_, err := br.Discard(4)
		return err
	default:
		return fmt.Errorf("proto: illegal wireType %d", wireType)
	}
}

// skipInBuffer is like skip but works on a buffer slice
func skipInBuffer(dAtA []byte) (n int, err error) {
	l := len(dAtA)
	iNdEx := 0
	if iNdEx < l {
		var wire uint64
		for shift := uint(0); ; shift += 7 {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			if iNdEx >= l {
				return 0, io.ErrUnexpectedEOF
			}
			b := dAtA[iNdEx]
			iNdEx++
			wire |= (uint64(b) & 0x7F) << shift
			if b < 0x80 {
				break
			}
		}
		wireType := int(wire & 0x7)
		switch wireType {
		case 0:
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				iNdEx++
				if dAtA[iNdEx-1] < 0x80 {
					break
				}
			}
		case 1:
			iNdEx += 8
		case 2:
			var length int
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				b := dAtA[iNdEx]
				iNdEx++
				length |= (int(b) & 0x7F) << shift
				if b < 0x80 {
					break
				}
			}
			if length < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			iNdEx += length
		case 5:
			iNdEx += 4
		default:
			return 0, fmt.Errorf("proto: illegal wireType %d", wireType)
		}
		if iNdEx < 0 {
			return 0, pbstore.ErrInvalidLength
		}
		return iNdEx, nil
	}
	return 0, io.ErrUnexpectedEOF
}

func skip(dAtA []byte) (n int, err error) {
	l := len(dAtA)
	iNdEx := 0
	depth := 0
	for iNdEx < l {
		var wire uint64
		for shift := uint(0); ; shift += 7 {
			if shift >= 64 {
				return 0, pbstore.ErrIntOverflow
			}
			if iNdEx >= l {
				return 0, io.ErrUnexpectedEOF
			}
			b := dAtA[iNdEx]
			iNdEx++
			wire |= (uint64(b) & 0x7F) << shift
			if b < 0x80 {
				break
			}
		}
		wireType := int(wire & 0x7)
		switch wireType {
		case 0:
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				iNdEx++
				if dAtA[iNdEx-1] < 0x80 {
					break
				}
			}
		case 1:
			iNdEx += 8
		case 2:
			var length int
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 {
					return 0, pbstore.ErrIntOverflow
				}
				if iNdEx >= l {
					return 0, io.ErrUnexpectedEOF
				}
				b := dAtA[iNdEx]
				iNdEx++
				length |= (int(b) & 0x7F) << shift
				if b < 0x80 {
					break
				}
			}
			if length < 0 {
				return 0, pbstore.ErrInvalidLength
			}
			iNdEx += length
		case 3:
			depth++
		case 4:
			if depth == 0 {
				return 0, pbstore.ErrUnexpectedEndOfGroup
			}
			depth--
		case 5:
			iNdEx += 4
		default:
			return 0, fmt.Errorf("proto: illegal wireType %d", wireType)
		}
		if iNdEx < 0 {
			return 0, pbstore.ErrInvalidLength
		}
		if depth == 0 {
			return iNdEx, nil
		}
	}
	return 0, io.ErrUnexpectedEOF
}

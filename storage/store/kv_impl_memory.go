package store

import (
	"fmt"
	"iter"
	"sort"
	"strings"

	"github.com/streamingfast/substreams/metrics"
	"github.com/streamingfast/substreams/storage/store/marshaller"
)

// defaultMaxInFlightMemorySnapshots bounds concurrent Snapshot() pointer-copies on a
// memory-backed store when the caller doesn't set MemoryBackendConfig.MaxInFlightSnapshots.
const defaultMaxInFlightMemorySnapshots = 4

// memoryKVImpl is an in-memory KVImpl backed by a Go map.
// All data lives in the Go heap. This is the original behavior and is kept for backward compatibility.
type memoryKVImpl struct {
	kv        map[string][]byte
	storeName string // for metrics labels

	// snapshotSem bounds concurrent in-flight Snapshot() pointer-copies; see
	// MemoryBackendConfig.MaxInFlightSnapshots.
	snapshotSem chan struct{}
}

// newMemoryKVImpl creates a new in-memory KVImpl.
func newMemoryKVImpl() *memoryKVImpl {
	return &memoryKVImpl{
		kv:          make(map[string][]byte),
		storeName:   "unknown",
		snapshotSem: make(chan struct{}, defaultMaxInFlightMemorySnapshots),
	}
}

// newMemoryKVImplWithStoreName creates a new in-memory KVImpl with a store name for metrics.
func newMemoryKVImplWithStoreName(storeName string) *memoryKVImpl {
	impl := newMemoryKVImpl()
	impl.storeName = storeName

	// Record backend type metric
	if metrics.StoreBackendType != nil {
		metrics.StoreBackendType.SetFloat64(2.0, "memory", storeName)
	}

	return impl
}

// newMemoryKVImplWithConfig creates a new in-memory KVImpl with explicit backend options.
func newMemoryKVImplWithConfig(storeName string, cfg *MemoryBackendConfig) *memoryKVImpl {
	impl := newMemoryKVImplWithStoreName(storeName)
	maxInFlight := cfg.MaxInFlightSnapshots
	if maxInFlight <= 0 {
		maxInFlight = defaultMaxInFlightMemorySnapshots
	}
	impl.snapshotSem = make(chan struct{}, maxInFlight)
	return impl
}

func (m *memoryKVImpl) Get(key string) ([]byte, bool) {
	val, found := m.kv[key]
	return val, found
}

func (m *memoryKVImpl) Set(key string, value []byte) error {
	m.kv[key] = value
	return nil
}

func (m *memoryKVImpl) Delete(key string) error {
	delete(m.kv, key)
	return nil
}

func (m *memoryKVImpl) Scan(prefix string, fn func(key string, value []byte) bool) error {
	// Collect matching keys first to ensure deterministic iteration order
	var keys []string
	for key := range m.kv {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	// Iterate in sorted order
	for _, key := range keys {
		if !fn(key, m.kv[key]) {
			break
		}
	}
	return nil
}

func (m *memoryKVImpl) Iter(fn func(key string, value []byte) error) error {
	// Collect all keys for deterministic iteration order
	keys := make([]string, 0, len(m.kv))
	for key := range m.kv {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// Iterate in sorted order
	for _, key := range keys {
		if err := fn(key, m.kv[key]); err != nil {
			return err
		}
	}
	return nil
}

func (m *memoryKVImpl) Clear() error {
	m.kv = make(map[string][]byte)
	return nil
}

func (m *memoryKVImpl) Load(it iter.Seq2[marshaller.StoreDataEntry, error]) (*marshaller.StoreDataTrailer, error) {
	m.kv = make(map[string][]byte)

	var trailer marshaller.StoreDataTrailer
	for entry, err := range it {
		if err != nil {
			return nil, err
		}
		if t := entry.Trailer(); t != nil {
			trailer.DeletePrefixes = append(trailer.DeletePrefixes, t.DeletePrefixes...)
			trailer.DeleteKeys = append(trailer.DeleteKeys, t.DeleteKeys...)
			if t.TotalSizeBytes > 0 {
				trailer.TotalSizeBytes = t.TotalSizeBytes
			}
			continue
		}
		kv := entry.KV()
		// TODO: Investigate this operation
		// Copy the key — UnmarshalIter uses unsafeGetString from a reused buffer,
		// so the string's backing bytes are only valid during this iteration.
		m.kv[strings.Clone(kv.Key)] = kv.Value
	}
	return &trailer, nil
}

func (m *memoryKVImpl) BatchDelete(keys []string) (map[string]int, error) {
	deleted := make(map[string]int, len(keys))
	for _, key := range keys {
		if val, found := m.kv[key]; found {
			deleted[key] = len(val)
			delete(m.kv, key)
		}
	}
	return deleted, nil
}

func (m *memoryKVImpl) BatchSet(kv map[string][]byte) error {
	for k, v := range kv {
		m.kv[k] = v
	}
	return nil
}

func (m *memoryKVImpl) GetMany(keys []string) (map[string][]byte, error) {
	result := make(map[string][]byte, len(keys))
	for _, k := range keys {
		if v, ok := m.kv[k]; ok {
			result[k] = v
		}
	}
	return result, nil
}

func (m *memoryKVImpl) GetManySizes(keys []string) (map[string]int, error) {
	result := make(map[string]int, len(keys))
	for _, k := range keys {
		if v, ok := m.kv[k]; ok {
			result[k] = len(v)
		}
	}
	return result, nil
}

func (m *memoryKVImpl) Save() iter.Seq2[marshaller.StoreDataEntry, error] {
	return func(yield func(marshaller.StoreDataEntry, error) bool) {
		keys := make([]string, 0, len(m.kv))
		for k := range m.kv {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			if !yield(marshaller.NewKVEntry(k, m.kv[k]), nil) {
				return
			}
		}
	}
}

// Snapshot returns a pull-based iterator over the store in sorted key order.
// Only the key slice is copied; values are read from the live map, matching
// the memory-backend assumption that the store is not mutated during a save.
// Snapshot captures a stable view of the store at call time. It copies the
// key/value *pointers* into a slice up front rather than holding the live map
// and reading it per Next(): with the lazy streaming marshal a snapshot's read
// window spans the whole upload, and reading the live map while another
// goroutine writes it is a fatal (unrecoverable) "concurrent map read and map
// write" panic. Copying the entries here gives memory the same "frozen during
// save" safety the mmap backend gets from its snapMu write-gate — the two
// backends must not have different concurrency envelopes.
//
// This copies pointers only, not value bytes: Set replaces map entries and
// never mutates a stored []byte in place, so the captured slices stay valid and
// unchanged for the snapshot's lifetime without duplicating the payload.
func (m *memoryKVImpl) Snapshot() (marshaller.KVSnapshotIter, error) {
	m.snapshotSem <- struct{}{}

	keys := make([]string, 0, len(m.kv))
	for k := range m.kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	entries := make([]memorySnapshotEntry, len(keys))
	for i, k := range keys {
		entries[i] = memorySnapshotEntry{key: k, value: m.kv[k]}
	}
	return &memorySnapshotIter{entries: entries, release: func() { <-m.snapshotSem }}, nil
}

type memorySnapshotEntry struct {
	key   string
	value []byte
}

type memorySnapshotIter struct {
	entries []memorySnapshotEntry
	idx     int
	closed  bool
	release func()
}

func (it *memorySnapshotIter) Next() (string, []byte, bool, error) {
	if it.idx >= len(it.entries) {
		return "", nil, false, nil
	}
	e := it.entries[it.idx]
	it.idx++
	return e.key, e.value, true, nil
}

func (it *memorySnapshotIter) Reset() error {
	if it.closed {
		return fmt.Errorf("memory snapshot iterator used after close")
	}
	it.idx = 0
	return nil
}

func (it *memorySnapshotIter) Close() error {
	if it.closed {
		return nil
	}
	it.closed = true
	it.entries = nil
	it.release()
	return nil
}

func (m *memoryKVImpl) KeyCount() int {
	return len(m.kv)
}

func (m *memoryKVImpl) Close() error {
	// Drop the backing map so a lingering reference to this store (e.g. a
	// deferred close before GC, or an in-flight metadata goroutine) retains an
	// empty shell instead of the full multi-GB dataset.
	m.kv = nil
	return nil
}

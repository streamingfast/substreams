package store

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"

	"github.com/shopspring/decimal"
	pbssinternal "github.com/streamingfast/substreams/pb/sf/substreams/intern/v2"
	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

var _ Store = (*PartialKV)(nil)

type PartialKV struct {
	*baseStore

	initialBlock    uint64 // block at which we initialized this store
	DeletedPrefixes []string
	DeletedKeys     []string

	loadedFrom   string
	seenPrefixes map[string]bool
	seenKeys     map[string]bool
}

func (p *PartialKV) Roll(lastBlock uint64) {
	p.initialBlock = lastBlock
	// Reset the KV impl
	if err := p.baseStore.kvImpl.Clear(); err != nil {
		panic(fmt.Sprintf("failed to clear kv impl: %v", err))
	}

	// The deletes recorded so far belong to the segment just saved: carried
	// into the next partial, its merge would delete them again from the full
	// store, along with any key the previous segment set after deleting it.
	p.DeletedPrefixes = nil
	p.DeletedKeys = nil
	clear(p.seenPrefixes)
	clear(p.seenKeys)
}

func (p *PartialKV) InitialBlock() uint64 { return p.initialBlock }

func (p *PartialKV) Load(ctx context.Context, file *FileInfo) error {
	p.loadedFrom = file.Filename
	p.logger.Debug("loading partial store state from file", zap.String("filename", file.Filename))

	reader, err := loadStoreStream(ctx, p.objStore, file.Filename)
	if err != nil {
		return fmt.Errorf("load store stream: %w", err)
	}
	defer reader.Close()

	size, err := unmarshalIterInto(ctx, p.kvImpl, p.marshaller, reader, func(deletePrefixes, deleteKeys []string) {
		p.DeletedPrefixes = deletePrefixes
		p.DeletedKeys = deleteKeys
	})
	if err != nil {
		return fmt.Errorf("unmarshal store (streaming): %w", err)
	}

	p.logger.Debug("partial store loaded", zap.String("filename", file.Filename), zap.Int("key_count", p.kvImpl.KeyCount()), zap.Uint64("data_size", size))
	return nil
}

func (p *PartialKV) Save(endBoundaryBlock uint64) (*FileInfo, *fileWriter, error) {
	p.logger.Debug("writing partial store state", zap.Object("store", p))

	file := NewPartialFileInfo(p.name, p.initialBlock, endBoundaryBlock)
	p.logger.Debug("partial store save written", zap.String("file_name", file.Filename), zap.Stringer("block_range", file.Range))

	snap, err := p.kvImpl.Snapshot()
	if err != nil {
		return nil, nil, fmt.Errorf("snapshotting store %q: %w", p.name, err)
	}
	reader := p.marshaller.MarshalStreamSnapshot(snap, p.DeletedPrefixes, p.DeletedKeys)

	fw := &fileWriter{
		store:    p.objStore,
		filename: file.Filename,
		reader:   reader,
	}

	return file, fw, nil
}

func (p *PartialKV) DeletePrefix(ord uint64, prefix string) {
	p.baseStore.DeletePrefix(ord, prefix)
	p.recordDeletedPrefix(prefix)
}

func (p *PartialKV) DeleteKey(ord uint64, key string) {
	p.baseStore.DeleteKey(ord, key)
	p.recordDeletedKey(key)
}

// ApplyOps applies operations cached from an earlier run of the module,
// recording their deletes as DeletePrefix and DeleteKey do: tier2 rebuilds a
// partial from cached operations when it is missing, and the squash must
// replay those deletes too.
func (p *PartialKV) ApplyOps(in []byte) error {
	ops := &pbssinternal.Operations{}
	if err := proto.Unmarshal(in, ops); err != nil {
		return err
	}

	for _, op := range ops.Operations {
		switch op.Type {
		case pbssinternal.Operation_DELETE_PREFIX:
			p.recordDeletedPrefix(op.Key)
		case pbssinternal.Operation_DELETE_KEY:
			p.recordDeletedKey(op.Key)
		}
	}

	p.kvOps = ops
	return p.Flush()
}

func (p *PartialKV) recordDeletedPrefix(prefix string) {
	if !p.seenPrefixes[prefix] {
		p.DeletedPrefixes = append(p.DeletedPrefixes, prefix)
		p.seenPrefixes[prefix] = true
	}
}

func (p *PartialKV) recordDeletedKey(key string) {
	if !p.seenKeys[key] {
		p.DeletedKeys = append(p.DeletedKeys, key)
		p.seenKeys[key] = true
	}
}

func (p *PartialKV) DeleteStore(ctx context.Context, file *FileInfo) (err error) {
	zlog.Debug("deleting partial store file", zap.String("file_name", file.Filename))

	if err = p.objStore.DeleteObject(ctx, file.Filename); err != nil {
		zlog.Warn("deleting file", zap.String("file_name", file.Filename), zap.Error(err))
	}
	return err
}

func (p *PartialKV) String() string {
	return fmt.Sprintf("partialKV name %s moduleInitialBlock %d  keyCount %d deltasCount %d loadFrom %s", p.Name(), p.moduleInitialBlock, p.kvImpl.KeyCount(), len(p.deltas), p.loadedFrom)
}

func valueToFloat64(value []byte) float64 {
	return math.Float64frombits(binary.LittleEndian.Uint64(value))
}

func valueToInt64(value []byte) int64 {
	big := new(big.Int)
	big.SetString(string(value), 10)
	return big.Int64()
}

func valueToBigInt(value []byte) *big.Int {
	big := new(big.Int)
	big.SetString(string(value), 10)
	return big
}

func valueToBigDecimal(value []byte) (decimal.Decimal, error) {
	val := decimal.Decimal{}
	err := val.UnmarshalBinary(value)
	if err != nil {
		return decimal.Decimal{}, err
	}
	return val, nil
}

func (p *PartialKV) ApplyDelta(delta *pbsubstreams.StoreDelta) {
	panic("caching store cannot be used with deltas")
}

func (p *PartialKV) ApplyDeltasReverse(deltas []*pbsubstreams.StoreDelta) {
	panic("caching store cannot be used with deltas")
}

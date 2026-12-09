package store

import (
	"context"
	"fmt"

	"github.com/streamingfast/derr"
	"github.com/streamingfast/dstore"
	"github.com/streamingfast/logging"
	"go.uber.org/zap"

	"github.com/streamingfast/substreams/block"
	pbssinternal "github.com/streamingfast/substreams/pb/sf/substreams/intern/v2"
	pbsubstreams "github.com/streamingfast/substreams/pb/sf/substreams/v1"
	"github.com/streamingfast/substreams/storage/store/marshaller"
)

type Config struct {
	name           string
	moduleHash     string
	objStore       dstore.Store
	outputsStore   dstore.Store
	quickSaveStore dstore.Store

	moduleInitialBlock uint64
	updatePolicy       pbsubstreams.Module_KindStore_UpdatePolicy
	valueType          string

	appendLimit    uint64
	totalSizeLimit uint64
	itemSizeLimit  uint64

	scratchSpace string // local directory for ephemeral store files
	backend      string // "memory" (default) or "mmap"; empty falls back to SUBSTREAMS_STORE_BACKEND (also memory-default)
}

var DefaultStoreSizeLimit uint64 = 1_073_741_824 // 1GiB
func NewConfig(
	name string,
	moduleInitialBlock uint64,
	moduleHash string,
	updatePolicy pbsubstreams.Module_KindStore_UpdatePolicy,
	valueType string,
	store dstore.Store,
	quickSaveStore dstore.Store,
	storeSizeLimit uint64,
	scratchSpace string,
	backend string,
) (*Config, error) {
	subStore, err := store.SubStore(fmt.Sprintf("%s/states", moduleHash))
	if err != nil {
		return nil, fmt.Errorf("creating sub store: %w", err)
	}
	outputsStore, err := store.SubStore(fmt.Sprintf("%s/outputs", moduleHash))
	if err != nil {
		return nil, fmt.Errorf("creating sub store: %w", err)
	}
	var qss dstore.Store
	if quickSaveStore != nil {
		qss, err = quickSaveStore.SubStore(moduleHash)
		if err != nil {
			return nil, fmt.Errorf("creating sub store: %w", err)
		}
	}

	return &Config{
		name:               name,
		updatePolicy:       updatePolicy,
		valueType:          valueType,
		objStore:           subStore,
		outputsStore:       outputsStore,
		quickSaveStore:     qss,
		moduleInitialBlock: moduleInitialBlock,
		moduleHash:         moduleHash,
		appendLimit:        8_388_608, // 8MiB = 8 * 1024 * 1024,
		totalSizeLimit: func() uint64 {
			if storeSizeLimit != 0 {
				return storeSizeLimit
			}
			return DefaultStoreSizeLimit
		}(),
		itemSizeLimit: 10_485_760, // 10MiB,
		scratchSpace:  scratchSpace,
		backend:       backend,
	}, nil
}

func (c *Config) newBaseStore(logger *zap.Logger) *baseStore {
	switch c.backend {
	case "memory":
		return c.newBaseStoreWithBackend(logger, &MemoryBackendConfig{})
	case "mmap":
		return c.newBaseStoreWithBackend(logger, c.mmapBackendConfig())
	default:
		// fall back to env var when backend is unset, but preserve scratchSpace
		t := getKVImplTypeFromEnv()
		if t == KVImplTypeMemory {
			return c.newBaseStoreWithBackend(logger, &MemoryBackendConfig{})
		}
		return c.newBaseStoreWithBackend(logger, c.mmapBackendConfig())
	}
}

// mmapBackendConfig builds the mmap backend options for this store, pre-sizing
// the bbolt mmap from the store's own size ceiling so the file can grow to its
// full extent without a single remap stall.
func (c *Config) mmapBackendConfig() *MmapBackendConfig {
	return &MmapBackendConfig{
		ScratchSpace:    c.scratchSpace,
		InitialMmapSize: mmapInitialSizeForLimit(c.totalSizeLimit),
	}
}

// mmapInitialSizeForLimit turns a store's uncompressed data-size limit into an
// mmap reservation. It reserves ~1.5x the limit to absorb bbolt's B+tree page
// overhead so a store never remaps as it approaches its cap, clamped to a
// [floor, cap] range: the floor keeps tiny stores from remapping during load,
// the cap keeps a pathologically large limit from reserving absurd address
// space (a late remap in that rare case is acceptable). The reservation is
// virtual only — unused pages never become resident.
func mmapInitialSizeForLimit(totalSizeLimit uint64) int {
	const floor = defaultInitialMmapSize
	const maxReservation = 8 << 30 // 8 GiB

	// Clamp before the ~1.5x multiply below: a totalSizeLimit close to the uint64 max
	// (e.g. an unvalidated StoreSizeLimit from a request) would otherwise overflow
	// want and wrap around to an arbitrary, possibly tiny, reservation.
	if totalSizeLimit > maxReservation {
		return maxReservation
	}

	want := totalSizeLimit + totalSizeLimit/2 // ~1.5x
	if want < floor {
		want = floor
	}
	if want > maxReservation {
		want = maxReservation
	}
	return int(want)
}

func (c *Config) newBaseStoreWithBackend(logger *zap.Logger, backend KVImplBackendConfig) *baseStore {
	kvImplCfg := DefaultKVImplConfig(c.name, c.moduleHash, backend)

	kvImpl, err := kvImplCfg.NewKVImpl(logger)
	if err != nil {
		logger.Warn("failed to create KV impl, falling back to in-memory", zap.Error(err))
		kvImpl = newMemoryKVImplWithStoreName(c.name)
	}

	return &baseStore{
		Config:                  c,
		kvOps:                   &pbssinternal.Operations{},
		kvImpl:                  kvImpl,
		logger:                  logger.Named("store").With(zap.String("store_name", c.name), zap.String("module_hash", c.moduleHash)),
		marshaller:              marshaller.Default(),
		recentlyDeletedPrefixes: make(DeletedPrefixes),
	}
}

func (c *Config) Name() string {
	return c.name
}

func (c *Config) ModuleHash() string {
	return c.moduleHash
}

func (c *Config) ValueType() string {
	return c.valueType
}

func (c *Config) UpdatePolicy() pbsubstreams.Module_KindStore_UpdatePolicy {
	return c.updatePolicy
}

func (c *Config) ModuleInitialBlock() uint64 {
	return c.moduleInitialBlock
}

func (c *Config) NewFullKV(logger *zap.Logger) *FullKV {
	return &FullKV{baseStore: c.newBaseStore(logger), loadedFrom: NotLoadedFilename}
}

// squasherMaxInFlightSnapshots is the memory backend's MaxInFlightSnapshots for a
// squasher-created store: generous enough that it never binds tighter than the
// squasher's own upload concurrency bound (see orchestrator/stage's squasherUploadConcurrency).
const squasherMaxInFlightSnapshots = 8

// NewSquasherFullKV is NewFullKV for a store the local squasher merges into and saves from
// concurrently: a segment's merge may start while the previous segment's save is still
// uploading. It opts the backend into whatever concurrent-write-safe snapshot mode it has
// (a single long-lived bbolt read transaction for mmap, a higher in-flight bound for
// memory) instead of the default exclusive write-gate. Safe to use for any store, since a
// caller that never saves while mutating sees identical behavior either way — but only the
// squasher actually needs it, so only it asks for it.
func (c *Config) NewSquasherFullKV(logger *zap.Logger) *FullKV {
	return &FullKV{baseStore: c.newBaseStoreWithBackend(logger, c.squasherBackendConfig()), loadedFrom: "N/A"}
}

// squasherBackendConfig mirrors newBaseStore's backend selection, additionally marking the
// result for NewSquasherFullKV's concurrent merge-while-save use.
func (c *Config) squasherBackendConfig() KVImplBackendConfig {
	backend := c.backend
	if backend == "" {
		backend = string(getKVImplTypeFromEnv())
	}
	if backend == "memory" {
		return &MemoryBackendConfig{MaxInFlightSnapshots: squasherMaxInFlightSnapshots}
	}
	mmapCfg := c.mmapBackendConfig()
	mmapCfg.LongLivedSnapshot = true
	return mmapCfg
}

func (c *Config) ExistsFullKV(ctx context.Context, upTo uint64) (bool, error) {
	filename := FullStateFileName(block.NewRange(c.moduleInitialBlock, upTo))
	return c.objStore.FileExists(ctx, filename)
}

func (c *Config) ExistsPartialKV(ctx context.Context, from, to uint64) (bool, error) {
	filename := PartialFileName(block.NewRange(from, to))
	return c.objStore.FileExists(ctx, filename)
}

func (c *Config) NewPartialKV(initialBlock uint64, logger *zap.Logger) *PartialKV {
	return &PartialKV{
		baseStore:    c.newBaseStoreWithBackend(logger, &MemoryBackendConfig{}),
		initialBlock: initialBlock,
		seenPrefixes: make(map[string]bool),
		seenKeys:     make(map[string]bool),
	}
}

func (c *Config) FileSize(ctx context.Context, fileInfo *FileInfo) (int64, error) {
	var size int64
	err := derr.RetryContext(ctx, 3, func(ctx context.Context) error {
		attr, err := c.objStore.ObjectAttributes(ctx, fileInfo.Filename)
		if err != nil {
			return fmt.Errorf("getting object attributes: %w", err)
		}

		size = attr.Size
		return nil
	})
	if err != nil {
		return 0, err
	}
	return size, nil
}

func (c *Config) ListSnapshotFiles(ctx context.Context, from uint64, inclusiveTo *uint64) (files []*FileInfo, err error) {
	fromPrefix := FilenamePrefix(from)
	toPrefix := ""
	if inclusiveTo != nil {
		if *inclusiveTo >= 9999999999 {
			toPrefix = FilenamePrefix(9999999999)
		} else {
			toPrefix = FilenamePrefix(*inclusiveTo + 1)
		}
	}

	logger := logging.Logger(ctx, zlog)
	err = derr.RetryContext(ctx, 3, func(ctx context.Context) error {
		// We need to clear each time we start because a previous retry could have accumulated a partial state
		files = nil

		deletedOldFiles := 0
		return c.objStore.WalkFromTo(ctx, "", fromPrefix, toPrefix, func(filename string) (err error) {
			fileInfo, ok := parseFileName(c.Name(), filename)
			if !ok {
				logger.Warn("seen snapshot file that we don't know how to parse", zap.String("filename", filename))
				return nil
			}

			if fileInfo.WithTraceID {
				if deletedOldFiles < 100 {
					go func() {
						if err := c.objStore.DeleteObject(ctx, filename); err != nil { // clean up all old files with traceID in them, they will only slow every next run
							logger.Warn("cannot delete old partial file with trace_id", zap.String("filename", filename), zap.Error(err))
						}
					}()
					deletedOldFiles++
				}
				return nil
			}

			files = append(files, fileInfo)
			return nil
		})
	})
	if err == dstore.StopIteration {
		return files, nil
	}
	if err != nil {
		return nil, fmt.Errorf("walking files: %w", err)
	}

	return files, nil
}

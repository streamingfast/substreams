package store

import (
	"context"
	"testing"
	"time"

	"github.com/streamingfast/bstream"
	"github.com/streamingfast/dstore"
	pbssinternal "github.com/streamingfast/substreams/pb/sf/substreams/intern/v2"
	"github.com/streamingfast/substreams/storage/store/marshaller"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestFullKV_QuickLoad_PendingQuickSave(t *testing.T) {
	defer func(interval time.Duration) { quickSavePendingPollInterval = interval }(quickSavePendingPollInterval)
	quickSavePendingPollInterval = 10 * time.Millisecond

	tests := []struct {
		name      string
		writeSave bool
		expectErr bool
	}{
		{"waits for the save to land", true, false},
		{"falls back when the writer gives up", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			memStore, err := dstore.NewStore("memory://quicksave", "zst", "zstd", true)
			require.NoError(t, err)
			// Hide Clone: a cloned MemoryStore shares its map but not its lock.
			quickSaveStore := struct{ dstore.Store }{memStore}

			saver := newQuickSaveTestKV(quickSaveStore, map[string][]byte{"key": []byte("value")})
			loader := newQuickSaveTestKV(quickSaveStore, nil)

			saver.markQuickSavePending(ctx, "hash", time.Now())
			saveDone := make(chan error, 1)
			go func() {
				time.Sleep(50 * time.Millisecond)
				var err error
				if tt.writeSave {
					err = saver.QuickSave(ctx, "hash")
				}
				saver.clearQuickSavePending(ctx, "hash")
				saveDone <- err
			}()

			start := time.Now()
			err = loader.QuickLoad(ctx, bstream.NewBlockRef("hash", 1))
			require.NoError(t, <-saveDone)
			require.Less(t, time.Since(start), 5*time.Second)
			if tt.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, loader.kvImpl.KeyCount())
		})
	}
}

func newQuickSaveTestKV(quickSaveStore dstore.Store, data map[string][]byte) *FullKV {
	kvImpl := newMemoryKVImpl()
	if data != nil {
		kvImpl.Load(mapToIter(data))
	}
	return &FullKV{
		baseStore: &baseStore{
			kvImpl:     kvImpl,
			kvOps:      &pbssinternal.Operations{},
			logger:     zap.NewNop(),
			marshaller: marshaller.Default(),
			Config:     &Config{quickSaveStore: quickSaveStore},
		},
	}
}

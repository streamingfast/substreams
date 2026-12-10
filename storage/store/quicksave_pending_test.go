package store

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/streamingfast/bstream"
	"github.com/streamingfast/dstore"
	pbssinternal "github.com/streamingfast/substreams/pb/sf/substreams/intern/v2"
	"github.com/streamingfast/substreams/storage/store/marshaller"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestFullKV_QuickLoad_PendingQuickSave(t *testing.T) {
	tests := []struct {
		name         string
		save         bool
		clearPending bool
		expectWait   time.Duration
	}{
		{"waits for the save to land", true, true, 30 * time.Second},
		{"falls back when the save fails", false, true, 30 * time.Second},
		{"gives up on a writer that died", false, false, quickSavePendingMaxAge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				memStore, err := dstore.NewStore("memory://quicksave", "", "", true)
				require.NoError(t, err)
				// Hide Clone: a cloned MemoryStore shares its map but not its lock.
				quickSaveStore := struct{ dstore.Store }{memStore}

				saver := newQuickSaveTestKV(quickSaveStore, map[string][]byte{"key": []byte("value")})
				loader := newQuickSaveTestKV(quickSaveStore, nil)

				saver.markQuickSavePending(ctx, "hash", time.Now())
				saveDone := make(chan error, 1)
				go func() {
					time.Sleep(29500 * time.Millisecond)
					var err error
					if tt.save {
						err = saver.QuickSave(ctx, "hash")
					}
					if tt.clearPending {
						saver.clearQuickSavePending(ctx, "hash")
					}
					saveDone <- err
				}()

				start := time.Now()
				err = loader.QuickLoad(ctx, bstream.NewBlockRef("hash", 1))
				require.NoError(t, <-saveDone)
				require.Equal(t, tt.expectWait, time.Since(start))
				if !tt.save {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, loader.kvImpl.KeyCount())
			})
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

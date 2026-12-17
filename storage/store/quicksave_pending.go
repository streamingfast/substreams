package store

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/streamingfast/substreams/metrics"
	"go.uber.org/zap"
)

const (
	// QuickSaveTimeout caps a quicksave write, and so how long a reader waits for a pending one.
	QuickSaveTimeout = 2 * time.Minute

	quickSavePendingMaxAge       = QuickSaveTimeout + 10*time.Second
	quickSavePendingPollInterval = time.Second
)

func quickSaveFilename(atBlockHash string) string {
	return atBlockHash + ".quicksave"
}

func quickSavePendingFilename(atBlockHash string) string {
	return atBlockHash + ".quicksave.pending"
}

func (s *FullKV) markQuickSavePending(ctx context.Context, atBlockHash string, startedAt time.Time) {
	if s.quickSaveStore == nil {
		return
	}
	filename := quickSavePendingFilename(atBlockHash)
	if err := s.quickSaveStore.WriteObject(ctx, filename, strings.NewReader(startedAt.UTC().Format(time.RFC3339Nano))); err != nil {
		s.logger.Warn("quicksave: cannot write pending marker", zap.String("fileName", filename), zap.String("module_hash", s.moduleHash), zap.Error(err))
	}
}

func (s *FullKV) clearQuickSavePending(ctx context.Context, atBlockHash string) {
	if s.quickSaveStore == nil {
		return
	}
	// The save's context may have expired.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	filename := quickSavePendingFilename(atBlockHash)
	if err := s.quickSaveStore.DeleteObject(ctx, filename); err != nil {
		s.logger.Debug("quicksave: cannot delete pending marker", zap.String("fileName", filename), zap.String("module_hash", s.moduleHash), zap.Error(err))
	}
}

func (s *FullKV) readQuickSavePending(ctx context.Context, atBlockHash string) (time.Time, bool) {
	filename := quickSavePendingFilename(atBlockHash)
	if exists, err := s.quickSaveStore.FileExists(ctx, filename); err != nil || !exists {
		return time.Time{}, false
	}

	r, err := s.quickSaveStore.OpenObject(ctx, filename)
	if err != nil {
		return time.Time{}, false
	}
	defer r.Close()

	content, err := io.ReadAll(io.LimitReader(r, 128))
	if err != nil {
		return time.Time{}, false
	}
	startedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(content)))
	if err != nil {
		return time.Time{}, false
	}
	return startedAt, true
}

// waitForPendingQuickSave waits for the quicksave of atBlockHash if another tier1 is still
// writing it, and returns it opened with ctx. It polls with waitCtx, which the caller may
// cancel to stop waiting. Without a fresh pending marker, it returns openErr right away.
func (s *FullKV) waitForPendingQuickSave(ctx, waitCtx context.Context, atBlockHash string, openErr error) (io.ReadCloser, error) {
	startedAt, pending := s.readQuickSavePending(waitCtx, atBlockHash)
	if !pending {
		return nil, openErr
	}

	filename := quickSaveFilename(atBlockHash)
	pendingFilename := quickSavePendingFilename(atBlockHash)
	deadline := startedAt.Add(quickSavePendingMaxAge)
	if !time.Now().Before(deadline) {
		return nil, openErr
	}

	waitStart := time.Now()
	outcome := "stopped"
	defer func() { metrics.RecordQuickLoadPendingWait(outcome, time.Since(waitStart)) }()
	s.logger.Info("quickload: quicksave is still being written, waiting for it", zap.String("fileName", filename), zap.String("module_hash", s.moduleHash), zap.Time("save_started_at", startedAt))

	ticker := time.NewTicker(quickSavePendingPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-waitCtx.Done():
			return nil, fmt.Errorf("stopped waiting for pending quicksave: %w", openErr)
		case <-ticker.C:
		}

		saved, _ := s.quickSaveStore.FileExists(waitCtx, filename)
		if !saved {
			// The writer may have finished between the two checks, so look again once its marker is gone.
			if stillPending, err := s.quickSaveStore.FileExists(waitCtx, pendingFilename); err != nil || stillPending {
				if !time.Now().Before(deadline) {
					outcome = "timeout"
					return nil, fmt.Errorf("quicksave still not written after waiting %s: %w", time.Since(waitStart).Round(time.Millisecond), openErr)
				}
				continue
			}
		}

		r, err := s.quickSaveStore.OpenObject(ctx, filename)
		if err != nil {
			outcome = "not_written"
			return nil, fmt.Errorf("pending quicksave not written: %w", err)
		}
		outcome = "loaded"
		s.logger.Info("quickload: waited for pending quicksave", zap.String("fileName", filename), zap.String("module_hash", s.moduleHash), zap.Duration("waited", time.Since(waitStart)))
		return r, nil
	}
}

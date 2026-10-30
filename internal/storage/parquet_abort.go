package storage

import "github.com/NextronSystems/thor-lens/internal/timeline"

// Abort drops the buffered events and removes the partition files that are
// still being written, instead of flushing them as Close does. It is for an
// import that failed or was cancelled and whose output is discarded: flushing
// up to batchSize events per month partition would only delay that. Files
// that an earlier Flush completed are left to the caller.
func (w *ParquetWriter) Abort() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partitions = make(map[string][]timeline.Event)
	w.partitionBytes = make(map[string]int64)
	w.bufferedBytes = 0
	w.abortOutputs()
}

package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/apache/arrow/go/v15/parquet"
	"github.com/apache/arrow/go/v15/parquet/compress"
	"github.com/apache/arrow/go/v15/parquet/pqarrow"
)

const liveBatchVersion = 1

var ErrLiveSegmentConflict = errors.New("live parquet batch conflicts with an existing batch")

// LiveSegment identifies one immutable Parquet shard inside a live batch.
// RelativePath is always rooted below the events directory.
type LiveSegment struct {
	RelativePath string `json:"relative_path"`
	Rows         int64  `json:"rows"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
}

type LiveArtifact struct {
	RelativePath string `json:"relative_path"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
}

// LiveBatch is the commit record stored alongside one atomically published
// batch directory. Metadata belongs to the importer and carries source ranges,
// aggregate deltas, and the previous revision without coupling storage to it.
type LiveBatch struct {
	Version      int             `json:"version"`
	ID           string          `json:"id"`
	RelativePath string          `json:"relative_path"`
	Metadata     json.RawMessage `json:"metadata"`
	Segments     []LiveSegment   `json:"segments"`
	Artifacts    []LiveArtifact  `json:"artifacts,omitempty"`
}

// WriteLiveBatch builds a complete batch outside the DuckDB events glob and
// publishes the whole directory with one same-filesystem rename. A retry
// validates and adopts an identical committed batch and never overwrites a
// conflict.
func WriteLiveBatch(eventsDir, stagingDir, batchID string, metadata json.RawMessage, events []timeline.Event, artifacts map[string][]byte) (LiveBatch, error) {
	if err := validateLiveBatchID(batchID); err != nil {
		return LiveBatch{}, err
	}
	canonicalMetadata, err := compactLiveJSON(metadata)
	if err != nil || bytes.Equal(canonicalMetadata, []byte("null")) {
		return LiveBatch{}, fmt.Errorf("live batch metadata is invalid")
	}
	metadata = canonicalMetadata
	if filepath.Clean(stagingDir) == filepath.Clean(eventsDir) || pathWithin(eventsDir, stagingDir) {
		return LiveBatch{}, fmt.Errorf("live batch staging directory must be outside the events tree")
	}

	batchesDir := filepath.Join(eventsDir, "batches")
	finalDir := filepath.Join(batchesDir, batchID)
	if info, err := os.Lstat(finalDir); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return LiveBatch{}, ErrLiveSegmentConflict
		}
		existing, loadErr := loadLiveBatch(eventsDir, finalDir)
		if loadErr != nil || !bytes.Equal(existing.Metadata, metadata) {
			return LiveBatch{}, ErrLiveSegmentConflict
		}
		return existing, nil
	} else if !os.IsNotExist(err) {
		return LiveBatch{}, fmt.Errorf("inspect live batch destination: %w", err)
	}

	if err := ensureLiveDirectory(stagingDir, 0o700); err != nil {
		return LiveBatch{}, fmt.Errorf("create live batch staging directory: %w", err)
	}
	stageDir, err := os.MkdirTemp(stagingDir, ".batch-"+batchID+"-")
	if err != nil {
		return LiveBatch{}, fmt.Errorf("create live batch stage: %w", err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	partitions := partitionLiveEvents(events)
	// Keep an empty live projection queryable. This is needed when the last
	// received source is removed from an open network case: DuckDB still needs
	// one schema-bearing Parquet file even though it contains no evidence rows.
	if len(partitions) == 0 {
		partitions["1970-01-01"] = nil
	}
	months := make([]string, 0, len(partitions))
	for month := range partitions {
		months = append(months, month)
	}
	sort.Strings(months)
	segments := make([]LiveSegment, 0, len(months))
	for _, month := range months {
		partitionEvents := partitions[month]
		sort.SliceStable(partitionEvents, func(i, j int) bool {
			if !partitionEvents[i].Ts.Equal(partitionEvents[j].Ts) {
				return partitionEvents[i].Ts.Before(partitionEvents[j].Ts)
			}
			return partitionEvents[i].EventID < partitionEvents[j].EventID
		})
		segment, err := writeStagedLiveSegment(stageDir, batchID, month, partitionEvents)
		if err != nil {
			return LiveBatch{}, err
		}
		segments = append(segments, segment)
	}
	artifactNames := make([]string, 0, len(artifacts))
	for name := range artifacts {
		if name == "" || filepath.Base(name) != name || name == "batch.json" || strings.ContainsAny(name, `/\\`) {
			return LiveBatch{}, fmt.Errorf("live batch artifact name is invalid")
		}
		artifactNames = append(artifactNames, name)
	}
	sort.Strings(artifactNames)
	batchArtifacts := make([]LiveArtifact, 0, len(artifactNames))
	for _, name := range artifactNames {
		path := filepath.Join(stageDir, name)
		if err := writeSyncedFile(path, artifacts[name], 0o600); err != nil {
			return LiveBatch{}, fmt.Errorf("write live batch artifact: %w", err)
		}
		size, digest, err := fileDigest(path)
		if err != nil {
			return LiveBatch{}, fmt.Errorf("digest live batch artifact: %w", err)
		}
		batchArtifacts = append(batchArtifacts, LiveArtifact{
			RelativePath: filepath.ToSlash(filepath.Join("batches", batchID, name)),
			Bytes:        size, SHA256: digest,
		})
	}

	relativeBatch := filepath.ToSlash(filepath.Join("batches", batchID))
	batch := LiveBatch{
		Version: liveBatchVersion, ID: batchID, RelativePath: relativeBatch,
		Metadata: append(json.RawMessage(nil), metadata...), Segments: segments, Artifacts: batchArtifacts,
	}
	manifest, err := json.MarshalIndent(batch, "", "  ")
	if err != nil {
		return LiveBatch{}, fmt.Errorf("encode live batch manifest: %w", err)
	}
	if err := writeSyncedFile(filepath.Join(stageDir, "batch.json"), manifest, 0o600); err != nil {
		return LiveBatch{}, fmt.Errorf("write live batch manifest: %w", err)
	}
	if err := syncLiveDirectory(stageDir); err != nil {
		return LiveBatch{}, fmt.Errorf("sync live batch stage: %w", err)
	}
	if err := ensureLiveDirectory(eventsDir, 0o755); err != nil {
		return LiveBatch{}, fmt.Errorf("create live events directory: %w", err)
	}
	if err := ensureLiveDirectory(batchesDir, 0o755); err != nil {
		return LiveBatch{}, fmt.Errorf("create live batches directory: %w", err)
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if existing, loadErr := loadLiveBatch(eventsDir, finalDir); loadErr == nil && bytes.Equal(existing.Metadata, metadata) {
			return existing, nil
		}
		return LiveBatch{}, fmt.Errorf("publish live parquet batch: %w", err)
	}
	removeStage = false
	if err := syncLiveDirectory(batchesDir); err != nil {
		return LiveBatch{}, fmt.Errorf("sync live batch directory: %w", err)
	}
	return batch, nil
}

// ListLiveBatches discovers complete, atomically committed batch directories.
// Incomplete staging directories are outside the events tree and ignored.
// Hidden entries, such as the .DS_Store that Finder leaves, are skipped: no
// batch ID starts with a dot. Any other entry that is not a batch fails.
func ListLiveBatches(eventsDir string) ([]LiveBatch, error) {
	batchesDir := filepath.Join(eventsDir, "batches")
	entries, err := os.ReadDir(batchesDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list live parquet batches: %w", err)
	}
	result := make([]LiveBatch, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() || validateLiveBatchID(entry.Name()) != nil {
			return nil, fmt.Errorf("live parquet batch directory is invalid")
		}
		batch, err := loadLiveBatch(eventsDir, filepath.Join(batchesDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		result = append(result, batch)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func loadLiveBatch(eventsDir, batchDir string) (LiveBatch, error) {
	info, err := os.Lstat(batchDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return LiveBatch{}, fmt.Errorf("live parquet batch is unavailable")
	}
	manifestPath := filepath.Join(batchDir, "batch.json")
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil || !manifestInfo.Mode().IsRegular() || manifestInfo.Mode()&os.ModeSymlink != 0 {
		return LiveBatch{}, fmt.Errorf("live parquet batch manifest is unavailable")
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return LiveBatch{}, fmt.Errorf("read live parquet batch manifest: %w", err)
	}
	var batch LiveBatch
	if err := json.Unmarshal(data, &batch); err != nil || batch.Version != liveBatchVersion || validateLiveBatchID(batch.ID) != nil {
		return LiveBatch{}, fmt.Errorf("decode live parquet batch manifest")
	}
	canonicalMetadata, err := compactLiveJSON(batch.Metadata)
	if err != nil {
		return LiveBatch{}, fmt.Errorf("live parquet batch metadata is invalid")
	}
	batch.Metadata = canonicalMetadata
	wantRelative := filepath.ToSlash(filepath.Join("batches", batch.ID))
	wantDir := filepath.Join(eventsDir, filepath.FromSlash(wantRelative))
	if batch.RelativePath != wantRelative || filepath.Clean(wantDir) != filepath.Clean(batchDir) || !json.Valid(batch.Metadata) {
		return LiveBatch{}, fmt.Errorf("live parquet batch manifest identity is invalid")
	}
	if err := VerifyLiveSegments(eventsDir, batch.Segments); err != nil {
		return LiveBatch{}, err
	}
	if err := verifyLiveArtifacts(eventsDir, batch.Artifacts); err != nil {
		return LiveBatch{}, err
	}
	return batch, nil
}

func partitionLiveEvents(events []timeline.Event) map[string][]timeline.Event {
	partitions := make(map[string][]timeline.Event)
	for _, event := range events {
		NormalizeEventTimestamps(&event)
		month := event.Ts.UTC().Format("2006-01") + "-01"
		partitions[month] = append(partitions[month], event)
	}
	return partitions
}

func writeStagedLiveSegment(stageDir, batchID, month string, events []timeline.Event) (LiveSegment, error) {
	partDir := filepath.Join(stageDir, "month="+month)
	if err := ensureLiveDirectory(partDir, 0o700); err != nil {
		return LiveSegment{}, fmt.Errorf("create staged live partition: %w", err)
	}
	path := filepath.Join(partDir, "part-0000.parquet")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return LiveSegment{}, fmt.Errorf("create staged live parquet segment: %w", err)
	}

	model, err := NewParquetWriter("")
	if err != nil {
		_ = file.Close()
		return LiveSegment{}, err
	}
	writerProps := parquet.NewWriterProperties(
		parquet.WithCompression(compress.Codecs.Snappy),
		parquet.WithVersion(parquet.V2_6),
		// The writer keeps a copy of the smallest and the largest value of
		// each column of each row group until the file is closed, also those
		// over 4 KiB that it leaves out of the footer. For string columns
		// that is up to two values of every row group, as much memory as the
		// row groups for rows of a few megabytes. Only the time and integer
		// columns, of fixed size, keep statistics.
		parquet.WithStats(false),
		parquet.WithStatsFor("ts", true),
		parquet.WithStatsFor("observed_at", true),
		parquet.WithStatsFor("score", true),
		parquet.WithStatsFor("source_line", true),
	)
	arrowProps := pqarrow.NewArrowWriterProperties(pqarrow.WithStoreSchema())
	// Arrow closes an io.WriteCloser after writing the footer. Keep ownership of
	// the descriptor so the complete file can be fsynced before it is closed.
	writer, err := pqarrow.NewFileWriter(model.schema, writerOnly{Writer: file}, writerProps, arrowProps)
	if err != nil {
		_ = file.Close()
		return LiveSegment{}, fmt.Errorf("create live parquet writer: %w", err)
	}
	// The rows go into row groups of at most batchSize rows or about
	// partitionByteBudget bytes of text, as ParquetWriter.Write writes them.
	// One Arrow record of all rows of a month could need more memory than a
	// batch may take, and more text than its 32-bit string offsets reach.
	// Rows within that budget stay one row group, as before.
	for start := 0; ; {
		end := liveRowGroupEnd(events, start)
		if err := writeLiveRowGroup(writer, model, events[start:end]); err != nil {
			_ = writer.Close()
			_ = file.Close()
			return LiveSegment{}, err
		}
		if end >= len(events) {
			break
		}
		start = end
	}
	if err := writer.Close(); err != nil {
		_ = file.Close()
		return LiveSegment{}, fmt.Errorf("close live parquet writer: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return LiveSegment{}, fmt.Errorf("sync live parquet segment: %w", err)
	}
	if err := file.Close(); err != nil {
		return LiveSegment{}, fmt.Errorf("close live parquet segment: %w", err)
	}
	if err := syncLiveDirectory(partDir); err != nil {
		return LiveSegment{}, fmt.Errorf("sync staged live partition: %w", err)
	}
	size, digest, err := fileDigest(path)
	if err != nil {
		return LiveSegment{}, fmt.Errorf("digest live parquet segment: %w", err)
	}
	return LiveSegment{
		RelativePath: filepath.ToSlash(filepath.Join("batches", batchID, "month="+month, "part-0000.parquet")),
		Rows:         int64(len(events)), Bytes: size, SHA256: digest,
	}, nil
}

// liveRowGroupEnd returns the end of the row group of events that starts at
// start: it holds batchSize rows, or the rows up to the first that brings it
// to partitionByteBudget bytes (bufferedEventBytes), or the rest.
func liveRowGroupEnd(events []timeline.Event, start int) int {
	var size int64
	for end := start; end < len(events); {
		size += bufferedEventBytes(&events[end])
		end++
		if end-start >= batchSize || size >= partitionByteBudget {
			return end
		}
	}
	return len(events)
}

// writeLiveRowGroup writes events as one row group of writer. An empty
// events writes an empty row group, which keeps an empty segment readable.
func writeLiveRowGroup(writer *pqarrow.FileWriter, model *ParquetWriter, events []timeline.Event) error {
	record, err := model.buildRecord(events)
	if err != nil {
		return fmt.Errorf("build live parquet record: %w", err)
	}
	defer record.Release()
	if err := writer.Write(record); err != nil {
		return fmt.Errorf("write live parquet segment: %w", err)
	}
	return nil
}

// VerifyLiveSegments checks every batch-referenced shard without accepting a
// symlink or changed content.
func VerifyLiveSegments(eventsDir string, segments []LiveSegment) error {
	for _, segment := range segments {
		path, err := liveSegmentPath(eventsDir, segment.RelativePath)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("live parquet segment is unavailable")
		}
		size, digest, err := fileDigest(path)
		if err != nil || size != segment.Bytes || !strings.EqualFold(digest, segment.SHA256) {
			return fmt.Errorf("live parquet segment failed integrity validation")
		}
	}
	return nil
}

func verifyLiveArtifacts(eventsDir string, artifacts []LiveArtifact) error {
	for _, artifact := range artifacts {
		path, err := liveSegmentPath(eventsDir, artifact.RelativePath)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("live batch artifact is unavailable")
		}
		size, digest, err := fileDigest(path)
		if err != nil || size != artifact.Bytes || !strings.EqualFold(digest, artifact.SHA256) {
			return fmt.Errorf("live batch artifact failed integrity validation")
		}
	}
	return nil
}

// CopyLiveArtifact streams one verified immutable batch artifact.
func CopyLiveArtifact(destination io.Writer, eventsDir string, artifact LiveArtifact) error {
	if err := verifyLiveArtifacts(eventsDir, []LiveArtifact{artifact}); err != nil {
		return err
	}
	path, err := liveSegmentPath(eventsDir, artifact.RelativePath)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(destination, io.LimitReader(file, artifact.Bytes))
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if written != artifact.Bytes {
		return io.ErrUnexpectedEOF
	}
	return closeErr
}

func validateLiveBatchID(value string) error {
	if value == "" || len(value) > 128 {
		return fmt.Errorf("live batch identity is invalid")
	}
	for _, character := range value {
		if !(unicode.IsLetter(character) || unicode.IsDigit(character) || character == '-' || character == '_') || character > unicode.MaxASCII {
			return fmt.Errorf("live batch identity is invalid")
		}
	}
	return nil
}

func liveSegmentPath(eventsDir, relative string) (string, error) {
	if relative == "" || filepath.IsAbs(relative) {
		return "", fmt.Errorf("live parquet relative path is invalid")
	}
	clean := filepath.Clean(filepath.FromSlash(relative))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("live parquet relative path escapes events directory")
	}
	path := filepath.Join(eventsDir, clean)
	check, err := filepath.Rel(eventsDir, path)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("live parquet relative path escapes events directory")
	}
	return path, nil
}

func ensureLiveDirectory(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(path, mode); err != nil {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("managed live path is not a directory")
	}
	return nil
}

func writeSyncedFile(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func compactLiveJSON(value []byte) (json.RawMessage, error) {
	if !json.Valid(value) || len(bytes.TrimSpace(value)) == 0 {
		return nil, fmt.Errorf("invalid JSON")
	}
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, value); err != nil {
		return nil, err
	}
	return append(json.RawMessage(nil), buffer.Bytes()...), nil
}

func pathWithin(parent, child string) bool {
	relative, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func fileDigest(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	digest := sha256.New()
	written, copyErr := io.Copy(digest, file)
	closeErr := file.Close()
	if copyErr != nil {
		return 0, "", copyErr
	}
	if closeErr != nil {
		return 0, "", closeErr
	}
	return written, hex.EncodeToString(digest.Sum(nil)), nil
}

type writerOnly struct {
	io.Writer
}

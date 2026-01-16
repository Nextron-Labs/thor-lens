package importer

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog/log"
)

// Config holds import configuration
type Config struct {
	LogPath   string
	CaseName  string
	CaseDir   string
	EventsDir string
	Workers   int
}

// Result holds import statistics
type Result struct {
	InputLines   int64
	InputBytes   int64
	TimelineRows int64
	ParseErrors  int64
}

// Run executes the import process
func Run(cfg Config) (*Result, error) {
	// Open log file
	file, err := os.Open(cfg.LogPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	// Get file size for progress
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}

	// Check if file is gzipped
	var reader io.Reader = file
	isGzipped := strings.HasSuffix(strings.ToLower(cfg.LogPath), ".gz")
	if isGzipped {
		gzReader, err := gzip.NewReader(file)
		if err != nil {
			return nil, err
		}
		defer gzReader.Close()
		reader = gzReader
		log.Info().Msg("Reading gzipped log file")
	}

	// Create parquet writer
	writer, err := storage.NewParquetWriter(cfg.EventsDir)
	if err != nil {
		return nil, err
	}
	defer writer.Close()

	// Initialize type registry
	registry := types.NewRegistry()

	// Statistics
	var inputLines, inputBytes, timelineRows, parseErrors int64
	var minTs, maxTs time.Time
	objectTypeCounts := make(map[string]int64)
	var countsMu sync.Mutex

	// Worker pool
	lineChan := make(chan lineWork, cfg.Workers*100)
	resultChan := make(chan []timeline.Event, cfg.Workers*100)
	var wg sync.WaitGroup

	// Start workers
	for i := 0; i < cfg.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for work := range lineChan {
				events, err := processLine(cfg.CaseName, work.line, registry)
				if err != nil {
					atomic.AddInt64(&parseErrors, 1)
					log.Debug().Err(err).Int64("line", work.lineNum).Msg("Parse error")
					continue
				}
				if len(events) > 0 {
					resultChan <- events
				}
			}
		}()
	}

	// Collector goroutine
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		for events := range resultChan {
			for _, evt := range events {
				// Update statistics
				countsMu.Lock()
				objectTypeCounts[evt.ObjectType]++
				if minTs.IsZero() || evt.Ts.Before(minTs) {
					minTs = evt.Ts
				}
				if maxTs.IsZero() || evt.Ts.After(maxTs) {
					maxTs = evt.Ts
				}
				countsMu.Unlock()

				// Write to parquet
				if err := writer.Write(evt); err != nil {
					log.Error().Err(err).Msg("Failed to write event")
				}
				atomic.AddInt64(&timelineRows, 1)
			}
		}
	}()

	// Read file line by line
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024*1024), 10*1024*1024) // 10MB max line

	var lineNum int64
	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		atomic.AddInt64(&inputBytes, int64(len(line)))
		atomic.AddInt64(&inputLines, 1)

		if lineNum%50000 == 0 {
			log.Info().Int64("lines", lineNum).Msg("Progress")
		}

		lineChan <- lineWork{lineNum: lineNum, line: line}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	// Close channels and wait
	close(lineChan)
	wg.Wait()
	close(resultChan)
	<-collectorDone

	// Flush remaining batches
	if err := writer.Flush(); err != nil {
		return nil, err
	}

	// Save metadata
	meta := &timeline.CaseMeta{
		CaseName:         cfg.CaseName,
		SourceFile:       filepath.Base(cfg.LogPath),
		ImportTime:       time.Now().UTC(),
		ToolVersion:      version.Version,
		InputLines:       inputLines,
		InputBytes:       inputBytes + stat.Size(), // Include newlines
		ParseErrors:      parseErrors,
		TimelineRows:     timelineRows,
		ObjectTypeCounts: objectTypeCounts,
	}
	if !minTs.IsZero() {
		meta.MinTs = &minTs
	}
	if !maxTs.IsZero() {
		meta.MaxTs = &maxTs
	}

	if err := meta.Save(cfg.CaseDir); err != nil {
		return nil, err
	}

	return &Result{
		InputLines:   inputLines,
		InputBytes:   stat.Size(),
		TimelineRows: timelineRows,
		ParseErrors:  parseErrors,
	}, nil
}

type lineWork struct {
	lineNum int64
	line    string
}

// processLine parses a single JSONL line and extracts timeline events
func processLine(caseName, line string, registry *types.Registry) ([]timeline.Event, error) {
	// Parse envelope
	var record timeline.AuditRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		return nil, err
	}

	// Get object type for routing
	objectType, err := record.GetObjectType()
	if err != nil {
		return nil, err
	}

	// Get type handler
	handler := registry.Get(objectType)

	// Extract timestamps from the timestamps map
	timestamps := handler.ExtractTimestamps(record.Object, record.Timestamps)

	// Extract title and entity
	title := handler.ExtractTitle(record.Object)
	entity := handler.ExtractEntity(record.Object)

	// Convert to raw JSON strings
	rawObject := string(record.Object)
	rawReasons := string(record.Reasons)
	rawReferences := string(record.References)

	// Calculate score from reasons
	score := calculateScore(record.Reasons)

	// Generate events for each timestamp
	var events []timeline.Event
	for _, ts := range timestamps {
		eventID := timeline.GenerateEventID(caseName, record.ID, objectType, ts.TimeKind, ts.Value)

		precision := "second"
		if ts.Value.Nanosecond() != 0 {
			precision = "nanosecond"
		}

		events = append(events, timeline.Event{
			EventID:       eventID,
			ObjectID:      record.ID,
			Ts:            ts.Value,
			TsPrecision:   precision,
			TimeKind:      ts.TimeKind,
			ObjectType:    objectType,
			Title:         title,
			Entity:        entity,
			RawObject:     rawObject,
			RawReasons:    rawReasons,
			RawReferences: rawReferences,
			Score:         score,
		})
	}

	return events, nil
}

// Reason represents a single reason from the audit trail
type Reason struct {
	Type      string    `json:"type"`
	Summary   string    `json:"summary"`
	Signature Signature `json:"signature"`
}

// Signature contains the score and metadata for a reason
type Signature struct {
	Score float64 `json:"score"`
}

// calculateScore computes the total score from reasons using THOR's formula:
// score = 100 * (1 - (1 - s0/100/2^0) * (1 - s1/100/2^1) * ...)
// Where scores are sorted descending. Result is rounded to nearest integer.
func calculateScore(reasonsJSON json.RawMessage) int {
	if len(reasonsJSON) == 0 || string(reasonsJSON) == "null" {
		return 0
	}

	// Parse reasons array
	var reasons []Reason
	if err := json.Unmarshal(reasonsJSON, &reasons); err != nil {
		return 0
	}

	if len(reasons) == 0 {
		return 0
	}

	// Extract scores
	var scores []float64
	for _, r := range reasons {
		if r.Signature.Score > 0 {
			scores = append(scores, r.Signature.Score)
		}
	}

	if len(scores) == 0 {
		return 0
	}

	// Sort descending
	sort.Slice(scores, func(i, j int) bool {
		return scores[i] > scores[j]
	})

	// Calculate total score using THOR formula
	product := 1.0
	for i, s := range scores {
		divisor := math.Pow(2, float64(i))
		product *= 1 - (s / 100 / divisor)
	}

	// Round to nearest integer
	return int(math.Round(100 * (1 - product)))
}

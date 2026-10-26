package server

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

const operationsCacheTTL = 10 * time.Second

const (
	operationsHostCountBasisMetadata         = "metadata"
	operationsHostCountBasisAuditEnvironment = "audit_environment"
)

type operationsStorageVolume struct {
	TotalBytes     uint64 `json:"total_bytes"`
	FreeBytes      uint64 `json:"free_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type operationsMeasurement struct {
	CaseStorageBytes  int64
	MeasuredAt        time.Time
	StorageVolume     *operationsStorageVolume
	ObservedHostCount *int
	HostCountBasis    string
}

type operationsResponse struct {
	CaseName          string                   `json:"case_name"`
	CaseStorageBytes  int64                    `json:"case_storage_bytes"`
	InputBytes        int64                    `json:"input_bytes"`
	MeasuredAt        time.Time                `json:"measured_at"`
	StorageVolume     *operationsStorageVolume `json:"storage_volume,omitempty"`
	ObservedHostCount *int                     `json:"observed_host_count,omitempty"`
	HostCountBasis    string                   `json:"host_count_basis,omitempty"`
}

// HandleOperations returns the filesystem metrics for the active service case.
// It is registered with the case API so the host's activation binding and
// lifecycle cancellation apply just like they do for timeline requests.
func (h *APIHandler) HandleOperations(w http.ResponseWriter, r *http.Request) {
	meta, err := h.operationsMeta(r.Context())
	if err != nil || meta == nil {
		writeError(w, http.StatusInternalServerError, "case metadata is unavailable")
		return
	}

	measurement, err := h.operationsMeasurement(r.Context(), meta)
	if err != nil {
		if r.Context().Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		writeError(w, http.StatusInternalServerError, "case storage is unavailable")
		return
	}

	writeJSON(w, operationsResponse{
		CaseName:          meta.CaseName,
		CaseStorageBytes:  measurement.CaseStorageBytes,
		InputBytes:        meta.InputBytes,
		MeasuredAt:        measurement.MeasuredAt,
		StorageVolume:     measurement.StorageVolume,
		ObservedHostCount: measurement.ObservedHostCount,
		HostCountBasis:    measurement.HostCountBasis,
	})
}

// operationsMeta returns the case metadata for Operations. The service routes
// it outside the query-generation lease, so it reads meta.json through the
// metadata cache of the case API with the current generation: the cache key
// includes the file's identity, size and modification time, so an entry
// always holds what the file says. A poll then decodes meta.json only after a
// publication or another change of the file. Without a query engine there is
// no generation, and meta.json is read on every request.
func (h *APIHandler) operationsMeta(ctx context.Context) (*timeline.CaseMeta, error) {
	if _, leased := ctx.Value(apiSnapshotContextKey{}).(*apiQuerySnapshot); leased || h.query == nil {
		snapshot, err := h.querySnapshot(ctx)
		if err != nil {
			return nil, err
		}
		return snapshot.meta, nil
	}
	meta, _, err := h.metaCache.load(h.caseDir, h.query.CurrentQueryGeneration())
	return meta, err
}

func (h *APIHandler) operationsMeasurement(ctx context.Context, meta *timeline.CaseMeta) (operationsMeasurement, error) {
	if err := ctx.Err(); err != nil {
		return operationsMeasurement{}, err
	}

	now := time.Now()
	h.operationsMu.Lock()
	if !h.operationsUntil.IsZero() && now.Before(h.operationsUntil) {
		cached := h.operationsCache
		h.operationsMu.Unlock()
		return cached, nil
	}
	h.operationsMu.Unlock()

	caseStorageBytes, err := caseDirectorySize(ctx, h.caseDir)
	if err != nil {
		return operationsMeasurement{}, err
	}

	measurement := operationsMeasurement{
		CaseStorageBytes: caseStorageBytes,
		MeasuredAt:       time.Now().UTC(),
	}
	volumeLookup := h.operationsVolume
	if volumeLookup == nil {
		volumeLookup = storageVolumeForPath
	}
	volume, err := volumeLookup(h.caseDir)
	if err != nil {
		log.Debug().Err(err).Str("case_dir", h.caseDir).Msg("Case storage volume metrics are unavailable")
	} else {
		measurement.StorageVolume = volume
	}
	hostCount, hostCountBasis, err := h.cachedFileCaseHostCount(ctx, meta)
	if err != nil {
		if ctx.Err() != nil {
			return operationsMeasurement{}, ctx.Err()
		}
		log.Debug().Err(err).Str("case_dir", h.caseDir).Msg("Case host count is unavailable")
	} else {
		measurement.ObservedHostCount = hostCount
		measurement.HostCountBasis = hostCountBasis
	}

	if err := ctx.Err(); err != nil {
		return operationsMeasurement{}, err
	}
	h.operationsMu.Lock()
	// A concurrent request may have completed a newer measurement while this
	// request walked the case. Never replace that newer cache entry.
	if h.operationsUntil.IsZero() || !measurement.MeasuredAt.Before(h.operationsCache.MeasuredAt) {
		h.operationsCache = measurement
		h.operationsUntil = measurement.MeasuredAt.Add(operationsCacheTTL)
	} else {
		measurement = h.operationsCache
	}
	h.operationsMu.Unlock()
	return measurement, nil
}

// cachedFileCaseHostCount resolves immutable file-import identity once per
// active case runtime. The Operations endpoint refreshes disk metrics every
// few seconds, but repeatedly scanning a large evidence set for a value that
// cannot change would create avoidable operator load. Failed or canceled
// attempts are not cached and may be retried by the next refresh.
func (h *APIHandler) cachedFileCaseHostCount(ctx context.Context, meta *timeline.CaseMeta) (*int, string, error) {
	h.operationsHostMu.Lock()
	if h.operationsHostCached {
		count, basis := h.operationsHostCount, h.operationsHostBasis
		h.operationsHostMu.Unlock()
		return count, basis, nil
	}
	h.operationsHostMu.Unlock()

	count, basis, err := h.fileCaseHostCount(ctx, meta)
	if err != nil {
		return nil, "", err
	}

	h.operationsHostMu.Lock()
	if !h.operationsHostCached {
		h.operationsHostCount = count
		h.operationsHostBasis = basis
		h.operationsHostCached = true
	} else {
		count, basis = h.operationsHostCount, h.operationsHostBasis
	}
	h.operationsHostMu.Unlock()
	return count, basis, nil
}

// fileCaseHostCount returns an exact count only when the active case is a
// finite file import with attributable source hosts. Receiver populations use
// their live scan inventory instead. Audit-trail inference is intentionally
// kept out of /api/hostname-counts because those inferred source identities
// are not stored on each timeline event and therefore are not filter facets.
func (h *APIHandler) fileCaseHostCount(ctx context.Context, meta *timeline.CaseMeta) (*int, string, error) {
	if meta == nil || (meta.Ingestion != nil && meta.Ingestion.NetworkReceived) {
		return nil, "", nil
	}

	sourceFormat := strings.ToLower(strings.TrimSpace(meta.SourceFormat))
	// Mixed imports do not persist per-file formats. Returning only the
	// standard-log names from metadata could silently undercount audit sources.
	if sourceFormat == "mixed" {
		return nil, "", nil
	}
	if count := normalizedHostnameCount(meta.Hostnames); count > 0 {
		return intPointer(count), operationsHostCountBasisMetadata, nil
	}
	if sourceFormat != "audit_trail" || h.query == nil {
		return nil, "", nil
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	// The filesystem walk is deliberately outside this lease. Only the single
	// DuckDB inference query pins a publication generation.
	lease, err := h.query.AcquireQueryGeneration(0)
	if err != nil {
		return nil, "", err
	}
	hostnames, resolved, queryErr := h.query.GetAuditEnvironmentHostnamesContext(ctx)
	lease.Release()
	if queryErr != nil {
		return nil, "", queryErr
	}
	if !resolved {
		return nil, "", nil
	}
	count := normalizedHostnameCount(hostnames)
	if count == 0 {
		return nil, "", nil
	}
	return intPointer(count), operationsHostCountBasisAuditEnvironment, nil
}

func normalizedHostnameCount(hostnames []string) int {
	unique := make(map[string]struct{}, len(hostnames))
	for _, hostname := range hostnames {
		normalized := strings.ToLower(strings.TrimSpace(hostname))
		if normalized == "" || normalized == "(unknown)" {
			continue
		}
		unique[normalized] = struct{}{}
	}
	return len(unique)
}

func intPointer(value int) *int {
	return &value
}

func caseDirectorySize(ctx context.Context, caseDir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(caseDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			// A live case can remove or replace a child between directory listing
			// and inspection. Ignore only that harmless race, never a missing root.
			if path != caseDir && errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			if path != caseDir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > math.MaxInt64-total {
			return errors.New("case storage size exceeds supported range")
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

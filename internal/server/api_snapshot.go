package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const dataVersionHeader = "X-THOR-Lens-Data-Version"

type apiSnapshotContextKey struct{}

type apiQuerySnapshot struct {
	meta       *timeline.CaseMeta
	scanStates *storage.ScanStateResolver
	generation uint64
}

// caseMetaCache keeps the decoded meta.json of a case and the scan-state
// resolver built from it. A receiver case with thousands of scans has a
// meta.json of several megabytes, and every case API request needs both. An
// entry is reused only for the query generation it was loaded in and while
// meta.json is the same file with the same size and modification time. A live
// publication advances the generation and replaces meta.json by rename, so the
// next request reads it again. Requests share the cached values: treat them
// as read-only.
type caseMetaCache struct {
	mu    sync.Mutex
	entry *caseMetaCacheEntry
}

type caseMetaCacheEntry struct {
	generation uint64
	file       os.FileInfo
	meta       *timeline.CaseMeta
	scanStates *storage.ScanStateResolver
}

// load returns the metadata of caseDir for a caller that holds a lease on
// generation, decoding meta.json only when the cached entry does not match.
// Operations, which runs without a lease, passes the current generation.
func (c *caseMetaCache) load(caseDir string, generation uint64) (*timeline.CaseMeta, *storage.ScanStateResolver, error) {
	file, err := os.Open(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	// Stat the open file, not the path: the identity compared below then
	// belongs to the content read below even if a writer replaces meta.json.
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entry; entry != nil && entry.generation == generation && sameMetaFile(entry.file, info) {
		return entry.meta, entry.scanStates, nil
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, err
	}
	var meta timeline.CaseMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, nil, err
	}
	c.entry = &caseMetaCacheEntry{
		generation: generation, file: info, meta: &meta, scanStates: storage.NewScanStateResolver(meta.Ingestion),
	}
	return c.entry.meta, c.entry.scanStates, nil
}

func sameMetaFile(cached, current os.FileInfo) bool {
	return os.SameFile(cached, current) && cached.Size() == current.Size() && cached.ModTime().Equal(current.ModTime())
}

// requestBodyReadTimeout bounds how long a case API client may take to send
// its request body, at most maxRequestBodyBytes of JSON. Over loopback or an
// SSH tunnel that takes well under a second; a client that is slower than this
// has stopped sending.
const requestBodyReadTimeout = 30 * time.Second

// WithQuerySnapshot pins every delegated case API request to one evidence
// generation and loads metadata only after acquiring that lease.
//
// A query-generation lease is a read lock on the case's evidence: while any
// request holds one, a live publication waits, and so does every request that
// comes after the waiting publication. A request therefore holds its lease
// only while it queries, never while it waits for its client:
//
//   - the request body is read into memory before the lease is taken;
//   - the handler writes its answer into memory under the lease;
//   - the lease is released, and only then is the answer sent.
//
// A client that sends its body or reads its answer slowly, or stops halfway,
// delays only itself. The case export streams its answer and takes a lease
// per page instead (HandleCaseEventsExport); MCP tool calls hold theirs only
// while the tool runs (internal/mcp, registerTool).
func (h *APIHandler) WithQuerySnapshot(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected, err := requestedDataVersion(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := readRequestBody(w, r); err != nil {
			if requestCancelled(w, r) {
				return
			}
			writeError(w, http.StatusBadRequest, "could not read the request body")
			return
		}
		snapshot, lease, ok := h.acquireQuerySnapshot(w, expected)
		if !ok {
			return
		}
		// A handler that panics must not keep the lease; Release is idempotent.
		defer lease.Release()

		answer := newBufferedResponse(w.Header())
		answer.Header().Set(dataVersionHeader, strconv.FormatUint(snapshot.generation, 10))
		next.ServeHTTP(answer, r.WithContext(context.WithValue(r.Context(), apiSnapshotContextKey{}, snapshot)))
		lease.Release()
		answer.send(w)
	})
}

// acquireQuerySnapshot takes a query-generation lease on the generation
// expected names (0 for the current one) and loads the case metadata of that
// generation. When it cannot, it answers the request, 409 when the case data
// changed, and returns false. The caller releases the lease.
func (h *APIHandler) acquireQuerySnapshot(w http.ResponseWriter, expected uint64) (*apiQuerySnapshot, *storage.QueryGenerationLease, bool) {
	lease, err := h.query.AcquireQueryGeneration(expected)
	if err != nil {
		if errors.Is(err, storage.ErrQueryGenerationChanged) {
			w.Header().Set(dataVersionHeader, strconv.FormatUint(h.query.CurrentQueryGeneration(), 10))
			writeError(w, http.StatusConflict, "case data changed; refresh and retry")
			return nil, nil, false
		}
		writeError(w, http.StatusInternalServerError, "case data is unavailable")
		return nil, nil, false
	}
	meta, scanStates, err := h.metaCache.load(h.caseDir, lease.Generation())
	if err != nil {
		lease.Release()
		writeError(w, http.StatusInternalServerError, "case metadata is unavailable")
		return nil, nil, false
	}
	return &apiQuerySnapshot{meta: meta, scanStates: scanStates, generation: lease.Generation()}, lease, true
}

// readRequestBody reads the body of r into memory, at most one byte more than
// maxRequestBodyBytes so that decodeJSONBody still refuses a larger one with
// 413, and gives the client requestBodyReadTimeout to send it.
func readRequestBody(w http.ResponseWriter, r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	controller := http.NewResponseController(w)
	// A ResponseWriter without deadlines (httptest's) reads without one.
	_ = controller.SetReadDeadline(time.Now().Add(requestBodyReadTimeout))
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return err
	}
	_ = controller.SetReadDeadline(time.Time{})
	r.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// bufferedResponse holds a case API answer in memory until the request's
// query-generation lease is released, see WithQuerySnapshot. It starts with a
// copy of the headers already set, such as the security headers, and send
// replaces them with its own.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponse(header http.Header) *bufferedResponse {
	return &bufferedResponse{header: header.Clone()}
}

func (b *bufferedResponse) Header() http.Header {
	return b.header
}

// WriteHeader keeps the first status, as net/http does.
func (b *bufferedResponse) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferedResponse) Write(data []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(data)
}

// send writes the held answer to w. An answer that wrote nothing stays
// unwritten, so net/http answers 200 with an empty body as it would have.
func (b *bufferedResponse) send(w http.ResponseWriter) {
	header := w.Header()
	clear(header)
	maps.Copy(header, b.header)
	if b.status == 0 {
		return
	}
	w.WriteHeader(b.status)
	_, _ = b.body.WriteTo(w)
}

func requestedDataVersion(r *http.Request) (uint64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("data_version"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get(dataVersionHeader))
	}
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		return 0, errors.New("data_version must be a positive integer")
	}
	return value, nil
}

func (h *APIHandler) querySnapshot(ctx context.Context) (*apiQuerySnapshot, error) {
	if snapshot, ok := ctx.Value(apiSnapshotContextKey{}).(*apiQuerySnapshot); ok && snapshot != nil {
		return snapshot, nil
	}
	// Direct handler tests and embedders without the middleware still get fresh
	// metadata. Runtime traffic always uses WithQuerySnapshot.
	meta, err := timeline.LoadCaseMeta(h.caseDir)
	if err != nil {
		return nil, err
	}
	generation := uint64(1)
	if h.query != nil {
		generation = h.query.CurrentQueryGeneration()
	}
	return &apiQuerySnapshot{
		meta: meta, scanStates: storage.NewScanStateResolver(meta.Ingestion),
		generation: generation,
	}, nil
}

func (h *APIHandler) enrichScanEvent(ctx context.Context, event *storage.EventRow) {
	snapshot, err := h.querySnapshot(ctx)
	if err == nil {
		snapshot.scanStates.EnrichEvent(event)
	}
}

func (h *APIHandler) enrichScanEvents(ctx context.Context, events []storage.EventRow) {
	snapshot, err := h.querySnapshot(ctx)
	if err == nil {
		snapshot.scanStates.EnrichEvents(events)
	}
}

func (h *APIHandler) resolveScanFilter(r *http.Request) (*storage.ScanFilter, error) {
	values := r.URL.Query()
	singular := strings.TrimSpace(values.Get("scan_state"))
	plural := strings.TrimSpace(values.Get("scan_states"))
	if singular != "" && plural != "" {
		return nil, errors.New("scan_state and scan_states cannot be combined")
	}
	raw := plural
	if raw == "" {
		raw = singular
	}
	states := splitTrimmed(raw, ",")
	for _, state := range states {
		if !storage.ValidScanState(state) {
			return nil, errors.New("scan_states must contain only receiving, complete, partial, or unknown")
		}
	}
	mode := strings.TrimSpace(values.Get("scan_state_mode"))
	if mode == "" {
		mode = "include"
	}
	if err := validateEnum(mode, "scan_state_mode", "include", "exclude"); err != nil {
		return nil, err
	}
	snapshot, err := h.querySnapshot(r.Context())
	if err != nil {
		if len(states) == 0 {
			return nil, nil
		}
		return nil, errors.New("case metadata is unavailable")
	}
	return snapshot.scanStates.ResolveFilter(states, mode == "exclude"), nil
}

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"github.com/NextronSystems/thor-lens/internal/version"
)

// healthResponse is the answer of /healthz. It says whether the service runs,
// never what a case holds: no case name, no path, no evidence.
type healthResponse struct {
	// Status is "ok", or "stopping" once the service has begun to stop.
	Status     string `json:"status"`
	Version    string `json:"version"`
	CaseActive bool   `json:"case_active"`
	// Receiver is set when the service runs a network receiver.
	Receiver *receiverHealth `json:"receiver,omitempty"`
}

// receiverHealth is the state of the network receiver: whether it receives,
// and whether the projection that makes received records queryable keeps up.
type receiverHealth struct {
	Lifecycle         string `json:"lifecycle"`
	Health            string `json:"health"`
	Transport         string `json:"transport"`
	ActiveConnections int    `json:"active_connections"`
	ReceiptPaused     bool   `json:"receipt_paused"`
	ReceiptStopped    bool   `json:"receipt_stopped"`
	ProjectionStatus  string `json:"projection_status,omitempty"`
}

// Health is the answer of /healthz, as ReadHealth returns it, and
// ReceiverHealth its part on the network receiver.
type (
	Health         = healthResponse
	ReceiverHealth = receiverHealth
)

// ReadHealth asks the service that cfg describes, on this system, for its
// /healthz. It fails when nothing answers at the address, or when what
// answers is not THOR Lens. A service that is stopping still answers.
func ReadHealth(ctx context.Context, cfg Config) (Health, error) {
	address := "http://" + net.JoinHostPort(cfg.localServiceHost(), strconv.Itoa(cfg.Port)) + "/healthz"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Health{}, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return Health{}, err
	}
	defer response.Body.Close()
	var health Health
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&health); err != nil || health.Status == "" || health.Version == "" {
		return Health{}, fmt.Errorf("%s did not answer as THOR Lens", address)
	}
	return health, nil
}

// handleHealth answers GET and HEAD /healthz for monitoring: 200 while the
// service runs, with or without a case, and 503 with the status "stopping"
// once it has begun to stop, before its port closes. The route is outside the
// case API, so it answers while a case opens or closes, and it takes none of
// the locks that those hold.
func (h *caseHost) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	response := healthResponse{Status: "ok", Version: version.Version, CaseActive: h.caseActive(), Receiver: h.ingestion.health()}
	status := http.StatusOK
	if h.shutdownContext().Err() != nil {
		response.Status, status = "stopping", http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

// caseActive reports whether a case is open and not closing.
func (h *caseHost) caseActive() bool {
	h.runtimeMu.RLock()
	runtime := h.runtime
	h.runtimeMu.RUnlock()
	if runtime == nil {
		return false
	}
	runtime.lifecycleMu.Lock()
	defer runtime.lifecycleMu.Unlock()
	return !runtime.closing
}

// health returns the receiver's state for /healthz, or nil without a
// receiver.
func (s *ingestionService) health() *receiverHealth {
	if s == nil || s.receiver == nil {
		return nil
	}
	snapshot := s.receiver.Snapshot()
	s.statusMu.RLock()
	projection := s.projectionStatus
	s.statusMu.RUnlock()
	return &receiverHealth{
		Lifecycle:         string(snapshot.Lifecycle),
		Health:            string(snapshot.Health),
		Transport:         string(snapshot.Transport),
		ActiveConnections: snapshot.ActiveConnections,
		ReceiptPaused:     snapshot.Limits.Paused,
		ReceiptStopped:    snapshot.ReceiptStopped,
		ProjectionStatus:  projection,
	}
}

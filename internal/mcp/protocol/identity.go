// Package protocol contains THOR Lens MCP wire-level extensions shared by the
// server and its built-in client.
package protocol

import (
	"crypto/rand"
	"encoding/hex"
)

const (
	// CaseActivationIDMetaField identifies the currently active case runtime in
	// MCP result metadata. The value is opaque and changes whenever a case is
	// closed and activated again, including when the same case is reopened.
	CaseActivationIDMetaField = "thor_lens_case_activation_id"

	// CaseActivationIDHeader lets a client pin subsequent HTTP tool calls to the
	// case activation that produced its first result. It is optional so generic
	// MCP clients remain fully compatible.
	CaseActivationIDHeader = "Thor-Lens-Case-Activation-ID"
	// AgentRunTokenHeader carries the secret token of a registered agent run.
	// The annotation write tools accept run provenance only from a request
	// that carries the token of that run while it runs.
	AgentRunTokenHeader = "Thor-Lens-Run-Token"

	// SessionIDHeader is the Streamable HTTP session header of the MCP
	// specification. THOR Lens answers initialize with a session ID that lasts
	// as long as the case activation, and answers 404 for it afterwards.
	SessionIDHeader = "Mcp-Session-Id"
)

// NewCaseActivationID returns an opaque identity for one activation of a case.
// It is shared by the setup API precondition and MCP result pinning so every
// client can recognize the same service-case transition.
func NewCaseActivationID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

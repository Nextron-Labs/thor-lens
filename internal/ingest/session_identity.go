package ingest

// SessionIdentity identifies the receive session in a session directory, as
// its committed manifest records it.
type SessionIdentity struct {
	SessionID   string
	AutoManaged bool
	Lifecycle   LifecycleState
}

// ReadSessionIdentity reads the identity of the receive session of caseName
// from the committed manifest in sessionDir. It takes no session lock and
// writes nothing. It applies the manifest checks of Open: the manifest is a
// regular file that decodes, has the current manifest version, belongs to
// caseName and has a session ID. Open accepts it for an automatic case name
// only when AutoManaged is set.
func ReadSessionIdentity(sessionDir, caseName string) (SessionIdentity, error) {
	state, err := readCommittedManifest(sessionDir, caseName)
	if err != nil {
		return SessionIdentity{}, err
	}
	return SessionIdentity{SessionID: state.SessionID, AutoManaged: state.AutoManaged, Lifecycle: state.Lifecycle}, nil
}

package ingest

import "errors"

// AcknowledgeHealth is a stub for the failing tests.
func (r *Receiver) AcknowledgeHealth(by, client string, seen map[string]int64) error {
	return errors.New("acknowledging receiver health is not implemented")
}

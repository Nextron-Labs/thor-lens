package llm

import "context"

// bytesPerTokenEstimate is the size of a token where a count is estimated:
// the request's encoded size for a request not sent yet, and the prompts and
// the answer of an answer the provider reported no usage for.
const bytesPerTokenEstimate = 4

// RequestGate decides whether a client may send one more request to the
// provider. A client calls it before every request it sends, a transport
// retry and a corrective retry included, with the request's token estimate:
// its encoded size at four bytes a token, plus the output-token limit it asks
// for. An error stops the call, which returns that error.
type RequestGate func(estimatedTokens int64) error

type requestGateKey struct{}

// WithRequestGate returns a context whose model calls pass each request they
// send through gate first.
func WithRequestGate(ctx context.Context, gate RequestGate) context.Context {
	return context.WithValue(ctx, requestGateKey{}, gate)
}

// requestRefusedError is a gate's refusal, which postJSON returns as it is:
// the provider did not fail.
type requestRefusedError struct{ err error }

func (e *requestRefusedError) Error() string { return e.err.Error() }
func (e *requestRefusedError) Unwrap() error { return e.err }

// passRequestGate asks ctx's gate, if it has one, whether a request with the
// given estimate may be sent.
func passRequestGate(ctx context.Context, estimatedTokens int64) error {
	gate, _ := ctx.Value(requestGateKey{}).(RequestGate)
	if gate == nil {
		return nil
	}
	if err := gate(estimatedTokens); err != nil {
		return &requestRefusedError{err: err}
	}
	return nil
}

// estimateTokens is the token estimate of size bytes.
func estimateTokens(size int) int64 {
	return int64(size+bytesPerTokenEstimate-1) / bytesPerTokenEstimate
}

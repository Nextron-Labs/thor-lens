package server

import "time"

// testWaitTimeout bounds how long a test waits for something the code under
// test must do, such as a receiver committing records, a projection or
// publication finishing, or a goroutine returning. Each of those takes
// milliseconds on a quiet machine, but far longer while other test binaries
// and the race detector load the machine. The bound only has to turn a hang
// into a failure, so it is generous. A wait whose length is itself what a test
// checks keeps its own bound.
const testWaitTimeout = time.Minute

package ingest

// recordParser parses each received frame. It is parseRecord; tests replace
// it to make the parse of a frame panic.
var recordParser = parseRecord

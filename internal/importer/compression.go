package importer

import (
	"compress/gzip"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// StripCompressionSuffix removes one supported compression suffix, preserving
// the spelling and directory of the underlying logical source name.
func StripCompressionSuffix(path string) string {
	lower := strings.ToLower(path)
	for _, suffix := range []string{".gz", ".zst", ".zstd"} {
		if strings.HasSuffix(lower, suffix) {
			return path[:len(path)-len(suffix)]
		}
	}
	return path
}

// decompressedLogReader shares decoding between format detection and import.
// The caller owns input; closeReader releases only decompressor resources.
func decompressedLogReader(path string, input io.Reader) (reader io.Reader, closeReader func(), err error) {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".gz"):
		decoder, err := gzip.NewReader(input)
		if err != nil {
			return nil, nil, err
		}
		return decoder, func() { _ = decoder.Close() }, nil
	case strings.HasSuffix(lower, ".zst"), strings.HasSuffix(lower, ".zstd"):
		decoder, err := zstd.NewReader(input, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, nil, err
		}
		return decoder, decoder.Close, nil
	default:
		return input, func() {}, nil
	}
}

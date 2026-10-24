package importer

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// compressionSuffixes are the file name suffixes of compressed logs and the
// compression each one names.
var compressionSuffixes = []struct{ suffix, compression string }{
	{".gz", "Gzip"},
	{".zst", "Zstandard"},
	{".zstd", "Zstandard"},
}

// The signatures that compressed content starts with.
var (
	gzipSignature = []byte{0x1f, 0x8b}
	zstdSignature = []byte{0x28, 0xb5, 0x2f, 0xfd}
)

// StripCompressionSuffix removes one supported compression suffix, preserving
// the spelling and directory of the underlying logical source name.
func StripCompressionSuffix(path string) string {
	lower := strings.ToLower(path)
	for _, named := range compressionSuffixes {
		if strings.HasSuffix(lower, named.suffix) {
			return path[:len(path)-len(named.suffix)]
		}
	}
	return path
}

// decompressedLogReader shares decoding between format detection and import.
// The content decides: input that starts with the Gzip or Zstandard signature
// is decoded whatever its name, and other content is read as it is. A name
// with a compression suffix on content without that signature is an error, as
// a damaged header and a misnamed file cannot be told apart. The caller owns
// input; closeReader releases only decompressor resources.
func decompressedLogReader(path string, input io.Reader) (reader io.Reader, closeReader func(), err error) {
	buffered := bufio.NewReader(input)
	head, err := buffered.Peek(len(zstdSignature))
	if err != nil && err != io.EOF {
		return nil, nil, err
	}
	switch {
	case bytes.HasPrefix(head, gzipSignature):
		decoder, err := newGzipLogReader(buffered)
		if err != nil {
			return nil, nil, err
		}
		return decoder, func() { _ = decoder.Close() }, nil
	case bytes.HasPrefix(head, zstdSignature):
		decoder, err := zstd.NewReader(buffered, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, nil, err
		}
		return decoder, decoder.Close, nil
	case len(head) == 0:
		// An empty file is empty whatever its name says.
		return buffered, func() {}, nil
	}
	lower := strings.ToLower(path)
	for _, named := range compressionSuffixes {
		if strings.HasSuffix(lower, named.suffix) {
			return nil, nil, fmt.Errorf("the name ends in %s, but the content is not %s data",
				path[len(path)-len(named.suffix):], named.compression)
		}
	}
	return buffered, func() {}, nil
}

// errGzipDataAfterPadding is returned when bytes other than zero follow the
// zero padding after the last Gzip member.
var errGzipDataAfterPadding = errors.New("gzip: data after the zero padding that follows the last member")

// gzipLogReader decodes the members of a Gzip file one after the other, as
// gunzip does, and ends at zero bytes after the last member: copies made
// through tape or block devices are padded to a whole block.
type gzipLogReader struct {
	input   *bufio.Reader
	decoder *gzip.Reader
	members int
	err     error
}

func newGzipLogReader(input *bufio.Reader) (*gzipLogReader, error) {
	decoder, err := gzip.NewReader(input)
	if err != nil {
		return nil, err
	}
	decoder.Multistream(false)
	return &gzipLogReader{input: input, decoder: decoder, members: 1}, nil
}

func (r *gzipLogReader) Read(p []byte) (int, error) {
	for r.err == nil {
		n, err := r.decoder.Read(p)
		switch {
		case err == io.EOF:
			// The member ended with a valid checksum and size.
			err = r.nextMember()
		case errors.Is(err, io.ErrUnexpectedEOF):
			err = fmt.Errorf("gzip data is truncated: %w", err)
		}
		r.err = err
		if n > 0 || err != nil || len(p) == 0 {
			return n, err
		}
	}
	return 0, r.err
}

// nextMember starts decoding the member that follows the one that ended. It
// returns io.EOF at the end of the input, also when only zero bytes are left.
func (r *gzipLogReader) nextMember() error {
	next, err := r.input.Peek(1)
	if len(next) == 0 {
		return err
	}
	if next[0] == 0 {
		return skipZeroPadding(r.input)
	}
	if err := r.decoder.Reset(r.input); err != nil {
		return fmt.Errorf("data after gzip member %d is not a gzip member: %w", r.members, err)
	}
	r.decoder.Multistream(false)
	r.members++
	return nil
}

// skipZeroPadding reads input to its end and returns io.EOF when every byte
// was zero.
func skipZeroPadding(input io.Reader) error {
	block := make([]byte, 32*1024)
	for {
		n, err := input.Read(block)
		if len(bytes.TrimLeft(block[:n], "\x00")) > 0 {
			return errGzipDataAfterPadding
		}
		if err != nil {
			return err
		}
	}
}

func (r *gzipLogReader) Close() error {
	return r.decoder.Close()
}

package importer

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	// maxImportLineBytes is the longest line, without its line terminator, that
	// the file import loads. It is the live projection's record limit. A longer
	// line is read through without being held and becomes an unparsed row
	// with an oversize_line diagnostic.
	maxImportLineBytes = defaultLiveRecordSize

	// oversizeLinePreviewBytes is how much of the start and of the end of an
	// oversize line its unparsed row keeps.
	oversizeLinePreviewBytes = 1024

	importReadBufferBytes = 1024 * 1024
)

// carriageReturns supplies the carriage returns a line builder held back.
var carriageReturns = bytes.Repeat([]byte{'\r'}, 4096)

// oversizeLine describes an input line longer than the line limit. The line
// itself is not kept, only its preview (see importLineReader.next).
type oversizeLine struct {
	size   int64  // bytes without the line terminator
	sha256 string // hex SHA-256 of the line without its terminator
	limit  int
}

func (o *oversizeLine) diagnostic() *lineDiagnostic {
	return &lineDiagnostic{
		kind: diagnosticOversizeLine,
		message: fmt.Sprintf(
			"line of %d bytes exceeds the %d-byte line limit; only its SHA-256 and its first and last %d bytes are kept",
			o.size, o.limit, oversizeLinePreviewBytes,
		),
	}
}

// importLineReader reads the lines of an input without a token-size ceiling
// and without holding a line longer than limit: memory per line stays at
// limit bytes, however long the line is.
type importLineReader struct {
	reader  *bufio.Reader
	limit   int
	started bool
}

func newImportLineReader(reader io.Reader, limit int) *importLineReader {
	return &importLineReader{reader: bufio.NewReaderSize(reader, importReadBufferBytes), limit: limit}
}

// next reads the next line and returns it without its line feed and trailing
// carriage returns, the first line also without a UTF-8 byte order mark. read
// reports whether any bytes were read, so a line can be empty. A line longer
// than the limit comes back as its first and last oversizeLinePreviewBytes
// bytes, joined by a note of how many bytes were left out, with oversize
// describing the whole line. err is io.EOF at the end of the input, returned
// together with a last line that has no line feed.
func (r *importLineReader) next() (line string, oversize *oversizeLine, read bool, err error) {
	builder := lineBuilder{limit: r.limit}
	for {
		fragment, err := r.reader.ReadSlice('\n')
		read = read || len(fragment) > 0
		if !r.started {
			r.started = true
			fragment = bytes.TrimPrefix(fragment, []byte(utf8ByteOrderMark))
		}
		if err == bufio.ErrBufferFull {
			builder.add(fragment, true)
			continue
		}
		line, oversize = builder.finish(bytes.TrimSuffix(fragment, []byte{'\n'}))
		return line, oversize, read, err
	}
}

// lineBuilder assembles one line from the fragments of a buffered reader. It
// keeps the line while it fits in limit bytes; from the first byte past the
// limit it only hashes the line and keeps its start and end. Carriage returns
// at the end of a fragment are counted, not added: they are part of the line
// only if more of it follows, which trims them from the end of the line as
// strings.TrimRight(line, "\r\n") does.
type lineBuilder struct {
	limit     int
	pieces    [][]byte
	size      int
	pendingCR int
	oversize  *oversizeLineBuilder
}

// add appends a fragment of the line. retain copies it, because the reader
// reuses its buffer.
func (b *lineBuilder) add(fragment []byte, retain bool) {
	content := bytes.TrimRight(fragment, "\r")
	if len(content) == 0 {
		b.pendingCR += len(fragment)
		return
	}
	for b.pendingCR > 0 {
		count := min(b.pendingCR, len(carriageReturns))
		b.write(carriageReturns[:count], false)
		b.pendingCR -= count
	}
	b.write(content, retain)
	b.pendingCR = len(fragment) - len(content)
}

func (b *lineBuilder) write(content []byte, retain bool) {
	if b.oversize == nil && b.size+len(content) <= b.limit {
		if retain {
			content = bytes.Clone(content)
		}
		b.pieces = append(b.pieces, content)
		b.size += len(content)
		return
	}
	if b.oversize == nil {
		b.oversize = &oversizeLineBuilder{hash: sha256.New()}
		for _, piece := range b.pieces {
			b.oversize.write(piece)
		}
		b.pieces = nil
	}
	b.oversize.write(content)
}

// finish adds the last fragment of the line and returns the line. The last
// fragment is consumed before the next read, so it is not copied.
func (b *lineBuilder) finish(last []byte) (string, *oversizeLine) {
	if len(b.pieces) == 0 && b.pendingCR == 0 && b.oversize == nil {
		// The whole line is one fragment, as almost every line is.
		if content := bytes.TrimRight(last, "\r"); len(content) <= b.limit {
			return string(content), nil
		}
	}
	b.add(last, false)
	if b.oversize != nil {
		return b.oversize.finish(b.limit)
	}
	if len(b.pieces) == 1 {
		return string(b.pieces[0]), nil
	}
	var line strings.Builder
	line.Grow(b.size)
	for _, piece := range b.pieces {
		line.Write(piece)
	}
	return line.String(), nil
}

// oversizeLineBuilder hashes an oversize line and keeps its first and last
// oversizeLinePreviewBytes bytes.
type oversizeLineBuilder struct {
	hash hash.Hash
	size int64
	head []byte
	tail []byte
}

func (o *oversizeLineBuilder) write(content []byte) {
	o.hash.Write(content)
	o.size += int64(len(content))
	if room := oversizeLinePreviewBytes - len(o.head); room > 0 {
		o.head = append(o.head, content[:min(room, len(content))]...)
	}
	o.tail = append(o.tail, content[max(0, len(content)-oversizeLinePreviewBytes):]...)
	if len(o.tail) > 2*oversizeLinePreviewBytes {
		o.tail = append(o.tail[:0], o.tail[len(o.tail)-oversizeLinePreviewBytes:]...)
	}
}

// finish returns the preview of the line: its start and end, cut on rune
// boundaries, around a note of how many bytes were left out.
func (o *oversizeLineBuilder) finish(limit int) (string, *oversizeLine) {
	// The end never overlaps the start, should a line be shorter than both.
	tailBytes := min(int64(oversizeLinePreviewBytes), o.size-int64(len(o.head)))
	head := o.head
	for index := len(head) - 1; index >= 0 && index >= len(head)-utf8.UTFMax; index-- {
		if utf8.RuneStart(head[index]) {
			if !utf8.FullRune(head[index:]) {
				head = head[:index]
			}
			break
		}
	}
	tail := o.tail[int64(len(o.tail))-tailBytes:]
	for index := 0; index < len(tail) && index < utf8.UTFMax; index++ {
		if utf8.RuneStart(tail[index]) {
			tail = tail[index:]
			break
		}
	}
	omitted := o.size - int64(len(head)) - int64(len(tail))
	preview := fmt.Sprintf("%s...[%d bytes omitted]...%s", head, omitted, tail)
	return preview, &oversizeLine{size: o.size, sha256: hex.EncodeToString(o.hash.Sum(nil)), limit: limit}
}

package ingest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
)

var errFrameTooLarge = errors.New("syslog frame exceeds configured size limit")

// readFrame supports RFC6587 octet-counting ("<length> <message>") and the
// commonly deployed non-transparent newline framing. Only digits followed by
// a space are a length; a line of digits alone is a newline frame. Empty
// newline frames are ignored by the caller. grow is called with the number of
// bytes the frame buffer is about to add, before they are allocated; its error
// ends the read.
//
// An oversized frame is skipped without buffering it. readFrame returns the
// bare errFrameTooLarge once the whole frame is consumed, so the next frame
// starts at the reader's position, and errFrameTooLarge wrapping the read
// error if the connection fails before the frame ends.
func readFrame(reader *bufio.Reader, maxBytes int, grow func(int) error) ([]byte, error) {
	first, err := reader.ReadByte()
	if err != nil {
		return nil, err
	}
	if first == '\n' {
		return []byte{}, nil
	}
	if first >= '0' && first <= '9' {
		digits := []byte{first}
		for len(digits) <= 19 {
			next, readErr := reader.ReadByte()
			if readErr != nil {
				return append([]byte(nil), digits...), fmt.Errorf("truncated RFC6587 length: %w", readErr)
			}
			if next == ' ' {
				length, parseErr := strconv.ParseInt(string(digits), 10, 64)
				if parseErr != nil || length < 0 {
					return nil, fmt.Errorf("invalid RFC6587 frame length")
				}
				if length > int64(maxBytes) {
					if _, skipErr := io.CopyN(io.Discard, reader, length); skipErr != nil {
						return nil, fmt.Errorf("%w: %w", errFrameTooLarge, skipErr)
					}
					return nil, errFrameTooLarge
				}
				return readOctetFrame(reader, append(digits, ' '), int(length), grow)
			}
			if next == '\n' {
				// A line of digits alone is a newline frame, not a length.
				if len(digits) > maxBytes {
					return nil, errFrameTooLarge
				}
				return appendFrame(nil, digits, len(digits), grow)
			}
			if next < '0' || next > '9' {
				prefix := append(digits, next)
				return readNewlineFrame(reader, prefix, maxBytes, grow)
			}
			digits = append(digits, next)
		}
		return append([]byte(nil), digits...), fmt.Errorf("invalid RFC6587 frame length")
	}
	return readNewlineFrame(reader, []byte{first}, maxBytes, grow)
}

// readOctetFrame reads the length bytes of an RFC 6587 payload after its
// prefix, the length and the space. The buffer holds the prefix and grows as
// the payload arrives, as a newline frame's does, so a sender that stops in
// the middle of a frame holds only what it has sent, not what it declared. A
// frame that ends early is returned with its prefix, for its diagnostic.
func readOctetFrame(reader *bufio.Reader, prefix []byte, length int, grow func(int) error) ([]byte, error) {
	total := len(prefix) + length
	frame, err := appendFrame(nil, prefix, len(prefix), grow)
	if err != nil {
		return nil, err
	}
	for len(frame) < total {
		if _, readErr := reader.Peek(1); readErr != nil {
			return frame, fmt.Errorf("truncated RFC6587 payload: %w", readErr)
		}
		// Peek does not wait for bytes that are buffered already.
		chunk, _ := reader.Peek(min(reader.Buffered(), total-len(frame)))
		need := len(frame) + len(chunk)
		room := need
		if need < total {
			room = min(need+need/4, total)
		}
		if frame, err = appendFrame(frame, chunk, room, grow); err != nil {
			return nil, err
		}
		_, _ = reader.Discard(len(chunk))
	}
	return frame[len(prefix):], nil
}

func readNewlineFrame(reader *bufio.Reader, prefix []byte, maxBytes int, grow func(int) error) ([]byte, error) {
	// The buffer holds at most the payload, a CR and the LF.
	limit := maxBytes + 2
	frame, err := appendFrame(nil, prefix, len(prefix), grow)
	if err != nil {
		return nil, err
	}
	for {
		fragment, readErr := reader.ReadSlice('\n')
		need := len(frame) + len(fragment)
		if need > limit {
			return nil, skipLine(reader, fragment, readErr)
		}
		// A frame that continues gets a quarter more room, as append would give
		// it; a complete frame gets exactly its size.
		room := need
		if errors.Is(readErr, bufio.ErrBufferFull) {
			room = min(need+need/4, limit)
		}
		if frame, err = appendFrame(frame, fragment, room, grow); err != nil {
			return nil, err
		}
		if containsNewline(fragment) {
			payloadEnd := len(frame) - 1
			if payloadEnd > 0 && frame[payloadEnd-1] == '\r' {
				payloadEnd--
			}
			if payloadEnd > maxBytes {
				return nil, errFrameTooLarge
			}
			return frame[:payloadEnd], nil
		}
		switch {
		case errors.Is(readErr, bufio.ErrBufferFull):
			continue
		case errors.Is(readErr, io.EOF):
			if len(frame) == 0 {
				return nil, io.EOF
			}
			if len(frame) > maxBytes {
				return nil, errFrameTooLarge
			}
			return frame, nil
		default:
			if len(frame) > maxBytes {
				return nil, fmt.Errorf("%w: %w", errFrameTooLarge, readErr)
			}
			return frame, readErr
		}
	}
}

// appendFrame appends data to frame. If frame is too small, it first asks grow
// for the bytes it adds and then moves frame to a buffer of room bytes.
func appendFrame(frame, data []byte, room int, grow func(int) error) ([]byte, error) {
	if len(frame)+len(data) > cap(frame) {
		if err := grow(room - cap(frame)); err != nil {
			return nil, err
		}
		grown := make([]byte, len(frame), room)
		copy(grown, frame)
		frame = grown
	}
	return append(frame, data...), nil
}

// skipLine consumes the rest of an oversized newline frame without buffering
// it. fragment and readErr are the last ReadSlice result.
func skipLine(reader *bufio.Reader, fragment []byte, readErr error) error {
	for !containsNewline(fragment) {
		if !errors.Is(readErr, bufio.ErrBufferFull) {
			return fmt.Errorf("%w: %w", errFrameTooLarge, readErr)
		}
		fragment, readErr = reader.ReadSlice('\n')
	}
	return errFrameTooLarge
}

func containsNewline(value []byte) bool {
	return len(value) > 0 && value[len(value)-1] == '\n'
}

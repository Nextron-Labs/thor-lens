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
				if growErr := grow(int(length)); growErr != nil {
					return nil, growErr
				}
				frame := make([]byte, int(length))
				n, readErr := io.ReadFull(reader, frame)
				if readErr != nil {
					raw := append(append(append([]byte(nil), digits...), ' '), frame[:n]...)
					return raw, fmt.Errorf("truncated RFC6587 payload: %w", readErr)
				}
				return frame, nil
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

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
// commonly deployed non-transparent newline framing. Empty newline frames are
// ignored by the caller.
func readFrame(reader *bufio.Reader, maxBytes int) ([]byte, error) {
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
					return nil, errFrameTooLarge
				}
				frame := make([]byte, int(length))
				n, readErr := io.ReadFull(reader, frame)
				if readErr != nil {
					raw := append(append(append([]byte(nil), digits...), ' '), frame[:n]...)
					return raw, fmt.Errorf("truncated RFC6587 payload: %w", readErr)
				}
				return frame, nil
			}
			if next < '0' || next > '9' {
				prefix := append(digits, next)
				return readNewlineFrame(reader, prefix, maxBytes)
			}
			digits = append(digits, next)
		}
		return append([]byte(nil), digits...), fmt.Errorf("invalid RFC6587 frame length")
	}
	return readNewlineFrame(reader, []byte{first}, maxBytes)
}

func readNewlineFrame(reader *bufio.Reader, prefix []byte, maxBytes int) ([]byte, error) {
	frame := append([]byte(nil), prefix...)
	for {
		fragment, err := reader.ReadSlice('\n')
		frame = append(frame, fragment...)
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
		case errors.Is(err, bufio.ErrBufferFull):
			// One extra byte is temporarily allowed because it may be the CR in
			// a valid max-sized CRLF frame. Any further payload is oversized.
			if len(frame) > maxBytes+1 {
				return nil, errFrameTooLarge
			}
			continue
		case errors.Is(err, io.EOF):
			if len(frame) == 0 {
				return nil, io.EOF
			}
			if len(frame) > maxBytes {
				return nil, errFrameTooLarge
			}
			return frame, nil
		case err != nil:
			if len(frame) > maxBytes {
				return nil, errFrameTooLarge
			}
			return frame, err
		default:
			if len(frame) > maxBytes+1 {
				return nil, errFrameTooLarge
			}
		}
	}
}

func containsNewline(value []byte) bool {
	return len(value) > 0 && value[len(value)-1] == '\n'
}

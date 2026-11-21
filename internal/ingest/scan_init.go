package ingest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

// What ReadInit reads of a log: the records before the first module starts,
// and no more than these limits. THOR writes about 60 records there.
const (
	maxInitRecords     = 2000
	maxInitBytes       = 8 << 20
	maxInitRecordBytes = 1 << 20
	maxInitObjectBytes = 256 << 10
	maxInitMessages    = 300
	maxInitFieldsBytes = 2 << 10
)

// ScanInit is what a THOR scan said before its first module started: the
// system it ran on, how it was started, and its other startup messages.
type ScanInit struct {
	// System is the "system information" object of the "System Information"
	// record, as THOR sent it.
	System json.RawMessage
	// Scan is the "THOR invocation information" object of the "Scan
	// Information" record, with the values of secret arguments and the
	// license hash removed.
	Scan json.RawMessage
	// DisabledComponents are the fields of the "Disabled components" record.
	DisabledComponents json.RawMessage
	// Messages are the other messages, in the order THOR wrote them.
	Messages []InitMessage
	// Records is how many records were read. MoreMessages is set when
	// Messages holds only the first of them.
	Records      int
	MoreMessages bool
}

// InitMessage is one startup message of a scan. Fields is nil when the
// record has none or more than a few lines of them.
type InitMessage struct {
	Time    string
	Level   string
	Module  string
	Message string
	Fields  json.RawMessage
}

// ReadInit reads what the scan said before its first module started from the
// committed records of the log. It reads the head of the log only, so its
// cost does not grow with the scan. A scan whose head holds no such record,
// as one that was cut off before, yields an empty ScanInit.
func (l ReceivedLog) ReadInit() (ScanInit, error) {
	reader, err := l.Open()
	if err != nil {
		return ScanInit{}, err
	}
	defer reader.Close()

	var init ScanInit
	buffered := bufio.NewReaderSize(io.LimitReader(reader, maxInitBytes), 64<<10)
	for init.Records < maxInitRecords {
		line, tooLong, err := readInitLine(buffered)
		if len(line) > 0 && !tooLong {
			init.Records++
			if init.add(line) {
				break
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ScanInit{}, err
		}
	}
	return init, nil
}

// readInitLine reads one line without its end. A line of more than
// maxInitRecordBytes is read to its end and reported as too long.
func readInitLine(reader *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, readErr := reader.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(part) > maxInitRecordBytes {
				tooLong, line = true, nil
			} else {
				line = append(line, part...)
			}
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimRight(line, "\r\n"), tooLong, readErr
	}
}

// add takes one record of the head of a log, and reports whether the head
// ends with it: the first module starts.
func (init *ScanInit) add(line []byte) bool {
	_, envelope, err := parseRecord(line)
	if err != nil || envelope.Type != "THOR message" {
		return false
	}
	if _, finished, ok := envelope.moduleEvent(); ok && !finished {
		return true
	}
	if envelope.Meta.Module == "Init" && len(envelope.Fields) > 0 && len(envelope.Fields) <= maxInitObjectBytes {
		var fields struct {
			Object json.RawMessage `json:"object"`
		}
		switch envelope.Message {
		case "System Information":
			if json.Unmarshal(envelope.Fields, &fields) == nil && isJSONObject(fields.Object) {
				init.System = fields.Object
				return false
			}
		case "Scan Information":
			if json.Unmarshal(envelope.Fields, &fields) == nil && isJSONObject(fields.Object) {
				init.Scan = withoutSecrets(fields.Object)
				return false
			}
		case "Disabled components":
			if isJSONObject(envelope.Fields) {
				init.DisabledComponents = envelope.Fields
				return false
			}
		}
	}
	if len(init.Messages) == maxInitMessages {
		init.MoreMessages = true
		return false
	}
	message := InitMessage{
		Time: envelope.Meta.Time, Level: envelope.Meta.Level, Module: envelope.Meta.Module,
		Message: truncateText(envelope.Message, maxErrorMessageBytes),
	}
	if fields := bytes.TrimSpace(envelope.Fields); len(fields) > 2 && len(fields) <= maxInitFieldsBytes && isJSONObject(fields) {
		message.Fields = fields
	}
	init.Messages = append(init.Messages, message)
	return false
}

func isJSONObject(value json.RawMessage) bool {
	value = bytes.TrimSpace(value)
	return len(value) > 1 && value[0] == '{' && json.Valid(value)
}

// secretArgument matches the name of a command-line flag whose value is a
// secret, such as --portal-api-key.
var secretArgument = regexp.MustCompile(`(?i)(key|token|passw|secret|credential)`)

// redactedArgument stands in for the value of a secret argument.
const redactedArgument = "(not shown)"

// withoutSecrets returns the invocation object without the values of secret
// arguments and without the hash of the license. The whole record stays in
// the log; what is shown on a screen leaves these out. An object it cannot
// read is returned without its arguments and license.
func withoutSecrets(object json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(object, &fields) != nil {
		return nil
	}
	if raw, ok := fields["arguments"]; ok {
		var arguments []string
		if json.Unmarshal(raw, &arguments) == nil {
			fields["arguments"], _ = json.Marshal(redactArguments(arguments))
		} else {
			delete(fields, "arguments")
		}
	}
	if raw, ok := fields["license"]; ok {
		var license map[string]json.RawMessage
		if json.Unmarshal(raw, &license) == nil {
			delete(license, "hash")
			fields["license"], _ = json.Marshal(license)
		} else {
			delete(fields, "license")
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return encoded
}

// redactArguments replaces the value of each secret flag: the argument after
// "--name", or what follows "=" in "--name=value".
func redactArguments(arguments []string) []string {
	redacted := make([]string, 0, len(arguments))
	hide := false
	for _, argument := range arguments {
		isFlag := strings.HasPrefix(argument, "-")
		switch {
		case hide && !isFlag:
			redacted = append(redacted, redactedArgument)
			hide = false
			continue
		case isFlag:
			name, _, hasValue := strings.Cut(argument, "=")
			hide = false
			if secretArgument.MatchString(name) {
				if hasValue {
					argument = name + "=" + redactedArgument
				} else {
					hide = true
				}
			}
		}
		redacted = append(redacted, argument)
	}
	return redacted
}

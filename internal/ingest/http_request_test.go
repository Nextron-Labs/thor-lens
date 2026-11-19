package ingest

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestIsHTTPRequestLine(t *testing.T) {
	for line, want := range map[string]bool{
		"GET / HTTP/1.1":                          true,
		"POST /mcp HTTP/1.1":                      true,
		"OPTIONS * HTTP/1.0":                      true,
		"CONNECT example.org:443 HTTP/1.1":        true,
		"PRI * HTTP/2.0":                          true,
		"GET /":                                   false,
		"get / http/1.1":                          false,
		`{"type":"THOR message","meta":{}}`:       false,
		`<134>Jan  8 15:00:00 host THOR: {"a":1}`: false,
		"42": false,
		"":   false,
	} {
		if got := isHTTPRequestLine([]byte(line)); got != want {
			t.Errorf("isHTTPRequestLine(%q) = %t, want %t", line, got, want)
		}
	}
}

// A browser that opens the receiver port sends an HTTP request. Its lines are
// not kept as diagnostics, which would open a receiver case that holds only
// them: the browser is told where it is and the connection ends.
func TestReceiverAnswersAWebRequestAndKeepsNothingOfIt(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "web-request", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	connection := dialReceiver(t, receiver)
	defer connection.Close()
	request := "GET / HTTP/1.1\r\nHost: 127.0.0.1:9443\r\nConnection: keep-alive\r\n" +
		"sec-ch-ua: \"Chromium\";v=\"157\"\r\nUser-Agent: Mozilla/5.0\r\nAccept: text/html\r\n\r\n"
	if _, err := io.WriteString(connection, request); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = connection.SetReadDeadline(time.Now().Add(testWaitTimeout))
	answer, err := io.ReadAll(connection)
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	for _, want := range []string{
		"HTTP/1.1 400 Bad Request\r\n",
		"Connection: close\r\n",
		"This is the network receiver of THOR Lens",
		"--remote-log <this host>:<this port>:JSON:TCP",
		"The web interface and MCP listen on another port",
	} {
		if !strings.Contains(string(answer), want) {
			t.Errorf("answer lacks %q:\n%s", want, answer)
		}
	}

	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.ActiveConnections == 0 && snapshot.TransportErrors == 1
	})
	if snapshot.Records != 0 || snapshot.Rejected != 0 || snapshot.Diagnostics != 0 {
		t.Fatalf("records=%d rejected=%d diagnostics=%d after a web request; want none kept",
			snapshot.Records, snapshot.Rejected, snapshot.Diagnostics)
	}
}

// A line that reads like an HTTP request after a record is a rejected frame
// like any other: only the first line of a connection tells a web client.
func TestReceiverKeepsAnHTTPLikeLineAfterARecordAsADiagnostic(t *testing.T) {
	receiver, cancel, serveDone := startTestReceiver(t, Config{
		CasesDir: t.TempDir(), CaseName: "http-like-line", ListenAddress: "127.0.0.1:0",
	})
	defer func() { cancel(); receiver.Close(); <-serveDone }()

	connection := dialReceiver(t, receiver)
	record := v3Record("THOR message", "Info", "Startup", "HOST", "scan", "started", `{}`)
	if _, err := io.WriteString(connection, record+"\nGET / HTTP/1.1\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = connection.Close()
	snapshot := waitSnapshot(t, receiver, func(snapshot Snapshot) bool {
		return snapshot.ActiveConnections == 0 && snapshot.Records+snapshot.Rejected >= 2
	})
	if snapshot.Records != 1 || snapshot.Rejected != 1 || snapshot.Diagnostics != 1 || snapshot.TransportErrors != 0 {
		t.Fatalf("records=%d rejected=%d diagnostics=%d transport errors=%d; want the record and one diagnostic",
			snapshot.Records, snapshot.Rejected, snapshot.Diagnostics, snapshot.TransportErrors)
	}
}

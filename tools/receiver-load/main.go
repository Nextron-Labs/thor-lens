// Command receiver-load measures a THOR Lens service under the load it is
// run for in the service profile: many hosts send their THOR scan to the
// network receiver, and clients query the growing case over MCP.
//
// It sends synthetic THOR JSON Log v3 scans, one connection per host as THOR
// opens it, waits until every record is queryable, and then times a set of
// MCP tool calls. With -seal it seals the case and times the calls again.
//
//	thorlens serve --data-dir /tmp/lens-load --ingest-listen 127.0.0.1:9443 &
//	go run ./tools/receiver-load -hosts 500 -records 1000
//
// The scans are synthetic: every host reports the same share of findings,
// with file subjects whose times are spread over the last 90 days. See
// docs/operations.md, "Sizing a receiver case", for measured results.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

type options struct {
	ingest   string
	lens     string
	hosts    int
	records  int
	findings float64
	senders  int
	rate     float64
	prefix   string
	repeat   int
	seal     bool
	token    string
}

func main() {
	var opts options
	flag.StringVar(&opts.ingest, "ingest", "127.0.0.1:9443", "address of the network receiver (--ingest-listen)")
	flag.StringVar(&opts.lens, "lens", "http://127.0.0.1:8080", "base URL of the web interface and MCP")
	flag.IntVar(&opts.hosts, "hosts", 100, "number of hosts, each with one scan")
	flag.IntVar(&opts.records, "records", 1000, "records per scan, the report included (at least 10)")
	flag.Float64Var(&opts.findings, "findings", 0.3, "share of the records that are findings")
	flag.IntVar(&opts.senders, "senders", 32, "hosts that send at the same time")
	flag.Float64Var(&opts.rate, "rate", 0, "records per second each host sends, as a scan that takes its time does (0: as fast as the receiver reads)")
	flag.StringVar(&opts.prefix, "prefix", "load", "prefix of the host names, to add a population to a case that has one")
	flag.IntVar(&opts.repeat, "repeat", 5, "times each MCP call is timed; the median is reported")
	flag.BoolVar(&opts.seal, "seal", false, "seal the receiver case afterwards and time the MCP calls again")
	flag.Parse()
	// The MCP client logs every call; the timings are the output here.
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	opts.token = os.Getenv(mcpclient.AuthTokenEnv)
	if opts.hosts < 1 || opts.records < 10 || opts.senders < 1 || opts.findings < 0 || opts.findings > 1 {
		fmt.Fprintln(os.Stderr, "receiver-load: -hosts and -senders must be at least 1, -records at least 10, -findings between 0 and 1")
		os.Exit(2)
	}
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "receiver-load:", err)
		os.Exit(1)
	}
}

func run(opts options) error {
	before, err := receiverStatus(opts)
	if err != nil {
		return fmt.Errorf("read the receiver status at %s: %w", opts.lens, err)
	}
	pace := "as fast as the receiver reads"
	if opts.rate > 0 {
		pace = fmt.Sprintf("%.0f records/s per host", opts.rate)
	}
	fmt.Printf("Sending %d hosts x %d records to %s, %d at a time, %s\n", opts.hosts, opts.records, opts.ingest, opts.senders, pace)

	started := time.Now()
	sentBytes, err := sendPopulation(opts)
	if err != nil {
		return err
	}
	sendTime := time.Since(started)
	sentRecords := int64(opts.hosts) * int64(opts.records)
	fmt.Printf("  sent      %d records, %.1f MiB; the receiver had read them after %s\n", sentRecords,
		float64(sentBytes)/(1<<20), sendTime.Round(time.Millisecond))

	// Writing ends when the last byte is in a socket buffer; the receiver
	// has the records once it counts them, and clients once they are in the
	// queryable case.
	want := before.Session.Records + sentRecords
	status, received, err := waitUntilQueryable(opts, want)
	if err != nil {
		return err
	}
	receiveTime := received.Sub(started)
	fmt.Printf("  received  all records %s after the first was sent (%.0f records/s, %.1f MiB/s)\n",
		receiveTime.Round(time.Millisecond), float64(sentRecords)/receiveTime.Seconds(), float64(sentBytes)/(1<<20)/receiveTime.Seconds())
	fmt.Printf("  queryable all records %s after the first was sent, %s after the last was received\n",
		time.Since(started).Round(time.Millisecond), time.Since(received).Round(time.Millisecond))
	fmt.Printf("  receiver  %d records, %d rejected, %d scans, %d complete, %d eligible, coverage %s\n",
		status.Session.Records, status.Session.Rejected, status.Session.IdentifiedScans,
		status.Session.ReportedCompleteScans, status.Session.PopulationEligibleScans, status.Session.Coverage)

	if err := timeQueries(opts, "open receiver case"); err != nil {
		return err
	}
	if !opts.seal {
		return nil
	}
	sealStarted := time.Now()
	if err := seal(opts); err != nil {
		return err
	}
	fmt.Printf("  sealed    in %s\n", time.Since(sealStarted).Round(time.Millisecond))
	return timeQueries(opts, "sealed case")
}

// sendPopulation sends one scan per host and returns the bytes sent.
func sendPopulation(opts options) (int64, error) {
	var sent atomic.Int64
	hosts := make(chan int)
	failures := make(chan error, opts.senders)
	var senders sync.WaitGroup
	for range opts.senders {
		senders.Add(1)
		go func() {
			defer senders.Done()
			for host := range hosts {
				written, err := sendScan(opts, host)
				sent.Add(written)
				if err != nil {
					select {
					case failures <- fmt.Errorf("host %d: %w", host, err):
					default:
					}
					return
				}
			}
		}()
	}
	var failure error
dispatch:
	for host := range opts.hosts {
		select {
		case hosts <- host:
		case failure = <-failures:
			break dispatch
		}
	}
	close(hosts)
	senders.Wait()
	if failure == nil {
		select {
		case failure = <-failures:
		default:
		}
	}
	return sent.Load(), failure
}

// sendScan sends the scan of one host over a connection of its own, as
// newline-delimited JSON, the way THOR sends it with JSON:TCP.
func sendScan(opts options, host int) (int64, error) {
	connection, err := net.DialTimeout("tcp", opts.ingest, 10*time.Second)
	if err != nil {
		return 0, err
	}
	defer connection.Close()
	writer := bufio.NewWriterSize(connection, 256<<10)
	var written int64
	scan := newScan(opts, host)
	started := time.Now()
	for sent := 0; ; sent++ {
		record, ok := scan.next()
		if !ok {
			break
		}
		count, err := writer.Write(record)
		written += int64(count)
		if err != nil {
			return written, err
		}
		if opts.rate > 0 {
			// A paced scan sends each record when it is due.
			if err := writer.Flush(); err != nil {
				return written, err
			}
			due := started.Add(time.Duration(float64(sent+1) / opts.rate * float64(time.Second)))
			time.Sleep(time.Until(due))
		}
	}
	if err := writer.Flush(); err != nil {
		return written, err
	}
	// The receiver reads slower than a local sender writes. Closing now would
	// leave records in the socket buffers of a connection that nobody holds,
	// which the operating system gives up after a while. End the stream and
	// wait until the receiver has read it all and closes its side.
	if tcp, ok := connection.(*net.TCPConn); ok {
		if err := tcp.CloseWrite(); err != nil {
			return written, err
		}
		_ = connection.SetReadDeadline(time.Now().Add(30 * time.Minute))
		if _, err := io.Copy(io.Discard, connection); err != nil {
			return written, fmt.Errorf("wait for the receiver to read the scan: %w", err)
		}
	}
	return written, nil
}

// scan generates the records of one host's scan: startup messages, messages
// and findings in the configured share, and the report with the totals that
// the receiver compares with what it received.
type scan struct {
	hostname, scanID string
	records          int
	findings         float64
	random           *rand.Rand
	index            int
	now              time.Time
	levels           map[string]int
	infos            int
	buffer           bytes.Buffer
}

func newScan(opts options, host int) *scan {
	return &scan{
		hostname: fmt.Sprintf("%s-host-%05d", opts.prefix, host),
		scanID:   fmt.Sprintf("S-%s%05d", opts.prefix, host),
		records:  opts.records, findings: opts.findings,
		random: rand.New(rand.NewPCG(uint64(host), 0x7468_6f72)),
		now:    time.Now().UTC(), levels: map[string]int{},
	}
}

const reportRecords = 3

func (s *scan) next() ([]byte, bool) {
	if s.index >= s.records {
		return nil, false
	}
	defer func() { s.index++ }()
	s.buffer.Reset()
	meta := func(level, module string) string {
		return fmt.Sprintf(`{"time":%q,"level":%q,"module":%q,"scan_id":%q,"hostname":%q}`,
			s.now.Add(time.Duration(s.index)*time.Millisecond).Format(time.RFC3339Nano), level, module, s.scanID, s.hostname)
	}
	body := s.records - reportRecords
	switch {
	case s.index == body:
		fmt.Fprintf(&s.buffer, `{"type":"THOR message","meta":%s,"message":"Assessments","fields":{"assessments":{"alerts":%d,"warnings":%d,"notices":%d,"infos":0}},"log_version":"v3.0.0"}`,
			meta("Info", "Report"), s.levels["Alert"], s.levels["Warning"], s.levels["Notice"])
	case s.index == body+1:
		fmt.Fprintf(&s.buffer, `{"type":"THOR message","meta":%s,"message":"Messages","fields":{"messages":{"errors":0,"warnings":0,"notices":0,"infos":%d}},"log_version":"v3.0.0"}`,
			meta("Info", "Report"), s.infos)
	case s.index == body+2:
		fmt.Fprintf(&s.buffer, `{"type":"THOR message","meta":%s,"message":"Thor Scan finished","fields":{"end_time":%q},"log_version":"v3.0.0"}`,
			meta("Info", "Report"), s.now.Add(time.Duration(s.index)*time.Millisecond).Format(time.RFC3339Nano))
	case s.index < 3:
		s.infos++
		fmt.Fprintf(&s.buffer, `{"type":"THOR message","meta":%s,"message":%q,"fields":{},"log_version":"v3.0.0"}`,
			meta("Info", "Startup"), []string{"Thor Version: 11.0.0", "Run on system: " + s.hostname, "Signature Database: 2026/11/01"}[s.index])
	case s.random.Float64() < s.findings:
		s.writeFinding(meta)
	default:
		s.infos++
		fmt.Fprintf(&s.buffer, `{"type":"THOR message","meta":%s,"message":"Scanning path C:\\Windows\\System32\\drivers\\etc\\module-%04d with the default set of signatures and all enabled modules","fields":{"path":"C:\\Windows\\System32\\drivers\\etc\\module-%04d","elapsed_ms":%d,"files":%d},"log_version":"v3.0.0"}`,
			meta("Info", "Filescan"), s.index, s.index, s.random.IntN(9000), s.random.IntN(5000))
	}
	s.buffer.WriteByte('\n')
	return s.buffer.Bytes(), true
}

var (
	findingLevels = []string{"Notice", "Notice", "Notice", "Warning", "Warning", "Alert"}
	levelScores   = map[string]int{"Notice": 45, "Warning": 70, "Alert": 90}
	// A few paths are on every host, most on one: population analysis has
	// both common and rare entities to tell apart.
	commonPaths = []string{`C:\Windows\Temp\update-helper.exe`, `C:\ProgramData\agent\sync.dll`, `C:\Users\Public\tools\psexec.exe`}
)

func (s *scan) writeFinding(meta func(level, module string) string) {
	level := findingLevels[s.random.IntN(len(findingLevels))]
	s.levels[level]++
	path := fmt.Sprintf(`C:\Users\user%02d\AppData\Local\Temp\%s-%06d.exe`, s.random.IntN(40), s.hostname, s.index)
	if s.random.IntN(10) == 0 {
		path = commonPaths[s.random.IntN(len(commonPaths))]
	}
	modified := s.now.Add(-time.Duration(s.random.Int64N(int64(90 * 24 * time.Hour))))
	hash := fmt.Sprintf("%016x%016x", s.random.Uint64(), s.random.Uint64())
	score := levelScores[level] + s.random.IntN(10)
	fmt.Fprintf(&s.buffer, `{"type":"THOR finding","meta":%s,"message":"Suspicious file found","subject":{"type":"file","path":%q,"exists":"yes","extension":".exe","magic_header":"EXE","hashes":{"md5":%q,"sha1":"%s00000000","sha256":"%s%s"},"first_bytes":{"hex":"4d5a90000300000004000000ffff00008b000000","ascii":"MZ"},"file_times":{"modified":%q,"accessed":%q,"created":%q},"size":%d,"permissions":{"type":"Windows permissions","owner":"BUILTIN\\Administrators","acl":[{"group":"BUILTIN\\Administrators","access":"F"}]}},"score":%d,"reasons":[{"type":"reason","summary":"YARA rule SUSP_Load_Test_Rule_%02d / Detects a file that the load test generated","signature":{"score":%d,"reference":["https://example.org/load-test"],"origin":"internal","kind":"YARA Rule","date":"2026-01-23","rule_name":"SUSP_Load_Test_Rule_%02d","description":"Detects a file that the load test generated for a receiver population","author":"THOR Lens load test","tags":["SUSP","T1036"]},"matched":[{"data":{"data":"load-test-marker","encoding":"plain"},"context":{"data":"....load-test-marker....","encoding":"plain"},"offset":%d}]}],"reason_count":1,"context":null,"log_version":"v3.0.0"}`,
		meta(level, "Filescan"), path, hash, hash, hash, hash,
		modified.Format(time.RFC3339Nano), modified.Add(time.Hour).Format(time.RFC3339Nano), modified.Add(-24*time.Hour).Format(time.RFC3339Nano),
		1000+s.random.IntN(5_000_000), score, s.random.IntN(40), score, s.random.IntN(40), s.random.IntN(100000))
}

type receiverState struct {
	Session struct {
		Records                 int64  `json:"records"`
		Rejected                int64  `json:"rejected"`
		MaterializedRecords     int64  `json:"materialized_records"`
		ProjectionStatus        string `json:"projection_status"`
		ProjectionError         string `json:"projection_error"`
		IdentifiedScans         int    `json:"identified_scans"`
		ReportedCompleteScans   int    `json:"reported_complete_scans"`
		PopulationEligibleScans int    `json:"population_eligible_scans"`
		Coverage                string `json:"coverage"`
		Lifecycle               string `json:"lifecycle"`
	} `json:"session"`
}

func request(opts options, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(method, strings.TrimRight(opts.lens, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if opts.token != "" {
		req.Header.Set("Authorization", "Bearer "+opts.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-THOR-Lens-Request", "1")
	}
	return http.DefaultClient.Do(req)
}

func receiverStatus(opts options) (receiverState, error) {
	var state receiverState
	response, err := request(opts, http.MethodGet, "/api/ingest", nil)
	if err != nil {
		return state, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return state, fmt.Errorf("GET /api/ingest answered %s", response.Status)
	}
	return state, json.NewDecoder(response.Body).Decode(&state)
}

// waitUntilQueryable waits until the receiver holds want records and all of
// them are in the queryable case. It also returns when the receiver first
// counted all of them.
func waitUntilQueryable(opts options, want int64) (receiverState, time.Time, error) {
	deadline := time.Now().Add(60 * time.Minute)
	var received time.Time
	for {
		state, err := receiverStatus(opts)
		if err != nil {
			return state, received, err
		}
		if state.Session.ProjectionError != "" {
			return state, received, fmt.Errorf("the receiver could not make records queryable: %s", state.Session.ProjectionError)
		}
		if state.Session.Records+state.Session.Rejected >= want {
			if received.IsZero() {
				received = time.Now()
			}
			if state.Session.MaterializedRecords >= state.Session.Records {
				return state, received, nil
			}
		}
		if time.Now().After(deadline) {
			return state, received, fmt.Errorf("after 60 minutes the receiver has %d of %d records and %d are queryable",
				state.Session.Records, want, state.Session.MaterializedRecords)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func seal(opts options) error {
	response, err := request(opts, http.MethodPost, "/api/ingest/finalize", []byte(`{"allow_partial":false}`))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		var problem struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(response.Body).Decode(&problem)
		return fmt.Errorf("seal answered %s: %s", response.Status, problem.Error)
	}
	deadline := time.Now().Add(30 * time.Minute)
	for {
		state, err := receiverStatus(opts)
		if err != nil {
			return err
		}
		if state.Session.Lifecycle == "published" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the case is not sealed after 30 minutes (lifecycle %s)", state.Session.Lifecycle)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// timeQueries times the MCP calls an agent starts an investigation with.
func timeQueries(opts options, label string) error {
	client := mcpclient.NewClient(strings.TrimRight(opts.lens, "/") + "/mcp")
	client.SetAuthToken(opts.token)
	host := fmt.Sprintf("%s-host-%05d", opts.prefix, opts.hosts/2)
	calls := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"get_case_info", "get_case_info", nil},
		{"list_scans (first page)", "list_scans", map[string]any{"limit": 100}},
		{"get_hostname_counts", "get_hostname_counts", nil},
		{"get_object_type_counts", "get_object_type_counts", nil},
		{"get_high_score_events (100)", "get_high_score_events", map[string]any{"limit": 100}},
		{"search_events: one host, score >= 80", "search_events", map[string]any{"hostname": host, "min_score": 80, "limit": 100}},
		{"search_events: text, a common path", "search_events", map[string]any{"query": "psexec.exe", "limit": 100}},
		{"search_events: text, one rare file", "search_events", map[string]any{"query": host + "-000", "limit": 100}},
		{"get_time_buckets (month)", "get_time_buckets", map[string]any{"bucket": "month"}},
		{"get_top_entities (score >= 60)", "get_top_entities", map[string]any{"min_score": 60, "limit": 50}},
	}
	fmt.Printf("  MCP calls on the %s, median of %d:\n", label, opts.repeat)
	for _, call := range calls {
		var durations []time.Duration
		for range opts.repeat {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			started := time.Now()
			_, err := client.CallTool(ctx, call.tool, call.args)
			cancel()
			if err != nil {
				return fmt.Errorf("%s: %w", call.name, err)
			}
			durations = append(durations, time.Since(started))
		}
		slices.Sort(durations)
		fmt.Printf("    %-40s %8.0f ms   (max %.0f ms)\n", call.name,
			float64(durations[len(durations)/2].Microseconds())/1000, float64(durations[len(durations)-1].Microseconds())/1000)
	}
	return nil
}

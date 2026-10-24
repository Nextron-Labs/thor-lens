package importer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// The import benchmarks run Run end to end (read, parse, write Parquet, write
// meta.json) over a generated THOR v3 audit trail and a generated THOR v3 JSON
// log at 1, 2, 4 and 8 workers. The inputs mimic the record mix and line sizes
// of real scans: audit trails are mostly file records of about 1.2 KB, JSON
// logs mostly assessments of 2 to 4 KB with subjects, reasons and context.
// Besides the time of the whole import they report pipeline-s/op, the
// processing phase alone: reading, parsing and collecting the lines, without
// the Parquet flush at the end and the publication of the case.
//
//	go test -run '^$' -bench 'BenchmarkImport' -benchtime 5x ./internal/importer/
const (
	benchmarkAuditRecords    = 40000
	benchmarkStandardRecords = 15000
)

func BenchmarkImportAudit(b *testing.B) {
	benchmarkImport(b, "audit.jsonl", benchmarkAuditTrailLines(benchmarkAuditRecords))
}

func BenchmarkImportStandard(b *testing.B) {
	benchmarkImport(b, "thor.jsonl", benchmarkThorLogLines(benchmarkStandardRecords))
}

func benchmarkImport(b *testing.B, name string, lines []string) {
	previous := log.Logger
	log.Logger = zerolog.Nop()
	b.Cleanup(func() { log.Logger = previous })

	path := filepath.Join(b.TempDir(), name)
	size := writeBenchmarkInput(b, path, lines)
	for _, workers := range []int{1, 2, 4, 8} {
		b.Run("workers="+strconv.Itoa(workers), func(b *testing.B) {
			b.SetBytes(size)
			b.ReportAllocs()
			parent := b.TempDir()
			var pipeline time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var processing, finalizing time.Time
				caseDir := filepath.Join(parent, "case-"+strconv.Itoa(i))
				if _, err := Run(Config{
					LogPaths: []string{path}, CaseName: "bench", CaseDir: caseDir,
					EventsDir: filepath.Join(caseDir, "events"), Workers: workers,
					Progress: func(progress Progress) {
						if progress.Phase == ProgressPhaseProcessing && processing.IsZero() {
							processing = time.Now()
						}
						if progress.Phase == ProgressPhaseFinalizing && finalizing.IsZero() {
							finalizing = time.Now()
						}
					},
				}); err != nil {
					b.Fatal(err)
				}
				pipeline += finalizing.Sub(processing)
			}
			b.ReportMetric(float64(len(lines))*float64(b.N)/b.Elapsed().Seconds(), "lines/s")
			b.ReportMetric(pipeline.Seconds()/float64(b.N), "pipeline-s/op")
		})
	}
}

func writeBenchmarkInput(b *testing.B, path string, lines []string) int64 {
	b.Helper()
	file, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	writer := bufio.NewWriter(file)
	var size int64
	for _, line := range lines {
		n, _ := writer.WriteString(line + "\n")
		size += int64(n)
	}
	if err := writer.Flush(); err != nil {
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	return size
}

// benchmarkHex returns n deterministic hex digits for record i.
func benchmarkHex(salt string, i, n int) string {
	sum := sha256.Sum256([]byte(salt + strconv.Itoa(i)))
	digits := hex.EncodeToString(sum[:])
	for len(digits) < n {
		digits += digits
	}
	return digits[:n]
}

// benchmarkTime returns a deterministic RFC 3339 time with a 100 ns fraction
// for record i, spread over about two years.
func benchmarkTime(i, salt int) string {
	base := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	offset := time.Duration((i*7919+salt*104729)%(730*24*3600)) * time.Second
	return base.Add(offset + time.Duration(i%10000000)*100).Format(time.RFC3339Nano)
}

const (
	benchmarkHost   = "BENCH-HOST"
	benchmarkScanID = "S-benchmark"
)

// benchmarkFileObject is a v3 file object as THOR writes it for Windows.
func benchmarkFileObject(i int, path string) string {
	return fmt.Sprintf(`{"type":"file","path":%q,"exists":"yes","extension":".dll","magic_header":"EXE",`+
		`"hashes":{"md5":"%s","sha1":"%s","sha256":"%s"},"first_bytes":{"hex":"4d5a90000300000004000000ffff0000b8000000","ascii":"MZ\u003e"},`+
		`"file_times":{"modified":"%s","accessed":"%s","created":"%s"},"size":%d,`+
		`"permissions":{"type":"Windows permissions","owner":"NT SERVICE\\TrustedInstaller","acl":[{"group":"NT AUTHORITY\\SYSTEM","access":"R"},{"group":"BUILTIN\\Users","access":"R"},{"group":"BUILTIN\\Administrators","access":"F"}]},`+
		`"pe_info":{"company":"Microsoft Corporation","description":"Library %d","legal_copyright":"\u00a9 Microsoft Corporation. All rights reserved.","product":"Microsoft\u00ae Windows\u00ae Operating System","original_name":"lib%d.dll","signed":true,"imphash":"%s","creation_timestamp":"%s"}}`,
		path, benchmarkHex("md5", i, 32), benchmarkHex("sha1", i, 40), benchmarkHex("sha256", i, 64),
		benchmarkTime(i, 1), benchmarkTime(i, 2), benchmarkTime(i, 3), 4096+i%900000,
		i, i, benchmarkHex("imp", i, 32), benchmarkTime(i, 4))
}

const benchmarkReasons = `[{"type":"reason","summary":"Filename IOC \\\\tool\\.exe$","signature":{"score":60,"reference":["https://attack.mitre.org/techniques/T1219/"],"origin":"internal","kind":"Filename IOC","date":"2024-03-11","tags":["rmm","pua"],"rule_name":"Detects possibly unwanted remote management software","id":"4f214602-c6e2-4afc-a266-5f45f83390dd"},"matched":[{"data":{"data":"\\tool.exe","encoding":"plain"},"offset":30,"field":"/path"}]}]`

// benchmarkAuditTrailLines returns a THOR v3 audit trail: the startup and Init
// messages, records (nine in ten of them files, one in fifty with reasons)
// and the closing report.
func benchmarkAuditTrailLines(records int) []string {
	message := func(module, text, fields string) string {
		return fmt.Sprintf(`{"type":"THOR audit message","time":"2026-10-04T08:43:49.88458813Z","level":"Info","module":%q,"message":%q,"fields":%s,"log_version":"v3.0.0"}`,
			module, text, fields)
	}
	lines := []string{
		message("Startup", "Thor Version: 11.0.0", `{}`),
		message("Init", "System Information", `{"object":{"type":"system information","hostname":"`+benchmarkHost+`","platform":{"type":"Windows platform information","name":"Windows Server 2025","installed_on":"2026-04-27T14:53:30Z"},"cpu_count":2}}`),
		message("Init", "Scan Information", `{"object":{"type":"THOR invocation information","scan_id":"`+benchmarkScanID+`","versions":{"thor":"11.0.0"},"arguments":["--audit-trail"]}}`),
	}
	for i := 0; i < records; i++ {
		id := fmt.Sprintf("%s-%04d-4%03d-8%03d-%s", benchmarkHex("id", i, 8), i%10000, i%1000, i%1000, benchmarkHex("node", i, 12))
		reasons := "null"
		if i%50 == 0 {
			reasons = benchmarkReasons
		}
		var object, timestamps, references string
		switch {
		case i%10 < 9:
			path := fmt.Sprintf(`C:\Windows\System32\drivers\%d\lib%d.dll`, i%97, i)
			object = benchmarkFileObject(i, path)
			timestamps = fmt.Sprintf(`{"ACCESSED":"%s","CREATED":"%s","MODIFIED":"%s"}`, benchmarkTime(i, 2), benchmarkTime(i, 3), benchmarkTime(i, 1))
			references = fmt.Sprintf(`[{"target_id":"%s","relation":"child of"}]`, benchmarkHex("parent", i/100, 36))
		case i%20 == 9:
			object = fmt.Sprintf(`{"type":"environment variable","variable":"VAR_%d","value":"value %d"}`, i, i)
			timestamps = fmt.Sprintf(`{"OBSERVED":"%s"}`, benchmarkTime(i, 5))
			references = "null"
		default:
			object = fmt.Sprintf(`{"type":"log line","line_index":%d,"line":"2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization %d."}`, i, i)
			timestamps = fmt.Sprintf(`{"OBSERVED":"%s"}`, benchmarkTime(i, 6))
			references = `[{"target_id":"File:C:\\Windows\\Logs\\CBS\\CBS.log","relation_name":"origin"}]`
		}
		lines = append(lines, fmt.Sprintf(`{"type":"THOR audit record","id":%q,"object":%s,"timestamps":%s,"reasons":%s,"references":%s,"log_version":"v3.0.0"}`,
			id, object, timestamps, reasons, references))
	}
	return append(lines,
		message("Report", "Assessments", `{"assessments":{"warnings":1}}`),
		message("Report", "Messages", `{"messages":{"infos":3}}`),
		message("Report", "Thor Scan finished", `{"end_time":"2026-10-04T12:00:00Z"}`),
	)
}

// benchmarkThorLogLines returns a THOR v3 JSON log: the startup and Init
// messages, a mix of assessments (shim cache entries with their origin
// registry value, files, log lines with their origin file, processes, event
// log entries) and messages, and the closing report.
func benchmarkThorLogLines(records int) []string {
	meta := func(i int, level, module string) string {
		return fmt.Sprintf(`{"time":"%s","level":%q,"module":%q,"scan_id":"%s","hostname":"%s"}`,
			benchmarkTime(i, 9), level, module, benchmarkScanID, benchmarkHost)
	}
	message := func(i int, module, text, fields string) string {
		return fmt.Sprintf(`{"type":"THOR message","meta":%s,"message":%q,"fields":%s,"log_version":"v3.0.0"}`,
			meta(i, "Info", module), text, fields)
	}
	assessmentLevels := map[string]int{}
	assessment := func(i int, level, module, text string, score int, subject, reasons, context string) string {
		assessmentLevels[level]++
		reasonCount := 0
		if reasons != "null" {
			reasonCount = 1
		}
		return fmt.Sprintf(`{"type":"THOR assessment","meta":%s,"message":%q,"score":%d,"subject":%s,"reasons":%s,"reason_count":%d,"context":%s,"log_version":"v3.0.0"}`,
			meta(i, level, module), text, score, subject, reasons, reasonCount, context)
	}
	lines := []string{
		message(0, "Startup", "Thor Version: 11.0.0", `{}`),
		message(0, "Init", "System Information", `{"object":{"type":"system information","hostname":"`+benchmarkHost+`","platform":{"type":"Windows platform information","name":"Windows Server 2025","installed_on":"2026-04-27T14:53:30Z"},"cpu_count":2}}`),
		message(0, "Init", "Scan Information", `{"object":{"type":"THOR invocation information","scan_id":"`+benchmarkScanID+`","versions":{"thor":"11.0.0"},"arguments":null}}`),
	}
	messages := len(lines)
	for i := 0; i < records; i++ {
		reasons, score, level := "null", 0, "Info"
		if i%5 == 0 {
			reasons, score, level = benchmarkReasons, 60, "Warning"
		}
		path := fmt.Sprintf(`C:\Users\user%d\AppData\Local\Temp\tool%d.exe`, i%13, i)
		var line string
		switch i % 20 {
		case 0, 1, 2, 3, 4, 5, 6:
			subject := fmt.Sprintf(`{"type":"shim cache entry","timestamp":"%s","exec_flag":false,"path":%q}`, benchmarkTime(i, 1), path)
			context := fmt.Sprintf(`[{"object":{"type":"registry value","key":"SYSTEM\\ControlSet001\\Control\\Session Manager\\AppCompatCache\\AppCompatCache","modified":"%s","value":"%s","size":213438},`+
				`"relations":[{"relation_type":"derived from","relation_name":"origin","unique":true},{"relation_type":"derived from","relation_name":"parent","unique":true}]},`+
				`{"object":{"type":"file","path":%q,"exists":"no","extension":".exe"},"relations":[{"relation_type":"relates to","relation_name":"file","unique":false}]}]`,
				benchmarkTime(i/1000, 2), benchmarkHex("cache", i/1000, 1500), path)
			line = assessment(i, level, "SHIMCache", "shim cache entry found", score, subject, reasons, context)
		case 7, 8, 9, 10:
			line = assessment(i, level, "Filescan", "File found", score, benchmarkFileObject(i, path), reasons, "null")
		case 11, 12, 13:
			subject := fmt.Sprintf(`{"type":"log line","line_index":%d,"line":"   info 2026-04-28 19:11:05.%03d       gsvc   1256   1548   20           anynet.relay_connector - Connecting to relay %d"}`, i, i%1000, i)
			context := fmt.Sprintf(`[{"object":%s,"relations":[{"relation_type":"derived from","relation_name":"origin","unique":true},{"relation_type":"derived from","relation_name":"parent","unique":true}]}]`,
				benchmarkFileObject(i/500, `C:\ProgramData\AnyDesk\ad_svc.trace`))
			line = assessment(i, level, "LogScan", "Noteworthy log line found", score, subject, reasons, context)
		case 14:
			subject := fmt.Sprintf(`{"type":"process","pid":%d,"name":"tool%d.exe","command":"%s --run","owner":"NT AUTHORITY\\SYSTEM","image":%s,"parent_info":{"pid":4,"exe":"","command":""},"tree":["(PID 4)",%q],"created":"%s","session":"Services","listen_ports":null,"connections":[],"handles":[],"threads":null}`,
				1000+i, i, `C:\\Temp\\tool.exe`, benchmarkFileObject(i, path), path, benchmarkTime(i, 7))
			line = assessment(i, level, "ProcessCheck", "process found", score, subject, reasons, "null")
		case 15:
			subject := fmt.Sprintf(`{"type":"eventlog entry","entry":{"EventID":"28115","Provider_Name":"Microsoft-Windows-Shell-Core","Level":"4","TimeCreated_SystemTime":"%s","EventRecordID":"%d","Channel":"Microsoft-Windows-Shell-Core/Operational","Computer":"%s","Name":"Viewer %d","AppID":%q}}`,
				benchmarkTime(i, 8), i, benchmarkHost, i, path)
			line = assessment(i, level, "Eventlog", "Suspicious eventlog entry found", score, subject, reasons, "null")
		default:
			line = message(i, "RegistryChecks", "Registry key checked", fmt.Sprintf(`{"key":"HKLM\\SOFTWARE\\Vendor\\Key%d","values":%d}`, i, i%50))
			messages++
		}
		lines = append(lines, line)
	}
	return append(lines,
		message(records, "Report", "Assessments", fmt.Sprintf(`{"assessments":{"warnings":%d,"infos":%d}}`,
			assessmentLevels["Warning"], assessmentLevels["Info"])),
		message(records, "Report", "Messages", fmt.Sprintf(`{"messages":{"infos":%d}}`, messages)),
		message(records, "Report", "Thor Scan finished", `{"end_time":"2026-10-04T12:00:00Z"}`),
	)
}

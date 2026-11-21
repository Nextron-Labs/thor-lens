package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/spf13/cobra"
)

var (
	exportLogsCase      string
	exportLogsOut       string
	exportLogsDataDir   string
	exportLogsCasesDir  string
	exportLogsHosts     []string
	exportLogsOverwrite bool
)

var exportLogsCmd = &cobra.Command{
	Use:   "export-logs",
	Short: "Write the THOR logs a case was received as to a folder",
	Long: `Export-logs copies the THOR logs of a case that the network receiver
received to a folder: one JSON Lines file per scan, named
<host>_<scan ID>.jsonl. Each line is one record as THOR sent it, without the
transport framing, a Syslog prefix or insignificant space, so the files can be
read by other tools, or imported again with thorlens import.

It reads the receive session of the case below the cases directory, takes no
lock and changes nothing there. It works while the service receives into the
case, and then copies each log up to the last record the receiver committed;
and it works after the case was sealed. A scan that was deleted has no log.
A case that was imported from files has no receive session: its logs are the
files it was imported from.

--data-dir and --cases-dir name the cases as they do for serve, and are read
from THORLENS_DATA_DIR and THORLENS_CASES_DIR too. A file that exists in the
folder is refused unless --overwrite is given; nothing is written then.`,
	Example: `  thorlens export-logs --case live-thor-network-2026-11-20 --out ./thor-logs
  thorlens export-logs --case incident-42 --out ./thor-logs --host SRV-DC01 --host SRV-FS02
  thorlens export-logs --case incident-42 --out ./thor-logs --data-dir /srv/thorlens
  docker exec thor-lens thorlens export-logs --case incident-42 --out /data/export`,
	Args: noArguments("export-logs takes its case with --case and its folder with --out"),
	RunE: runExportLogs,
}

func init() {
	flags := exportLogsCmd.Flags()
	flags.StringVarP(&exportLogsCase, "case", "c", "", "Name of the received case (required)")
	flags.StringVarP(&exportLogsOut, "out", "o", "", "Folder to write the logs to; it is created when it is missing (required)")
	flags.StringVar(&exportLogsDataDir, "data-dir", "", "Data directory of the service (default: the working directory)")
	flags.StringVar(&exportLogsCasesDir, "cases-dir", "", "Directory containing the cases (default: <data-dir>/cases)")
	flags.StringArrayVar(&exportLogsHosts, "host", nil, "Export only the scans of this host; repeat --host for each host (default: all hosts)")
	flags.BoolVar(&exportLogsOverwrite, "overwrite", false, "Replace files of the same name in the folder")
	exportLogsCmd.MarkFlagRequired("case")
	exportLogsCmd.MarkFlagRequired("out")
}

func runExportLogs(cmd *cobra.Command, args []string) error {
	paths, err := server.ResolveRuntimePaths(server.Config{DataDir: exportLogsDataDir, CasesDir: exportLogsCasesDir})
	if err != nil {
		return &usageError{err: err}
	}
	logs, err := ingest.ReceivedLogs(paths.CasesDir, exportLogsCase)
	if errors.Is(err, ingest.ErrNoReceiveSession) {
		return fmt.Errorf("case %q in %s was not received over the network, so it has no received logs: "+
			"the logs of an imported case are the files it was imported from", exportLogsCase, paths.CasesDir)
	}
	if err != nil {
		return fmt.Errorf("read the receive session of case %q: %w", exportLogsCase, err)
	}
	if logs, err = selectLogHosts(logs, exportLogsHosts); err != nil {
		return err
	}
	if len(logs) == 0 {
		return fmt.Errorf("case %q has received no records yet", exportLogsCase)
	}
	if err := os.MkdirAll(exportLogsOut, 0o700); err != nil {
		return fmt.Errorf("create the folder: %w", err)
	}
	if !exportLogsOverwrite {
		for _, received := range logs {
			if _, err := os.Lstat(filepath.Join(exportLogsOut, received.FileName)); err == nil {
				return fmt.Errorf("%s already exists in %s; choose another folder or pass --overwrite",
					received.FileName, exportLogsOut)
			}
		}
	}

	stdout := cmd.OutOrStdout()
	var files int
	var records, size int64
	for _, received := range logs {
		err := exportLog(received, filepath.Join(exportLogsOut, received.FileName))
		if errors.Is(err, os.ErrNotExist) {
			// The scan was deleted after the session was listed.
			fmt.Fprintf(stdout, "  %s  skipped: the scan was deleted meanwhile\n", received.FileName)
			continue
		}
		if err != nil {
			return fmt.Errorf("export %s: %w", received.FileName, err)
		}
		files++
		records += received.Records
		size += received.Bytes
		fmt.Fprintf(stdout, "  %s  %d records, %s\n", received.FileName, received.Records, formatByteSize(received.Bytes))
	}
	fmt.Fprintf(stdout, "Exported %d %s with %d records (%s) of case %s to %s\n",
		files, plural(files, "log", "logs"), records, formatByteSize(size), exportLogsCase, exportLogsOut)
	return nil
}

// selectLogHosts returns the logs of the hosts that names lists, compared
// without case, or all logs when it lists none. A name without a log is an
// error that lists the hosts of the case.
func selectLogHosts(logs []ingest.ReceivedLog, names []string) ([]ingest.ReceivedLog, error) {
	if len(names) == 0 {
		return logs, nil
	}
	var selected []ingest.ReceivedLog
	for _, name := range names {
		found := false
		for _, received := range logs {
			if strings.EqualFold(received.Hostname, strings.TrimSpace(name)) {
				selected = append(selected, received)
				found = true
			}
		}
		if !found {
			var hosts []string
			for _, received := range logs {
				if received.Hostname != "" && (len(hosts) == 0 || hosts[len(hosts)-1] != received.Hostname) {
					hosts = append(hosts, received.Hostname)
				}
			}
			return nil, usageErrorf("--host %q: the case has no scan of this host; its hosts are %s", name, strings.Join(hosts, ", "))
		}
	}
	return selected, nil
}

// exportLog writes the committed records of received to target, which is
// complete once it has its name: the records go to a temporary file first.
func exportLog(received ingest.ReceivedLog, target string) (err error) {
	reader, err := received.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	// CreateTemp makes the file readable by its owner only: it is evidence.
	temporary, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*.part")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = temporary.Close()
			_ = os.Remove(temporary.Name())
		}
	}()
	if _, err = io.Copy(temporary, reader); err != nil {
		return err
	}
	if err = temporary.Sync(); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), target)
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// formatByteSize prints a size in the binary units the web interface uses.
func formatByteSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	value, suffix := float64(size), "B"
	for _, next := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value, suffix = value/unit, next
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

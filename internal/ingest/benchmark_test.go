package ingest

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// BenchmarkReceiverRealTwoHost exercises the actual TCP newline-framed path
// with two optional local THOR 11 fixtures. It intentionally includes durable
// group checkpoints and the forced finalization checkpoint.
func BenchmarkReceiverRealTwoHost(b *testing.B) {
	paths := []string{
		filepath.Join("..", "..", "testdata", "standard-log", "EC2AMAZ-DD5CKLJ_thor_2026-08-22_1041.jsonl"),
		filepath.Join("..", "..", "testdata", "standard-log", "EC2AMAZ-KD902D7_thor_2026-08-22_1133.jsonl"),
	}
	var totalBytes int64
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				b.Skipf("optional benchmark fixture is not available: %s", path)
			}
			b.Fatal(err)
		}
		totalBytes += info.Size()
	}
	b.SetBytes(totalBytes)
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		receiver, err := Open(Config{
			CasesDir: b.TempDir(), CaseName: fmt.Sprintf("real-two-host-%d", iteration), ListenAddress: "127.0.0.1:0",
			Finalize: func(context.Context, FinalizeRequest) error { return nil },
		})
		if err != nil {
			b.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		serveDone := make(chan error, 1)
		go func() { serveDone <- receiver.Serve(ctx) }()

		errorsFromSenders := make(chan error, len(paths))
		var senders sync.WaitGroup
		for _, path := range paths {
			path := path
			senders.Add(1)
			go func() {
				defer senders.Done()
				connection, err := net.DialTimeout("tcp", receiver.Snapshot().ListenAddress, time.Second)
				if err != nil {
					errorsFromSenders <- err
					return
				}
				defer connection.Close()
				input, err := os.Open(path)
				if err != nil {
					errorsFromSenders <- err
					return
				}
				defer input.Close()
				writer := bufio.NewWriterSize(connection, 256<<10)
				if _, err := writer.ReadFrom(input); err != nil {
					errorsFromSenders <- err
					return
				}
				if err := writer.Flush(); err != nil {
					errorsFromSenders <- err
				}
			}()
		}
		senders.Wait()
		close(errorsFromSenders)
		for err := range errorsFromSenders {
			if err != nil {
				b.Fatal(err)
			}
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			snapshot := receiver.Snapshot()
			if snapshot.Records == 11315 && snapshot.ActiveConnections == 0 {
				break
			}
			if time.Now().After(deadline) {
				b.Fatalf("receiver stalled at records=%d active=%d rejected=%d", snapshot.Records, snapshot.ActiveConnections, snapshot.Rejected)
			}
			time.Sleep(time.Millisecond)
		}
		if err := receiver.Finalize(context.Background(), true); err != nil {
			b.Fatal(err)
		}
		cancel()
		if err := receiver.Close(); err != nil {
			b.Fatal(err)
		}
		if err := <-serveDone; err != nil {
			b.Fatal(err)
		}
	}
}

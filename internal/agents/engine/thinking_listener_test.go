package engine

import (
	"testing"
	"time"
)

func TestThinkingLogUnsubscribeNeverBreaksConcurrentProducer(t *testing.T) {
	thinking := NewThinkingLog(false)
	stopProducing := make(chan struct{})
	producerDone := make(chan any, 1)
	go func() {
		defer func() { producerDone <- recover() }()
		for {
			select {
			case <-stopProducing:
				return
			default:
				thinking.Add(PhaseQuerying, "entry", "details")
			}
		}
	}()

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		id, _ := thinking.Subscribe()
		thinking.Unsubscribe(id)
		select {
		case r := <-producerDone:
			t.Fatalf("producer panicked while a listener unsubscribed: %v", r)
		default:
		}
	}
	close(stopProducing)
	if r := <-producerDone; r != nil {
		t.Fatalf("producer panicked while a listener unsubscribed: %v", r)
	}
}

func TestThinkingLogDeliversToSubscribersUntilUnsubscribe(t *testing.T) {
	thinking := NewThinkingLog(false)
	id, entries := thinking.Subscribe()

	thinking.Add(PhasePlanning, "first", "")
	select {
	case entry := <-entries:
		if entry.Summary != "first" || entry.Phase != PhasePlanning {
			t.Fatalf("delivered entry = %+v, want the planning entry \"first\"", entry)
		}
	default:
		t.Fatal("Add() returned without delivering the entry to the subscriber")
	}

	thinking.Unsubscribe(id)
	if _, open := <-entries; open {
		t.Fatal("Unsubscribe() left the listener channel open")
	}
	thinking.Add(PhasePlanning, "after unsubscribe", "") // must not send on the closed channel
}

func TestThinkingLogNumbersEntriesAcrossTrimAndSkippedListeners(t *testing.T) {
	thinking := NewThinkingLog(false)
	_, entries := thinking.Subscribe()
	const produced = 2500
	for i := 0; i < produced; i++ {
		// A caller-supplied sequence is ignored; the log numbers entries itself.
		thinking.AddStructured(ThinkingEntry{Sequence: 7, Phase: PhaseQuerying, Summary: "entry"})
	}

	retained := thinking.GetAll()
	for index, entry := range retained {
		if want := int64(produced - len(retained) + index + 1); entry.Sequence != want {
			t.Fatalf("retained[%d].Sequence = %d, want %d (the window keeps the latest entries' own numbers)", index, entry.Sequence, want)
		}
	}
	// The listener that never read got the first buffer-full of entries and
	// was skipped for the rest; the numbers it received are 1..cap.
	for want := int64(1); want <= int64(cap(entries)); want++ {
		if got := (<-entries).Sequence; got != want {
			t.Fatalf("listener received sequence %d, want %d", got, want)
		}
	}
}

func TestThinkingLogSkipsListenersThatDoNotRead(t *testing.T) {
	// Entries are now delivered while the log lock is held, so a full listener
	// buffer must drop entries instead of blocking every producer.
	thinking := NewThinkingLog(false)
	_, entries := thinking.Subscribe()
	const produced = 2500

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < produced; i++ {
			thinking.Add(PhaseQuerying, "entry", "")
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a listener that never reads blocked the producer")
	}

	if got := len(entries); got != cap(entries) {
		t.Fatalf("buffered entries = %d, want a full buffer of %d", got, cap(entries))
	}
	if got := thinking.Count(); got != 1000 {
		t.Fatalf("retained entries = %d, want the log's 1000 entry cap", got)
	}
}

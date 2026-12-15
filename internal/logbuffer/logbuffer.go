package logbuffer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Event struct {
	Severity   string    `json:"severity"`
	EventType  string    `json:"event_type"`
	Message    string    `json:"message"`
	Details    string    `json:"details,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}

type Buffer struct {
	path string
	mu   sync.Mutex
}

const (
	maxEventMessageBytes = 1000
	maxEventDetailsBytes = 4000
)

func New(path string) *Buffer {
	return &Buffer{path: path}
}

func (b *Buffer) Add(event Event) error {
	if event.Severity == "" {
		event.Severity = "info"
	}
	if event.EventType == "" {
		event.EventType = "runtime"
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	// Runtime diagnostics must never become an unbounded local queue or turn
	// into a high-bandwidth channel.  Secrets are intentionally never recorded
	// by callers; these bounds are a second line of defence.
	event.Message = truncate(event.Message, maxEventMessageBytes)
	event.Details = truncate(event.Details, maxEventDetailsBytes)
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(b.path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(b.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(data, '\n'))
	return err
}

func (b *Buffer) Flush(ctx context.Context, max int, send func(context.Context, []Event) error) error {
	return b.FlushLimited(ctx, max, 256*1024, send)
}

// FlushLimited sends a bounded batch.  The cap applies to the JSONL source
// bytes and keeps periodic diagnostic uploads predictable on slow links.
func (b *Buffer) FlushLimited(ctx context.Context, max int, maxBytes int, send func(context.Context, []Event) error) error {
	if max < 1 {
		max = 100
	}
	if maxBytes < 1024 {
		maxBytes = 64 * 1024
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	file, err := os.Open(b.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var events []Event
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	usedBytes := 0
	for scanner.Scan() {
		if len(events) >= max || (len(events) > 0 && usedBytes+len(scanner.Bytes())+1 > maxBytes) {
			break
		}
		var event Event
		if json.Unmarshal(scanner.Bytes(), &event) == nil {
			events = append(events, event)
			usedBytes += len(scanner.Bytes()) + 1
		}
	}
	if err := scanner.Err(); err != nil {
		_ = file.Close()
		return err
	}
	// Windows does not allow a file to be renamed or removed while this
	// process still has a handle open.  Close it before compacting the queue.
	if err := file.Close(); err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	if len(events) > max {
		events = events[:max]
	}
	if err := send(ctx, events); err != nil {
		return err
	}

	remaining, err := readRemaining(b.path, len(events))
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return os.Remove(b.path)
	}
	tmp := b.path + ".tmp"
	if err := os.WriteFile(tmp, remaining, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, b.path)
}

// Pending returns an inexpensive bounded queue depth for status telemetry.
func (b *Buffer) Pending(limit int) int {
	if limit < 1 {
		limit = 10000
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	file, err := os.Open(b.path)
	if err != nil {
		return 0
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	count := 0
	for scanner.Scan() && count < limit {
		count++
	}
	return count
}

func truncate(value string, limit int) string {
	if limit < 1 || len(value) <= limit {
		return value
	}
	return value[:limit]
}

func readRemaining(path string, consumed int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	var remaining []byte
	index := 0
	for scanner.Scan() {
		if index >= consumed {
			remaining = append(remaining, scanner.Bytes()...)
			remaining = append(remaining, '\n')
		}
		index++
	}
	return remaining, scanner.Err()
}

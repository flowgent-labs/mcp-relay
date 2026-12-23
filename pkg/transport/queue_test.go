package transport

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTailerRestoresOffsetAndWaitsForNewline(t *testing.T) {
	dir := t.TempDir()
	data, offset := filepath.Join(dir, Requests), filepath.Join(dir, ReqOffset)
	tailer, err := NewTailer(data, offset)
	if err != nil {
		t.Fatal(err)
	}
	if lines, err := tailer.Poll(); err != nil || len(lines) != 0 {
		t.Fatalf("missing queue: %q, %v", lines, err)
	}
	single := []byte(` {"one":1} `)
	if err := AppendLine(data, single); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(data, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(`{"two":`); err != nil {
		t.Fatal(err)
	}
	if lines, err := tailer.Poll(); err != nil || !reflect.DeepEqual(lines, [][]byte{single}) {
		t.Fatalf("first poll: %q, %v", lines, err)
	}
	tailer, err = NewTailer(data, offset)
	if err != nil {
		t.Fatal(err)
	}
	if lines, err := tailer.Poll(); err != nil || len(lines) != 0 {
		t.Fatalf("restarted poll with partial line: %q, %v", lines, err)
	}
	if _, err := f.WriteString("2}\n"); err != nil {
		t.Fatal(err)
	}
	if err := AppendLine(data, []byte("{\n  \"three\": 3\n}")); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{[]byte(`{"two":2}`), []byte(`{"three":3}`)}
	if lines, err := tailer.Poll(); err != nil || !reflect.DeepEqual(lines, want) {
		t.Fatalf("completed poll: %q, %v", lines, err)
	}
}

func TestConsumeCommitsAfterHandlerAndRetriesCheckpoint(t *testing.T) {
	dir := t.TempDir()
	data, offset := filepath.Join(dir, Requests), filepath.Join(dir, ReqOffset)
	if err := AppendLine(data, []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := AppendLine(data, []byte("2")); err != nil {
		t.Fatal(err)
	}
	tailer, err := NewTailer(data, offset)
	if err != nil {
		t.Fatal(err)
	}
	errHandler := errors.New("handler failure")
	if err := tailer.Consume(func(line []byte) error {
		if string(line) == "2" {
			return errHandler
		}
		return nil
	}); !errors.Is(err, errHandler) {
		t.Fatalf("consume error = %v", err)
	}
	tailer, err = NewTailer(data, offset)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(offset); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(offset, 0700); err != nil {
		t.Fatal(err)
	}
	calls := 0
	handle := func(line []byte) error {
		calls++
		if string(line) != "2" {
			t.Errorf("unexpected replay of %s", line)
		}
		return nil
	}
	if err := tailer.Consume(handle); err == nil {
		t.Fatal("expected checkpoint error")
	}
	if err := os.Remove(offset); err != nil {
		t.Fatal(err)
	}
	if err := tailer.Consume(handle); err != nil || calls != 1 {
		t.Fatalf("checkpoint retry: calls=%d, err=%v", calls, err)
	}
}

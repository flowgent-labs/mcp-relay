package queue

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestQueueKeyPrecedence(t *testing.T) {
	for _, test := range []struct{ name, config, env, effective string }{
		{"empty", "", "", ""},
		{"config", "configured", "", "configured"},
		{"environment only", "", "override", "override"},
		{"environment overrides config", "configured", "override", "override"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(KeyEnv, test.env)
			root := t.TempDir()
			logs, err := Open(root, test.config)
			if err != nil {
				t.Fatal(err)
			}
			if err := logs.Requests.AppendLine([]byte("{}")); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(root, Requests))
			if err != nil {
				t.Fatal(err)
			}
			if encrypted := bytes.HasPrefix(raw, []byte(encryptedPrefix)); encrypted != (test.effective != "") {
				t.Fatal("unexpected queue format")
			}
			t.Setenv(KeyEnv, "")
			if _, err := Open(root, test.effective); err != nil {
				t.Fatalf("queue could not be reopened with the effective key: %v", err)
			}
		})
	}
}

func TestEncryptedQueueRoundTripAndResume(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	const key = "round-trip-test-key"
	logs, err := Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	for name, log := range map[string]Log{Requests: logs.Requests, Responses: logs.Responses} {
		t.Run(name, func(t *testing.T) {
			message := []byte(` { "jsonrpc":"2.0","id":"relay-test-sensitive-value" } `)
			tailer, err := log.NewTailer()
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := log.AppendLine(message); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(log.dataPath)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
			if len(lines) != 2 || !json.Valid(lines[0]) || !json.Valid(lines[1]) ||
				bytes.Equal(lines[0], lines[1]) || bytes.Contains(raw, []byte("relay-test-sensitive-value")) {
				t.Fatal("expected two distinct encrypted JSONL records")
			}
			messages, err := tailer.Poll()
			if err != nil || len(messages) != 2 || !bytes.Equal(messages[0], message) || !bytes.Equal(messages[1], message) {
				t.Fatalf("decrypt round trip failed: %v", err)
			}
			checkpoint, err := os.ReadFile(log.offsetFile)
			if err != nil || string(checkpoint) != strconv.Itoa(len(raw))+"\n" {
				t.Fatalf("checkpoint %q, error %v; expected offset %d", checkpoint, err, len(raw))
			}
			peer, err := Open(root, key)
			if err != nil {
				t.Fatal(err)
			}
			reader := peer.Requests
			if name == Responses {
				reader = peer.Responses
			}
			tailer, err = reader.NewTailer()
			if err != nil {
				t.Fatal(err)
			}
			if batch, err := tailer.Poll(); err != nil || len(batch) != 0 {
				t.Fatalf("encrypted queue replay after restart: %d entries, %v", len(batch), err)
			}
		})
	}
	if _, err := Open(root, ""); err == nil {
		t.Fatal("opened encrypted queues with encryption disabled")
	}
	if _, err := Open(root, "wrong"); err == nil {
		t.Fatal("opened encrypted queues with a mismatched key")
	}
}

func TestEncryptedQueueRejectsInvalidRecordsWithoutAdvancing(t *testing.T) {
	t.Setenv(KeyEnv, "")
	for _, test := range []string{"plaintext", "tampered", "wrong direction"} {
		t.Run(test, func(t *testing.T) {
			logs, err := Open(t.TempDir(), "invalid-record-test-key")
			if err != nil {
				t.Fatal(err)
			}
			msg := []byte(`{"jsonrpc":"2.0","id":1}`)
			record := msg
			switch test {
			case "tampered":
				record = logs.Requests.codec.encode(msg)
				record[len(encryptedPrefix)] ^= 1
			case "wrong direction":
				record = logs.Responses.codec.encode(msg)
			}
			log := logs.Requests
			if err := os.WriteFile(log.dataPath, record, 0600); err != nil {
				t.Fatal(err)
			}
			tailer, err := log.NewTailer()
			if err != nil {
				t.Fatal(err)
			}
			if lines, err := tailer.Poll(); err != nil || len(lines) != 0 {
				t.Fatalf("partial encrypted record: %d entries, %v", len(lines), err)
			}
			if err := os.WriteFile(log.dataPath, append(record, '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			if lines, err := tailer.Poll(); err == nil || len(lines) != 0 {
				t.Fatalf("accepted %s record: %d entries, %v", test, len(lines), err)
			}
			if _, err := os.Stat(log.offsetFile); !os.IsNotExist(err) {
				t.Fatalf("unexpected checkpoint after rejecting invalid record: %v", err)
			}
		})
	}
}

func TestEncryptionRequiresFreshQueuesAfterPlaintextUse(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	if err := AppendLine(filepath.Join(root, Requests), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, "format-test-key"); err == nil {
		t.Fatal("opened a plaintext queue in encrypted mode")
	}
}

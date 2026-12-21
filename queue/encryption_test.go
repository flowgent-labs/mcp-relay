package queue

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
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

func TestEncryptedQueueReadsLegacyAndCurrentRecords(t *testing.T) {
	t.Setenv(KeyEnv, "")
	root := t.TempDir()
	logs, err := Open(root, "mixed-queue-key")
	if err != nil {
		t.Fatal(err)
	}
	log := logs.Requests
	oldMessage := []byte(`{"id":"legacy"}`)
	oldPayload := log.codec.legacy.Seal(nil, nil, oldMessage, log.codec.direction)
	oldRecord := base64.RawStdEncoding.AppendEncode([]byte(legacyEncryptedPrefix), oldPayload)
	if err := os.WriteFile(log.dataPath, append(oldRecord, '"', '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	logs, err = Open(root, "mixed-queue-key")
	if err != nil {
		t.Fatal(err)
	}
	newMessage := []byte(`{"id":"current"}`)
	if err := logs.Requests.AppendLine(newMessage); err != nil {
		t.Fatal(err)
	}
	tailer, err := logs.Requests.NewTailer()
	if err != nil {
		t.Fatal(err)
	}
	messages, err := tailer.Poll()
	if err != nil || len(messages) != 2 || !bytes.Equal(messages[0], oldMessage) || !bytes.Equal(messages[1], newMessage) {
		t.Fatalf("read mixed-version queue: %q, %v", messages, err)
	}
}

func TestEncryptedQueueOpenSSLDump(t *testing.T) {
	if version, err := exec.Command("openssl", "version").Output(); err != nil || !bytes.HasPrefix(version, []byte("OpenSSL 3.")) {
		t.Skip("OpenSSL 3 CLI is required")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("Bash is required")
	}
	const key = " relay fixture key "
	t.Setenv(KeyEnv, key)
	logs, err := Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, log := range []Log{logs.Requests, logs.Responses} {
		message := []byte(`{"jsonrpc":"2.0","id":"inspect","method":"tools/call"}`)
		if err := log.AppendLine(message); err != nil {
			t.Fatal(err)
		}
		output, err := exec.Command("bash", "debug/openssl-dump.sh", log.dataPath).CombinedOutput()
		if err != nil || !bytes.Equal(output, append(message, '\n')) {
			t.Fatalf("read %s with OpenSSL: %q, %v", filepath.Base(log.dataPath), output, err)
		}
		if _, err := os.Stat(log.offsetFile); !os.IsNotExist(err) {
			t.Fatalf("debugger affected checkpoint: %v", err)
		}
	}
	cmd := exec.Command("bash", "debug/openssl-dump.sh", logs.Requests.dataPath)
	cmd.Env = append(os.Environ(), KeyEnv+"=wrong")
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if output, err := cmd.Output(); err == nil || len(output) != 0 || !bytes.Contains(diagnostic.Bytes(), []byte("authentication failed")) {
		t.Fatalf("OpenSSL debugger accepted invalid key: %q, %q, %v", output, diagnostic.Bytes(), err)
	}
}

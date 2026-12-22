package queue

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	KeyEnv                = "MCP_RELAY_QUEUE_KEY"
	encryptedPrefix       = `"mcp-relay-aes-cbc-hs512-v2:`
	legacyEncryptedPrefix = `"mcp-relay-aes-gcm-v1:`
)

var errAuthentication = errors.New("queue authentication failed")

type Logs struct {
	Requests  Log
	Responses Log
}

// Encrypted reports whether this project's request and response logs use encryption.
func (l Logs) Encrypted() bool { return l.Requests.codec.cbc != nil }

type Log struct {
	dataPath   string
	offsetFile string
	codec      lineCodec
}

// Open binds both logs to the selected format before the process starts I/O.
func Open(root, configuredKey string) (Logs, error) {
	return open(root, keyOverride(configuredKey))
}

func keyOverride(configuredKey string) string {
	if key := os.Getenv(KeyEnv); key != "" {
		return key
	}
	return configuredKey
}

func open(root, key string) (Logs, error) {
	logs := Logs{
		Requests:  Log{dataPath: filepath.Join(root, Requests), offsetFile: filepath.Join(root, ReqOffset)},
		Responses: Log{dataPath: filepath.Join(root, Responses), offsetFile: filepath.Join(root, RespOffset)},
	}
	if key != "" {
		codec, err := newLineCodec(key)
		if err != nil {
			return Logs{}, err
		}
		logs.Requests.codec = codec
		logs.Requests.codec.direction = []byte(Requests)
		logs.Responses.codec = codec
		logs.Responses.codec.direction = []byte(Responses)
	}
	for _, log := range []Log{logs.Requests, logs.Responses} {
		if err := log.checkFirstRecord(); err != nil {
			return Logs{}, err
		}
	}
	return logs, nil
}

func (l Log) checkFirstRecord() error {
	f, err := os.Open(l.dataPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := l.codec.decode(line); err != nil {
		return fmt.Errorf("check %s: %w", filepath.Base(l.dataPath), err)
	}
	return nil
}

type lineCodec struct {
	cbc       cipher.Block
	macKey    []byte
	legacy    cipher.AEAD
	direction []byte
}

func newLineCodec(key string) (lineCodec, error) {
	block, macKey, err := newCBCKeys(key)
	if err != nil {
		return lineCodec{}, err
	}
	digest := sha256.Sum256([]byte(key))
	legacyBlock, err := aes.NewCipher(digest[:])
	if err != nil {
		return lineCodec{}, err
	}
	legacy, err := cipher.NewGCMWithRandomNonce(legacyBlock)
	if err != nil {
		return lineCodec{}, err
	}
	return lineCodec{cbc: block, macKey: macKey, legacy: legacy}, nil
}

func (c lineCodec) decode(line []byte) ([]byte, error) {
	record := bytes.TrimSpace(line)
	legacy := bytes.HasPrefix(record, []byte(legacyEncryptedPrefix))
	current := bytes.HasPrefix(record, []byte(encryptedPrefix))
	if c.cbc == nil {
		if legacy || current {
			return nil, errors.New("encrypted queue record requires a queue key")
		}
		return line, nil
	}
	if !legacy && !current {
		return nil, errors.New("expected an encrypted queue record")
	}
	if record[len(record)-1] != '"' {
		return nil, errors.New("invalid encrypted queue record")
	}
	if current {
		return c.decodeCBC(record[len(encryptedPrefix) : len(record)-1])
	}
	payload, err := base64.RawStdEncoding.Strict().AppendDecode(nil, record[len(legacyEncryptedPrefix):len(record)-1])
	if err != nil {
		return nil, errors.New("invalid encrypted queue record")
	}
	msg, err := c.legacy.Open(payload[:0], nil, payload, c.direction)
	if err != nil {
		return nil, errAuthentication
	}
	return msg, nil
}

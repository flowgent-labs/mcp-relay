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
	KeyEnv          = "MCP_RELAY_QUEUE_KEY"
	encryptedPrefix = `"mcp-relay-aes-gcm-v1:`
)

type Logs struct {
	Requests  Log
	Responses Log
}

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
		digest := sha256.Sum256([]byte(key))
		block, err := aes.NewCipher(digest[:])
		if err != nil {
			return Logs{}, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return Logs{}, err
		}
		logs.Requests.codec = lineCodec{aead: aead, direction: []byte(Requests)}
		logs.Responses.codec = lineCodec{aead: aead, direction: []byte(Responses)}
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
	aead      cipher.AEAD
	direction []byte
}

var ciphertextEncoding = base64.RawStdEncoding.Strict()

func (c lineCodec) encode(msg []byte) []byte {
	if c.aead == nil {
		return msg
	}
	payload := c.aead.Seal(nil, nil, msg, c.direction)
	line := ciphertextEncoding.AppendEncode([]byte(encryptedPrefix), payload)
	return append(line, '"')
}

func (c lineCodec) decode(line []byte) ([]byte, error) {
	record := bytes.TrimSpace(line)
	if !bytes.HasPrefix(record, []byte(encryptedPrefix)) {
		if c.aead == nil {
			return line, nil
		}
		return nil, errors.New("expected an encrypted queue record")
	}
	if c.aead == nil {
		return nil, errors.New("encrypted queue record requires a queue key")
	}
	if len(record) <= len(encryptedPrefix) || record[len(record)-1] != '"' {
		return nil, errors.New("invalid encrypted queue record")
	}
	payload, err := ciphertextEncoding.AppendDecode(nil, record[len(encryptedPrefix):len(record)-1])
	if err != nil {
		return nil, errors.New("invalid encrypted queue record")
	}
	msg, err := c.aead.Open(payload[:0], nil, payload, c.direction)
	if err != nil {
		return nil, errors.New("queue authentication failed")
	}
	return msg, nil
}

// Package queue implements an append-only, single-writer JSON Lines queue.
package queue

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	Requests   = "app.log"
	Responses  = "app.out"
	ReqOffset  = "app.idx"
	RespOffset = "app.out.idx"
)

// AppendLine writes a single JSON value and its delimiter in one append.
// Single-line messages retain their original bytes. Multiline JSON is compacted
// so that physical line breaks cannot be mistaken for queue delimiters.
func AppendLine(path string, msg []byte) error {
	return (Log{dataPath: path}).AppendLine(msg)
}

func (l Log) AppendLine(msg []byte) error {
	if !json.Valid(msg) {
		return errors.New("invalid JSON queue message")
	}
	if bytes.ContainsAny(msg, "\r\n") {
		var compact bytes.Buffer
		if err := json.Compact(&compact, msg); err != nil {
			return err
		}
		msg = compact.Bytes()
	}
	msg = l.codec.encode(msg)
	line := make([]byte, len(msg)+1)
	copy(line, msg)
	line[len(msg)] = '\n'

	f, err := os.OpenFile(l.dataPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(line)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// Tailer is owned by one reader. The queue file must remain append-only.
type Tailer struct {
	dataPath   string
	offsetFile string
	codec      lineCodec
	offset     int64
	pending    int64
}

func NewTailer(dataPath, offsetFile string) (*Tailer, error) {
	return (Log{dataPath: dataPath, offsetFile: offsetFile}).NewTailer()
}

func (l Log) NewTailer() (*Tailer, error) {
	t := &Tailer{dataPath: l.dataPath, offsetFile: l.offsetFile, codec: l.codec}
	data, err := os.ReadFile(l.offsetFile)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	t.offset, err = strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || t.offset < 0 {
		return nil, fmt.Errorf("invalid offset in %s", l.offsetFile)
	}
	return t, nil
}

// Poll returns all complete lines consumed in this poll, in order. Entries
// returned alongside an error have already been delivered to this reader.
func (t *Tailer) Poll() (messages [][]byte, err error) {
	err = t.Consume(func(line []byte) error {
		messages = append(messages, line)
		return nil
	})
	return messages, err
}

// Consume commits each line after handle succeeds. On a failed checkpoint it
// retries that checkpoint before reading more, without repeating handle.
func (t *Tailer) Consume(handle func([]byte) error) error {
	if t.pending != 0 {
		if err := t.commit(); err != nil {
			return err
		}
	}
	f, err := os.Open(t.dataPath)
	if errors.Is(err, os.ErrNotExist) && t.offset == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < t.offset {
		return fmt.Errorf("queue %s was truncated below offset %d", t.dataPath, t.offset)
	}
	reader := bufio.NewReader(io.NewSectionReader(f, t.offset, info.Size()-t.offset))
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		msg, err := t.codec.decode(bytes.TrimSuffix(line[:len(line)-1], []byte("\r")))
		if err != nil {
			return fmt.Errorf("read %s at offset %d: %w", filepath.Base(t.dataPath), t.offset, err)
		}
		if err := handle(msg); err != nil {
			return err
		}
		t.pending = t.offset + int64(len(line))
		if err := t.commit(); err != nil {
			return err
		}
	}
}

func (t *Tailer) commit() error {
	value := strconv.AppendInt(nil, t.pending, 10)
	if err := replaceFile(t.offsetFile, append(value, '\n')); err != nil {
		return err
	}
	t.offset, t.pending = t.pending, 0
	return nil
}

func replaceFile(path string, value []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".relay-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_, err = tmp.Write(value)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(name, path)
}

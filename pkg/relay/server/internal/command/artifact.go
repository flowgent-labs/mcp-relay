package command

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"mcp-relay/pkg/relay"
)

type artifactStore struct {
	root    *os.Root
	hostDir string
	vmDir   string
}

type artifactFile struct {
	store     *artifactStore
	file      *os.File
	temp      string
	requestID string
	extension string
	mu        sync.Mutex
	output    limitedWriter
}

type metadata struct {
	HostPath       string          `json:"host_path"`
	VMPath         string          `json:"vm_path"`
	LineCount      int64           `json:"line_count"`
	SizeBytes      int64           `json:"size_bytes"`
	Truncated      bool            `json:"truncated"`
	Stream         string          `json:"stream,omitempty"`
	NextCursor     *int64          `json:"next_cursor"`
	FirstTimestamp json.RawMessage `json:"first_timestamp,omitempty"`
	LastTimestamp  json.RawMessage `json:"last_timestamp,omitempty"`
}

func newArtifactStore(shared relay.SharedRoot) (artifactStore, error) {
	if err := relay.CheckDirectory(shared.Host); err != nil {
		return artifactStore{}, err
	}
	if !path.IsAbs(shared.VM) {
		return artifactStore{}, errors.New("artifact VM root must be an absolute POSIX path")
	}
	if shared.Artifacts == "" {
		shared.Artifacts = relay.DefaultArtifacts
	}
	dir, err := filepath.Localize(shared.Artifacts)
	if err != nil || !validLocalPath(shared.Artifacts) || strings.Contains(shared.Artifacts, "/") {
		return artifactStore{}, errors.New("artifact directory must be a local directory name")
	}
	parent, err := os.OpenRoot(shared.Host)
	if err != nil {
		return artifactStore{}, err
	}
	defer parent.Close()
	if err := parent.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return artifactStore{}, err
	}
	info, err := parent.Lstat(dir)
	if err != nil {
		return artifactStore{}, err
	}
	if !info.IsDir() {
		return artifactStore{}, errors.New("artifact root must be a real directory")
	}
	root, err := parent.OpenRoot(dir)
	if err != nil {
		return artifactStore{}, err
	}
	return artifactStore{
		root:    root,
		hostDir: filepath.Join(shared.Host, dir),
		vmDir:   path.Join(shared.VM, shared.Artifacts),
	}, nil
}

func (s *artifactStore) close() error {
	return s.root.Close()
}

func artifactExtension(name string) (string, bool) {
	if name == "" {
		return ".log", true
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if !validLocalPath(name) {
		return "", false
	}
	ext := path.Ext(name)
	if ext == "" {
		return ".log", true
	}
	for _, c := range ext[1:] {
		if !isASCIIAlphanumeric(c) {
			return "", false
		}
	}
	return ext, len(ext) <= 16
}

func validLocalPath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	return true
}

func (s *artifactStore) create(id json.RawMessage, extension string, limit int64) (*artifactFile, error) {
	// The staging name is relative to the opened mailbox artifacts directory.
	tempName := ".relay-output-" + rand.Text()
	f, err := s.root.OpenFile(tempName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	return &artifactFile{
		store: s, file: f, temp: tempName, requestID: artifactRequestID(id), extension: extension,
		output: limitedWriter{dst: f, remaining: limit},
	}, nil
}

func (a *artifactFile) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.output.Write(p)
}

func (a *artifactFile) discard() {
	if a.file != nil {
		_ = a.file.Close()
	}
	if a.temp != "" {
		_ = a.store.root.Remove(a.temp)
	}
}

func (a *artifactFile) publish() (metadata, error) {
	stat, err := a.file.Stat()
	if err != nil {
		return metadata{}, err
	}
	stats := metadata{SizeBytes: stat.Size(), Truncated: a.output.truncated}
	if stats.Truncated {
		stats.NextCursor = &stats.SizeBytes
	}
	if err := collectStats(io.NewSectionReader(a.file, 0, stat.Size()), &stats); err != nil {
		return metadata{}, err
	}
	if err := a.file.Sync(); err != nil {
		return metadata{}, err
	}
	err = a.file.Close()
	a.file = nil
	if err != nil {
		return metadata{}, err
	}
	name, err := a.store.reserveName(a.requestID, a.extension, time.Now())
	if err != nil {
		return metadata{}, err
	}
	if err := a.store.root.Rename(a.temp, name); err != nil {
		return metadata{}, errors.Join(err, a.store.root.Remove(name))
	}
	a.temp = ""
	stats.HostPath = filepath.Join(a.store.hostDir, name)
	stats.VMPath = path.Join(a.store.vmDir, name)
	return stats, nil
}

// Reserve the shared path before publishing, including when request IDs repeat.
func (s *artifactStore) reserveName(requestID, extension string, now time.Time) (string, error) {
	for attempt := range 1000 {
		name := artifactName(requestID, extension, now.Add(time.Duration(attempt)*time.Millisecond), runtime.GOOS == "windows")
		if !filepath.IsLocal(name) {
			name = "_" + name
		}
		if err := reserveFile(s.root, name); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return "", err
		}
		return name, nil
	}
	return "", errors.New("could not allocate a unique artifact name")
}

func reserveFile(root *os.Root, name string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(name)
		return err
	}
	return nil
}

func artifactName(id, extension string, at time.Time, windows bool) string {
	zone := at.Format("-07:00")
	if windows {
		zone = at.Format("-0700")
	}
	return fmt.Sprintf("%s_%s%03d%s%s", id, at.Format("20060102T150405"), at.Nanosecond()/int(time.Millisecond), zone, extension)
}

func artifactRequestID(id json.RawMessage) string {
	if len(id) == 0 {
		return "notification"
	}
	var value string
	if err := json.Unmarshal(id, &value); err != nil || string(id) == "null" {
		value = string(id)
	}
	var safe strings.Builder
	for _, c := range value {
		if safe.Len() == 80 {
			break
		}
		if isASCIIAlphanumeric(c) || c == '.' || c == '_' || c == '-' {
			safe.WriteByte(byte(c))
		} else {
			safe.WriteByte('_')
		}
	}
	if safe.Len() == 0 {
		return "request"
	}
	return safe.String()
}

func isASCIIAlphanumeric(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func collectStats(src io.Reader, stats *metadata) error {
	reader := bufio.NewReader(src)
	jsonLines := true
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(line) == 0 || (errors.Is(err, io.EOF) && stats.Truncated) {
			break
		}
		stats.LineCount++
		line = bytes.TrimSpace(line)
		if !jsonLines || len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			jsonLines = false
			stats.FirstTimestamp, stats.LastTimestamp = nil, nil
			continue
		}
		if timestamp := lineTimestamp(line); timestamp != nil {
			if stats.FirstTimestamp == nil {
				stats.FirstTimestamp = timestamp
			}
			stats.LastTimestamp = timestamp
		}
	}
	return nil
}

func lineTimestamp(line []byte) json.RawMessage {
	if line[0] != '{' {
		return nil
	}
	var fields struct {
		Timestamp json.RawMessage `json:"timestamp"`
		TS        json.RawMessage `json:"ts"`
		Time      json.RawMessage `json:"time"`
	}
	if json.Unmarshal(line, &fields) != nil {
		return nil
	}
	for _, value := range []json.RawMessage{fields.Timestamp, fields.TS, fields.Time} {
		if len(value) != 0 && (value[0] == '"' || value[0] == '-' || (value[0] >= '0' && value[0] <= '9')) {
			return value
		}
	}
	return nil
}

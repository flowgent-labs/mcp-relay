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
	"strings"

	"mcp-relay/relay"
)

type artifactStore struct {
	root   *os.Root
	shared relay.SharedRoot
	dir    string
}

type artifactFile struct {
	store  *artifactStore
	file   *os.File
	temp   string
	target string
	output limitedWriter
}

type metadata struct {
	HostPath       string          `json:"host_path"`
	VMPath         string          `json:"vm_path"`
	LineCount      int64           `json:"line_count"`
	SizeBytes      int64           `json:"size_bytes"`
	Truncated      bool            `json:"truncated"`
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
	return artifactStore{root: root, shared: shared, dir: dir}, err
}

func (s *artifactStore) relativePath(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	return strings.TrimPrefix(name, s.shared.Artifacts+"/")
}

func (s *artifactStore) validPath(name string) bool {
	relative := s.relativePath(name)
	_, err := filepath.Localize(relative)
	return err == nil && validLocalPath(relative)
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

func (s *artifactStore) create(name string, limit int64) (*artifactFile, error) {
	target, err := filepath.Localize(s.relativePath(name))
	if err != nil {
		return nil, err
	}
	if err := s.root.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return nil, err
	}
	temp := ".relay-output-" + rand.Text()
	f, err := s.root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	return &artifactFile{
		store: s, file: f, temp: temp, target: target,
		output: limitedWriter{dst: f, remaining: limit},
	}, nil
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
	host := filepath.Join(a.store.shared.Host, a.store.dir, a.target)
	vm, err := mapVMPath(a.store.shared.Host, a.store.shared.VM, host)
	if err != nil {
		return metadata{}, err
	}
	stat, err := a.file.Stat()
	if err != nil {
		return metadata{}, err
	}
	stats := metadata{HostPath: host, VMPath: vm, SizeBytes: stat.Size(), Truncated: a.output.truncated}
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
	if err := a.store.root.Rename(a.temp, a.target); err != nil {
		return metadata{}, err
	}
	a.temp = ""
	return stats, nil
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

// mapVMPath substitutes the mount prefix at a path-component boundary.
func mapVMPath(hostRoot, vmRoot, hostPath string) (string, error) {
	windows := strings.HasPrefix(hostRoot, `\\`) || strings.HasPrefix(hostRoot, "//") ||
		(len(hostRoot) > 1 && hostRoot[1] == ':')
	if windows {
		hostRoot = strings.ReplaceAll(hostRoot, "\\", "/")
		hostPath = strings.ReplaceAll(hostPath, "\\", "/")
	}
	prefix := strings.TrimSuffix(path.Clean(hostRoot), "/") + "/"
	hostPath = path.Clean(hostPath)
	if len(hostPath) >= len(prefix) {
		candidate := hostPath[:len(prefix)]
		if candidate == prefix || (windows && strings.EqualFold(candidate, prefix)) {
			return path.Join(vmRoot, hostPath[len(prefix):]), nil
		}
	}
	return "", fmt.Errorf("artifact path %q is outside shared root %q", hostPath, hostRoot)
}

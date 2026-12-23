package transport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// OpenProject validates the queue entries and opens them with the resolved workspace key.
func OpenProject(queueDir, key string) (Logs, error) {
	for _, name := range []string{Requests, Responses, ReqOffset, RespOffset} {
		info, err := os.Lstat(filepath.Join(queueDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Logs{}, err
		}
		if !info.Mode().IsRegular() {
			return Logs{}, fmt.Errorf("project queue entry %s must be a regular file", name)
		}
	}
	return open(queueDir, key)
}

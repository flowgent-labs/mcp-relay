package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"mcp-relay/pkg/relay"
)

const maxReplyBytes = 16 << 20

func readReply(res *http.Response, id json.RawMessage) (relay.Response, error) {
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return relay.Response{}, errors.New("invalid upstream MCP content type")
	}
	key, _ := relay.IDKey(id)
	switch mediaType {
	case "application/json":
		data, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes+1))
		if err != nil {
			return relay.Response{}, err
		}
		if len(data) > maxReplyBytes {
			return relay.Response{}, errors.New("upstream MCP response exceeds size limit")
		}
		response, matched, err := matchReply(data, key)
		if err == nil && !matched {
			err = errors.New("unexpected upstream MCP response id")
		}
		return response, err
	case "text/event-stream":
		return readEventStream(io.LimitReader(res.Body, maxReplyBytes), key)
	default:
		return relay.Response{}, errors.New("unsupported upstream MCP content type")
	}
}

func readEventStream(stream io.Reader, key string) (relay.Response, error) {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), maxReplyBytes)
	var event bytes.Buffer
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 && event.Len() != 0 {
			data := bytes.TrimSpace(event.Bytes())
			if len(data) != 0 {
				response, matched, err := matchReply(data, key)
				if err != nil || matched {
					return response, err
				}
			}
			event.Reset()
			continue
		}
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			event.Write(bytes.TrimPrefix(data, []byte(" ")))
			event.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return relay.Response{}, err
	}
	return relay.Response{}, errors.New("upstream MCP event stream ended without the requested response")
}

func matchReply(data []byte, key string) (relay.Response, bool, error) {
	var response relay.Response
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if !json.Valid(data) || decoder.Decode(&response) != nil || response.JSONRPC != "2.0" {
		return response, false, errors.New("invalid upstream MCP response")
	}
	if id, err := relay.IDKey(response.ID); err != nil || id != key {
		return response, false, nil
	}
	if (response.Result == nil) == (response.Error == nil) {
		return response, false, errors.New("upstream MCP response must contain result or error")
	}
	return response, true, nil
}

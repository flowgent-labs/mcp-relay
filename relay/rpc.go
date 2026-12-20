package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
)

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func Failure(id json.RawMessage, code int, message string, data any) Response {
	return Response{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: message, Data: data}}
}

func ParseRequest(data []byte) (req Request, rpcErr *RPCError) {
	if !json.Valid(data) {
		return req, &RPCError{Code: -32700, Message: "parse error"}
	}
	if err := json.Unmarshal(data, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return req, &RPCError{Code: -32600, Message: "invalid request"}
	}
	if req.ID != nil {
		if _, err := IDKey(req.ID); err != nil {
			return req, &RPCError{Code: -32600, Message: "invalid request id"}
		}
	}
	return req, nil
}

// IDKey normalizes string escapes and the decimal spelling of numbers without
// floating-point rounding or expanding large exponents.
func IDKey(id json.RawMessage) (string, error) {
	if !json.Valid(id) {
		return "", errors.New("missing or invalid id")
	}
	value := string(bytes.TrimSpace(id))
	if value[0] == '"' {
		var decoded string
		err := json.Unmarshal(id, &decoded)
		return "s:" + decoded, err
	}
	if value == "null" {
		return "null", nil
	}
	if (value[0] < '0' || value[0] > '9') && value[0] != '-' {
		return "", errors.New("id must be a string, number or null")
	}
	negative := strings.HasPrefix(value, "-")
	value = strings.TrimPrefix(value, "-")
	var exponent big.Int
	if i := strings.IndexAny(value, "eE"); i >= 0 {
		exponent.SetString(value[i+1:], 10)
		value = value[:i]
	}
	whole, fraction, _ := strings.Cut(value, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "n:0", nil
	}
	significant := strings.TrimRight(digits, "0")
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(significant)-len(fraction))))
	if negative {
		significant = "-" + significant
	}
	return "n:" + significant + "e" + exponent.String(), nil
}

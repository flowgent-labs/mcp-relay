package relay

import (
	"encoding/json"
	"testing"
)

func TestIDKey(t *testing.T) {
	for _, test := range []struct {
		first, second string
		equal         bool
	}{
		{`"abc"`, `"\u0061bc"`, true},
		{`"1"`, "1", false},
		{"9007199254740992", "9007199254740993", false},
		{"1.01e1", "10.10", true},
		{"1e999999999999999999999", "10e999999999999999999998", true},
		{"-0.00e4", "0", true},
	} {
		k1, err1 := IDKey(json.RawMessage(test.first))
		k2, err2 := IDKey(json.RawMessage(test.second))
		if err1 != nil || err2 != nil || (k1 == k2) != test.equal {
			t.Errorf("IDKey(%s) = %q, %v; IDKey(%s) = %q, %v", test.first, k1, err1, test.second, k2, err2)
		}
	}
}

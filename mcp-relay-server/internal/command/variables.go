package command

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

var (
	commandVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	commandVariable     = regexp.MustCompile(`\$\$|\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)
)

// expandCommandValue expands declared variables once, without parsing shell syntax.
func expandCommandValue(input string) (string, error) {
	var expandErr error
	expanded := commandVariable.ReplaceAllStringFunc(input, func(token string) string {
		if expandErr != nil {
			return ""
		}
		if token == "$$" {
			return "$"
		}
		name := strings.Trim(token[1:], "{}")
		if name == "HOME" {
			home, err := os.UserHomeDir()
			if err != nil {
				expandErr = fmt.Errorf("resolve relay user's home directory: %w", err)
			}
			return home
		}
		value, ok := exportedCommandValue(name)
		if !ok {
			expandErr = fmt.Errorf("unknown command variable %q", name)
		}
		return value
	})
	if expandErr != nil {
		return "", expandErr
	}
	return expanded, nil
}

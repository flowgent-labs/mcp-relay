package command

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mcp-relay/relay"
)

const (
	argMaxBytes  = 4096
	argsMaxBytes = 16 * 1024
)

var flagName = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func validateArgs(args []string, policy relay.CommandPolicy) error {
	total := 0
	afterDelimiter := false
	for index, arg := range args {
		if len(arg) > argMaxBytes {
			return fmt.Errorf("args[%d]: exceeds %d bytes", index, argMaxBytes)
		}
		total += len(arg)
		if total > argsMaxBytes {
			return fmt.Errorf("args[%d]: total argument length exceeds %d bytes", index, argsMaxBytes)
		}
		if !utf8.ValidString(arg) || strings.IndexFunc(arg, func(char rune) bool { return char < 0x20 }) >= 0 {
			return fmt.Errorf("args[%d]: must be valid UTF-8 without control characters (U+0000–U+001F)", index)
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		if afterDelimiter {
			return fmt.Errorf("args[%d]: value must not start with '-' after '--'", index)
		}
		if arg == "--" {
			afterDelimiter = true
			continue
		}
		flag, value, attached := strings.Cut(arg, "=")
		if !flagName.MatchString(flag) || !slices.Contains(policy.Flags, flag) {
			return fmt.Errorf("args[%d]: flag is not allowlisted for this executable", index)
		}
		if strings.HasPrefix(value, "-") {
			return fmt.Errorf("args[%d]: flag value must not start with '-'", index)
		}
		if pattern := policy.FlagValues[flag]; pattern != "" {
			if !attached {
				if index+1 == len(args) || strings.HasPrefix(args[index+1], "-") {
					return fmt.Errorf("args[%d]: flag requires an identifier value", index)
				}
				value = args[index+1]
			}
			if match, err := regexp.MatchString(pattern, value); err != nil || !match {
				return fmt.Errorf("args[%d]: invalid identifier value for %s", index, flag)
			}
		}
	}
	return nil
}

func validateCommandSafety(args []string, policy relay.CommandPolicy) error {
	if len(policy.ReadOnlyPrefixes) != 0 {
		allowed := false
		for _, prefix := range policy.ReadOnlyPrefixes {
			words := strings.Fields(prefix)
			if len(args) >= len(words) && slices.Equal(args[:len(words)], words) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("operation is outside the read-only allowlist: %w", os.ErrPermission)
		}
	}
	for index, arg := range args {
		if slices.Contains(policy.DeniedArgs, arg) {
			return fmt.Errorf("args[%d]: action is outside the read-only allowlist: %w", index, os.ErrPermission)
		}
	}
	if policy.DenyShellAfterDelimiter {
		if boundary := slices.Index(args, "--"); boundary >= 0 && boundary+1 < len(args) && shellExecutable(args[boundary+1]) {
			return fmt.Errorf("args[%d]: remote shell executables are not supported: %w", boundary+1, os.ErrPermission)
		}
	}
	return nil
}

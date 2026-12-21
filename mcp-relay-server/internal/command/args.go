package command

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	argMaxBytes  = 4096
	argsMaxBytes = 16 * 1024
)

var (
	flagName      = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	kubeLabel     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	gcloudProject = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9.-]*:)?(?:[a-z][-a-z0-9]{4,28}[a-z0-9]|[0-9]+)$`)
)

var builtinFlags = map[string][]string{
	"egctl":   {"--namespace", "-n"},
	"find":    {"-name", "-iname", "-path", "-type", "-maxdepth", "-mindepth", "-print", "-print0"},
	"gcloud":  {"--project", "--format", "--limit", "--quiet", "--freshness", "--order"},
	"grep":    {"-e", "-F", "-E", "-i", "-n", "-v", "-w", "-c", "-m"},
	"kubectl": {"--namespace", "-n", "--request-timeout", "-o", "--output", "--field-selector", "-l", "--selector", "--filename", "-f", "--dry-run", "--ignore-not-found", "--wait", "--sort-by", "--since", "--since-time", "--tail", "--limit-bytes", "--timestamps", "--previous", "-p", "--container", "-c", "--pod-running-timeout", "--image", "--attach", "--profile", "--quiet"},
	"ls":      {"-a", "-l", "-la", "-al", "-h", "-lh"},
}

func validateArgs(command string, args []string, allowed []string) error {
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
		if !flagName.MatchString(flag) || !slices.Contains(allowed, flag) {
			return fmt.Errorf("args[%d]: flag is not allowlisted for this executable", index)
		}
		if strings.HasPrefix(value, "-") {
			return fmt.Errorf("args[%d]: flag value must not start with '-'", index)
		}
		if pattern := identifierFlagPattern(command, flag); pattern != nil {
			if !attached {
				if index+1 == len(args) || strings.HasPrefix(args[index+1], "-") {
					return fmt.Errorf("args[%d]: flag requires an identifier value", index)
				}
				value = args[index+1]
			}
			if (value == "" && command == "gcloud") || (value != "" && (!pattern.MatchString(value) || command != "gcloud" && len(value) > 63)) {
				return fmt.Errorf("args[%d]: invalid identifier value for %s", index, flag)
			}
		}
	}
	return nil
}

func identifierFlagPattern(command, flag string) *regexp.Regexp {
	switch command {
	case "kubectl", "egctl":
		if flag == "--namespace" || flag == "-n" || command == "kubectl" && (flag == "--container" || flag == "-c") {
			return kubeLabel
		}
	case "gcloud":
		if flag == "--project" {
			return gcloudProject
		}
	}
	return nil
}

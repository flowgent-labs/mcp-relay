package permission

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func compileTestPolicy(t *testing.T, config Config) *Policy {
	t.Helper()
	policy, err := Compile(config)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestCommandRules(t *testing.T) {
	for _, test := range []struct {
		name, rule string
		argv       []string
		want       Decision
	}{
		{"exact", "Bash(cargo build)", []string{"cargo", "build"}, Allow},
		{"exact with more args", "Bash(cargo build)", []string{"cargo", "build", "--release"}, Unmatched},
		{"prefix bare", "Bash(cargo build *)", []string{"cargo", "build"}, Allow},
		{"prefix with flags", "Bash(cargo build *)", []string{"cargo", "build", "--release"}, Allow},
		{"different subcommand", "Bash(cargo build *)", []string{"cargo", "check"}, Unmatched},
		{"prefix false match", "Bash(cargo build *)", []string{"cargo", "builder"}, Unmatched},
		{"no executable lookalike", "Bash(go *)", []string{"gofmt"}, Unmatched},
		{"one argument is still one argument", "Bash(cargo build *)", []string{"cargo", "build --release"}, Unmatched},
		{"bare wildcard suffix", "Bash(go *)", []string{"go"}, Allow},
		{"attached wildcard", "Bash(ls*)", []string{"lsof", "-n"}, Allow},
		{"legacy prefix", "Bash(go test:*)", []string{"go", "test", "-race"}, Allow},
		{"middle wildcard", "Bash(git * main)", []string{"git", "log", "-5", "main"}, Allow},
		{"missing middle argument", "Bash(git * main)", []string{"git", "main"}, Unmatched},
		{"multiple wildcards", "Bash(* --help *)", []string{"go", "--help", "test"}, Allow},
		{"multiple wildcard missing tail", "Bash(* --help *)", []string{"go", "--help"}, Unmatched},
		{"quoted argument", `Bash(git commit -m "hello world")`, []string{"git", "commit", "-m", "hello world"}, Allow},
		{"argv boundary for quoted argument", `Bash(git commit -m "hello world")`, []string{"git", "commit", "-m", "hello", "world"}, Unmatched},
		{"literal no shell evaluation", "Bash(gcloud logging read *)", []string{"gcloud", "logging", "read", `severity>=ERROR && textPayload="ok"`}, Allow},
		{"bare tool", "Bash", []string{"go", "test"}, Allow},
		{"wildcard tool specifier", "Bash(*)", []string{"go", "test"}, Allow},
		{"malformed argument", "Bash(*)", []string{"go", "a\x00b"}, Deny},
		{"missing executable", "Bash(*)", []string{""}, Deny},
	} {
		t.Run(test.name, func(t *testing.T) {
			policy := compileTestPolicy(t, Config{Allow: []string{test.rule}})
			if got := policy.Check(Input{Tool: "Bash", Argv: test.argv}); got != test.want {
				t.Fatalf("Check(%q, %q) = %v, want %v", test.rule, test.argv, got, test.want)
			}
		})
	}
}

func TestPrecedenceAndToolBoundaries(t *testing.T) {
	policy := compileTestPolicy(t, Config{
		Allow: []string{"Bash(kubectl *)", "PowerShell(Get-Content *)", "WinDOS(kubectl *)", "mcp__reports__*"},
		Ask:   []string{"Bash(kubectl apply *)", "Bash(kubectl delete *)"},
		Deny:  []string{"Bash(kubectl delete *)", "Bash(run_in_background:true)", "mcp__reports__delete_*"},
	})
	for _, test := range []struct {
		input Input
		want  Decision
	}{
		{Input{Tool: "Bash", Argv: []string{"kubectl", "get", "pods"}}, Allow},
		{Input{Tool: "Bash", Argv: []string{"kubectl", "apply", "file"}}, Ask},
		{Input{Tool: "Bash", Argv: []string{"kubectl", "delete", "pod"}}, Deny},
		{Input{Tool: "Bash", Argv: []string{"kubectl", "get"}, Parameters: map[string]string{"run_in_background": "true"}}, Deny},
		{Input{Tool: "PowerShell", Argv: []string{"get-content", "file.txt"}}, Allow},
		{Input{Tool: "PowerShell", Argv: []string{"kubectl", "get", "pods"}}, Unmatched},
		{Input{Tool: "WinDOS", Argv: []string{"KUBECTL", "get", "pods"}}, Allow},
		{Input{Tool: "mcp__reports__list"}, Allow},
		{Input{Tool: "mcp__reports__delete_item"}, Deny},
		{Input{Tool: "mcp__reports_backup__list"}, Unmatched},
	} {
		if got := policy.Check(test.input); got != test.want {
			t.Errorf("Check(%+v) = %v, want %v", test.input, got, test.want)
		}
	}
	for _, rule := range []string{"mcp__reports", "mcp__reports__list"} {
		if got := compileTestPolicy(t, Config{Allow: []string{rule}}).Check(Input{Tool: "mcp__reports__list"}); got != Allow {
			t.Errorf("%q did not allow the named tool", rule)
		}
	}
}

func TestWebFetchDomains(t *testing.T) {
	policy := compileTestPolicy(t, Config{
		Allow: []string{"WebFetch(domain:github.com)", "WebFetch(domain:*.example.com)", "WebFetch(domain:docs.*)"},
		Deny:  []string{"WebFetch(domain:blocked.example.com)"},
	})
	for _, test := range []struct {
		url  string
		want Decision
	}{
		{"https://github.com/repo", Allow},
		{"https://GitHub.COM.:443/repo", Allow},
		{"https://api.github.com/repo", Unmatched},
		{"https://github.com.example.net/", Unmatched},
		{"https://github.com@example.net/", Unmatched},
		{"https://a.b.example.com/", Allow},
		{"https://example.com/", Unmatched},
		{"https://blocked.example.com/", Deny},
		{"http://docs.org/", Allow},
		{"http://docs.site.org/", Unmatched},
		{"file:///etc/hosts", Deny},
		{"github.com", Deny},
	} {
		if got := policy.Check(Input{Tool: "WebFetch", URL: test.url}); got != test.want {
			t.Errorf("Check(%q) = %v, want %v", test.url, got, test.want)
		}
	}
}

func TestEnvironmentNames(t *testing.T) {
	policy := compileTestPolicy(t, Config{PrefixEnvs: []string{"KUBE_", "KUBECONFIG", "APP*", "MCP_RELAY_*"}})
	for _, name := range []string{"KUBE_LOG_LEVEL", "KUBE_NAMESPACE", "KUBECONFIG", "APP_NAME"} {
		if !policy.AllowsEnv(name) {
			t.Errorf("%q was rejected", name)
		}
	}
	for _, name := range []string{"", "KUBE", "KUBECONFIG_EXTRA", "OTHER_KUBE_ENV", "KUBE_X=1", "MCP_RELAY_QUEUE_KEY", "LD_PRELOAD"} {
		if policy.AllowsEnv(name) {
			t.Errorf("%q was allowed", name)
		}
	}
	if got := policy.AllowsEnv("kube_log_level"); got != (runtime.GOOS == "windows") {
		t.Errorf("platform casing mismatch: %v", got)
	}
}

func TestStructuredToolInputs(t *testing.T) {
	root := t.TempDir()
	policy := compileTestPolicy(t, Config{
		Allow: []string{"Cd(./work/*)", "Edit(./docs/**)", "Grep", "Skill"},
		Deny:  []string{"Agent(Explore)", "Skill(skill:private)", "Read(./docs/private.txt)"},
	})
	for _, test := range []struct {
		input Input
		want  Decision
	}{
		{Input{Tool: "Cd", Directory: root, Path: "work/project"}, Allow},
		{Input{Tool: "Cd", Directory: root, Path: "work/project/src"}, Unmatched},
		{Input{Tool: "Write", Directory: root, Path: "docs/public.txt"}, Allow},
		{Input{Tool: "Write", Directory: root, Path: "docs/private.txt"}, Deny},
		{Input{Tool: "Grep", Directory: root, Path: "docs/private.txt"}, Deny},
		{Input{Tool: "Agent", Parameters: map[string]string{"subagent_type": "Explore"}}, Deny},
		{Input{Tool: "Agent", Parameters: map[string]string{"subagent_type": "Plan"}}, Unmatched},
		{Input{Tool: "Skill", Parameters: map[string]string{"skill": "plugin:private"}}, Deny},
		{Input{Tool: "Skill", Parameters: map[string]string{"skill": "public"}}, Allow},
	} {
		if got := policy.Check(test.input); got != test.want {
			t.Errorf("Check(%+v) = %v, want %v", test.input, got, test.want)
		}
	}
}

func TestInvalidPermissionRules(t *testing.T) {
	for _, config := range []Config{
		{Allow: []string{"Bash(go *"}},
		{Allow: []string{"Bash()"}},
		{Allow: []string{"Bash('go *)"}},
		{Allow: []string{"Bash(go\n*)"}},
		{Allow: []string{"*"}},
		{Allow: []string{"WebFetch(domain:https://github.com)"}},
		{Allow: []string{"mcp__reports__list(*)"}},
		{Deny: []string{"Bash(command:go *)"}},
		{Deny: []string{"Read(../outside)"}},
		{Deny: []string{"Read(./invalid[)"}},
		{PrefixEnvs: []string{"*"}},
		{PrefixEnvs: []string{"A=B"}},
	} {
		if _, err := Compile(config); err == nil {
			t.Errorf("accepted invalid config %+v", config)
		}
	}
}

func TestReadDenyPaths(t *testing.T) {
	project := t.TempDir()
	settings := t.TempDir()
	home := t.TempDir()
	absolute := filepath.Join(home, "absolute.key")
	normalized := filepath.ToSlash(absolute)
	if runtime.GOOS == "windows" {
		normalized = "/" + normalized[:1] + normalized[2:]
	}
	policy := compileTestPolicy(t, Config{
		Allow: []string{"Read", "Edit", "Write"},
		Deny: []string{
			"Read(.credentials)", "Read(./.env)", "Read(./.env.*)", "Read(./secrets/**)",
			"Read(.claude/settings.json)", "Read(/private/**)", "Read(~/.ssh/**)",
			"Read(/" + normalized + ")", "Read(**/tokens/[ab]?.json)",
		},
	})
	for _, test := range []struct {
		name string
		want Decision
	}{
		{".credentials", Deny},
		{"nested/.credentials", Deny},
		{"nested/.credentials.bak", Allow},
		{".env", Deny},
		{"./.env.local", Deny},
		{"nested/../.env", Deny},
		{"nested/.env", Allow},
		{".envfile", Allow},
		{"secrets", Deny},
		{"secrets/nested/key.txt", Deny},
		{"nested/secrets/key.txt", Allow},
		{".claude/settings.json", Deny},
		{".claude/settings.local.json", Allow},
		{"nested/tokens/a1.json", Deny},
		{"nested/tokens/z1.json", Allow},
		{filepath.Join(settings, "private", "key.txt"), Deny},
		{filepath.Join(project, "private", "key.txt"), Allow},
		{filepath.Join(home, ".ssh", "id_example"), Deny},
		{absolute, Deny},
	} {
		input := Input{Tool: "Read", Path: test.name, Directory: project, SettingsDir: settings, Home: home}
		if got := policy.Check(input); got != test.want {
			t.Errorf("Check(%q) = %v, want %v", test.name, got, test.want)
		}
	}
	for _, tool := range []string{"Edit", "Write"} {
		if got := policy.Check(Input{Tool: tool, Path: ".env", Directory: project}); got != Deny {
			t.Errorf("%s escaped the Read deny: %v", tool, got)
		}
	}
}

func TestReadNegationAndSymlinks(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, "secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	policy := compileTestPolicy(t, Config{
		Allow: []string{"Read"},
		Deny:  []string{"Read(*.env)", "Read(!sample.env)", "Read(secrets/**)", "Read(!secrets/sample.env)", "Read(/private.env)", "Read(!private.env)"},
	})
	for _, test := range []struct {
		name string
		want Decision
	}{
		{"sample.env", Allow},
		{"other.env", Deny},
		{"nested/sample.env", Allow},
		{"nested/secrets/sample.env", Deny},
		{"secrets/sample.env", Deny},
		{"private.env", Deny},
	} {
		if got := policy.Check(Input{Tool: "Read", Directory: project, Path: test.name}); got != test.want {
			t.Errorf("Check(%q) = %v, want %v", test.name, got, test.want)
		}
	}
	private := filepath.Join(project, "private.env")
	if err := os.WriteFile(private, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "public.txt")
	if err := os.Symlink(private, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := policy.Check(Input{Tool: "Read", Directory: project, Path: link}); got != Deny {
		t.Fatalf("symlink to denied file was allowed: %v", got)
	}
	policy = compileTestPolicy(t, Config{Allow: []string{"Read(./public.txt)"}})
	if got := policy.Check(Input{Tool: "Read", Directory: project, Path: link}); got != Unmatched {
		t.Fatalf("symlink target unexpectedly inherited allow: %v", got)
	}
}

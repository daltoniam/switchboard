package mcp_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"mvdan.cc/sh/v3/syntax"
)

type goreleaserBuild struct {
	ID        string   `yaml:"id"`
	Env       []string `yaml:"env"`
	Goos      []string `yaml:"goos"`
	Goarch    []string `yaml:"goarch"`
	Overrides []struct {
		Goos   string   `yaml:"goos"`
		Goarch string   `yaml:"goarch"`
		Env    []string `yaml:"env"`
	} `yaml:"overrides"`
}

func loadGoreleaserBuilds(t *testing.T) []goreleaserBuild {
	t.Helper()
	data, err := os.ReadFile(".goreleaser.yml")
	require.NoError(t, err)
	var cfg struct {
		Builds []goreleaserBuild `yaml:"builds"`
	}
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	require.NotEmpty(t, cfg.Builds)
	return cfg.Builds
}

// envValue returns the last value of key, as later entries override earlier
// ones.
func envValue(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true
		}
	}
	return val, found
}

// TestGoreleaserCgoTargets guards the release build split. macOS binaries
// need cgo so the 1Password SDK can load the desktop app's library; Linux and
// Windows binaries must stay static for the FROM scratch Docker image and the
// distro packages.
func TestGoreleaserCgoTargets(t *testing.T) {
	builds := loadGoreleaserBuilds(t)

	tests := []struct {
		goos    string
		goarch  string
		cgo     string
		needsCC bool
	}{
		{"darwin", "amd64", "1", true},
		{"darwin", "arm64", "1", true},
		{"linux", "amd64", "0", false},
		{"linux", "arm64", "0", false},
		{"windows", "amd64", "0", false},
		{"windows", "arm64", "0", false},
	}
	for _, tc := range tests {
		t.Run(tc.goos+"_"+tc.goarch, func(t *testing.T) {
			var matched []goreleaserBuild
			for _, b := range builds {
				if slices.Contains(b.Goos, tc.goos) && slices.Contains(b.Goarch, tc.goarch) {
					matched = append(matched, b)
				}
			}
			require.Len(t, matched, 1, "exactly one build must produce %s/%s, or archives and packages get duplicate binaries", tc.goos, tc.goarch)
			b := matched[0]

			// goreleaser appends a matching override's env to the build env,
			// so the last value of a key wins.
			env := slices.Clone(b.Env)
			for _, o := range b.Overrides {
				if o.Goos == tc.goos && o.Goarch == tc.goarch {
					env = append(env, o.Env...)
				}
			}

			cgo, ok := envValue(env, "CGO_ENABLED")
			require.True(t, ok, "build %q must set CGO_ENABLED explicitly", b.ID)
			assert.Equal(t, tc.cgo, cgo, "build %q CGO_ENABLED for %s/%s", b.ID, tc.goos, tc.goarch)

			if tc.cgo == "1" {
				assert.Len(t, b.Goos, 1, "cgo build %q must only target %s, so other platforms stay static", b.ID, tc.goos)
			}

			cc, _ := envValue(env, "CC")
			if tc.needsCC {
				assert.NotEmpty(t, cc, "build %q needs a per-target CC override (osxcross clang) for %s/%s", b.ID, tc.goos, tc.goarch)
			} else {
				assert.Empty(t, cc, "build %q must not set a C compiler for %s/%s", b.ID, tc.goos, tc.goarch)
			}
		})
	}
}

// TestReleaseWorkflowsShareCrossImage keeps the tag-triggered release and
// the pull request dry run on the same goreleaser-cross toolchain, so a
// passing dry run proves the release build.
func TestReleaseWorkflowsShareCrossImage(t *testing.T) {
	t.Run("scripts/goreleaser-cross.sh", func(t *testing.T) {
		data, err := os.ReadFile("scripts/goreleaser-cross.sh")
		require.NoError(t, err)
		runs := alwaysRunCalls(t, string(data), func(w []string) bool {
			return len(w) >= 3 && w[0] == "exec" && w[1] == "docker" && w[2] == "run"
		})
		require.Len(t, runs, 1, "the script must end in one top-level `exec docker run`")
		pinned := regexp.MustCompile(`^ghcr\.io/goreleaser/goreleaser-cross:v[0-9]+\.[0-9]+\.[0-9]+(-[0-9]+)?$`)
		image := dockerRunImage(runs[0][3:])
		assert.Regexp(t, pinned, image, "docker run's image must be goreleaser-cross pinned to a version tag")
	})

	tests := []struct {
		workflow string
		snapshot bool
	}{
		{".github/workflows/release.yml", false},
		{".github/workflows/release-dry-run.yml", true},
	}
	for _, tc := range tests {
		t.Run(tc.workflow, func(t *testing.T) {
			wf := parseWorkflowShell(t, tc.workflow)
			for _, uses := range wf.uses {
				assert.NotContains(t, uses, "goreleaser/goreleaser-action", "%s must not build with the host toolchain, which has no macOS SDK", tc.workflow)
			}
			assert.Empty(t, wf.hostGoreleaser, "%s must not run goreleaser with the host toolchain, which has no macOS SDK", tc.workflow)
			assert.Empty(t, wf.conditional, "%s must run the release as a plain top-level command of an unconditional step", tc.workflow)
			require.Len(t, wf.releases, 1, "%s must run `scripts/goreleaser-cross.sh release` exactly once", tc.workflow)
			args := wf.releases[0]
			assert.NotContains(t, args, dynamicWord, "release arguments must be plain or quoted literals")
			if tc.snapshot {
				assert.Contains(t, args, "--snapshot", "the dry run must not publish")
				assert.Contains(t, args, "--skip=publish", "the dry run must not publish")
			} else {
				for _, a := range args {
					// --snapshot, --auto-snapshot and --skip, bare or with =value.
					publishes := !strings.HasPrefix(a, "--snapshot") && !strings.HasPrefix(a, "--auto-snapshot") && !strings.HasPrefix(a, "--skip")
					assert.True(t, publishes, "the release must publish every artifact, got %q", a)
				}
			}
		})
	}
}

// dockerRunImage returns the image operand of `docker run` given the words
// after `run`: the first plain word that is not an option or an option's
// value. Expanded words (the script's "${args[@]}" option list) are skipped.
func dockerRunImage(words []string) string {
	takesValue := map[string]bool{"-v": true, "--volume": true, "-w": true, "--workdir": true, "-e": true, "--env": true, "--name": true, "--entrypoint": true, "--platform": true, "-u": true, "--user": true, "--network": true}
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == dynamicWord:
		case takesValue[w]:
			i++
		case strings.HasPrefix(w, "-"):
		default:
			return w
		}
	}
	return ""
}

func TestDockerRunImage(t *testing.T) {
	tests := []struct {
		name  string
		words []string
		want  string
	}{
		{"after expanded options", []string{dynamicWord, "img:v1", dynamicWord}, "img:v1"},
		{"command after image", []string{"alpine", "echo", "img:v1"}, "alpine"},
		{"option values skipped", []string{"--rm", "-v", "a:b", "-w", "/src", "img:v1"}, "img:v1"},
		{"no image", []string{"--rm"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, dockerRunImage(tc.words))
		})
	}
}

// dynamicWord stands for a shell word whose value can't be read statically:
// it has an expansion ($VAR, $(cmd)) or a backslash escape.
const dynamicWord = "<dynamic>"

// staticWord returns a word's value after quote removal: plain, '...' and
// "..." parts without expansions or backslashes. Anything else is
// dynamicWord.
func staticWord(w *syntax.Word) string {
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.Contains(p.Value, "\\") {
				return dynamicWord
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok || strings.Contains(lit.Value, "\\") {
					return dynamicWord
				}
				b.WriteString(lit.Value)
			}
		default:
			return dynamicWord
		}
	}
	return b.String()
}

func callWords(call *syntax.CallExpr) []string {
	out := make([]string, len(call.Args))
	for i, w := range call.Args {
		out[i] = staticWord(w)
	}
	return out
}

// shellCalls parses a shell script and returns the words of each command
// matching match, split into commands that always run (plain top-level
// commands, not backgrounded or negated, before any top-level exit, return
// or exec of another command) and
// all other matches (inside if, loops, functions, subshells, && or ||
// lists, or after exit).
func shellCalls(t *testing.T, script string, match func([]string) bool) (always, other [][]string) {
	t.Helper()
	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	require.NoError(t, err, "parse shell script")

	top := map[*syntax.CallExpr]bool{}
	reachable := true
	for _, stmt := range file.Stmts {
		call, ok := stmt.Cmd.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			continue
		}
		w := callWords(call)
		if reachable && !stmt.Background && !stmt.Coprocess && !stmt.Negated && match(w) {
			always = append(always, w)
			top[call] = true
		}
		// exit and return end the script; exec with a command replaces it.
		if w[0] == "exit" || w[0] == "return" || (w[0] == "exec" && len(w) > 1) {
			reachable = false
		}
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok && len(call.Args) > 0 && !top[call] {
			if w := callWords(call); match(w) {
				other = append(other, w)
			}
		}
		return true
	})
	return always, other
}

// alwaysRunCalls returns the matching commands of a script that always run
// and fails the test if a matching command might not run.
func alwaysRunCalls(t *testing.T, script string, match func([]string) bool) [][]string {
	t.Helper()
	always, other := shellCalls(t, script, match)
	assert.Empty(t, other, "matching commands must be plain top-level commands that always run")
	return always
}

func isRelease(w []string) bool {
	args, ok := crossScriptArgs(w)
	return ok && len(args) > 0 && args[0] == "release"
}

type workflowShell struct {
	uses []string
	// releases holds the arguments after `scripts/goreleaser-cross.sh
	// release` for each run that always executes: a plain top-level command
	// of an unconditional step, before any top-level exit.
	releases [][]string
	// conditional holds release runs that might not execute: inside an
	// if, loop, function, subshell, && or || list, in the background,
	// after exit, or in a step or job with an `if:` condition.
	conditional    [][]string
	hostGoreleaser [][]string // goreleaser run directly on the runner
}

// parseWorkflowShell parses every step's `run` script with a real shell
// parser, so comments and echoed text are told apart from commands, and
// sorts release runs into ones that always execute and ones that might not.
func parseWorkflowShell(t *testing.T, path string) workflowShell {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var wf struct {
		Jobs map[string]struct {
			If    string `yaml:"if"`
			Steps []struct {
				If   string `yaml:"if"`
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(data, &wf))

	var out workflowShell
	for _, job := range wf.Jobs {
		for _, step := range job.Steps {
			if step.Uses != "" {
				out.uses = append(out.uses, step.Uses)
			}
			if step.Run == "" {
				continue
			}
			always, other := shellCalls(t, step.Run, isRelease)
			out.conditional = append(out.conditional, other...)
			for _, w := range always {
				if job.If != "" || step.If != "" {
					out.conditional = append(out.conditional, w)
					continue
				}
				args, _ := crossScriptArgs(w)
				out.releases = append(out.releases, args[1:])
			}
			a, o := shellCalls(t, step.Run, func(w []string) bool { return w[0] == "goreleaser" })
			out.hostGoreleaser = append(append(out.hostGoreleaser, a...), o...)
		}
	}
	return out
}

// crossScriptArgs returns the arguments of a command that runs
// scripts/goreleaser-cross.sh, directly or through bash or sh.
func crossScriptArgs(words []string) ([]string, bool) {
	isScript := func(w string) bool {
		return w == "scripts/goreleaser-cross.sh" || w == "./scripts/goreleaser-cross.sh"
	}
	switch {
	case isScript(words[0]):
		return words[1:], true
	case (words[0] == "bash" || words[0] == "sh") && len(words) > 1 && isScript(words[1]):
		return words[2:], true
	}
	return nil, false
}

func TestParseWorkflowShell(t *testing.T) {
	const dry = "bash scripts/goreleaser-cross.sh release --snapshot --skip=publish"
	tests := []struct {
		name        string
		run         string
		stepIf      string
		releases    [][]string
		conditional int
		host        int
	}{
		{"wrapper with env prefix and continuation", "A=\"$HOME\" \\\n  " + dry, "", [][]string{{"--snapshot", "--skip=publish"}}, 0, 0},
		{"trailing comment is not an argument", "bash scripts/goreleaser-cross.sh release --clean # --snapshot --skip=publish", "", [][]string{{"--clean"}}, 0, 0},
		{"commented-out command", "# " + dry + "\ngoreleaser release", "", nil, 0, 1},
		{"echo is not an invocation", "echo " + dry, "", nil, 0, 0},
		{"chained invocations both count", dry + "; scripts/goreleaser-cross.sh release", "", [][]string{{"--snapshot", "--skip=publish"}, {}}, 0, 0},
		{"other subcommand", "bash scripts/goreleaser-cross.sh check", "", nil, 0, 0},
		{"inside if", "if false; then " + dry + "; fi", "", nil, 1, 0},
		{"inside uncalled function", "f() { " + dry + "; }", "", nil, 1, 0},
		{"after &&", "false && " + dry, "", nil, 1, 0},
		{"in background", dry + " &", "", nil, 1, 0},
		{"after exit", "exit 0\n" + dry, "", nil, 1, 0},
		{"after exec", "exec true\n" + dry, "", nil, 1, 0},
		{"step with if condition", dry, "github.event_name == 'never'", nil, 1, 0},
		{"quoted flags are decoded", "bash scripts/goreleaser-cross.sh release '--snapshot' \"--skip=publish\"", "", [][]string{{"--snapshot", "--skip=publish"}}, 0, 0},
		{"escaped flags are dynamic", "bash scripts/goreleaser-cross.sh release --snap\\shot \"--s\\kip=publish\"", "", [][]string{{dynamicWord, dynamicWord}}, 0, 0},
		{"expanded flags are dynamic", "bash scripts/goreleaser-cross.sh release $FLAGS \"$X\"", "", [][]string{{dynamicWord, dynamicWord}}, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			step := map[string]string{"run": tc.run}
			if tc.stepIf != "" {
				step["if"] = tc.stepIf
			}
			wf, err := yaml.Marshal(map[string]any{"jobs": map[string]any{"j": map[string]any{"steps": []map[string]string{step}}}})
			require.NoError(t, err)
			path := t.TempDir() + "/wf.yml"
			require.NoError(t, os.WriteFile(path, wf, 0o600))
			got := parseWorkflowShell(t, path)
			assert.Equal(t, tc.releases, got.releases)
			assert.Len(t, got.conditional, tc.conditional)
			assert.Len(t, got.hostGoreleaser, tc.host)
		})
	}
}

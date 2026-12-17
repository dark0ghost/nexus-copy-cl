package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestCompletionScripts(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		var out, errBuf bytes.Buffer
		if code := ExecuteIO(&out, &errBuf, "completion", sh); code != 0 {
			t.Fatalf("completion %s exit code = %d, stderr: %s", sh, code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, "nexus-copy-cli") || !strings.Contains(got, "__complete") {
			t.Fatalf("completion %s must reference the binary and __complete, got: %s", sh, got)
		}
		if errBuf.Len() != 0 {
			t.Fatalf("completion %s must not write to stderr, got: %s", sh, errBuf.String())
		}
	}
}

func TestCompletionNoShell(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, "completion"); code != 0 {
		t.Fatalf("completion without arguments exit code = %d", code)
	}
	for _, want := range []string{"bash", "zsh", "fish", "powershell"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("completion usage must mention %s, got: %s", want, out.String())
		}
	}
	if errBuf.Len() != 0 {
		t.Fatalf("completion without arguments must not write to stderr, got: %s", errBuf.String())
	}
}

func TestCompletionUnknownShell(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, "completion", "tcsh"); code != 2 {
		t.Fatalf("completion tcsh exit code = %d, want 2", code)
	}
	want := `error: unsupported shell type "tcsh": bash, zsh, fish, powershell` + "\n"
	if errBuf.String() != want {
		t.Fatalf("stderr = %q, want %q", errBuf.String(), want)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing must be written to stdout, got: %s", out.String())
	}
}

func TestCompletionListed(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, "--help"); code != 0 {
		t.Fatalf("--help exit code = %d", code)
	}
	if want := "Commands:\n  completion  Generate the autocompletion script"; !strings.Contains(out.String(), want) {
		t.Fatalf("--help must list the completion command, got: %s", out.String())
	}
}

func TestCompletionShells(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, "completion", "tcsh"); code != 2 {
		t.Fatalf("completion tcsh exit code = %d, want 2", code)
	}
	want := `error: unsupported shell type "tcsh": bash, zsh, fish, powershell` + "\n"
	if errBuf.String() != want {
		t.Fatalf("stderr = %q, want %q", errBuf.String(), want)
	}

	for name, args := range map[string][]string{
		"no shell": {"completion"},
		"--help":   {"completion", "--help"},
		"-h":       {"completion", "-h"},
	} {
		out.Reset()
		errBuf.Reset()
		if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
			t.Fatalf("%s: exit code = %d, stderr: %s", name, code, errBuf.String())
		}
		got := out.String()
		for _, want := range []string{"nexus-copy-cli completion [command]", "bash", "zsh", "fish", "powershell", "--help"} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s: usage must mention %q, got: %s", name, want, got)
			}
		}
		if strings.Contains(got, "GLOBAL OPTIONS") {
			t.Fatalf("%s: usage must not show the root flags, got: %s", name, got)
		}
	}

	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		for _, args := range [][]string{{"completion", sh, "--help"}, {"completion", sh, "-h"}} {
			out.Reset()
			if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
				t.Fatalf("%v: exit code = %d", args, code)
			}
			got := out.String()
			// The help names the command that prints the script and
			// tells how to load it; it is not the script itself.
			if want := "nexus-copy-cli completion " + sh; !strings.Contains(got, want) || !strings.Contains(got, "completion "+sh+" >") && !strings.Contains(got, "completion "+sh+" |") {
				t.Fatalf("%v: help must say how to load the script, got: %s", args, got)
			}
			if strings.HasPrefix(got, "#") || strings.HasPrefix(got, "function ") {
				t.Fatalf("%v: help must not print the script, got: %s", args, got)
			}
		}
	}
}

func TestFlagCompletions(t *testing.T) {
	withStdin := func(t *testing.T, words string) string {
		t.Helper()
		orig := stdio.Reader
		stdio.Reader = func() io.Reader { return strings.NewReader(words) }
		t.Cleanup(func() { stdio.Reader = orig })

		var out, errBuf bytes.Buffer
		if code := ExecuteIO(&out, &errBuf, "completion", "__complete"); code != 0 {
			t.Fatalf("__complete exit code = %d, stderr: %s", code, errBuf.String())
		}
		return out.String()
	}

	got := withStdin(t, "--d\n")
	want := "--dest\n--dest-api\n--dest-password\n--dest-repository\n--dest-snapshot-repository\n--dest-url\n--dest-username\n--dry-run\n"
	if got != want {
		t.Fatalf("__complete --d =\n%s\nwant\n%s", got, want)
	}
	for name, words := range map[string]string{
		"unknown flag": "--x\n",
		"not a flag":   "g:a:v\n",
		"short flag":   "-\n",
		"after --":     "--source\n--\n--d\n",
		"empty input":  "\n",
	} {
		if got := withStdin(t, words); got != "" {
			t.Fatalf("%s: __complete printed %q", name, got)
		}
	}
	// A flag given earlier is still suggested.
	if got := withStdin(t, "--source\n--source-u\n"); got != "--source-url\n--source-username\n" {
		t.Fatalf("__complete --source-u = %q", got)
	}
}

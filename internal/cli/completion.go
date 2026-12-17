package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	urf "github.com/urfave/cli/v3"
)

// completionCommand returns the "completion" command that prints a shell
// completion script for nexus-copy-cli. The scripts complete flag names only;
// they query the hidden "__complete" subcommand, so the flag list is always
// the one of the running binary.
func completionCommand(stdout io.Writer) *urf.Command {
	scripts := map[string]string{
		"bash":       completionBash,
		"zsh":        completionZsh,
		"fish":       completionFish,
		"powershell": completionPowerShell,
	}
	shells := []string{"bash", "zsh", "fish", "powershell"}

	return &urf.Command{
		Name:      "completion",
		Usage:     "Generate the autocompletion script for nexus-copy-cli for the specified shell",
		ArgsUsage: "bash | zsh | fish | powershell",
		Hidden:    true,
		// Root flags are not accepted here, so the default template's
		// "global options" section would be misleading.
		CustomHelpTemplate: completionHelpTemplate,
		Writer:             stdout,
		Commands: []*urf.Command{
			{
				Name:   "__complete",
				Usage:  "Print flag names matching the last argument (used by the completion scripts)",
				Hidden: true,
				Action: func(_ context.Context, _ *urf.Command) error {
					// The root flags are parsed before the subcommand is
					// chosen, so a partial flag can only arrive via stdin.
					words, err := readLines(stdio.Reader())
					if err != nil {
						return err
					}
					writeFlagCompletions(stdout, words)
					return nil
				},
			},
		},
		Action: func(_ context.Context, cmd *urf.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				_, err := io.WriteString(stdout, completionUsage)
				return err
			}
			script, ok := scripts[args[0]]
			if !ok {
				return fmt.Errorf("unsupported shell type %q: %s", args[0], strings.Join(shells, ", "))
			}
			_, err := io.WriteString(stdout, script)
			return err
		},
	}
}

// completionUsage is printed by "completion" without a shell argument.
const completionUsage = `Generate the autocompletion script for nexus-copy-cli for the specified shell.
See each sub-command's help for details on how to use the generated script.

Usage:
  nexus-copy-cli completion [command]

Available Commands:
  bash        Generate the autocompletion script for bash
  fish        Generate the autocompletion script for fish
  powershell  Generate the autocompletion script for powershell
  zsh         Generate the autocompletion script for zsh

Use "nexus-copy-cli completion [command] --help" for more information about a command.
`

// completionHelpTemplate is the help text of the completion commands.
const completionHelpTemplate = `NAME:
   {{.FullName}} - {{.Usage}}

USAGE:
   {{.FullName}}{{if .ArgsUsage}} {{.ArgsUsage}}{{end}}

OPTIONS:
   --help, -h  show help
`

// stdio lets tests substitute the standard input of the completion command.
var stdio = struct {
	Reader func() io.Reader
}{Reader: func() io.Reader { return os.Stdin }}

// readLines returns the non-empty lines of r, one word per line.
func readLines(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var words []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line != "" {
			words = append(words, line)
		}
	}
	return words, nil
}

// flagCompletions returns the long names of the user flags in help order.
func flagCompletions() []string {
	var names []string
	for _, fl := range userFlags(&flags{}) {
		names = append(names, "--"+fl.Names()[0])
	}
	slices.Sort(names)
	return names
}

// writeFlagCompletions prints every flag that starts with the last word.
// Nothing is printed once "--" has been given or the last word is not a flag.
func writeFlagCompletions(w io.Writer, words []string) {
	if len(words) == 0 {
		return
	}
	prefix := words[len(words)-1]
	if !strings.HasPrefix(prefix, "--") || slices.Contains(words, "--") {
		return
	}
	for _, name := range flagCompletions() {
		if strings.HasPrefix(name, prefix) {
			fmt.Fprintln(w, name)
		}
	}
}

const completionBash = `# bash completion for nexus-copy-cli
__nexus_copy_cli_completions() {
    local cur
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    [[ "$cur" == -* ]] || return 0
    local IFS=$'\n'
    local reply
    reply="$(printf '%s\n' "${COMP_WORDS[@]:1:COMP_CWORD}" | "${COMP_WORDS[0]}" completion __complete 2>/dev/null)"
    [[ -n "$reply" ]] && COMPREPLY=($reply)
    return 0
}
complete -o default -F __nexus_copy_cli_completions nexus-copy-cli
`

const completionZsh = `#compdef nexus-copy-cli
# zsh completion for nexus-copy-cli
_nexus_copy_cli() {
    local -a reply
    if [[ "${words[CURRENT]}" == -* ]]; then
        reply=(${(f)"$(print -l -- ${words[1,CURRENT]} | nexus-copy-cli completion __complete 2>/dev/null)"})
        _describe -t flags 'flags' reply
    else
        _files
    fi
}
compdef _nexus_copy_cli nexus-copy-cli
`

const completionFish = `# fish completion for nexus-copy-cli
function __nexus_copy_cli_complete
    set -l tokens (commandline -opc) (commandline -ct)
    printf '%s\n' $tokens[2..-1] | command nexus-copy-cli completion __complete 2>/dev/null
end
complete -c nexus-copy-cli -f -a "(__nexus_copy_cli_complete)"
`

const completionPowerShell = `# PowerShell completion for nexus-copy-cli
Register-ArgumentCompleter -CommandName 'nexus-copy-cli' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    if (-not $wordToComplete.StartsWith('-')) { return }
    $tokens = @($commandAst.CommandElements | Select-Object -Skip 1 | ForEach-Object { $_.ToString() }) + @($wordToComplete)
    $tokens | & nexus-copy-cli completion __complete 2>$null | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterName', $_)
    }
}
`

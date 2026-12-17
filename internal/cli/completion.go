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

// shell describes one supported shell.
type shell struct {
	name   string
	script string
	// install tells how to load the script, for the session and for good.
	install string
}

var shells = []shell{
	{
		name:   "bash",
		script: completionBash,
		install: `To load completion in the current shell:

   source <(nexus-copy-cli completion bash)

To load it in every shell, write the script where bash-completion looks:

   nexus-copy-cli completion bash > /etc/bash_completion.d/nexus-copy-cli

(${HOME}/.local/share/bash-completion/completions or
/usr/local/etc/bash_completion.d with Homebrew on macOS).`,
	},
	{
		name:   "zsh",
		script: completionZsh,
		install: `The script must be in a directory of fpath under the name the
completion function has:

   nexus-copy-cli completion zsh > "${fpath[1]}/_nexus-copy-cli"

Then start a new shell. To use it in the current one without a file:

   source <(nexus-copy-cli completion zsh)
   compdef _nexus_copy_cli nexus-copy-cli`,
	},
	{
		name:   "fish",
		script: completionFish,
		install: `To load completion in the current session:

   nexus-copy-cli completion fish | source

To load it in every session:

   nexus-copy-cli completion fish > ~/.config/fish/completions/nexus-copy-cli.fish`,
	},
	{
		name:   "powershell",
		script: completionPowerShell,
		install: `To load completion in the current session:

   nexus-copy-cli completion powershell | Out-String | Invoke-Expression

To load it in every session, add the line to the profile:

   nexus-copy-cli completion powershell >> $PROFILE`,
	},
}

// completionCommand returns the "completion" command. The shells are
// handled in its action rather than as subcommands: the root command
// parses "--help" before a subcommand sees it, so help of a nested command
// cannot be left to the library.
//
// Each shell prints a completion script. The scripts complete flag names
// only; they query the hidden "__complete" subcommand, so the flag list is
// always the one of the running binary.
func completionCommand(stdout io.Writer) *urf.Command {
	return &urf.Command{
		Name:   "completion",
		Usage:  "Generate the autocompletion script for nexus-copy-cli for the specified shell",
		Writer: stdout,
		// The help is printed by the action: urfave would render the
		// flags of the root command as "global options", which the
		// command does not take.
		HideHelp: true,
		Commands: []*urf.Command{
			{
				Name:     "__complete",
				Usage:    "Print flag names matching the last argument (used by the completion scripts)",
				Hidden:   true,
				HideHelp: true,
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
			// "--help" is taken by the root command before this one runs:
			// it is read from there.
			wantsHelp := helpFlag.wanted(cmd.Root())
			// Without a shell, or asked for it: the list of shells.
			if len(args) == 0 || wantsHelp && !slices.ContainsFunc(shells, func(sh shell) bool { return sh.name == args[0] }) {
				_, err := io.WriteString(stdout, completionUsage())
				return err
			}
			for _, sh := range shells {
				if sh.name != args[0] {
					continue
				}
				if wantsHelp {
					_, err := io.WriteString(stdout, shellHelp(sh))
					return err
				}
				_, err := io.WriteString(stdout, sh.script)
				return err
			}
			return fmt.Errorf("unsupported shell type %q: %s", args[0], strings.Join(shellNames(), ", "))
		},
	}
}

// shellHelp is the help of "completion <shell>": how to load the script.
func shellHelp(sh shell) string {
	return `Generate the autocompletion script for the ` + sh.name + ` shell.

Usage:
  nexus-copy-cli completion ` + sh.name + ` [options]

The script completes flag names of nexus-copy-cli. It calls
"nexus-copy-cli completion __complete" on every Tab, so it does not need to
be regenerated when flags change.

` + sh.install + `
`
}

// completionUsage is printed by "completion" without a shell.
func completionUsage() string {
	var b strings.Builder
	b.WriteString(`Generate the autocompletion script for nexus-copy-cli for the specified shell.
See each sub-command's help for details on how to use the generated script.

Usage:
  nexus-copy-cli completion [command]

Available Commands:
`)
	names := shellNames()
	slices.Sort(names)
	for _, n := range names {
		b.WriteString("  " + n + strings.Repeat(" ", max(0, 12-len(n))) + "Generate the autocompletion script for " + n + "\n")
	}
	b.WriteString("\nUse \"nexus-copy-cli completion [command] --help\" for more information about a command.\n")
	return b.String()
}

func shellNames() []string {
	names := make([]string, 0, len(shells))
	for _, sh := range shells {
		names = append(names, sh.name)
	}
	return names
}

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

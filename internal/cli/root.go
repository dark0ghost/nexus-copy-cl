package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	urf "github.com/urfave/cli/v3"

	"nexus-copy-cli/internal/config"
	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/localrepo"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/report"
	"nexus-copy-cli/internal/transfer"
)

type exitCoder interface {
	error
	ExitCode() int
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *exitError) ExitCode() int { return e.code }

type flags struct {
	configPath string
	source     string
	dest       string

	sourceURL                string
	sourceRepository         string
	sourceSnapshotRepository string
	sourceAPI                string
	sourceUsername           string
	sourcePassword           string

	destURL                string
	destRepository         string
	destSnapshotRepository string
	destAPI                string
	destUsername           string
	destPassword           string

	file        string
	concurrency int
	overwrite   bool
	dryRun      bool
	retries     int
	timeout     time.Duration
	tempDir     string
	quiet       bool
	verbose     bool
}

// Version is the CLI version, set by main from the build-time ldflags value.
var Version = "dev"

const (
	rootName  = "nexus-copy-cli"
	rootUse   = "nexus-copy-cli [flags] groupId:artifactId:version..."
	rootShort = "Copy maven artifacts by GAV between Nexus Repository Manager 2/3 servers"
)

// builtinFlag is a bool flag for --help / --version that urfave/cli does not
// recognise as its own built-in flag: Get returns builtinValue instead of bool,
// so the library neither short-circuits on it nor reports it through cmd.Bool.
// The command action checks both flags itself, in the same order as before
// the migration: a flag parse error wins over --help, and --help wins over --version.
type builtinValue bool

type builtinFlag struct {
	urf.BoolFlag
}

// wanted reports whether the flag was given as true.
func (f *builtinFlag) wanted(cmd *urf.Command) bool {
	return cmd.Value(f.Name) == builtinValue(true)
}

func (f *builtinFlag) Get() any {
	return builtinValue(f.BoolFlag.Get().(bool))
}

func NewRoot(stdout, stderr io.Writer, state *runState) *urf.Command {
	f := &flags{}
	all := append(userFlags(f), builtinFlags()...)

	cmd := &urf.Command{
		Name:    rootName,
		Usage:   rootShort,
		Version: Version,
		// The tool takes GAV coordinates as positional arguments, so a
		// "help" subcommand must stay a plain argument.
		HideHelpCommand: true,
		Commands:        []*urf.Command{completionCommand(stdout)},
		// Combined short flags (-hv) work as before the migration.
		UseShortOptionHandling: true,
		Writer:                 stdout,
		ErrWriter:              stderr,
		// Errors are reported by ExecuteIO: no usage dump, no os.Exit.
		ExitErrHandler: func(context.Context, *urf.Command, error) {},
		// Flag errors are returned as is; ExecuteIO rewrites their messages.
		OnUsageError: func(_ context.Context, _ *urf.Command, err error, _ bool) error {
			return &usageError{err: err}
		},
		CustomRootCommandHelpTemplate: helpTemplate(all...),
		Flags:                         all,
		Action: func(_ context.Context, cmd *urf.Command) error {
			if helpFlag.wanted(cmd) {
				return urf.ShowRootCommandHelp(cmd)
			}
			if versionFlag.wanted(cmd) {
				urf.ShowVersion(cmd)
				return nil
			}
			state.runStarted = true
			return run(cmd, f, stdout, stderr)
		},
	}
	return cmd
}

func userFlags(f *flags) []urf.Flag {
	return []urf.Flag{
		&urf.StringFlag{Name: "config", Usage: "path to YAML config file (default: NEXUS_COPY_CONFIG or " + configHint() + ")", Destination: &f.configPath},
		&urf.StringFlag{Name: "source", Usage: "source server name from config", Destination: &f.source},
		&urf.StringFlag{Name: "dest", Usage: "destination server name from config", Destination: &f.dest},

		&urf.StringFlag{Name: "source-url", Usage: "source server base URL, or file:///path/to/a/local/repository (for example file://~/.m2/repository); repository, credentials and api are not used for a directory", Destination: &f.sourceURL},
		&urf.StringFlag{Name: "source-repository", Usage: "source repository name", Destination: &f.sourceRepository},
		&urf.StringFlag{Name: "source-api", Usage: "source Nexus version: auto, nexus2, nexus3", Destination: &f.sourceAPI},
		&urf.StringFlag{Name: "source-username", Usage: "source username", Destination: &f.sourceUsername},
		&urf.StringFlag{Name: "source-password", Usage: "source password", Destination: &f.sourcePassword},

		&urf.StringFlag{Name: "dest-url", Usage: "destination server base URL, or file:///path/to/a/local/repository; repository, credentials and api are not used for a directory", Destination: &f.destURL},
		&urf.StringFlag{Name: "dest-repository", Usage: "destination repository name", Destination: &f.destRepository},
		&urf.StringFlag{Name: "dest-snapshot-repository", Usage: "destination repository for SNAPSHOT versions", Destination: &f.destSnapshotRepository},
		&urf.StringFlag{Name: "dest-api", Usage: "destination Nexus version: auto, nexus2, nexus3", Destination: &f.destAPI},
		&urf.StringFlag{Name: "dest-username", Usage: "destination username", Destination: &f.destUsername},
		&urf.StringFlag{Name: "dest-password", Usage: "destination password", Destination: &f.destPassword},

		&urf.StringFlag{Name: "file", Usage: "file with GAV list, one per line, # comments", Destination: &f.file},
		&urf.IntFlag{Name: "concurrency", Usage: "parallel transfers (default 8)", Destination: &f.concurrency},
		&urf.BoolFlag{Name: "overwrite", Usage: "upload even if the file already exists on destination", Destination: &f.overwrite},
		&urf.BoolFlag{Name: "dry-run", Usage: "show the plan without transferring", Destination: &f.dryRun},
		&urf.IntFlag{Name: "retries", Value: 3, Usage: "retries per download/upload on network errors and 5xx", Destination: &f.retries},
		&urf.DurationFlag{Name: "timeout", Value: 30 * time.Minute, Usage: "per-file download/upload timeout", Destination: &f.timeout},
		&urf.StringFlag{Name: "temp-dir", Usage: "temp directory for downloads (default: system temp)", Destination: &f.tempDir},
		&urf.BoolFlag{Name: "quiet", Usage: "only errors and summary", Destination: &f.quiet},
		&urf.BoolFlag{Name: "verbose", Usage: "debug logging to stderr", Destination: &f.verbose},
	}
}

var (
	helpFlag    = &builtinFlag{BoolFlag: urf.BoolFlag{Name: "help", Aliases: []string{"h"}, Usage: "help for nexus-copy-cli"}}
	versionFlag = &builtinFlag{BoolFlag: urf.BoolFlag{Name: "version", Aliases: []string{"v"}, Usage: "version for nexus-copy-cli"}}
)

func builtinFlags() []urf.Flag {
	return []urf.Flag{helpFlag, versionFlag}
}

// helpTemplate renders the help text in the layout used before the migration.
// Keep the root help layout: commands are hidden and not listed here.
// The flags are static, so their lines are rendered here rather than by a
// urfave/cli template.
func helpTemplate(flags ...urf.Flag) string {
	slices.SortStableFunc(flags, func(a, b urf.Flag) int {
		return strings.Compare(a.Names()[0], b.Names()[0])
	})
	type line struct{ left, usage string }
	var lines []line
	maxlen := 0
	for _, fl := range flags {
		var l line
		names := fl.Names()
		if len(names) > 1 {
			l.left = fmt.Sprintf("  -%s, --%s", names[1], names[0])
		} else {
			l.left = fmt.Sprintf("      --%s", names[0])
		}
		if kind := flagKind(fl); kind != "" {
			l.left += " " + kind
		}
		usage := ""
		if doc, ok := fl.(interface{ GetUsage() string }); ok {
			usage = doc.GetUsage()
		}
		l.usage = usage + flagDefault(fl)
		if len(l.left) > maxlen {
			maxlen = len(l.left)
		}
		lines = append(lines, l)
	}
	var b strings.Builder
	b.WriteString(rootShort + "\n\nUsage:\n  " + rootUse + "\n\nCommands:\n  completion\t" +
		completionCommand(io.Discard).Usage + "\n\nFlags:\n")
	for _, l := range lines {
		b.WriteString(l.left + " " + strings.Repeat(" ", maxlen-len(l.left)+1) + " " + l.usage + "\n")
	}
	// The text goes through text/template: keep braces of the config path literal.
	return strings.ReplaceAll(b.String(), "{{", "{{\"{{\"}}")
}

func flagKind(fl urf.Flag) string {
	switch fl.(type) {
	case *urf.StringFlag:
		return "string"
	case *urf.IntFlag:
		return "int"
	case *urf.DurationFlag:
		return "duration"
	}
	return ""
}

// flagDefault mirrors the "(default X)" suffix shown for non-zero defaults.
func flagDefault(fl urf.Flag) string {
	switch v := fl.Get().(type) {
	case string:
		if v != "" {
			return fmt.Sprintf(" (default %q)", v)
		}
	case int:
		if v != 0 {
			return fmt.Sprintf(" (default %d)", v)
		}
	case time.Duration:
		if v != 0 {
			return fmt.Sprintf(" (default %s)", v)
		}
	case bool:
		if v {
			return " (default true)"
		}
	}
	return ""
}

func configHint() string {
	p, err := config.DefaultPath()
	if err != nil {
		return "user config dir"
	}
	return p
}

func kindOf(api string) nexus.Kind {
	switch api {
	case config.APINexus2:
		return nexus.KindNexus2
	case config.APINexus3:
		return nexus.KindNexus3
	default:
		return nexus.KindAuto
	}
}

func overrides(cmd *urf.Command, f *flags) config.Overrides {
	ov := config.Overrides{}
	set := func(name string, dst *string, val string) {
		if cmd.IsSet(name) {
			*dst = val
		}
	}
	set("source-url", &ov.Source.URL, f.sourceURL)
	set("source-repository", &ov.Source.Repository, f.sourceRepository)
	set("source-api", &ov.Source.API, f.sourceAPI)
	set("source-username", &ov.Source.Username, f.sourceUsername)
	set("source-password", &ov.Source.Password, f.sourcePassword)
	set("dest-url", &ov.Dest.URL, f.destURL)
	set("dest-repository", &ov.Dest.Repository, f.destRepository)
	set("dest-snapshot-repository", &ov.Dest.SnapshotRepository, f.destSnapshotRepository)
	set("dest-api", &ov.Dest.API, f.destAPI)
	set("dest-username", &ov.Dest.Username, f.destUsername)
	set("dest-password", &ov.Dest.Password, f.destPassword)
	if cmd.IsSet("concurrency") {
		ov.Concurrency = f.concurrency
		ov.ConcurrencySet = true
	}
	return ov
}

func parseInputs(args []string, file string) ([]gav.GAV, error) {
	var fromArgs []gav.GAV
	for i, a := range args {
		g, err := gav.Parse(a)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", i+1, err)
		}
		fromArgs = append(fromArgs, g)
	}
	var fromFile []gav.GAV
	if file != "" {
		var err error
		fromFile, err = gav.ParseFile(file)
		if err != nil {
			return nil, err
		}
	}
	gs := gav.Merge(fromArgs, fromFile)
	if len(gs) == 0 {
		return nil, errors.New("no GAVs given: pass groupId:artifactId:version arguments or use --file PATH (see --help)")
	}
	return gs, nil
}

func run(cmd *urf.Command, f *flags, stdout, stderr io.Writer) error {
	args := cmd.Args().Slice()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(f.configPath)
	if err != nil {
		return &exitError{code: 2, err: err}
	}
	gs, err := parseInputs(args, f.file)
	if err != nil {
		return &exitError{code: 2, err: err}
	}
	srcCfg, dstCfg, concurrency, err := config.Resolve(f.source, f.dest, overrides(cmd, f), os.Getenv, cfg)
	if err != nil {
		return &exitError{code: 2, err: err}
	}
	if err := config.Validate(srcCfg, dstCfg, concurrency); err != nil {
		return &exitError{code: 2, err: err}
	}
	if f.retries < 0 {
		return &exitError{code: 2, err: fmt.Errorf("retries: must be >= 0, got %d", f.retries)}
	}

	log := newLogger(stderr, f.verbose)
	hc := &http.Client{}
	dstURL := config.NormalizeURL(dstCfg.URL)
	src, err := newClient(srcCfg, hc, log)
	if err != nil {
		return &exitError{code: 2, err: err}
	}
	dst, err := newClient(dstCfg, hc, log)
	if err != nil {
		return &exitError{code: 2, err: err}
	}

	var dstSnapshot nexus.Client
	if dstCfg.SnapshotRepository != "" {
		dstSnapshot = nexus.New(dstURL, dstCfg.SnapshotRepository, kindOf(dstCfg.API), dstCfg.Username, dstCfg.Password, hc, log)
	}
	dest := transfer.Dest{Client: dst, SnapshotClient: dstSnapshot, Repo: dstCfg.Repository, SnapshotRepo: dstCfg.SnapshotRepository}
	var targets []transfer.RepoTarget
	anySnapshot := false
	for _, g := range gs {
		if g.IsSnapshot() {
			anySnapshot = true
			break
		}
	}
	targets = append(targets, transfer.RepoTarget{Name: dstCfg.Repository, Snapshot: false})
	if anySnapshot {
		// Without a snapshot repository snapshots go to the main one, which
		// must then accept them.
		if dstCfg.SnapshotRepository != "" {
			targets = append(targets, transfer.RepoTarget{Name: dstCfg.SnapshotRepository, Snapshot: true})
		} else {
			targets = append(targets, transfer.RepoTarget{Name: dstCfg.Repository, Snapshot: true})
		}
	}
	if err := transfer.Preflight(ctx, dst, targets); err != nil {
		return &exitError{code: 2, err: err}
	}

	rep := report.New(stderr, f.quiet)
	plan, err := transfer.ResolveAll(ctx, src, gs, dest, concurrency)
	if err != nil {
		if ctx.Err() != nil {
			return &exitError{code: 130, err: errors.New("interrupted")}
		}
		return &exitError{code: 1, err: err}
	}
	for _, ge := range plan.GAVErrors {
		rep.GAVFailed(ge.GAV.String(), ge.Err)
	}

	if f.dryRun {
		failed := len(plan.GAVErrors)
		if err := transfer.Decide(ctx, dest, plan.Items, f.overwrite); err != nil && ctx.Err() == nil {
			return &exitError{code: 1, err: err}
		}
		copied, skipped := 0, 0
		for _, item := range plan.Items {
			switch {
			case item.Err != nil:
				failed++
				rep.Failed(item, item.Err)
			case item.Decision == transfer.DecisionSkip:
				skipped++
				fmt.Fprintf(stdout, "WOULD SKIP %s\n", displayPath(item))
			case item.Optional && !sourceHas(ctx, src, item):
				// The engine drops it too: a checksum the source does not have.
				skipped++
				fmt.Fprintf(stdout, "WOULD SKIP %s (not on source)\n", displayPath(item))
			default:
				copied++
				fmt.Fprintf(stdout, "WOULD COPY %s (%s)\n", displayPath(item), report.HumanBytes(item.File.Size))
			}
		}
		fmt.Fprintf(stdout, "would copy: %d\nwould skip: %d\n", copied, skipped)
		if failed > 0 {
			return &exitError{code: 1, err: nil}
		}
		return nil
	}

	tempDir := f.tempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	} else if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return &exitError{code: 2, err: fmt.Errorf("temp-dir: %w", err)}
	}

	engine := &transfer.Engine{
		Src:         src,
		Dst:         dst,
		DstSnapshot: dstSnapshot,
		Retrier:     transfer.DefaultRetrier(f.retries),
		TempDir:     tempDir,
		Timeout:     f.timeout,
		Concurrency: concurrency,
		Overwrite:   f.overwrite,
		Progress:    rep,
	}
	stats := engine.Run(ctx, plan)
	rep.Summary()

	if stats.Aborted {
		repo := dstCfg.Repository
		if anySnapshot && dstCfg.SnapshotRepository != "" {
			repo += ", " + dstCfg.SnapshotRepository
		}
		return &exitError{code: 2, err: fmt.Errorf("destination authorization failed for %s (repositories: %s): check deploy permissions", dstURL, repo)}
	}
	if ctx.Err() != nil {
		return &exitError{code: 130, err: errors.New("interrupted")}
	}
	if stats.Failed+len(plan.GAVErrors) > 0 {
		return &exitError{code: 1, err: nil}
	}
	return nil
}

// newClient returns a Nexus client, or a local directory for file:// URLs.
func newClient(s config.Server, hc *http.Client, log *slog.Logger) (nexus.Client, error) {
	if config.IsLocal(s) {
		u, err := url.Parse(s.URL)
		if err != nil {
			return nil, fmt.Errorf("invalid URL %q: %w", s.URL, err)
		}
		return localrepo.New(filepath.FromSlash(u.Path))
	}
	return nexus.New(config.NormalizeURL(s.URL), s.Repository, kindOf(s.API), s.Username, s.Password, hc, log), nil
}

// displayPath is where the file lands: "repo/path", or just the path for a
// local directory, which has a single root.
func displayPath(item *transfer.PlanItem) string {
	if item.DestRepo == "" {
		return item.File.Path
	}
	return item.DestRepo + "/" + item.File.Path
}

// sourceHas reports whether the source has an optional file. It reads rather
// than stats: a checksum is small, and Stat of it may answer for its file.
func sourceHas(ctx context.Context, src nexus.Client, item *transfer.PlanItem) bool {
	_, err := src.ReadSmall(ctx, item.File.Path, 4096)
	return err == nil
}

func newLogger(stderr io.Writer, verbose bool) *slog.Logger {
	level := slog.LevelWarn
	if verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
}

type runState struct {
	runStarted bool
}

// usageError marks a flag parsing error, as opposed to an error of the run.
type usageError struct {
	err error
}

func (e *usageError) Error() string { return e.err.Error() }

func (e *usageError) Unwrap() error { return e.err }

// invalidValueRe matches the urfave/cli message for a value that a flag
// could not parse.
var invalidValueRe = regexp.MustCompile(`^invalid value ("(?:[^"\\]|\\.)*") for flag -([^:]+): (.*)$`)

// normalizeUsageError rewrites urfave/cli flag parsing errors into the
// messages the CLI printed before the migration. args are the arguments the
// command was run with (without the program name).
func normalizeUsageError(cmd *urf.Command, err error, args []string) error {
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag provided but not defined: -"); ok {
		// urfave/cli drops the leading dashes, so the original token tells a
		// long flag from a shorthand flag or a group of them (-vx).
		if len(name) == 1 {
			if slices.Contains(args, "--"+name) {
				return fmt.Errorf("unknown flag: --%s", name)
			}
			return unknownShorthand(rune(name[0]), name)
		}
		if slices.Contains(args, "-"+name) {
			// A group of shorthand flags: the first unknown letter is reported.
			for i, c := range name {
				if cmd.Value(string(c)) == nil {
					return unknownShorthand(c, name[i:])
				}
			}
		}
		return fmt.Errorf("unknown flag: --%s", name)
	}
	if m := invalidValueRe.FindStringSubmatch(msg); m != nil {
		quoted, name, reason := m[1], m[2], m[3]
		// urfave/cli hides the reason for bool flags; it is always this one.
		if _, isBool := cmd.Value(name).(bool); isBool && reason == "parse error" {
			reason = fmt.Sprintf("strconv.ParseBool: parsing %s: invalid syntax", quoted)
		}
		return fmt.Errorf("invalid argument %s for %q flag: %s", quoted, "--"+name, reason)
	}
	return err
}

// unknownShorthand reports the letter c of the single-dash token.
func unknownShorthand(c rune, token string) error {
	return fmt.Errorf("unknown shorthand flag: %q in -%s", c, token)
}

func ExecuteIO(stdout, stderr io.Writer, args ...string) int {
	state := &runState{}
	cmd := NewRoot(stdout, stderr, state)
	// Run takes os.Args-style arguments: the program name comes first.
	err := cmd.Run(context.Background(), append([]string{rootName}, args...))
	if err == nil {
		return 0
	}
	var ue *usageError
	if errors.As(err, &ue) {
		err = normalizeUsageError(cmd, ue.err, args)
	}
	var ec exitCoder
	if errors.As(err, &ec) {
		if ec.Error() != "" {
			fmt.Fprintln(stderr, "error:", ec.Error())
		}
		return ec.ExitCode()
	}
	if state.runStarted {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintln(stderr, "error:", err)
	return 2
}

func Execute() int {
	return ExecuteIO(os.Stdout, os.Stderr, os.Args[1:]...)
}

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	archsync "github.com/azohra/gopro-yank/internal/sync"
	"github.com/azohra/gopro-yank/internal/tui"
	"github.com/charmbracelet/x/term"
)

type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e exitError) Unwrap() error { return e.err }

// App holds injectable I/O and dependencies for the gopro-yank CLI.
type App struct {
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	Version       string
	ClientOptions []gopro.Option
	IsInteractive func() bool
	OpenURL       func(string) error
	RunTUI        func(ctx context.Context, demo bool) error
}

// NewApp returns an App wired to standard OS I/O, browser launching, and the Bubble Tea TUI.
func NewApp(version string) *App {
	app := &App{
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		Version:       version,
		IsInteractive: terminalIsInteractive,
		OpenURL:       tui.OpenURL,
	}
	app.RunTUI = func(ctx context.Context, demo bool) error {
		return tui.Run(ctx, tui.Options{
			Version:       app.Version,
			Demo:          demo,
			ClientOptions: app.ClientOptions,
		})
	}
	return app
}

// Main runs the CLI with standard OS I/O and returns a process exit code.
func Main(ctx context.Context, args []string, version string) int {
	return NewApp(version).Run(ctx, args)
}

func (a *App) defaults() {
	if a.Stdin == nil {
		a.Stdin = os.Stdin
	}
	if a.Stdout == nil {
		a.Stdout = os.Stdout
	}
	if a.Stderr == nil {
		a.Stderr = os.Stderr
	}
	if a.Version == "" {
		a.Version = "dev"
	}
	if a.IsInteractive == nil {
		a.IsInteractive = terminalIsInteractive
	}
	if a.OpenURL == nil {
		a.OpenURL = tui.OpenURL
	}
	if a.RunTUI == nil {
		a.RunTUI = func(ctx context.Context, demo bool) error {
			return tui.Run(ctx, tui.Options{
				Version:       a.Version,
				Demo:          demo,
				ClientOptions: a.ClientOptions,
			})
		}
	}
}

// Run executes the CLI command and returns a process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	a.defaults()
	err := a.dispatch(ctx, args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if errors.Is(err, tui.ErrInterrupted) {
		return 130
	}
	var exit exitError
	if errors.As(err, &exit) {
		if exit.err != nil {
			_, _ = fmt.Fprintln(a.Stderr, "gopro-yank:", exit.err)
		}
		return exit.code
	}
	_, _ = fmt.Fprintln(a.Stderr, "gopro-yank:", err)
	return 1
}

func (a *App) usage() {
	_, _ = fmt.Fprint(a.Stdout, `gopro-yank — bring your GoPro library home

Usage:
  gopro-yank                    Open the interactive app
  gopro-yank --demo             Explore the interactive app with sample data
  gopro-yank library [options]  Inspect your library without downloading
  gopro-yank archive [options]  Archive or resume available originals
  gopro-yank verify [options]   Check every archived file
  gopro-yank status [options]   Show local archive summary
  gopro-yank list [options]     List items in a local archive
  gopro-yank report [options]   Generate the offline HTML report
  gopro-yank skip [options]     Mark items for manual export

Account:
  gopro-yank login [options]    Connect without the interactive app

Flags:
  --version, -v                 Print version
  --help, -h                    Show this help

Run gopro-yank <command> --help for command options.
`)
}

func (a *App) newFlagSet(name string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

func (a *App) parseFlags(flags *flag.FlagSet, args []string, header string) error {
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		if header != "" {
			_, _ = fmt.Fprintln(a.Stdout, header)
		}
		flags.SetOutput(a.Stdout)
		flags.PrintDefaults()
		flags.SetOutput(io.Discard)
		return flag.ErrHelp
	}
	if err != nil {
		return exitError{code: 2, err: err}
	}
	return nil
}

func (a *App) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		if a.IsInteractive() {
			return a.RunTUI(ctx, false)
		}
		a.usage()
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		a.usage()
		return nil
	case "-v", "--version", "version":
		_, _ = fmt.Fprintf(a.Stdout, "gopro-yank %s\n", a.Version)
		return nil
	case "--demo":
		if a.IsInteractive() {
			return a.RunTUI(ctx, true)
		}
		return errors.New("--demo requires an interactive terminal")
	case "library":
		return a.libraryCommand(ctx, args[1:])
	case "archive", "pull":
		return a.archiveCommand(ctx, args[1:])
	case "verify":
		return a.verifyCommand(ctx, args[1:])
	case "status":
		return a.statusCommand(args[1:])
	case "list":
		return a.listCommand(args[1:])
	case "report":
		return a.reportCommand(args[1:])
	case "skip":
		return a.skipCommand(args[1:])
	case "login":
		return a.loginCommand(ctx, args[1:])
	default:
		a.usage()
		return exitError{code: 2, err: fmt.Errorf("unknown command: %s", strconv.Quote(args[0]))}
	}
}

func (a *App) readPrompt(reader *bufio.Reader, label string) (string, error) {
	_, _ = fmt.Fprint(a.Stdout, label)
	value, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" && errors.Is(err, io.EOF) {
		return "", err
	}
	return trimmed, nil
}

func readClipboard() string {
	var commands [][]string
	switch runtime.GOOS {
	case "darwin":
		commands = [][]string{{"pbpaste"}}
	case "windows":
		commands = [][]string{{"powershell", "-NoProfile", "-Command", "Get-Clipboard"}}
	default:
		commands = [][]string{{"wl-paste", "--no-newline"}, {"xclip", "-selection", "clipboard", "-o"}, {"xsel", "--clipboard", "--output"}}
	}
	for _, parts := range commands {
		if _, err := exec.LookPath(parts[0]); err != nil {
			continue
		}
		if output, err := exec.Command(parts[0], parts[1:]...).Output(); err == nil {
			return strings.TrimSpace(string(output))
		}
	}
	return ""
}

func (a *App) captureCredential(reader *bufio.Reader, label string, paste bool) (string, error) {
	if !paste {
		_, _ = fmt.Fprintf(a.Stdout, "Copy %s in the browser, then press Enter here: ", label)
		if _, err := reader.ReadString('\n'); err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if value := readClipboard(); value != "" {
			_, _ = fmt.Fprintf(a.Stdout, "captured %d characters\n", len(value))
			return value, nil
		}
		_, _ = fmt.Fprintln(a.Stdout, "Clipboard unavailable; paste directly instead.")
	}
	return a.readPrompt(reader, label+": ")
}

func (a *App) loginCommand(ctx context.Context, args []string) error {
	flags := a.newFlagSet("login")
	envPath := flags.String("env-file", gopro.DefaultEnvFile(), "saved GoPro login")
	noBrowser := flags.Bool("no-browser", false, "paste a login token instead")
	paste := flags.Bool("paste", false, "paste the login token instead of reading the clipboard")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank login [options]"); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(a.Stdout, "GoPro Yank login")
	var token string
	var err error
	if !*noBrowser && !*paste {
		_, _ = fmt.Fprintln(a.Stdout, "\nOpening a separate GoPro sign-in window...\nSign in there. GoPro Yank never sees your password.")
		token, err = gopro.LoginInBrowser(ctx)
		if err != nil {
			return fmt.Errorf("automatic sign-in failed: %w; use gopro-yank login --no-browser for the manual option", err)
		}
	} else {
		_, _ = fmt.Fprintln(a.Stdout, "\nSign in at gopro.com, then copy gp_access_token from the browser's cookies.\nYou may also paste a Cookie header containing it.")
		if !*noBrowser {
			_ = a.OpenURL(gopro.MediaLibraryURL)
		}
		reader := bufio.NewReader(a.Stdin)
		value, captureErr := a.captureCredential(reader, "gp_access_token", *paste)
		if captureErr != nil {
			return captureErr
		}
		token = gopro.ParseCredential(value, "gp_access_token")
		if token == "" {
			return errors.New("gp_access_token was not found")
		}
	}
	_, _ = fmt.Fprintln(a.Stdout, "Checking the connection...")
	_, user, err := gopro.Connect(ctx, token, "", a.ClientOptions...)
	if err != nil {
		return err
	}
	if err := gopro.SaveCredentials(*envPath, token, user); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(a.Stdout, "Connected to GoPro\nLogin saved on this computer\nNext: gopro-yank library")
	return nil
}

func (a *App) archiveCommand(ctx context.Context, args []string) error {
	flags := a.newFlagSet("archive")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	envPath := flags.String("env-file", gopro.DefaultEnvFile(), "saved GoPro login")
	parallel := flags.Int("parallel", 8, "downloads to run at once")
	perPage := flags.Int("per-page", 100, "GoPro items requested at once")
	ignoreSpace := flags.Bool("ignore-space-check", false, "continue when the disk-space check fails")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank archive [options]"); err != nil {
		return err
	}
	lastStage := ""
	result, err := archsync.ArchiveLibrary(ctx, archsync.ArchiveOptions{
		Root:             *out,
		EnvPath:          *envPath,
		Parallel:         *parallel,
		PerPage:          *perPage,
		IgnoreSpaceCheck: *ignoreSpace,
		ClientOptions:    a.ClientOptions,
	}, func(event archsync.ArchiveEvent) {
		if event.Stage != "" && event.Stage != lastStage {
			_, _ = fmt.Fprintln(a.Stdout, event.Stage+"...")
			lastStage = event.Stage
		}
		if event.Result != nil {
			switch event.Result.Status {
			case "ok":
				_, _ = fmt.Fprintf(a.Stdout, "✓ %d/%d · %s · %s\n", event.Current, event.Total, event.Result.MediaID, archive.HumanBytes(event.Result.Bytes))
			case "skip":
				_, _ = fmt.Fprintf(a.Stdout, "· %d/%d · %s · already archived\n", event.Current, event.Total, event.Result.MediaID)
			case "canceled":
				_, _ = fmt.Fprintf(a.Stdout, "– %d/%d · %s · stopped\n", event.Current, event.Total, event.Result.MediaID)
			case "auth":
				_, _ = fmt.Fprintf(a.Stdout, "✗ %s · sign-in expired (%s)\n", event.Result.MediaID, event.Result.Info)
			default:
				_, _ = fmt.Fprintf(a.Stdout, "✗ %s · %s\n", event.Result.MediaID, event.Result.Info)
			}
		}
		if event.Inspection != nil {
			inspection := event.Inspection
			_, _ = fmt.Fprintf(a.Stdout, "GoPro: %d original(s) · %d archived · %d to archive (%s) · %d need manual export\n",
				inspection.Total, inspection.Archived, inspection.Remaining, archive.HumanBytes(inspection.RemainingBytes), inspection.Manual)
		}
	})
	if result.Transferred > 0 {
		_, _ = fmt.Fprintf(a.Stdout, "Transferred %s in %s\n", archive.HumanBytes(result.Transferred), result.Elapsed.Round(time.Second))
	}
	if result.ReportPath != "" {
		a.printSummaryValues(result.Summary, &result.Verification)
		_, _ = fmt.Fprintf(a.Stdout, "Offline report: %s\n", result.ReportPath)
	}
	if errors.Is(err, archsync.ErrArchiveIncomplete) {
		return exitError{code: 1}
	}
	if err != nil && ctx.Err() != nil {
		return exitError{code: 130, err: err}
	}
	return err
}

func (a *App) printLibraryInspection(inspection archsync.LibraryInspection) {
	_, _ = fmt.Fprintf(a.Stdout, "GoPro library: %d original(s), %s", inspection.Total, archive.HumanBytes(inspection.TotalBytes))
	if inspection.Earliest != "" {
		_, _ = fmt.Fprintf(a.Stdout, " · %s to %s", inspection.Earliest, inspection.Latest)
	}
	_, _ = fmt.Fprintln(a.Stdout)
	kinds := make([]string, 0, len(inspection.Types))
	for kind := range inspection.Types {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		_, _ = fmt.Fprintf(a.Stdout, "  %-18s %d\n", kind, inspection.Types[kind])
	}
	_, _ = fmt.Fprintf(a.Stdout, "Archive: %d saved · %d remaining (%s) · %d need manual export\n",
		inspection.Archived, inspection.Remaining, archive.HumanBytes(inspection.RemainingBytes), inspection.Manual)
	_, _ = fmt.Fprintln(a.Stdout, "Nothing was downloaded.")
}

func (a *App) libraryCommand(ctx context.Context, args []string) error {
	flags := a.newFlagSet("library")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	envPath := flags.String("env-file", gopro.DefaultEnvFile(), "saved GoPro login")
	perPage := flags.Int("per-page", 100, "GoPro items requested at once")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank library [options]"); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(a.Stdout, "Reading your GoPro library...")
	inspection, err := archsync.InspectLibrary(ctx, *out, *envPath, *perPage, a.ClientOptions...)
	if err != nil {
		return err
	}
	a.printLibraryInspection(inspection)
	_, _ = fmt.Fprintln(a.Stdout, "Next: gopro-yank archive")
	return nil
}

func (a *App) printSummaryValues(summary archive.Summary, verification *archive.VerificationResult) {
	_, _ = fmt.Fprintf(a.Stdout, "Archive: %d original(s), %d file(s), %s saved, %d need manual export, %d need attention\n",
		summary.Archived, summary.Files, archive.HumanBytes(summary.Bytes), summary.Manual, summary.Blockers)
	if verification != nil {
		if verification.OK() {
			_, _ = fmt.Fprintln(a.Stdout, "File check: passed")
		} else {
			_, _ = fmt.Fprintf(a.Stdout, "File check: %d issue(s)\n", len(verification.Issues))
		}
	}
	_, _ = fmt.Fprintln(a.Stdout, summary.Verdict(verification).Text)
}

func (a *App) statusCommand(args []string) error {
	flags := a.newFlagSet("status")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank status [options]"); err != nil {
		return err
	}
	arch, err := archive.Open(*out)
	if err != nil {
		return err
	}
	a.printSummaryValues(arch.Summary(), nil)
	return nil
}

func (a *App) verifyCommand(ctx context.Context, args []string) error {
	flags := a.newFlagSet("verify")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	envPath := flags.String("env-file", gopro.DefaultEnvFile(), "saved GoPro login")
	source := flags.Bool("source", false, "compare with your current GoPro library")
	replica := flags.String("replica", "", "copied archive folder")
	perPage := flags.Int("per-page", 100, "GoPro items requested at once")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank verify [options]"); err != nil {
		return err
	}
	if *source {
		err := archsync.RefreshSnapshot(ctx, *out, *envPath, *perPage, func(event archsync.ArchiveEvent) {
			if event.Stage != "" {
				_, _ = fmt.Fprintln(a.Stdout, event.Stage+"...")
			}
		}, a.ClientOptions...)
		if err != nil {
			return err
		}
	}
	result, verifyErr := archsync.VerifyArchive(ctx, *out, *replica)
	if verifyErr != nil && !errors.Is(verifyErr, archsync.ErrArchiveIncomplete) {
		return verifyErr
	}
	_, _ = fmt.Fprintf(a.Stdout, "Checked %d item(s), %d file(s), %s\n",
		result.Verification.CheckedItems, result.Verification.CheckedFiles, archive.HumanBytes(result.Verification.CheckedBytes))
	for _, issue := range result.Verification.Issues {
		_, _ = fmt.Fprintf(a.Stdout, "%s · %s · %s · %s\n", issue.MediaID, issue.Kind, issue.Path, issue.Message)
	}
	a.printSummaryValues(result.Summary, &result.Verification)
	if errors.Is(verifyErr, archsync.ErrArchiveIncomplete) {
		return exitError{code: 1}
	}
	return nil
}

func (a *App) listCommand(args []string) error {
	flags := a.newFlagSet("list")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	pending := flags.Bool("pending", false, "only items needing attention")
	done := flags.Bool("done", false, "only successfully checked items")
	asJSON := flags.Bool("json", false, "JSON lines")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank list [options]"); err != nil {
		return err
	}
	if *pending && *done {
		return exitError{code: 2, err: errors.New("--pending and --done are mutually exclusive")}
	}
	arch, err := archive.Open(*out)
	if err != nil {
		return err
	}
	for _, record := range arch.Items() {
		bad := record.Integrity != nil && record.Integrity.Status == "failed"
		if *pending && record.Status == "archived" && !bad {
			continue
		}
		if *done && (record.Status != "archived" || bad) {
			continue
		}
		if *asJSON {
			payload, err := json.Marshal(record)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintln(a.Stdout, string(payload))
		} else {
			_, _ = fmt.Fprintf(a.Stdout, "%-10s %-10s %-24s %10s  %s\n",
				record.Status, firstDate(record.CapturedAt, record.CreatedAt), record.Filename, archive.HumanBytes(record.FileSize), record.MediaID)
		}
	}
	return nil
}

func firstDate(values ...string) string {
	for _, value := range values {
		if archive.DatePath(value) != "_unsorted" {
			return value[:10]
		}
	}
	return "—"
}

func (a *App) reportCommand(args []string) error {
	flags := a.newFlagSet("report")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	open := flags.Bool("open", false, "open report in browser")
	if err := a.parseFlags(flags, args, "Usage: gopro-yank report [options]"); err != nil {
		return err
	}
	arch, err := archive.Open(*out)
	if err != nil {
		return err
	}
	reportPath, err := archive.RenderReport(arch, nil)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(a.Stdout, reportPath)
	if *open {
		target, err := tui.FileURL(reportPath)
		if err != nil {
			return err
		}
		return a.OpenURL(target)
	}
	return nil
}

func (a *App) skipCommand(args []string) error {
	flags := a.newFlagSet("skip")
	out := flags.String("out", archive.DefaultRoot(), "archive folder")
	reason := flags.String("reason", "", "why this item needs manual handling")
	const header = "Usage: gopro-yank skip [options] <media-id>..."

	var ids []string
	remaining := args
	for len(remaining) > 0 {
		if remaining[0] == "--" {
			ids = append(ids, remaining[1:]...)
			break
		}
		if !strings.HasPrefix(remaining[0], "-") || remaining[0] == "-" {
			ids = append(ids, remaining[0])
			remaining = remaining[1:]
			continue
		}
		if err := a.parseFlags(flags, remaining, header); err != nil {
			return err
		}
		tail := flags.Args()
		consumed := len(remaining) - len(tail)
		if consumed > 0 && remaining[consumed-1] == "--" {
			ids = append(ids, tail...)
			break
		}
		remaining = tail
	}

	if strings.TrimSpace(*reason) == "" || len(ids) == 0 {
		return exitError{code: 2, err: errors.New("--reason and at least one media ID are required")}
	}
	arch, err := archive.Open(*out)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := arch.MarkManual(id, *reason); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(a.Stdout, "manual %s · %s\n", id, *reason)
	}
	_, err = archive.RenderReport(arch, nil)
	return err
}

func terminalIsInteractive() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

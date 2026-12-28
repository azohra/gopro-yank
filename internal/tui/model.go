package tui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	archsync "github.com/azohra/gopro-yank/internal/sync"
)

type screen int

const (
	screenHome screen = iota
	screenLibrary
	screenConfirm
	screenPath
	screenProgress
	screenResult
	screenDeleteConfirm
	screenError
)

type resultKind int

const (
	resultNone resultKind = iota
	resultArchive
	resultVerify
)

type action struct {
	id    string
	label string
	help  string
}

type loginFinishedMsg struct{ err error }
type inspectionFinishedMsg struct {
	inspection archsync.LibraryInspection
	err        error
}
type verificationFinishedMsg struct {
	result archsync.VerifyResult
	err    error
}
type deletionFinishedMsg struct {
	result archive.DeleteResult
	err    error
}
type openFinishedMsg struct{ err error }

type archiveMessage struct {
	event  *archsync.ArchiveEvent
	result *archsync.ArchiveResult
	err    error
}

// Options configures the interactive TUI program.
type Options struct {
	Version       string
	Demo          bool
	ArchiveRoot   string
	EnvPath       string
	ClientOptions []gopro.Option
	OpenFileURL   func(string) error
}

// ErrInterrupted signals that the TUI exited due to context cancellation.
var ErrInterrupted = errors.New("interrupted")

type model struct {
	ctx              context.Context
	version          string
	demo             bool
	screen           screen
	pathReturnScreen screen
	width            int
	height           int
	dark             bool
	connected        bool
	archiveRoot      string
	envPath          string
	clientOptions    []gopro.Option
	openFileURL      func(string) error
	archive          *archive.Archive
	inspection       *archsync.LibraryInspection
	cursor           int
	busy             bool
	busyText         string
	status           string
	err              error
	spinner          spinner.Model
	progress         progress.Model
	pathInput        textinput.Model
	deleteInput      textinput.Model
	cancel           context.CancelFunc
	events           <-chan archiveMessage
	archiveRun       archsync.ArchiveResult
	verifyRun        archsync.VerifyResult
	lastResultKind   resultKind
	progressCurrent  int
	progressTotal    int
	progressBytes    int64
	progressStart    time.Time
	recent           []archsync.DownloadResult
	deletePlan       archive.DeletePlan
	errorNote        string
}

// FileURL converts a local filesystem path into a properly encoded file:// URL.
func FileURL(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String(), nil
}

// OpenURL opens a URL in the platform's default handler and reaps the child process.
func OpenURL(address string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", address)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	default:
		command = exec.Command("xdg-open", address)
	}
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }()
	return nil
}

// OpenFileURL opens a local file path in the default browser using a properly encoded file:// URL.
func OpenFileURL(path string) error {
	target, err := FileURL(path)
	if err != nil {
		return err
	}
	return OpenURL(target)
}

func newModel(ctx context.Context, opts Options) model {
	root := opts.ArchiveRoot
	if root == "" {
		root = archive.DefaultRoot()
	}
	envPath := opts.EnvPath
	if envPath == "" {
		envPath = gopro.DefaultEnvFile()
	}
	openFn := opts.OpenFileURL
	if openFn == nil {
		openFn = OpenFileURL
	}

	spin := spinner.New(spinner.WithSpinner(spinner.Dot))
	bar := progress.New(
		progress.WithDefaultBlend(),
		progress.WithFillCharacters('━', '─'),
		progress.WithoutPercentage(),
	)
	input := textinput.New()
	input.Prompt = "Archive folder  "
	input.CharLimit = 1024
	input.SetValue(root)
	input.CursorEnd()
	input.SetStyles(textinput.DefaultStyles(true))

	deleteInput := textinput.New()
	deleteInput.Prompt = "Type DELETE  "
	deleteInput.CharLimit = len("DELETE")
	deleteInput.SetStyles(textinput.DefaultStyles(true))

	a, _ := archive.New(root)
	m := model{
		ctx:              ctx,
		version:          opts.Version,
		demo:             opts.Demo,
		screen:           screenHome,
		pathReturnScreen: screenHome,
		dark:             true,
		archiveRoot:      root,
		envPath:          envPath,
		clientOptions:    opts.ClientOptions,
		openFileURL:      openFn,
		archive:          a,
		spinner:          spin,
		progress:         bar,
		pathInput:        input,
		deleteInput:      deleteInput,
	}
	if _, _, err := gopro.LoadCredentials(m.envPath); err == nil {
		m.connected = true
	}
	if opts.Demo {
		m.connected = true
		m.archive = &archive.Archive{Root: m.archiveRoot}
		inspection := demoLibraryInspection(m.archiveRoot)
		m.inspection = &inspection
		m.screen = screenLibrary
	}
	return m
}

func demoLibraryInspection(root string) archsync.LibraryInspection {
	return archsync.LibraryInspection{
		Total:          847,
		TotalBytes:     386 * 1024 * 1024 * 1024,
		Archived:       312,
		ArchivedBytes:  142 * 1024 * 1024 * 1024,
		Remaining:      531,
		RemainingBytes: 244 * 1024 * 1024 * 1024,
		Manual:         4,
		Earliest:       "2018-06-14",
		Latest:         "2026-07-28",
		Types:          map[string]int{"Photo": 493, "Video": 350, "MultiClipEdit": 4},
		ArchiveRoot:    root,
	}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.spinner.Tick)
}

func (m model) homeActions() []action {
	actions := []action{}
	if !m.connected {
		actions = append(actions, action{"connect", "Connect GoPro", "Sign in safely on GoPro's website"})
	} else {
		actions = append(actions, action{"library", "View GoPro library", "Read-only — nothing downloads"})
	}
	if m.archive != nil && m.archive.Exists {
		actions = append(actions, action{"verify", "Check archive", "Read and verify every saved file"})
		if _, err := os.Stat(m.archive.ReportPath); err == nil {
			actions = append(actions, action{"report", "Open report", "View the archive report in your browser"})
		}
		actions = append(actions, action{"delete", "Delete local archive", "Remove its saved files from this computer"})
	}
	actions = append(actions, action{"folder", "Change archive folder", "Pick a local folder or external drive"})
	actions = append(actions, action{"quit", "Quit", "Leave everything as it is"})
	return actions
}

func (m *model) clampCursor() {
	actions := m.homeActions()
	if len(actions) == 0 {
		m.cursor = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(actions) {
		m.cursor = len(actions) - 1
	}
}

func (m *model) reloadArchive() {
	if m.demo {
		m.archive = &archive.Archive{Root: m.archiveRoot}
		return
	}
	a, err := archive.New(m.archiveRoot)
	if err == nil {
		m.archive = a
	}
	m.clampCursor()
}

func (m *model) openPathEditor(returnTo screen) {
	m.pathReturnScreen = returnTo
	m.pathInput.SetValue(m.archiveRoot)
	m.pathInput.Err = nil
	m.pathInput.CursorEnd()
	m.pathInput.Focus()
	m.screen = screenPath
}

func (m *model) startTask(label string) context.Context {
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	m.busy = true
	m.busyText = label
	m.status = ""
	m.err = nil
	m.errorNote = ""
	return ctx
}

func (m model) activeResult() (archive.Summary, archive.VerificationResult, string, int) {
	switch m.lastResultKind {
	case resultVerify:
		return m.verifyRun.Summary, m.verifyRun.Verification, m.verifyRun.ReportPath, 0
	case resultArchive:
		return m.archiveRun.Summary, m.archiveRun.Verification, m.archiveRun.ReportPath, m.archiveRun.Failures
	default:
		return archive.Summary{}, archive.VerificationResult{}, "", 0
	}
}

func loginCmd(ctx context.Context, envPath string, clientOpts []gopro.Option) tea.Cmd {
	return func() tea.Msg {
		return loginFinishedMsg{err: archsync.ConnectAccountInBrowser(ctx, envPath, clientOpts...)}
	}
}

func inspectCmd(ctx context.Context, root, envPath string, clientOpts []gopro.Option) tea.Cmd {
	return func() tea.Msg {
		inspection, err := archsync.InspectLibrary(ctx, root, envPath, 100, clientOpts...)
		return inspectionFinishedMsg{inspection: inspection, err: err}
	}
}

func verifyCmd(ctx context.Context, root string) tea.Cmd {
	return func() tea.Msg {
		result, err := archsync.VerifyArchive(ctx, root, "")
		return verificationFinishedMsg{result: result, err: err}
	}
}

func deleteCmd(ctx context.Context, root string) tea.Cmd {
	return func() tea.Msg {
		result, err := archive.DeleteLocalArchive(ctx, root)
		return deletionFinishedMsg{result: result, err: err}
	}
}

func openCmd(openFn func(string) error, path string) tea.Cmd {
	return func() tea.Msg { return openFinishedMsg{err: openFn(path)} }
}

func waitArchiveMessage(events <-chan archiveMessage) tea.Cmd {
	return func() tea.Msg { return <-events }
}

func startArchive(ctx context.Context, options archsync.ArchiveOptions, demo bool) <-chan archiveMessage {
	events := make(chan archiveMessage, 64)
	go func() {
		defer close(events)
		if demo {
			start := time.Now()
			var transferred int64
			for index := 1; index <= 12; index++ {
				timer := time.NewTimer(120 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					events <- archiveMessage{err: ctx.Err()}
					return
				case <-timer.C:
				}
				download := archsync.DownloadResult{
					MediaID: fmt.Sprintf("demo-%03d", index),
					Status:  "ok",
					Bytes:   int64(140+index*9) * 1024 * 1024,
				}
				transferred += download.Bytes
				event := archsync.ArchiveEvent{
					Stage:       "Archiving originals",
					Current:     index,
					Total:       12,
					Transferred: transferred,
					Result:      &download,
				}
				events <- archiveMessage{event: &event}
			}
			result := archsync.ArchiveResult{
				Transferred: transferred,
				Elapsed:     time.Since(start),
				Summary: archive.Summary{
					Archived: 324,
					Files:    324,
					Bytes:    144 * 1024 * 1024 * 1024,
					Manual:   4,
				},
				Verification: archive.VerificationResult{
					CheckedItems: 324,
					CheckedFiles: 324,
					CheckedBytes: 144 * 1024 * 1024 * 1024,
				},
			}
			events <- archiveMessage{result: &result}
			return
		}
		result, err := archsync.ArchiveLibrary(ctx, options, func(event archsync.ArchiveEvent) {
			eventCopy := event
			select {
			case events <- archiveMessage{event: &eventCopy}:
			case <-ctx.Done():
			}
		})
		events <- archiveMessage{result: &result, err: err}
	}()
	return events
}

func (m *model) beginArchive() tea.Cmd {
	ctx := m.startTask("Preparing your archive")
	m.screen = screenProgress
	m.recent = nil
	m.archiveRun = archsync.ArchiveResult{}
	m.progressCurrent = 0
	m.progressTotal = 0
	m.progressBytes = 0
	m.progressStart = time.Now()
	m.progress.SetPercent(0)
	m.events = startArchive(ctx, archsync.ArchiveOptions{
		Root:          m.archiveRoot,
		EnvPath:       m.envPath,
		Parallel:      8,
		PerPage:       100,
		ClientOptions: m.clientOptions,
	}, m.demo)
	return waitArchiveMessage(m.events)
}

func (m *model) stopTask() {
	if m.cancel != nil {
		m.cancel()
	}
	m.status = "Stopping safely — finished files will be kept"
}

func normalizeArchivePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("archive folder cannot be empty")
	}
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if value == "~" {
			value = home
		} else {
			value = filepath.Join(home, strings.TrimPrefix(value, "~/"))
		}
	}
	return filepath.Abs(value)
}

func (m model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	var commands []tea.Cmd
	switch msg := message.(type) {
	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.pathInput.SetStyles(textinput.DefaultStyles(m.dark))
		m.deleteInput.SetStyles(textinput.DefaultStyles(m.dark))
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.progress.SetWidth(max(20, min(72, msg.Width-12)))
		m.pathInput.SetWidth(max(20, min(72, msg.Width-20)))
	case spinner.TickMsg:
		var command tea.Cmd
		m.spinner, command = m.spinner.Update(msg)
		commands = append(commands, command)
	case progress.FrameMsg:
		var command tea.Cmd
		m.progress, command = m.progress.Update(msg)
		commands = append(commands, command)
	case loginFinishedMsg:
		m.busy, m.cancel = false, nil
		if errors.Is(msg.err, context.Canceled) {
			m.screen = screenHome
			m.status = "Stopped"
		} else if msg.err != nil {
			m.err, m.screen = msg.err, screenError
		} else {
			m.connected = true
			m.status = "Connected to GoPro"
			m.cursor = 0
		}
	case inspectionFinishedMsg:
		m.busy, m.cancel = false, nil
		if errors.Is(msg.err, context.Canceled) {
			m.screen = screenHome
			m.status = "Stopped"
		} else if msg.err != nil {
			if errors.Is(msg.err, gopro.ErrAuth) {
				m.connected = false
			}
			m.err, m.screen = msg.err, screenError
		} else {
			m.inspection = &msg.inspection
			m.screen = screenLibrary
		}
	case verificationFinishedMsg:
		m.busy, m.cancel = false, nil
		m.verifyRun = msg.result
		if errors.Is(msg.err, context.Canceled) {
			m.screen = screenHome
			m.status = "Stopped"
		} else if msg.err != nil && !errors.Is(msg.err, archsync.ErrArchiveIncomplete) {
			m.err, m.screen = msg.err, screenError
		} else {
			m.lastResultKind = resultVerify
			m.screen = screenResult
			m.status = "Archive check complete"
			m.reloadArchive()
		}
	case deletionFinishedMsg:
		m.busy, m.cancel = false, nil
		if msg.err != nil {
			m.err, m.screen = msg.err, screenError
			m.errorNote = "Deletion did not finish. Some local files may already be gone. GoPro cloud media was not touched."
		} else {
			m.reloadArchive()
			m.inspection = nil
			m.screen, m.cursor = screenHome, 0
			m.status = fmt.Sprintf("Deleted %d local file(s) · %s. GoPro cloud media was not touched.", msg.result.RemovedFiles, archive.HumanBytes(msg.result.RemovedBytes))
		}
	case openFinishedMsg:
		m.busy = false
		if msg.err != nil {
			m.err, m.screen = msg.err, screenError
		} else {
			m.status = "Opened the archive report"
		}
	case archiveMessage:
		if msg.event != nil {
			if msg.event.Stage != "" {
				m.busyText = msg.event.Stage
			}
			m.progressCurrent = msg.event.Current
			m.progressTotal = msg.event.Total
			m.progressBytes = msg.event.Transferred
			if msg.event.Result != nil {
				m.recent = append(m.recent, *msg.event.Result)
				if len(m.recent) > 5 {
					m.recent = m.recent[len(m.recent)-5:]
				}
			}
			if msg.event.Total > 0 {
				command := m.progress.SetPercent(float64(msg.event.Current) / float64(msg.event.Total))
				commands = append(commands, command)
			}
			commands = append(commands, waitArchiveMessage(m.events))
		} else {
			m.busy, m.cancel = false, nil
			if msg.result != nil {
				m.archiveRun = *msg.result
			}
			if errors.Is(msg.err, context.Canceled) {
				m.screen, m.cursor = screenHome, 0
				m.status = "Stopped safely. Run archive again to continue."
				m.reloadArchive()
			} else if msg.err != nil && !errors.Is(msg.err, archsync.ErrArchiveIncomplete) {
				if errors.Is(msg.err, gopro.ErrAuth) {
					m.connected = false
				}
				m.err, m.screen = msg.err, screenError
			} else {
				m.lastResultKind = resultArchive
				m.screen = screenResult
				m.status = "Archive run complete"
				m.reloadArchive()
			}
		}
	}

	key, isKey := message.(tea.KeyPressMsg)
	if !isKey {
		return m, tea.Batch(commands...)
	}
	stroke := key.String()

	// Ctrl+C must always work on every screen, including text input screens.
	if stroke == "ctrl+c" {
		if m.busy {
			m.stopTask()
			return m, tea.Batch(commands...)
		}
		return m, tea.Quit
	}

	if m.screen == screenPath {
		switch stroke {
		case "esc":
			m.pathInput.Blur()
			m.screen = m.pathReturnScreen
			m.clampCursor()
			return m, nil
		case "enter":
			root, err := normalizeArchivePath(m.pathInput.Value())
			if err != nil {
				m.pathInput.Err = err
				return m, nil
			}
			m.archiveRoot = root
			m.pathInput.Blur()
			if m.demo {
				inspection := demoLibraryInspection(root)
				m.inspection = &inspection
			} else if m.inspection != nil {
				inspection, planErr := archsync.ReplanLibrary(root, *m.inspection)
				if planErr != nil {
					m.err, m.screen = planErr, screenError
					return m, nil
				}
				m.inspection = &inspection
			}
			m.reloadArchive()
			m.screen = m.pathReturnScreen
			m.clampCursor()
			return m, nil
		}
		var command tea.Cmd
		m.pathInput, command = m.pathInput.Update(message)
		return m, command
	}

	if m.screen == screenDeleteConfirm && !m.busy {
		switch stroke {
		case "esc":
			m.deleteInput.Blur()
			m.deleteInput.Err = nil
			m.screen = screenHome
			m.clampCursor()
			return m, nil
		case "enter":
			if m.deleteInput.Value() != "DELETE" {
				m.deleteInput.Err = errors.New("type DELETE exactly to continue")
				return m, nil
			}
			m.deleteInput.Blur()
			ctx := m.startTask("Deleting the local archive — GoPro cloud untouched")
			return m, deleteCmd(ctx, m.archiveRoot)
		}
		var command tea.Cmd
		m.deleteInput, command = m.deleteInput.Update(message)
		return m, command
	}

	if stroke == "q" {
		if m.busy {
			m.stopTask()
			return m, tea.Batch(commands...)
		}
		return m, tea.Quit
	}

	if m.busy {
		if stroke == "esc" {
			m.stopTask()
		}
		return m, tea.Batch(commands...)
	}

	switch m.screen {
	case screenHome:
		actions := m.homeActions()
		m.clampCursor()
		switch stroke {
		case "up", "k":
			m.cursor = (m.cursor - 1 + len(actions)) % len(actions)
		case "down", "j":
			m.cursor = (m.cursor + 1) % len(actions)
		case "e":
			m.openPathEditor(screenHome)
		case "enter":
			if len(actions) == 0 {
				break
			}
			switch actions[m.cursor].id {
			case "connect":
				ctx := m.startTask("Waiting for you to sign in on GoPro")
				commands = append(commands, loginCmd(ctx, m.envPath, m.clientOptions))
			case "library":
				ctx := m.startTask("Reading your GoPro library — nothing will download")
				commands = append(commands, inspectCmd(ctx, m.archiveRoot, m.envPath, m.clientOptions))
			case "verify":
				ctx := m.startTask("Checking every archived file")
				commands = append(commands, verifyCmd(ctx, m.archiveRoot))
			case "report":
				m.busy, m.busyText = true, "Opening your archive report"
				commands = append(commands, openCmd(m.openFileURL, m.archive.ReportPath))
			case "delete":
				plan, err := archive.PlanLocalArchive(m.archiveRoot)
				if err != nil {
					m.err, m.screen = err, screenError
					break
				}
				m.deletePlan = plan
				m.deleteInput.SetValue("")
				m.deleteInput.Err = nil
				m.deleteInput.Focus()
				m.screen = screenDeleteConfirm
			case "folder":
				m.openPathEditor(screenHome)
			case "quit":
				commands = append(commands, tea.Quit)
			}
		}
	case screenLibrary:
		switch stroke {
		case "enter", "a":
			if m.inspection != nil {
				m.screen = screenConfirm
			}
		case "e":
			m.openPathEditor(screenLibrary)
		case "esc", "b":
			m.screen, m.cursor = screenHome, 0
			m.clampCursor()
		}
	case screenConfirm:
		switch stroke {
		case "enter", "a":
			commands = append(commands, m.beginArchive())
		case "e":
			m.openPathEditor(screenConfirm)
		case "esc", "b":
			m.screen = screenLibrary
		}
	case screenProgress:
		if stroke == "esc" {
			m.stopTask()
		}
	case screenResult:
		switch stroke {
		case "o":
			_, _, reportPath, _ := m.activeResult()
			if reportPath != "" {
				m.busy, m.busyText = true, "Opening your archive report"
				commands = append(commands, openCmd(m.openFileURL, reportPath))
			}
		case "enter", "esc", "b":
			m.screen, m.cursor = screenHome, 0
			m.clampCursor()
		}
	case screenError:
		if stroke == "enter" || stroke == "esc" || stroke == "b" {
			m.err, m.errorNote, m.screen, m.cursor = nil, "", screenHome, 0
			m.clampCursor()
		}
	}
	return m, tea.Batch(commands...)
}

func (m model) View() tea.View {
	content := m.render()
	view := tea.NewView(content)
	view.AltScreen = true
	view.WindowTitle = "GoPro Yank"
	return view
}

// Run starts the interactive Bubble Tea v2 application.
func Run(ctx context.Context, opts Options) error {
	_, err := tea.NewProgram(newModel(ctx, opts), tea.WithContext(ctx)).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrInterrupted, ctx.Err())
	}
	return err
}

func sortedTypeNames(types map[string]int) []string {
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

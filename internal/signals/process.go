package signals

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type ProcessProvider struct {
	ProcRoot            string
	Names               map[string]struct{}
	CommandLineContains []string
}

func (ProcessProvider) Name() string { return "game-process" }

func (p ProcessProvider) Observe(_ context.Context) (Activity, string, error) {
	entries, err := os.ReadDir(p.ProcRoot)
	if err != nil {
		return ActivityUnknown, "", fmt.Errorf("read proc root: %w", err)
	}
	readable := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		processRoot := filepath.Join(p.ProcRoot, entry.Name())
		comm, commErr := readLimited(filepath.Join(processRoot, "comm"), 4096)
		cmdline, cmdErr := readLimited(filepath.Join(processRoot, "cmdline"), 64<<10)
		if commErr != nil && cmdErr != nil {
			continue // Processes can disappear while /proc is being scanned.
		}
		readable++
		name := strings.TrimSpace(string(comm))
		executable, _ := os.Readlink(filepath.Join(processRoot, "exe"))
		if configured, matched := p.matchName(name, string(cmdline)); matched {
			return ActivityGame, fmt.Sprintf("process name %q matched (pid %s)", configured, entry.Name()), nil
		}
		commandLine := strings.ReplaceAll(string(cmdline), "\x00", " ")
		if matched, reason := builtInGameMatch(name, commandLine, executable); matched {
			return ActivityGame, fmt.Sprintf("%s (pid %s)", reason, entry.Name()), nil
		}
		if wineWindowsProcess(name, string(cmdline)) {
			return ActivityGame, fmt.Sprintf("Wine Windows process %q detected (pid %s)", name, entry.Name()), nil
		}
		for _, literal := range p.CommandLineContains {
			if strings.Contains(commandLine, literal) {
				return ActivityGame, fmt.Sprintf("command-line literal %q matched (pid %s)", literal, entry.Name()), nil
			}
		}
	}
	if readable == 0 {
		return ActivityUnknown, "", fmt.Errorf("no readable processes in %s", p.ProcRoot)
	}
	return ActivityIdle, "no configured game process matched", nil
}

// maxCommLen is TASK_COMM_LEN-1: the kernel truncates /proc/<pid>/comm to
// this many bytes, so a longer configured name can never equal comm exactly.
const maxCommLen = 15

// matchName reports which configured name matches a process. Names that fit
// in comm must equal it exactly. Longer names match when comm equals the
// kernel-truncated name and an argv element's basename (split on / or \ so
// Wine paths work) equals the full name, so a shared 15-byte prefix alone
// does not match.
func (p ProcessProvider) matchName(comm, cmdline string) (string, bool) {
	if _, matched := p.Names[comm]; matched {
		return comm, true
	}
	var args []string
	for name := range p.Names {
		if len(name) <= maxCommLen || strings.TrimSpace(name[:maxCommLen]) != comm {
			continue
		}
		if args == nil {
			args = strings.Split(cmdline, "\x00")
		}
		for _, arg := range args {
			// The second check covers processes that rewrote argv into a
			// single space-separated string (setproctitle).
			if argBase(arg) == name || argBase(firstField(arg)) == name {
				return name, true
			}
		}
	}
	return "", false
}

func argBase(arg string) string {
	if i := strings.LastIndexAny(arg, `/\`); i >= 0 {
		return arg[i+1:]
	}
	return arg
}

func firstField(arg string) string {
	if fields := strings.Fields(arg); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

func builtInGameMatch(name, commandLine, executable string) (bool, string) {
	lowerName := strings.ToLower(name)
	lowerCommand := strings.ToLower(commandLine)
	lowerExecutable := strings.ToLower(filepath.Base(executable))
	fields := strings.Fields(lowerCommand)
	if lowerName == "gamescope" || (len(fields) > 0 && filepath.Base(fields[0]) == "gamescope") {
		return true, "gamescope process detected"
	}
	if lowerName == "reaper" && strings.Contains(lowerCommand, "appid=") {
		return true, "Steam reaper with AppId detected"
	}
	if strings.Contains(lowerCommand, "steamlaunch") && (lowerName == "reaper" || strings.Contains(lowerCommand, "steam") && strings.Contains(lowerCommand, "reaper")) {
		return true, "Steam SteamLaunch child detected"
	}
	if lowerName == "wine" || lowerName == "wine64" || lowerName == "wine-preloader" || lowerName == "wine64-preloader" || lowerName == "proton" || lowerName == "proton-preloader" || strings.HasPrefix(lowerExecutable, "wine") {
		return true, fmt.Sprintf("Proton/Wine game process %q detected", name)
	}
	if isProtonLaunch(fields) {
		return true, "Proton game launch detected"
	}
	return false, ""
}

// maxCommBytes is TASK_COMM_LEN-1: the kernel truncates /proc/<pid>/comm.
const maxCommBytes = 15

// wineWindowsProcess recognizes a process that Wine started for a Windows
// program using only world-readable /proc data. The reporter normally runs as
// an unprivileged user and cannot read another user's /proc/<pid>/exe
// (EACCES), so the exe-based preloader match in builtInGameMatch never fires
// for the desktop user's games. Wine leaves two markers in comm and cmdline,
// which stay readable:
//   - argv[0] is the Windows path of the program (C:\..., Z:\...), which no
//     native Linux process uses; or
//   - argv[0] is a path to a .exe and comm is that file name, because Wine
//     sets comm to the program name with PR_SET_NAME (kernel-truncated).
//
// Only argv[0] of the raw NUL-separated cmdline is considered, so a native
// process that mentions a .exe in a later argument (an editor, grep, mono) is
// not matched, and a Windows path containing spaces stays one argument.
func wineWindowsProcess(comm, rawCmdline string) bool {
	argv0, _, _ := strings.Cut(rawCmdline, "\x00")
	argv0 = strings.ToLower(argv0)
	if !strings.HasSuffix(argv0, ".exe") {
		return false
	}
	if windowsDrivePath(argv0) {
		return true
	}
	base := argv0
	if slash := strings.LastIndexAny(base, `/\`); slash >= 0 {
		base = base[slash+1:]
	}
	if base == ".exe" {
		return false
	}
	if len(base) > maxCommBytes {
		base = base[:maxCommBytes]
	}
	return base == strings.ToLower(comm)
}

func windowsDrivePath(value string) bool {
	return len(value) >= 3 && value[0] >= 'a' && value[0] <= 'z' && value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

// isProtonLaunch reports whether argv looks like "<...>/proton run|waitforexitandrun ...",
// optionally behind one interpreter (e.g. "python /path/proton run"). The verb must be
// an exact argument so unrelated paths such as /proton-notes/running.txt do not match.
func isProtonLaunch(fields []string) bool {
	for i := 0; i < len(fields) && i < 2; i++ {
		if !strings.Contains(fields[i], "/proton") {
			continue
		}
		for _, arg := range fields[i+1:] {
			if arg == "run" || arg == "waitforexitandrun" {
				return true
			}
		}
	}
	return false
}

func readLimited(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

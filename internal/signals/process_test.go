package signals

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestProcessProviderDetectsGamesFromFakeProc(t *testing.T) {
	tests := []struct {
		name, comm, cmdline, executable string
		want                            Activity
	}{
		{name: "desktop session only", comm: "gnome-shell", cmdline: "gnome-shell", want: ActivityIdle},
		{name: "Steam reaper AppId", comm: "reaper", cmdline: "reaper SteamLaunch AppId=12345 -- /games/game.exe", want: ActivityGame},
		{name: "SteamLaunch child", comm: "reaper", cmdline: "reaper SteamLaunch 12345 -- game", want: ActivityGame},
		{name: "gamescope", comm: "gamescope", cmdline: "gamescope -- steam", want: ActivityGame},
		{name: "wine process", comm: "wine64-preloader", cmdline: "wine64-preloader /games/game.exe", want: ActivityGame},
		{name: "Proton game preloader executable", comm: "game.exe", cmdline: "/games/game.exe", executable: "/steam/compatibilitytools.d/Proton/files/bin/wine-preloader", want: ActivityGame},
		{name: "Proton command", comm: "python", cmdline: "/steam/compatibilitytools.d/Proton/run waitforexitandrun game.exe", want: ActivityGame},
		{name: "configured process name", comm: "custom-game", cmdline: "custom-game", want: ActivityGame},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFakeProcess(t, root, i+100, tt.comm, tt.cmdline, tt.executable)
			names := map[string]struct{}{}
			if tt.name == "configured process name" {
				names["custom-game"] = struct{}{}
			}
			activity, _, err := (ProcessProvider{ProcRoot: root, Names: names}).Observe(context.Background())
			if err != nil {
				t.Fatalf("Observe() error = %v", err)
			}
			if activity != tt.want {
				t.Fatalf("Observe() activity = %q, want %q", activity, tt.want)
			}
		})
	}
}

func TestProcessProviderIgnoresLooseCommandLineMentions(t *testing.T) {
	for i, cmdline := range []string{
		`pgrep -f gamescope --`,
		`grep gamescope -- /var/log/syslog`,
		`vim /home/me/proton-notes/running.txt`,
		`less /opt/proton/run`,
	} {
		root := t.TempDir()
		writeFakeProcess(t, root, 300+i, strings.Fields(cmdline)[0], cmdline, "")
		activity, _, err := (ProcessProvider{ProcRoot: root}).Observe(context.Background())
		if err != nil || activity != ActivityIdle {
			t.Fatalf("%q: Observe() = (%q, %v), want idle", cmdline, activity, err)
		}
	}
}

func TestProcessProviderStillDetectsWrappedLaunches(t *testing.T) {
	for i, cmdline := range []string{
		`/usr/bin/gamescope -W 1920 -- game`,
		`python3 /steam/compatibilitytools.d/GE-Proton9/proton waitforexitandrun /games/g.exe`,
		`/steam/Proton/proton run /games/g.exe`,
	} {
		root := t.TempDir()
		writeFakeProcess(t, root, 400+i, "x", cmdline, "")
		activity, _, err := (ProcessProvider{ProcRoot: root}).Observe(context.Background())
		if err != nil || activity != ActivityGame {
			t.Fatalf("%q: Observe() = (%q, %v), want game", cmdline, activity, err)
		}
	}
}

func TestProcessProviderIgnoresUnrelatedSteamProcess(t *testing.T) {
	root := t.TempDir()
	writeFakeProcess(t, root, 200, "steam", "steam", "")
	activity, _, err := (ProcessProvider{ProcRoot: root}).Observe(context.Background())
	if err != nil || activity != ActivityIdle {
		t.Fatalf("Observe() = (%q, %v), want idle", activity, err)
	}
}

// The reporter runs unprivileged, so /proc/<pid>/exe of the desktop user's
// processes is unreadable. Wine games must still be detected from comm and
// cmdline alone (#118). writeFakeProcess with executable "" models that.
func TestProcessProviderDetectsWineGamesWithoutExe(t *testing.T) {
	for i, tt := range []struct{ name, comm, argv string }{
		{name: "Proton game Windows path", comm: "Game.exe", argv: `Z:\home\josh\Games\Game.exe`},
		{name: "Windows path with spaces and args", comm: "Cyberpunk2077.e", argv: "C:\\Program Files\\CD Projekt\\Cyberpunk2077.exe\x00-windowed"},
		{name: "Wine service process", comm: "services.exe", argv: `C:\windows\system32\services.exe`},
		{name: "forward-slash drive path", comm: "game.exe", argv: `C:/Games/game.exe`},
		{name: "plain wine unix path", comm: "Game.exe", argv: "/home/josh/Games/Game.exe"},
		{name: "unix path with spaces", comm: "Game.exe", argv: "/home/josh/My Games/Game.exe\x00--fullscreen"},
		{name: "truncated comm", comm: "SuperLongGameNa", argv: "/home/josh/Games/SuperLongGameName.exe"},
		{name: "upper-case extension", comm: "GAME.EXE", argv: "/games/GAME.EXE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFakeProcessArgv(t, root, 500+i, tt.comm, tt.argv)
			activity, reason, err := (ProcessProvider{ProcRoot: root}).Observe(context.Background())
			if err != nil || activity != ActivityGame {
				t.Fatalf("Observe() = (%q, %q, %v), want game", activity, reason, err)
			}
			if !strings.Contains(reason, "Wine Windows process") {
				t.Fatalf("reason = %q, want Wine Windows process", reason)
			}
		})
	}
}

func TestProcessProviderIgnoresNonWineExeMentions(t *testing.T) {
	for i, tt := range []struct{ name, comm, argv string }{
		{name: "editor opening an exe", comm: "vim", argv: "vim\x00/home/josh/Games/Game.exe"},
		{name: "mono assembly", comm: "mono", argv: "/usr/bin/mono\x00/opt/app/Tool.exe"},
		{name: "exe as a later argument with matching comm", comm: "game.exe", argv: "/usr/bin/cat\x00/games/game.exe"},
		{name: "exe basename differs from comm", comm: "launcher", argv: "/opt/tools/other.exe"},
		{name: "exe in a directory name", comm: "bash", argv: "/home/josh/foo.exe/bash"},
		{name: "drive-like text later in argv", comm: "grep", argv: `grep\x00C:\Games\game.exe`},
		{name: "bare extension", comm: ".exe", argv: "/tmp/.exe"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFakeProcessArgv(t, root, 600+i, tt.comm, tt.argv)
			activity, reason, err := (ProcessProvider{ProcRoot: root}).Observe(context.Background())
			if err != nil || activity != ActivityIdle {
				t.Fatalf("Observe() = (%q, %q, %v), want idle", activity, reason, err)
			}
		})
	}
}

// writeFakeProcessArgv writes cmdline verbatim (NUL-separated argv), so an
// argument may contain spaces, and leaves exe unreadable.
func writeFakeProcessArgv(t *testing.T, root string, pid int, comm, argv string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(argv+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeFakeProcess(t *testing.T, root string, pid int, comm, cmdline, executable string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(strings.ReplaceAll(cmdline, " ", "\x00")), 0o600); err != nil {
		t.Fatal(err)
	}
	if executable != "" {
		if err := os.Symlink(executable, filepath.Join(dir, "exe")); err != nil {
			t.Fatal(err)
		}
	}
}

// The kernel truncates /proc/<pid>/comm to 15 bytes, so configured names
// longer than that must still match a running game (issue #116).
func TestProcessProviderMatchesConfiguredNamesLongerThanComm(t *testing.T) {
	names := map[string]struct{}{"HorizonZeroDawn.exe": {}, "short-game": {}}
	tests := []struct {
		name, comm, cmdline string
		want                Activity
	}{
		{name: "native path argv0", comm: "HorizonZeroDawn", cmdline: "/opt/hzd/HorizonZeroDawn.exe\x00-skipintro", want: ActivityGame},
		{name: "wine windows path with spaces", comm: "HorizonZeroDawn", cmdline: `C:\Program Files\HZD\HorizonZeroDawn.exe` + "\x00", want: ActivityGame},
		{name: "full name in later argv element", comm: "HorizonZeroDawn", cmdline: "launcher\x00Z:\\games\\HorizonZeroDawn.exe", want: ActivityGame},
		{name: "setproctitle single string", comm: "HorizonZeroDawn", cmdline: "HorizonZeroDawn.exe --render vulkan", want: ActivityGame},
		{name: "short name still exact", comm: "short-game", cmdline: "short-game", want: ActivityGame},
		{name: "shared 15-byte prefix only", comm: "HorizonZeroDawn", cmdline: "/opt/other/HorizonZeroDawnTools\x00--edit", want: ActivityIdle},
		{name: "name only as substring", comm: "HorizonZeroDawn", cmdline: "/opt/hzd/HorizonZeroDawn.exe.bak", want: ActivityIdle},
		{name: "unreadable cmdline does not confirm", comm: "HorizonZeroDawn", cmdline: "", want: ActivityIdle},
		{name: "other process mentions name", comm: "vim", cmdline: "vim\x00/opt/hzd/HorizonZeroDawn.exe", want: ActivityIdle},
		{name: "truncated short name is not prefix matched", comm: "short-gam", cmdline: "short-gam", want: ActivityIdle},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, strconv.Itoa(500+i))
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(tt.comm+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(tt.cmdline), 0o600); err != nil {
				t.Fatal(err)
			}
			activity, reason, err := (ProcessProvider{ProcRoot: root, Names: names}).Observe(context.Background())
			if err != nil {
				t.Fatalf("Observe() error = %v", err)
			}
			if activity != tt.want {
				t.Fatalf("Observe() = (%q, %q), want %q", activity, reason, tt.want)
			}
			if tt.want == ActivityGame && tt.comm == "HorizonZeroDawn" && !strings.Contains(reason, `"HorizonZeroDawn.exe"`) {
				t.Fatalf("reason %q should name the configured process", reason)
			}
		})
	}
}

package host

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/transport"
)

// findWindowsHopsesh prints where hopsesh.exe is on a Windows machine (the copy hopsesh set
// up itself, its PATH, else where install.ps1 puts it) and the shell its OpenSSH server runs
// commands with. A path with letters outside ASCII (a user name in Japanese or Chinese) is
// given in its 8.3 short form when it has one, so no shell or code page can garble it.
const findWindowsHopsesh = `[Console]::OutputEncoding = [Text.Encoding]::UTF8
$own = Join-Path $env:USERPROFILE '.hopsesh\bin\hopsesh.exe'
$c = Get-Command hopsesh.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
$p = if (Test-Path -LiteralPath $own) { $own } elseif ($c) { $c.Source } else { Join-Path $env:LOCALAPPDATA 'Programs\hopsesh\hopsesh.exe' }
if (-not (Test-Path -LiteralPath $p)) { [Console]::Error.WriteLine('hopsesh is not installed'); exit 127 }
if ($p -match '[^\x00-\x7F]') { $s = (New-Object -ComObject Scripting.FileSystemObject).GetFile($p).ShortPath; if ($s) { $p = $s } }
$sh = (Get-ItemProperty -Path 'HKLM:\SOFTWARE\OpenSSH' -Name DefaultShell -ErrorAction SilentlyContinue).DefaultShell
Write-Output $p
Write-Output $sh`

// ErrNoHopsesh is a machine without hopsesh.
var ErrNoHopsesh = errors.New("hopsesh is not installed")

// WindowsHopsesh is hopsesh on a Windows machine: its program and the shell its OpenSSH
// server runs commands with ("" is cmd.exe).
type WindowsHopsesh struct{ Exe, Shell string }

// Line is the command line running it with args (plain words). The program runs directly,
// so its input and output are the connection's.
func (w WindowsHopsesh) Line(args string) string { return WindowsLine(w.Exe, w.Shell, args) }

// WindowsHopsesh finds hopsesh on a Windows machine reached over SSH.
func (m *Machine) WindowsHopsesh(ctx context.Context) (WindowsHopsesh, error) {
	out, err := m.Conn.RunPowerShell(ctx, findWindowsHopsesh)
	if err != nil {
		var re *transport.RemoteError
		if errors.As(err, &re) && re.Code == 127 {
			return WindowsHopsesh{}, fmt.Errorf("%w on %s", ErrNoHopsesh, m.Name)
		}
		return WindowsHopsesh{}, err
	}
	f := strings.SplitN(strings.ReplaceAll(strings.TrimSpace(string(out)), "\r", ""), "\n", 2)
	w := WindowsHopsesh{Exe: strings.TrimSpace(f[0])}
	if len(f) == 2 {
		w.Shell = strings.TrimSpace(f[1])
	}
	return w, nil
}

// WindowsLine runs the program exe with args (plain words) in a Windows machine's ssh
// shell: cmd.exe (the default), PowerShell, or a bash (Git Bash, MSYS2).
func WindowsLine(exe, shell, args string) string {
	s := strings.ToLower(shell)
	switch {
	case strings.Contains(s, "powershell") || strings.Contains(s, "pwsh"):
		return "& " + transport.PSQuote(exe) + " " + args
	case strings.HasSuffix(s, "bash.exe") || strings.HasSuffix(s, `\sh.exe`):
		return transport.ShQuote(strings.ReplaceAll(exe, `\`, "/")) + " " + args // C:/… works there
	}
	return `"` + exe + `" ` + args // Windows OpenSSH quotes the whole line for cmd /c itself
}

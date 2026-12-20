// Package fakeagy is the stand-in agy (Google Antigravity's CLI) the tests, the scenarios
// and the test bundle run in place of the real one. It has no model, no sign-in and no
// network, and it answers only what hopsesh asks agy, the way agy 1.5.30 does:
//
//   - --version prints the version alone ("1.5.30"; $FAKE_AGY_VERSION sets another);
//   - -r, --conversation or --resume <id> opens a conversation of agy's own store: its
//     database must be there and read in the format hopsesh reads (package pb's check of
//     every step and of the trajectory). It prints one line and exits 0, or exits 1 with
//     `conversation "<id>" not found` (agy's words in print mode). -p/--print/--prompt and
//     --output-format are accepted with it; no turn is run. With $FAKE_AGY_HOLD set to a
//     file, it holds the conversation open the way agy does (an exclusive lock on its
//     presence/<id>.lock), writes that file once the lock is held, and keeps it until the
//     file is removed;
//   - conversations list [--limit N] [--sort size|age] prints agy's table of its saved
//     conversations, as agy 1.6.1 does (CI compares the stand-in with the latest agy):
//     largest first (then newest), or with --sort age oldest first, and a "Showing N of M"
//     line when --limit cuts the table short. A bad --sort or --limit exits 1 with agy's
//     "Error: ..." line on stderr (after the sub-command's usage when the flag does not
//     parse).
//
// The gemini folder is --gemini_dir (or --gemini-dir), else ~/.gemini. Everything else
// exits 2 with a message saying the stand-in does not implement it. Every call is
// appended to $FAKE_AGENT_LOG as "agy <args>".
//
// Write and Demo make conversations for it (and for hopsesh) to read.
package fakeagy

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version is the agy version the stand-in plays.
const Version = "1.5.30"

// Proc is one run of the stand-in.
type Proc struct {
	Args   []string
	Dir    string                      // the working folder
	Getenv func(string) (string, bool) // its environment (nil: the process's)
	Stdout io.Writer
	Stderr io.Writer
}

func (p Proc) getenv(k string) string {
	if p.Getenv != nil {
		v, _ := p.Getenv(k)
		return v
	}
	return os.Getenv(k)
}

func (p Proc) log(line string) {
	if f := p.getenv("FAKE_AGENT_LOG"); f != "" {
		if w, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(w, line)
			w.Close()
		}
	}
}

// args is a command line as agy reads it.
type args struct {
	version, print bool
	conversation   string // -r
	gemini         string
	outputFormat   string
	positional     []string
	// sub-command flags (conversations list)
	limit int
	sort  string
}

// errUsage is a command line the stand-in does not implement.
type errUsage string

func (e errUsage) Error() string { return string(e) }

// errAgy is a command line agy itself refuses: it prints "Error: <message>" on stderr,
// after the sub-command's usage when a flag does not parse, and exits 1 (agy 1.6.1).
type errAgy struct {
	msg   string
	usage bool
}

func (e errAgy) Error() string { return e.msg }

// listUsage is what agy prints for `conversations list` when one of its flags does not
// parse (agy 1.6.1).
const listUsage = `Usage: agy conversations list [flags]

List saved conversations and disk usage

Flags:
  -h       Show help
  --help   Show help
  --limit  Maximum conversations to show (0 for all) (default 20)
  --sort   Sort order: size or age (default size)
`

func notImplemented(what string) error {
	return errUsage("stand-in agy does not implement " + what + " (it plays agy " + Version + " for hopsesh's tests: --version, -r <id>, conversations list)")
}

// parse reads the flags agy takes, wherever they are (agy's are Go flags: -x, --x, -x=v,
// --x v), and the sub-command's.
func parse(in []string) (args, error) {
	a := args{limit: 20, sort: "size"}
	for i := 0; i < len(in); i++ {
		arg := in[i]
		if arg == "--" {
			a.positional = append(a.positional, in[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			a.positional = append(a.positional, arg)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		value := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(in) {
				if name == "limit" || name == "sort" {
					return "", errAgy{"flag needs an argument: -" + name, true}
				}
				return "", errUsage("flag needs an argument: -" + name)
			}
			i++
			return in[i], nil
		}
		var err error
		switch name {
		case "version":
			a.version = true
		case "r", "conversation", "resume":
			a.conversation, err = value()
		case "gemini_dir", "gemini-dir":
			a.gemini, err = value()
		case "p", "print", "prompt":
			a.print = true
			if hasVal {
				a.positional = append(a.positional, val)
			}
		case "output-format":
			a.outputFormat, err = value()
			if err == nil && a.outputFormat != "text" && a.outputFormat != "json" && a.outputFormat != "stream-json" {
				err = errUsage("invalid --output-format " + strconv.Quote(a.outputFormat))
			}
		case "limit":
			var v string
			if v, err = value(); err == nil {
				var perr error
				switch a.limit, perr = strconv.Atoi(v); {
				case perr != nil:
					err = errAgy{"invalid value " + strconv.Quote(v) + " for flag -limit: strconv.ParseInt: parsing " + strconv.Quote(v) + ": invalid syntax", true}
				case a.limit < 0:
					err = errAgy{"--limit must be non-negative", false}
				}
			}
		case "sort":
			if a.sort, err = value(); err == nil && a.sort != "size" && a.sort != "age" {
				err = errAgy{fmt.Sprintf("invalid --sort %q (want size or age)", a.sort), false}
			}
		default:
			err = notImplemented("the flag " + arg)
		}
		if err != nil {
			return a, err
		}
	}
	return a, nil
}

// geminiDir is the gemini folder: --gemini_dir, else ~/.gemini.
func (p Proc) geminiDir(a args) string {
	if a.gemini != "" {
		if !filepath.IsAbs(a.gemini) {
			return filepath.Join(p.Dir, a.gemini)
		}
		return a.gemini
	}
	home := p.getenv("HOME")
	if home == "" {
		home = p.getenv("USERPROFILE")
	}
	return filepath.Join(home, ".gemini")
}

// Main runs the stand-in and returns its exit code.
func Main(p Proc) int {
	p.log("agy " + strings.Join(p.Args, " "))
	a, err := parse(p.Args)
	if e, ok := err.(errAgy); ok {
		if e.usage {
			fmt.Fprint(p.Stderr, listUsage)
		}
		fmt.Fprintln(p.Stderr, "Error: "+e.msg)
		return 1
	}
	if err != nil {
		fmt.Fprintln(p.Stderr, err)
		return 2
	}
	switch {
	case a.version:
		v := p.getenv("FAKE_AGY_VERSION")
		if v == "" {
			v = Version
		}
		fmt.Fprintln(p.Stdout, v)
		return 0
	case len(a.positional) >= 1 && a.positional[0] == "conversations" && a.conversation == "" && !a.print:
		if len(a.positional) == 2 && a.positional[1] == "list" {
			return p.list(a)
		}
		fmt.Fprintln(p.Stderr, notImplemented("agy "+strings.Join(a.positional, " ")))
		return 2
	case a.conversation != "":
		if !a.print && len(a.positional) > 0 {
			fmt.Fprintln(p.Stderr, notImplemented("a first message with -r"))
			return 2
		}
		return p.resume(a)
	case a.print:
		fmt.Fprintln(p.Stderr, notImplemented("a new conversation: it has no model"))
		return 2
	case len(a.positional) > 0:
		fmt.Fprintln(p.Stderr, notImplemented("agy "+strings.Join(a.positional, " ")))
		return 2
	}
	fmt.Fprintln(p.Stderr, notImplemented("an interactive session: it has no model"))
	return 2
}

// resume opens a conversation of agy's store, checks it reads, and holds it open while
// $FAKE_AGY_HOLD asks.
func (p Proc) resume(a args) int {
	sid := a.conversation
	store := filepath.Join(p.geminiDir(a), string(CLI))
	file := filepath.Join(store, "conversations", sid+".db")
	if strings.ContainsAny(sid, `/\`) || sid == "" || sid == "." || sid == ".." {
		fmt.Fprintf(p.Stderr, "conversation %q not found\n", sid)
		return 1
	}
	if fi, err := os.Stat(file); err != nil || !fi.Mode().IsRegular() {
		fmt.Fprintf(p.Stderr, "conversation %q not found\n", sid)
		return 1
	}
	steps, err := Check(file)
	if err != nil {
		fmt.Fprintf(p.Stderr, "failed to load conversation %q: %v\n", sid, err)
		return 1
	}
	if hold := p.getenv("FAKE_AGY_HOLD"); hold != "" {
		if err := holdOpen(filepath.Join(store, "presence", sid+".lock"), hold); err != nil {
			fmt.Fprintf(p.Stderr, "stand-in agy: holding conversation %s: %v\n", sid, err)
			return 1
		}
	}
	switch a.outputFormat {
	case "json":
		fmt.Fprintf(p.Stdout, "{\"conversation_id\":%q,\"steps\":%d,\"result\":\"\"}\n", sid, steps)
	default:
		fmt.Fprintf(p.Stdout, "stand-in agy %s: conversation %s (%d steps); no model here, no turn run\n", Version, sid, steps)
	}
	return 0
}

// holdOpen takes the presence lock, writes ready, and keeps the lock until ready is
// removed (or two minutes pass).
func holdOpen(lockFile, ready string) error {
	if err := os.MkdirAll(filepath.Dir(lockFile), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	release, err := lockExclusive(f)
	if err != nil {
		return err
	}
	defer release()
	if err := os.WriteFile(ready, []byte("held\n"), 0o600); err != nil {
		return err
	}
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if _, err := os.Stat(ready); os.IsNotExist(err) {
			return nil
		}
	}
	return nil
}

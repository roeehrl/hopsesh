package mcp

// Kind is what a call does, which decides how it is served.
type Kind int

const (
	// Read changes nothing: it runs at once.
	Read Kind = iota
	// Write changes something (a session, a setting, a machine, the screen): the person
	// is asked first.
	Write
	// Window needs a person at a terminal (a password, a sign-in, a program to work in):
	// it opens in a terminal window, and the tool reports how it ended.
	Window
)

// Call is one call's command-line shape: its positional arguments and the flags given,
// by their command-line names.
type Call struct {
	Args  []string
	Flags map[string]any
}

// Set reports whether a flag was given and is not false or empty.
func (c Call) Set(flag string) bool {
	switch v := c.Flags[flag].(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case []string:
		return len(v) > 0
	}
	return true
}

// Any reports whether any flag was given.
func (c Call) Any() bool {
	for f := range c.Flags {
		if c.Set(f) {
			return true
		}
	}
	return false
}

// Policy is how one command is served.
type Policy struct {
	// Kind says what a call does. nil: the command is not served (Why says why).
	Kind func(Call) Kind
	// Bare names the action a command with sub-commands is when run by itself
	// (hopsesh hosts: "list").
	Bare string
	// NoJSON says when --json must not be added, for a command whose --json changes what
	// it does (hopsesh update --json only checks).
	NoJSON func(Call) bool
	// Terminal says the command may run in a terminal window (its Kind returns Window for
	// some call): the hidden terminal-cli verb runs no other command.
	Terminal bool
	// Asks says the call, run without --yes and with nobody at a terminal, prints what it
	// would do and stops at its question having changed nothing: the server runs it so to
	// show the person the plan. Set it only for a call whose every write is behind the
	// command's question; a command with --dry-run needs none (its dry run is the plan).
	Asks func(Call) bool
	// Mutates says some call of the command is not a Read, so its tool takes yes.
	Mutates bool
	// Why is why a command is not served.
	Why string
}

func always(k Kind) func(Call) Kind { return func(Call) Kind { return k } }

var (
	read  = Policy{Kind: always(Read)}
	write = Policy{Kind: always(Write), Mutates: true}
	// window is a command that always needs a terminal.
	window = Policy{Kind: always(Window), Terminal: true, Mutates: true}
)

// varies is a command whose calls differ: f says what each does.
func varies(f func(Call) Kind) Policy { return Policy{Kind: f, Mutates: true} }

// inTerminal is varies for a command some of whose calls need a terminal.
func inTerminal(f func(Call) Kind) Policy { return Policy{Kind: f, Mutates: true, Terminal: true} }

// readWith is a command that only reads when one of the flags is given (a plan, a list)
// and writes otherwise.
func readWith(flags ...string) Policy {
	return varies(func(c Call) Kind {
		for _, f := range flags {
			if c.Set(f) {
				return Read
			}
		}
		return Write
	})
}

// writeWith is a command that reads unless one of the flags is given.
func writeWith(flags ...string) Policy {
	return varies(func(c Call) Kind {
		for _, f := range flags {
			if c.Set(f) {
				return Write
			}
		}
		return Read
	})
}

func (p Policy) bare(name string) Policy { p.Bare = name; return p }

// asks marks a command that stops at its question before any write (see Policy.Asks).
func (p Policy) asks() Policy { p.Asks = func(Call) bool { return true }; return p }

// policies is every visible runnable command, by its words after "hopsesh" ("" is the
// program itself). TestEveryCommandHasAPolicy fails when the command line gains one that
// is not here, or loses one that is.
var policies = map[string]Policy{
	"": {Why: "the full-screen terminal UI: it is a way to pick the actions the other tools do, not an action"},
	// The server itself; its install, remove and status are served.
	"mcp":         {Why: "this server"},
	"mcp install": write,
	"mcp remove":  write,
	"mcp status":  read,

	"accounts add":     write,
	"accounts command": write,
	"accounts edit":    write,
	"accounts forget":  write,
	"accounts list":    read,
	// Without --run it prints the vendor's sign-in command; with it, the sign-in runs in a
	// terminal window.
	"accounts login":   writeWith("run"),
	"accounts refresh": read,
	"accounts scan":    read,
	"agents":           read,
	"archive":          read,
	"cd":               readWith("dry-run"),
	"cleanup":          readWith("dry-run"),
	"clouds":           read.bare("list"),
	"clouds allow":     write,
	"clouds cleanup":   readWith("list").asks(),
	"clouds continue":  write,
	"clouds deny":      write,
	// With a cloud alone it shows the remembered environments.
	"clouds env": varies(func(c Call) Kind {
		if len(c.Args) > 1 || c.Set("unset") {
			return Write
		}
		return Read
	}),
	"clouds test": read,
	"doctor":      read,
	"handoff":     readWith("dry-run"),
	// Any limit given is set; none shows them.
	"history": varies(func(c Call) Kind {
		if c.Any() {
			return Write
		}
		return Read
	}),
	"hosts": read.bare("list"),
	// A password machine logs in once to check the password, which is typed in a terminal.
	"hosts add": inTerminal(func(c Call) Kind {
		if c.Set("password") {
			return Window
		}
		return Write
	}),
	"hosts allow": write,
	"hosts auth": inTerminal(func(c Call) Kind {
		switch {
		case len(c.Args) > 1 && c.Args[1] == "password":
			return Window
		case len(c.Args) > 1 || c.Any():
			return Write
		}
		return Read
	}),
	"hosts deny":      write,
	"hosts setup":     write,
	"hosts setup-key": window,
	"hosts status":    read,
	"installs":        writeWith("align").asks(),
	"lineage archive": write,
	"lineage retry":   write,
	"ls":              read,
	"notices install": write,
	"notices remove":  write,
	"notices status":  read,
	// It opens a session in a terminal on the person's screen (--here too: nobody is at
	// the server's terminal).
	"open": write,
	"plan": read,
	// --json there leaves --run out.
	"pull": func() Policy {
		p := readWith("dry-run")
		p.NoJSON = func(c Call) bool { return c.Set("run") }
		return p
	}(),
	"push": readWith("dry-run"),
	"receive": varies(func(c Call) Kind {
		if len(c.Args) > 0 {
			return Write
		}
		return Read
	}),
	"serve":            window.bare("run"),
	"serve install":    write,
	"serve status":     read,
	"serve uninstall":  write,
	"show":             read,
	"skill":            read.bare("status"),
	"skill install":    write,
	"skill remove":     write,
	"terminals":        writeWith("use", "resume").bare("list"),
	"terminals attach": window,
	"terminals run":    window,
	"trust":            write.asks(),
	// --restore puts a block back without a question.
	"unblock": func() Policy {
		p := write
		p.Asks = func(c Call) bool { return !c.Set("restore") }
		return p
	}(),
	// --json there is for --list only.
	"undo": func() Policy {
		p := readWith("list").asks()
		p.NoJSON = func(c Call) bool { return !c.Set("list") }
		return p
	}(),
	// --json there only checks.
	"update": func() Policy {
		p := readWith("check").asks()
		p.NoJSON = func(c Call) bool { return !c.Set("check") }
		return p
	}(),
	"version": read,
}

// excludedFlags are flags no tool has as a parameter, with why. TestExcludedFlags fails
// on one the command line no longer has.
var excludedFlags = map[string]string{
	"json":           "every call asks for JSON where the command has it",
	"yes":            "the tools' own yes parameter, which the server passes on after the person agreed",
	"password-stdin": "a password never passes through a model: commands that need one open a terminal window",
}

// TerminalCommand reports whether the command (its words after "hopsesh") may run in a
// terminal window opened for a tool call.
func TerminalCommand(key string) bool { return policies[key].Terminal }

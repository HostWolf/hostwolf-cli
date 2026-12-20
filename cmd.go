package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// Command is one node of the command tree. A node with Sub is a group; a node
// with Run is a leaf. A group may name a Default sub command that runs when
// no sub command is given (e.g. "hostwolf apps servers" lists servers).
type Command struct {
	Name    string
	Aliases []string
	Short   string
	// Args documents the positional arguments, e.g. "<server> [directory]".
	Args string
	// Long is printed under the usage line by --help.
	Long string
	// Examples are printed at the end of --help.
	Examples []string
	Flags    func(f *flag.FlagSet)
	Run      func(c *Ctx) error
	Sub      []*Command
	Default  string
	// Hidden commands still run but are not listed in --help.
	Hidden bool
	// MinArgs/MaxArgs bound the positional arguments (MaxArgs -1 = unlimited).
	MinArgs, MaxArgs int
	parent           *Command
}

// UsageError is printed with the command's usage line and exits with code 2.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &UsageError{fmt.Sprintf(format, a...)} }

// ExitError carries a specific exit code (e.g. 3: confirmation needed).
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

const (
	exitError    = 1
	exitUsage    = 2
	exitConfirm  = 3
	exitAuth     = 4
	exitNotFound = 5
	exitCapacity = 6 // an order was refused: the region has no room right now (nothing ordered or charged)
	exitTimeout  = 124 // a command ended because its own timeout ran out (the coreutils `timeout` status; `apps run` documents the same)
)

func (c *Command) path() string {
	var parts []string
	for n := c; n != nil; n = n.parent {
		parts = append([]string{n.Name}, parts...)
	}
	return strings.Join(parts, " ")
}

func (c *Command) link() {
	for _, s := range c.Sub {
		s.parent = c
		s.link()
	}
}

func (c *Command) find(name string) *Command {
	for _, s := range c.Sub {
		if s.Name == name {
			return s
		}
		for _, a := range s.Aliases {
			if a == name {
				return s
			}
		}
	}
	return nil
}

// globalFlags are accepted by every command, before or after its arguments.
func globalFlags(f *flag.FlagSet) {
	f.Bool("json", false, "Print the API's JSON instead of a table")
	f.String("token", "", "API token to use instead of the saved one (or set HOSTWOLF_APPS_TOKEN / HOSTWOLF_GAMES_TOKEN)")
	f.Bool("no-update-check", false, "Skip the daily check for a newer version")
	f.Bool("help", false, "Show help")
}

func (c *Command) flagSet() *flag.FlagSet {
	fs := flag.NewFlagSet(c.path(), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	globalFlags(fs)
	if c.Flags != nil {
		c.Flags(fs)
	}
	return fs
}

type boolFlag interface{ IsBoolFlag() bool }

// parseArgs parses flags anywhere among the arguments ("--" ends flags).
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' || isNumber(a) {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		value, hasValue := "", false
		if k, v, ok := strings.Cut(name, "="); ok {
			name, value, hasValue = k, v, true
		}
		if name == "h" {
			name = "help"
		}
		fl := fs.Lookup(name)
		if fl == nil {
			return nil, usagef("unknown flag: -%s", strings.TrimLeft(a, "-"))
		}
		if bf, ok := fl.Value.(boolFlag); ok && bf.IsBoolFlag() {
			if !hasValue {
				value = "true"
			}
		} else if !hasValue {
			if i+1 >= len(args) {
				return nil, usagef("flag --%s needs a value", name)
			}
			i++
			value = args[i]
		}
		if err := fs.Set(name, value); err != nil {
			return nil, usagef("invalid value %q for --%s", value, name)
		}
	}
	return pos, nil
}

func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

// Execute runs the command line and returns the process exit code.
func Execute(root *Command, args []string, env *Env) int {
	root.link()
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-version" || args[0] == "-V") {
		// The flag every CLI answers: the same line as `hostwolf version`, without the update check.
		fmt.Fprintf(env.Stdout, "hostwolf %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}
	cmd := root
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "help" && cmd == root {
			// "hostwolf help apps servers" == "hostwolf apps servers --help"
			args = append(append([]string{}, args[i+1:]...), "--help")
			i = 0
			continue
		}
		if strings.HasPrefix(a, "-") {
			break
		}
		next := cmd.find(a)
		if next == nil {
			break
		}
		cmd = next
		i++
	}
	rest := args[i:]
	if cmd.Run == nil && cmd.Default != "" && !hasHelp(rest) {
		cmd = cmd.find(cmd.Default)
	}
	if cmd.Run == nil {
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			fmt.Fprintf(env.Stderr, "Error: unknown command %q for %q\n\n", rest[0], cmd.path())
			printHelp(env.Stderr, cmd)
			return exitUsage
		}
		printHelp(env.Stdout, cmd)
		if hasHelp(rest) || len(rest) == 0 {
			return 0
		}
		return exitUsage
	}
	fs := cmd.flagSet()
	pos, err := parseArgs(fs, rest)
	if err != nil {
		fmt.Fprintf(env.Stderr, "Error: %s\nUsage: %s\nRun '%s --help' for details.\n", err, usageLine(cmd), cmd.path())
		return exitUsage
	}
	if b, _ := strconv.ParseBool(fs.Lookup("help").Value.String()); b {
		printHelp(env.Stdout, cmd)
		return 0
	}
	if len(pos) < cmd.MinArgs || (cmd.MaxArgs >= 0 && len(pos) > cmd.MaxArgs) {
		msg := "missing arguments"
		if len(pos) > cmd.MinArgs {
			msg = "too many arguments"
		}
		fmt.Fprintf(env.Stderr, "Error: %s\nUsage: %s\nRun '%s --help' for details.\n", msg, usageLine(cmd), cmd.path())
		return exitUsage
	}
	ctx := &Ctx{Cmd: cmd, Args: pos, fs: fs, Env: env}
	ctx.JSON = ctx.Bool("json")
	err = cmd.Run(ctx)
	if !ctx.Bool("no-update-check") && !ctx.JSON && cmd.Name != "version" {
		maybeNotifyUpdate(env)
	}
	if err == nil {
		return 0
	}
	return reportError(env, cmd, err)
}

func hasHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

func reportError(env *Env, cmd *Command, err error) int {
	var ue *UsageError
	if errors.As(err, &ue) {
		fmt.Fprintf(env.Stderr, "Error: %s\nUsage: %s\nRun '%s --help' for details.\n", ue.msg, usageLine(cmd), cmd.path())
		return exitUsage
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintln(env.Stderr, ee.Msg)
		}
		return ee.Code
	}
	var ae *APIError
	if errors.As(err, &ae) {
		if ae.IsCapacity() {
			fmt.Fprintf(env.Stderr, "Error: %s\n", ae.Message)
		} else {
			fmt.Fprintf(env.Stderr, "Error: %s\n", ae.Error())
		}
		if hint := ae.Hint(); hint != "" {
			fmt.Fprintln(env.Stderr, hint)
		}
		switch {
		case ae.Status == 401 || ae.Status == 403:
			return exitAuth
		case ae.Status == 404:
			return exitNotFound
		case ae.IsCapacity():
			return exitCapacity
		case ae.ConfirmRequired:
			return exitConfirm
		}
		return exitError
	}
	fmt.Fprintf(env.Stderr, "Error: %s\n", err)
	return exitError
}

func usageLine(c *Command) string {
	s := c.path()
	if c.Run == nil {
		return s + " <command>"
	}
	if c.Args != "" {
		s += " " + c.Args
	}
	return s + " [flags]"
}

func printHelp(w io.Writer, c *Command) {
	if c.Short != "" {
		fmt.Fprintln(w, c.Short)
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "Usage:\n  %s\n", usageLine(c))
	if c.Long != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(c.Long, "\n"))
	}
	if len(c.Sub) > 0 {
		fmt.Fprintln(w, "\nCommands:")
		width := 0
		for _, s := range c.Sub {
			if s.Hidden {
				continue
			}
			if len(s.Name) > width {
				width = len(s.Name)
			}
		}
		for _, s := range c.Sub {
			if s.Hidden {
				continue
			}
			fmt.Fprintf(w, "  %-*s  %s\n", width, s.Name, s.Short)
		}
		if c.Default != "" {
			fmt.Fprintf(w, "\nWith no command, '%s' runs '%s %s'.\n", c.path(), c.path(), c.Default)
		}
	}
	if c.Run != nil {
		fs := c.flagSet()
		var own, global []*flag.Flag
		g := flag.NewFlagSet("", flag.ContinueOnError)
		globalFlags(g)
		fs.VisitAll(func(f *flag.Flag) {
			if g.Lookup(f.Name) != nil {
				global = append(global, f)
			} else {
				own = append(own, f)
			}
		})
		if len(own) > 0 {
			fmt.Fprintln(w, "\nFlags:")
			printFlags(w, own)
		}
		fmt.Fprintln(w, "\nGlobal flags:")
		printFlags(w, global)
	} else {
		fmt.Fprintf(w, "\nRun '%s <command> --help' for details on a command.\n", c.path())
	}
	if len(c.Examples) > 0 {
		fmt.Fprintln(w, "\nExamples:")
		for _, e := range c.Examples {
			fmt.Fprintf(w, "  %s\n", e)
		}
	}
}

func printFlags(w io.Writer, flags []*flag.Flag) {
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	rows := make([][2]string, 0, len(flags))
	width := 0
	for _, f := range flags {
		name := "--" + f.Name
		if bf, ok := f.Value.(boolFlag); !ok || !bf.IsBoolFlag() {
			name += " <value>"
		}
		if len(name) > width {
			width = len(name)
		}
		usage := f.Usage
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
			usage += fmt.Sprintf(" (default %s)", f.DefValue)
		}
		rows = append(rows, [2]string{name, usage})
	}
	for _, r := range rows {
		fmt.Fprintf(w, "  %-*s  %s\n", width, r[0], r[1])
	}
}

// Ctx is what a command's Run gets.
type Ctx struct {
	Cmd  *Command
	Args []string
	Env  *Env
	JSON bool
	fs   *flag.FlagSet
}

func (c *Ctx) String(name string) string {
	f := c.fs.Lookup(name)
	if f == nil {
		panic("undefined flag " + name)
	}
	return f.Value.String()
}

func (c *Ctx) Bool(name string) bool {
	b, _ := strconv.ParseBool(c.String(name))
	return b
}

func (c *Ctx) Int(name string) int {
	n, _ := strconv.Atoi(c.String(name))
	return n
}

func (c *Ctx) Float(name string) float64 {
	n, _ := strconv.ParseFloat(c.String(name), 64)
	return n
}

// IsSet reports whether the flag was given on the command line.
func (c *Ctx) IsSet(name string) bool {
	set := false
	c.fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func (c *Ctx) Arg(i int) string {
	if i < len(c.Args) {
		return c.Args[i]
	}
	return ""
}

func (c *Ctx) Printf(format string, a ...any) { fmt.Fprintf(c.Env.Stdout, format, a...) }
func (c *Ctx) Println(a ...any)               { fmt.Fprintln(c.Env.Stdout, a...) }

// Info goes to stderr so stdout stays clean for pipes.
func (c *Ctx) Info(format string, a ...any) { fmt.Fprintf(c.Env.Stderr, format+"\n", a...) }

// Env bundles the process environment so tests can swap it.
type Env struct {
	Stdout, Stderr io.Writer
	Stdin          io.Reader
	Getenv         func(string) string
	// OpenURL opens a browser; nil means print only.
	OpenURL func(string) error
	// StdinIsTerminal is used to decide whether to prompt.
	StdinIsTerminal  bool
	StderrIsTerminal bool
	ReadSecret       func(prompt string) (string, error)
}

func defaultEnv() *Env {
	return &Env{
		Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin, Getenv: os.Getenv,
		OpenURL: openBrowser, StdinIsTerminal: isTerminal(os.Stdin), StderrIsTerminal: isTerminal(os.Stderr), ReadSecret: readSecret,
	}
}

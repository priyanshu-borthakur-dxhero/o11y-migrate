// Command migrate moves an observability setup from another platform to
// Datadog. See PLAN.md.
//
//	migrate discover   read the source account (read-only) into a snapshot and write the report
//	migrate report     regenerate the report from a snapshot
//	migrate assess     write the stage-1 assessment (Excel and HTML) from a snapshot
//	migrate plan       translate the inventory (not implemented yet)
//	migrate generate   write Terraform and JSON drafts (not implemented yet)
//	migrate validate   compare source and target query results (not implemented yet)
//	migrate version    print the version
//
// Exit codes: 0 ok, 1 runtime error, 2 usage error, 3 partial (finished, but some
// items need manual work or did not match).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

const (
	exitOK      = 0
	exitRuntime = 1
	exitUsage   = 2
	exitPartial = 3
)

// Env is everything a command needs from the outside world, so tests can
// inject all of it.
type Env struct {
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	HTTP           *http.Client // nil means the library default
	Now            func() time.Time
	Ctx            context.Context // nil means context.Background()
}

func (e *Env) ctx() context.Context {
	if e.Ctx != nil {
		return e.Ctx
	}
	return context.Background()
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// cmdFunc runs one subcommand. args excludes the subcommand name.
type cmdFunc = func(args []string, env *Env) int

// commands is the dispatch table. Each command file registers itself in an
// init function, so adding a command never touches this file.
var commands = map[string]func(args []string, env *Env) int{
	"version": cmdVersion,
}

// summaries are the one-line descriptions shown by usage.
var summaries = map[string]string{
	"version": "print the version",
}

func register(name, summary string, fn cmdFunc) {
	commands[name] = fn
	summaries[name] = summary
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	env := &Env{Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Now: time.Now, Ctx: ctx}
	os.Exit(run(os.Args[1:], env))
}

// run dispatches args (without the program name) and returns the exit code.
func run(args []string, env *Env) int {
	if len(args) == 0 {
		usage(env.Stderr)
		return exitUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(env.Stdout)
		return exitOK
	}
	fn, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(env.Stderr, "migrate: unknown command %q\n\n", args[0])
		usage(env.Stderr)
		return exitUsage
	}
	return fn(args[1:], env)
}

func usage(w io.Writer) {
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("usage: migrate <command> [flags]\n\ncommands:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %-9s %s\n", n, summaries[n])
	}
	b.WriteString("\nRun 'migrate <command> -h' for the flags of a command.\n")
	_, _ = io.WriteString(w, b.String())
}

func cmdVersion(args []string, env *Env) int {
	fs := newFlagSet("version", env)
	if code, done := parse(fs, args); done {
		return code
	}
	fmt.Fprintf(env.Stdout, "migrate %s\n", version)
	return exitOK
}

// newFlagSet returns a FlagSet that reports errors to env.Stderr and never
// exits the process.
func newFlagSet(name string, env *Env) *flag.FlagSet {
	fs := flag.NewFlagSet("migrate "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs
}

// parse parses args. done is true when the command must return code at once
// (-h gives 0, a bad flag or stray argument gives 2).
func parse(fs *flag.FlagSet, args []string) (code int, done bool) {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK, true
		}
		return exitUsage, true
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(fs.Output(), "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return exitUsage, true
	}
	return 0, false
}

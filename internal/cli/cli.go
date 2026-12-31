package cli

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/arjunmahishi/tinyapps/internal/core"
	"github.com/arjunmahishi/tinyapps/internal/server"
)

//go:embed SKILL.md
var skillMarkdown string

type command struct {
	name       string
	summary    string
	help       string
	required   []string
	optional   []string
	flagsUsage string
	setupFlags func(*flag.FlagSet)
	run        func([]string) error
}

var commands = []command{
	{name: "skill", summary: "Print the tinyapps agent skill", run: printSkill},
	{name: "delete", summary: "Permanently remove a page and its data", required: []string{"<apps|artifacts>", "<name>"}, run: deletePage},
	{name: "list", summary: "List apps and artifacts with their file paths", optional: []string{"apps|artifacts"}, run: listPages},
	screenshotCommand(),
	{name: "version", summary: "Print the build version", run: printVersion},
}

func (cmd command) usage() string {
	usage := "Usage: tinyapps " + cmd.name
	for _, arg := range cmd.required {
		usage += " " + arg
	}
	for _, arg := range cmd.optional {
		usage += " [" + arg + "]"
	}
	if cmd.flagsUsage != "" {
		usage += " " + cmd.flagsUsage
	}
	return usage
}

const rootUsage = "Usage: tinyapps [command]"

func printHelp(text string) error {
	if _, err := io.WriteString(os.Stdout, text); err != nil {
		return fmt.Errorf("print help: %w", err)
	}
	return nil
}

func rootHelp() string {
	var help strings.Builder
	help.WriteString(rootUsage + "\n\nStart the server when no command is given.\n\nCommands:\n")
	for _, cmd := range commands {
		fmt.Fprintf(&help, "  %-10s %s\n", cmd.name, cmd.summary)
	}
	help.WriteString("\nRun tinyapps <command> --help for command usage.\n")
	return help.String()
}

func parseFlags(name string, args []string, setupFlags func(*flag.FlagSet)) ([]string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if setupFlags == nil {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		return flags.Args(), nil
	}
	setupFlags(flags)
	var flagArgs, positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positionals = append(positionals, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if f := flags.Lookup(name); f != nil && !hasValue {
			if boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !boolFlag.IsBoolFlag() {
				if i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			}
		}
	}
	if err := flags.Parse(flagArgs); err != nil {
		return nil, err
	}
	return positionals, nil
}

// Run executes the tinyapps command-line entry point.
func Run(args []string) error {
	args, err := parseFlags("tinyapps", args, nil)
	if errors.Is(err, flag.ErrHelp) {
		return printHelp(rootHelp())
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, rootUsage)
	}
	if len(args) == 0 {
		config, err := LoadConfig()
		if err != nil {
			return err
		}
		return serve(config)
	}

	for _, cmd := range commands {
		if cmd.name != args[0] {
			continue
		}
		positionals, err := parseFlags("tinyapps "+cmd.name, args[1:], cmd.setupFlags)
		if errors.Is(err, flag.ErrHelp) {
			description := cmd.summary
			if cmd.help != "" {
				description = cmd.help
			}
			return printHelp(cmd.usage() + "\n\n" + description + "\n")
		}
		if err != nil {
			return fmt.Errorf("%w\n%s", err, cmd.usage())
		}
		if len(positionals) < len(cmd.required) || len(positionals) > len(cmd.required)+len(cmd.optional) {
			return fmt.Errorf("wrong number of arguments\n%s", cmd.usage())
		}
		return cmd.run(positionals)
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], rootUsage)
}

func printSkill(_ []string) error {
	if _, err := io.WriteString(os.Stdout, skillMarkdown); err != nil {
		return fmt.Errorf("print skill: %w", err)
	}
	return nil
}

func printVersion(_ []string) error {
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok {
		var revision, timestamp string
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.time":
				timestamp = setting.Value
			}
		}
		if len(revision) >= 12 && timestamp != "" {
			committed, err := time.Parse(time.RFC3339, timestamp)
			if err != nil {
				return fmt.Errorf("parse build commit time: %w", err)
			}
			short := revision[:7]
			date := committed.UTC().Format(time.DateOnly)
			release := strings.TrimSuffix(info.Main.Version, "+dirty")
			// Go's Git pseudo-versions end with the 12-character commit ID.
			if strings.HasPrefix(release, "v") && !strings.HasSuffix(release, "-"+revision[:12]) {
				version = release
			}
			version = fmt.Sprintf("%s (%s, %s)", version, short, date)
		}
	}
	if _, err := fmt.Printf("tinyapps %s\n", version); err != nil {
		return fmt.Errorf("print version: %w", err)
	}
	return nil
}

func deletePage(args []string) error {
	home, err := resolveHome()
	if err != nil {
		return err
	}
	kind, name := args[0], args[1]
	if err := core.Delete(home, kind, name); err != nil {
		return err
	}
	singular := "artifact"
	if kind == core.KindApps {
		singular = "app"
	}
	if _, err := fmt.Printf("deleted %s %s\n", singular, name); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func serve(config Config) error {
	for _, kind := range []string{core.KindApps, core.KindArtifacts} {
		path := filepath.Join(config.Home, "web", kind)
		if err := os.MkdirAll(path, 0o777); err != nil {
			return fmt.Errorf("create %s: %w", path, err)
		}
	}
	dataPath := filepath.Join(config.Home, "data")
	if err := os.MkdirAll(dataPath, 0o777); err != nil {
		return fmt.Errorf("create %s: %w", dataPath, err)
	}

	address := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", address, err)
	}
	fmt.Printf("tinyapps serving %s on :%d\n", config.Home, config.Port)

	handler, err := server.New(config.Home, config.Hosts, config.BasePath)
	if err != nil {
		return err
	}
	defer handler.Close()
	return http.Serve(listener, handler)
}

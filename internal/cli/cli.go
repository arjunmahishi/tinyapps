package cli

import (
	_ "embed"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/arjunmahishi/tinyapps/internal/core"
	"github.com/arjunmahishi/tinyapps/internal/server"
)

//go:embed SKILL.md
var skillMarkdown string

func parseFlags(name string, args []string) ([]string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	return flags.Args(), nil
}

// Run executes the tinyapps command-line entry point.
func Run(args []string) error {
	args, err := parseFlags("tinyapps", args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		config, err := LoadConfig()
		if err != nil {
			return err
		}
		return serve(config)
	}

	switch args[0] {
	case "skill":
		args, err = parseFlags("tinyapps skill", args[1:])
		if err != nil {
			return err
		}
		if len(args) != 0 {
			return fmt.Errorf("usage: tinyapps")
		}
		if _, err := io.WriteString(os.Stdout, skillMarkdown); err != nil {
			return fmt.Errorf("print skill: %w", err)
		}
		return nil
	case "delete":
		args, err = parseFlags("tinyapps delete", args[1:])
		if err != nil {
			return err
		}
		if len(args) != 2 {
			return fmt.Errorf("usage: tinyapps")
		}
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
	default:
		return fmt.Errorf("usage: tinyapps")
	}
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

	handler, err := server.New(config.Home, config.Hosts)
	if err != nil {
		return err
	}
	defer handler.Close()
	return http.Serve(listener, handler)
}

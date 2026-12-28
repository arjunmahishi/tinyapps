package cli

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/arjunmahishi/tinyapps/internal/core"
	"github.com/arjunmahishi/tinyapps/internal/server"
)

// Run executes the tinyapps command-line entry point.
func Run(args []string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("usage: tinyapps")
	}
	return serve(config)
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

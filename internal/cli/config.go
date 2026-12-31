package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var basePathPattern = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)

// Config holds the server settings read from the environment.
type Config struct {
	Home     string
	Host     string
	Port     int
	Hosts    []string
	BasePath string
}

func resolveHome() (string, error) {
	home, ok := os.LookupEnv("TINYAPPS_HOME")
	if !ok {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("determine home directory: %w", err)
		}
		return filepath.Join(userHome, "tinyapps"), nil
	}
	return filepath.Clean(home), nil
}

func resolveBasePath() (string, error) {
	basePath := os.Getenv("TINYAPPS_BASE_PATH")
	if basePath != "" && (!basePathPattern.MatchString(basePath) || path.Clean(basePath) != basePath) {
		return "", fmt.Errorf("invalid TINYAPPS_BASE_PATH %q: expected a clean URL path such as /tinyapps", basePath)
	}
	return basePath, nil
}

// LoadConfig reads the tinyapps environment settings and applies defaults.
func LoadConfig() (Config, error) {
	home, err := resolveHome()
	if err != nil {
		return Config{}, err
	}

	portText, ok := os.LookupEnv("TINYAPPS_PORT")
	if !ok {
		portText = "8080"
	}
	port, err := strconv.Atoi(strings.TrimSpace(portText))
	if err != nil {
		return Config{}, fmt.Errorf("invalid TINYAPPS_PORT %q: %w", portText, err)
	}

	host, ok := os.LookupEnv("TINYAPPS_HOST")
	if !ok {
		host = "0.0.0.0"
	}

	var hosts []string
	for entry := range strings.SplitSeq(os.Getenv("TINYAPPS_HOSTS"), ",") {
		host := strings.ToLower(strings.TrimSpace(entry))
		if host != "" {
			hosts = append(hosts, host)
		}
	}

	basePath, err := resolveBasePath()
	if err != nil {
		return Config{}, err
	}

	return Config{
		Home:     home,
		Host:     host,
		Port:     port,
		Hosts:    hosts,
		BasePath: basePath,
	}, nil
}

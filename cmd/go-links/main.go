// Command go-links serves short links that redirect to UTM-tagged destinations and records
// each click in local TSV files.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/coreyhaines31/go-links/internal/links"
)

// minTokenLen is the shortest LINKS_TOKEN the server accepts.
const minTokenLen = 16

// settings is how the server was asked to run, read from the environment.
type settings struct {
	config    links.Config
	port      int
	listenAll bool
}

// settingsFromEnv reads LINKS_TOKEN (required, at least 16 characters), LINKS_DATA_DIR
// (default data), LINKS_PORT (default 8080), and LINKS_HOST (127.0.0.1 by default, or
// 0.0.0.0). An empty variable counts as unset.
func settingsFromEnv(getenv func(string) string) (settings, error) {
	token := getenv("LINKS_TOKEN")
	if len(token) < minTokenLen {
		return settings{}, fmt.Errorf("set LINKS_TOKEN to a secret of at least %d characters", minTokenLen)
	}
	dataDir := orDefault(getenv("LINKS_DATA_DIR"), "data")
	portText := orDefault(getenv("LINKS_PORT"), "8080")
	port, err := strconv.ParseUint(portText, 10, 64)
	if err != nil || port == 0 || port > 65535 {
		return settings{}, fmt.Errorf("LINKS_PORT must be a number from 1 to 65535, not '%s'", portText)
	}
	host := orDefault(getenv("LINKS_HOST"), "127.0.0.1")
	if host != "127.0.0.1" && host != "0.0.0.0" {
		return settings{}, fmt.Errorf("LINKS_HOST must be 127.0.0.1 or 0.0.0.0, not '%s'", host)
	}
	return settings{
		config:    links.Config{DataDir: dataDir, Token: token},
		port:      int(port),
		listenAll: host == "0.0.0.0",
	}, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Getenv, os.Stderr)
	stop()
	os.Exit(code)
}

// run serves until ctx is done, then lets open requests finish. It returns the exit code:
// 0 after a clean stop, 1 when the server fails, and 2 for bad settings.
func run(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	s, err := settingsFromEnv(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "go-links: %v\n", err)
		return 2
	}
	host := "127.0.0.1"
	if s.listenAll {
		host = "0.0.0.0"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(s.port)))
	if err != nil {
		fmt.Fprintf(stderr, "go-links: %v\n", err)
		return 1
	}
	app := links.NewApp(s.config)
	app.ErrorLog = stderr
	srv := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	fmt.Fprintf(stderr, "go-links: serving http://%s:%d with data in %s\n", host, s.port, s.config.DataDir)

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		fmt.Fprintf(stderr, "go-links: %v\n", err)
		return 1
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		fmt.Fprintf(stderr, "go-links: %v\n", err)
		return 1
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "go-links: %v\n", err)
		return 1
	}
	return 0
}

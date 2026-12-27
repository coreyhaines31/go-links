package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreyhaines31/go-links/internal/links"
)

const token = "0123456789abcdef"

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestSettingsDefaults(t *testing.T) {
	s, err := settingsFromEnv(envOf(map[string]string{"LINKS_TOKEN": token}))
	if err != nil {
		t.Fatal(err)
	}
	want := settings{config: links.Config{DataDir: "data", Token: token}, port: 8080, listenAll: false}
	if s != want {
		t.Fatalf("settings = %+v, want %+v", s, want)
	}
}

func TestSettingsReadPortHostAndDataFolder(t *testing.T) {
	s, err := settingsFromEnv(envOf(map[string]string{
		"LINKS_TOKEN":    token,
		"LINKS_PORT":     "9000",
		"LINKS_HOST":     "0.0.0.0",
		"LINKS_DATA_DIR": "/var/lib/links",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if s.port != 9000 || !s.listenAll || s.config.DataDir != "/var/lib/links" {
		t.Fatalf("settings = %+v", s)
	}
}

func TestSettingsRefuseMissingTokenBadPortOrHost(t *testing.T) {
	cases := []struct {
		env    map[string]string
		wantIn string
	}{
		{map[string]string{}, "LINKS_TOKEN"},
		{map[string]string{"LINKS_TOKEN": "short"}, "LINKS_TOKEN"},
		{map[string]string{"LINKS_TOKEN": token[:15]}, "LINKS_TOKEN"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "70000"}, "LINKS_PORT"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "0"}, "LINKS_PORT"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "-1"}, "LINKS_PORT"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "eighty"}, "LINKS_PORT"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "80", "LINKS_HOST": "example.com"}, "LINKS_HOST"},
		{map[string]string{"LINKS_TOKEN": token, "LINKS_HOST": "localhost"}, "LINKS_HOST"},
	}
	for _, c := range cases {
		_, err := settingsFromEnv(envOf(c.env))
		if err == nil || !strings.Contains(err.Error(), c.wantIn) {
			t.Errorf("%v: err = %v, want it to mention %s", c.env, err, c.wantIn)
		}
	}
	if _, err := settingsFromEnv(envOf(map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": "65535"})); err != nil {
		t.Errorf("port 65535: %v", err)
	}
}

// syncBuffer is a bytes.Buffer that the server goroutines and the test can share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunExitsWith2ForBadSettings(t *testing.T) {
	var stderr syncBuffer
	code := run(context.Background(), envOf(map[string]string{}), &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if got := stderr.String(); got != "go-links: set LINKS_TOKEN to a secret of at least 16 characters\n" {
		t.Fatalf("stderr = %q", got)
	}
}

func TestRunExitsWith1WhenThePortIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	var stderr syncBuffer
	code := run(context.Background(), envOf(map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": port, "LINKS_DATA_DIR": t.TempDir()}), &stderr)
	if code != 1 || !strings.HasPrefix(stderr.String(), "go-links: ") {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
}

// freePort finds a loopback port that nothing is listening on right now.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	return port
}

func TestRunServesUntilStoppedThenExitsWith0(t *testing.T) {
	port := freePort(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr syncBuffer
	exit := make(chan int, 1)
	go func() {
		exit <- run(ctx, envOf(map[string]string{"LINKS_TOKEN": token, "LINKS_PORT": port, "LINKS_DATA_DIR": dir}), &stderr)
	}()

	base := "http://127.0.0.1:" + port
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || string(body) != "ok\n" {
				t.Fatalf("healthz = %d %q", resp.StatusCode, body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never answered: %v (stderr %q)", err, stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	req, _ := http.NewRequest("POST", base+"/api/links", strings.NewReader(`{"slug":"bf","url":"https://shop.example/?utm_campaign=black-friday"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("create = %d", resp.StatusCode)
	}
	resp, err = client.Get(base + "/bf")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "https://shop.example/?utm_campaign=black-friday" {
		t.Fatalf("visit = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	cancel()
	select {
	case code := <-exit:
		if code != 0 {
			t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
	want := "go-links: serving http://127.0.0.1:" + port + " with data in " + dir + "\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	if strings.Contains(stderr.String(), token) {
		t.Fatal("the token was printed")
	}
}

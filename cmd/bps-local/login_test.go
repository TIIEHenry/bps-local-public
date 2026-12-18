package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sunboyzoey/GPT-BPS/internal/auth"
)

func TestLoginExistingCredentialsRefusedBeforeBrowserOrNetwork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oauth.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []loginOptions{{}, {Method: "device"}, {Method: "browser"}, {Method: "browser", NoBrowser: true}} {
		var output bytes.Buffer
		opts.AuthPath, opts.ProxyURL = path, "invalid proxy"
		err := runLogin(context.Background(), opts, strings.NewReader(""), &output)
		if err == nil || !strings.Contains(err.Error(), "destination exists") || output.Len() != 0 {
			t.Fatal("attempted login before refusing existing credentials", err)
		}
		contents, err := os.ReadFile(path)
		if err != nil || string(contents) != "original" {
			t.Fatal("existing credentials changed")
		}
	}
}

func TestLoginFlagsRejectUnusableModes(t *testing.T) {
	for _, tc := range []struct {
		login           bool
		method, browser string
		noBrowser       bool
	}{
		{false, "browser", "", false}, {false, "device", "", false}, {false, "", "chrome", false},
		{true, "unknown", "", false}, {true, "browser", "chrome", true}, {true, "device", "chrome", false},
	} {
		if err := validateLoginFlags(tc.login, tc.method, tc.browser, tc.noBrowser); err == nil {
			t.Fatal("unsupported flags were accepted", tc)
		}
	}
	if err := validateLoginFlags(true, "", "", true); err != nil {
		t.Fatal("server device login rejected", err)
	}
	if err := validateLoginFlags(true, "browser", "", false); err != nil {
		t.Fatal(err)
	}
	if err := validateLoginFlags(true, "browser", "", true); err != nil {
		t.Fatal("manual browser login rejected", err)
	}
}

func TestManualBrowserLoginPrintsPKCELinkAndValidatesCallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oauth.json")
	opts := loginOptions{Method: "browser", NoBrowser: true, AuthPath: path}
	input := auth.BrowserRedirect + "?code=fixture-secret&state=another-login\r\n"
	var output bytes.Buffer
	err := runLogin(context.Background(), opts, strings.NewReader(input), &output)
	if err == nil || !strings.Contains(err.Error(), "state mismatch") {
		t.Fatal("expected the pasted callback to be checked against this login")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid callback created an OAuth file")
	}
	for _, forbidden := range []string{"fixture-secret", "another-login", "code_verifier", "Device code", "Opening an isolated browser"} {
		if strings.Contains(output.String()+err.Error(), forbidden) {
			t.Fatal("unexpected manual login output", forbidden)
		}
	}
	links := 0
	for line := range strings.Lines(output.String()) {
		if !strings.HasPrefix(line, "https://") {
			continue
		}
		links++
		u, err := url.Parse(strings.TrimSpace(line))
		if err != nil || u.Host != "auth.openai.com" || u.Path != "/oauth/authorize" {
			t.Fatal("expected a standalone authorization link")
		}
		q := u.Query()
		if q.Get("redirect_uri") != auth.BrowserRedirect || q.Get("state") == "" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
			t.Fatal("missing browser authorization parameters")
		}
	}
	if links != 1 {
		t.Fatal("expected one copyable link")
	}
}

func TestPromptBrowserCallback(t *testing.T) {
	callback := auth.BrowserRedirect + "?code=fixture-secret&state=fixture-state"
	for _, line := range []string{callback, "  " + callback + "  \r\n", callback + "\n", callback + "xy\b\x7f\r"} {
		var out bytes.Buffer
		got, err := promptBrowserCallback(context.Background(), "https://example.org/", strings.NewReader(line), &out)
		if err != nil || got != callback || strings.Contains(out.String(), "fixture-secret") {
			t.Fatal("callback was changed or disclosed", err)
		}
	}
	for _, in := range []io.Reader{
		strings.NewReader(""), strings.NewReader(" \r\n"),
		strings.NewReader(strings.Repeat("x", auth.MaxBrowserCallbackBytes+1)),
		strings.NewReader(callback + "\x03"), strings.NewReader(callback + "\x04"),
		iotest.ErrReader(errors.New("fixture-secret")),
	} {
		got, err := promptBrowserCallback(context.Background(), "https://example.org/", in, io.Discard)
		if err == nil || got != "" || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatal("invalid input was accepted or disclosed")
		}
	}
}

func TestPromptBrowserCallbackDeadlineWhileWaiting(t *testing.T) {
	in, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := promptBrowserCallback(ctx, "https://example.org/", in, io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("callback prompt did not respect the login deadline", err)
	}
}

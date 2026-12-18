package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sunboyzoey/GPT-BPS/internal/auth"
	"golang.org/x/term"
)

func promptBrowserCallback(ctx context.Context, address string, in io.Reader, out io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, err := fmt.Fprintf(out, "Open this link in your browser and approve BPS access within 15 minutes. Keep both links private.\n\n%s\n\n"+
		"Copy the full bps.openai.com callback URL from the address bar, including code and state.\n"+
		"If the URL is no longer visible, press Ctrl+C and run again without --no-browser.\n", address)
	if err != nil {
		return "", errors.New("cannot display the BPS authorization link")
	}

	// Disable echo before prompting. Restore the terminal even when the login
	// deadline expires while stdin is still blocked.
	defer fmt.Fprintln(out)
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		state, err := term.MakeRaw(fd)
		if err != nil {
			return "", errors.New("cannot hide callback input in this terminal")
		}
		defer term.Restore(fd, state)
	}
	if _, err := fmt.Fprint(out, "Paste the callback URL and press Enter (input hidden) > "); err != nil {
		return "", errors.New("cannot display the BPS callback prompt")
	}

	type result struct {
		url string
		err error
	}
	done := make(chan result, 1)
	go func() {
		callback, err := readCallbackLine(in)
		done <- result{callback, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-done:
		return r.url, r.err
	}
}

func readCallbackLine(in io.Reader) (string, error) {
	reader := bufio.NewReader(in)
	var line []byte
	for {
		b, err := reader.ReadByte()
		if err != nil && err != io.EOF {
			return "", errors.New("cannot read the BPS callback URL")
		}
		if err == io.EOF || b == '\r' || b == '\n' {
			callback := strings.TrimSpace(string(line))
			if callback == "" {
				return "", errors.New("missing BPS callback URL")
			}
			return callback, nil
		}
		// Raw terminals deliver control keys as bytes.
		switch b {
		case 3, 4: // Ctrl+C, Ctrl+D
			return "", context.Canceled
		case '\b', 127:
			if len(line) > 0 {
				line = line[:len(line)-1]
			}
		default:
			if len(line) >= auth.MaxBrowserCallbackBytes {
				return "", errors.New("BPS OAuth callback is too large")
			}
			line = append(line, b)
		}
	}
}

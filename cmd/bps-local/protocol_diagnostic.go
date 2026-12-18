package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/sunboyzoey/GPT-BPS/internal/proxy"
)

type protocolDiagnosticFlags struct {
	Enabled bool
	Model   string
	Effort  string
	Output  string
}

func registerProtocolDiagnosticFlags(fs *flag.FlagSet) *protocolDiagnosticFlags {
	options := &protocolDiagnosticFlags{}
	fs.BoolVar(&options.Enabled, "protocol-diagnostic", false, "observe up to two short BPS WebSocket requests through the explicit proxy, then exit")
	fs.StringVar(&options.Model, "diagnostic-model", "gpt-6-astra", "requested model for the protocol diagnostic")
	fs.StringVar(&options.Effort, "diagnostic-effort", "medium", "requested reasoning effort: none, low, medium, high, xhigh")
	fs.StringVar(&options.Output, "diagnostic-output", "bps-protocol-diagnostic.json", "new diagnostic JSON report path; existing files are never overwritten")
	return options
}

type protocolDiagnosticConflicts struct {
	Login     bool
	Check     bool
	Transport string
	ARCText   bool
	Version   bool
	AuthPath  bool
	ProxyURL  string
}

func validateProtocolDiagnosticFlags(options *protocolDiagnosticFlags, other protocolDiagnosticConflicts) error {
	if other.Login || other.Check || other.ARCText || other.Version || other.AuthPath {
		return errors.New("--protocol-diagnostic cannot be combined with --login, --check, --arc-text-session, --version, or --auth-path")
	}
	if other.Transport != "ws" {
		return errors.New("--protocol-diagnostic requires --upstream-transport ws")
	}
	if strings.TrimSpace(options.Output) == "" {
		return errors.New("--diagnostic-output must specify a new report file")
	}
	if strings.EqualFold(strings.TrimSpace(options.Effort), "max") {
		return errors.New("--diagnostic-effort max is unsupported; choose none, low, medium, high, or xhigh")
	}
	if strings.TrimSpace(other.ProxyURL) == "" {
		return errors.New("--protocol-diagnostic requires --proxy or BPS_LOCAL_PROXY; direct connections are disabled")
	}
	u, err := url.Parse(other.ProxyURL)
	if err != nil || u.Host == "" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("protocol diagnostic proxy must be a valid http, https, socks5, or socks5h URL")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return errors.New("protocol diagnostic proxy must use http, https, socks5, or socks5h")
	}
}

func runProtocolDiagnosticCLI(ctx context.Context, cfg proxy.Config, store proxy.CredentialSource, options *protocolDiagnosticFlags) error {
	file, err := createProtocolDiagnosticReport(options.Output)
	if err != nil {
		return err
	}

	report, runErr := proxy.RunProtocolDiagnostic(ctx, cfg, store, proxy.ProtocolDiagnosticOptions{
		Model: options.Model, ReasoningEffort: options.Effort,
	})
	writeErr := writeProtocolDiagnosticReport(file, report)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return errors.New("protocol diagnostic report could not be closed successfully")
	}
	fmt.Printf("Protocol diagnostic report: %s\n仅观测，不改变账号状态\n", options.Output)
	if runErr != nil {
		// Upstream errors may contain credentials, proxy userinfo, or response
		// bodies. Only the runner's allowlisted report is safe to publish.
		return errors.New("protocol diagnostic did not complete successfully; inspect the saved report for observations")
	}
	return nil
}

func createProtocolDiagnosticReport(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil, errors.New("diagnostic output already exists; choose a new --diagnostic-output path")
		}
		return nil, errors.New("protocol diagnostic report could not be created")
	}
	return file, nil
}

func writeProtocolDiagnosticReport(file io.Writer, report any) error {
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.New("protocol diagnostic report could not be encoded")
	}
	raw = append(raw, '\n')
	if n, err := file.Write(raw); err != nil || n != len(raw) {
		return errors.New("protocol diagnostic report could not be written completely")
	}
	return nil
}

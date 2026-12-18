package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckReportsExpiredCredentialMetadata(t *testing.T) {
	const fixtureEnv = "BPS_TEST_EXPIRED_CHECK_FIXTURE"
	if fixture := os.Getenv(fixtureEnv); fixture != "" {
		os.Args = []string{"bps-local", "--auth", fixture, "--check"}
		flag.CommandLine = flag.NewFlagSet("bps-local", flag.ExitOnError)
		main()
		return
	}
	fixture := filepath.Join(t.TempDir(), "expired-oauth.json")
	const expiry = "2020-01-01T00:00:00Z"
	if err := os.WriteFile(fixture, []byte(`{"access_token":"private-offline-token","account_id":"offline-account","expires_at":"`+expiry+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestCheckReportsExpiredCredentialMetadata$")
	command.Env = append(os.Environ(), fixtureEnv+"="+fixture)
	output, err := command.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 || !strings.Contains(string(output), expiry) || !strings.Contains(string(output), "local token expired") {
		t.Fatalf("want an expiry timestamp and a failing status; exit=%v, output=%s", err, output)
	}
	if strings.Contains(string(output), "private-offline-token") || strings.Contains(string(output), "offline-account") {
		t.Fatal("check exposed the access token or the unmasked account ID")
	}
}

package workbench

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestGuestExecScriptQuotesSetupWithoutConcatenatingCommand(t *testing.T) {
	script, err := guestExecScript(guestExecRequest{
		Command: "printf '%s\\n' \"$TOKEN\"",
		Cwd:     "/tmp/with space/$(not-executed)",
		Env:     map[string]string{"TOKEN": "a b;$(not-executed)"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "cd -- '/tmp/with space/$(not-executed)'") ||
		!strings.Contains(script, "'TOKEN=a b;$(not-executed)'") ||
		!strings.Contains(script, " /bin/bash --noprofile --norc -c '") {
		t.Fatalf("command or setup was not passed as a quoted argument: %s", script)
	}
}

func TestGuestExecRejectsInvalidSetup(t *testing.T) {
	for _, input := range []guestExecRequest{
		{},
		{Command: "true", Cwd: "relative"},
		{Command: "true", Cwd: "/tmp/../etc"},
		{Command: "true", Env: map[string]string{"BAD-NAME": "x"}},
		{Command: "true", TimeoutSeconds: maxGuestExecTimeout + 1},
		{Command: "true", MaxOutputBytes: maxGuestExecOutput + 1},
	} {
		if _, err := normalizeGuestExec(input); err == nil {
			t.Errorf("accepted %+v", input)
		}
	}
}

func TestGuestExecCommandCapturesExitAndBoundsOutput(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestGuestExecHelperProcess")
	cmd.Env = guestHelperEnv("output")
	result, err := runGuestExecCommand(context.Background(), cmd, "", 5, 64)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 7 || !result.Truncated || len(result.Stdout)+len(result.Stderr) != 64 {
		t.Fatalf("result = %+v", result)
	}
	if result.Stdout+result.Stderr == "" {
		t.Fatalf("output was not captured: %+v", result)
	}
}

func TestGuestExecCommandKillsAtContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	cmd := exec.Command(os.Args[0], "-test.run=TestGuestExecHelperProcess")
	cmd.Env = guestHelperEnv("sleep")
	started := time.Now()
	result, err := runGuestExecCommand(ctx, cmd, "", 30, 1024)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("deadline did not interrupt command: result=%+v err=%v", result, err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("timed-out command was not killed promptly")
	}
}

func guestHelperEnv(mode string) []string {
	out := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "CAGE_GUEST_EXEC_HELPER=") {
			out = append(out, entry)
		}
	}
	return append(out, "CAGE_GUEST_EXEC_HELPER="+mode)
}

func TestGuestExecHelperProcess(t *testing.T) {
	if os.Getenv("CAGE_GUEST_EXEC_HELPER") == "" {
		return
	}
	switch os.Getenv("CAGE_GUEST_EXEC_HELPER") {
	case "output":
		_, _ = os.Stdout.WriteString(strings.Repeat("stdout", 64))
		_, _ = os.Stderr.WriteString(strings.Repeat("stderr", 64))
		os.Exit(7)
	case "sleep":
		time.Sleep(30 * time.Second)
	}
}

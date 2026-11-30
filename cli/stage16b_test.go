package main_test

import (
	"regexp"
	"strings"
	"testing"
)

func TestRunHTTPExample(t *testing.T) {
	want := strings.Join([]string{
		"201 true application/json",
		"hello, tsx /greet",
		"404 not found",
		"500 Internal Server Error",
		"404",
		"server closed",
	}, "\n") + "\n"
	out, errOut, code := tsv(t, "run", "--allow-net=127.0.0.1", "examples/http.tsv")
	first, rest, _ := strings.Cut(out, "\n")
	if code != 0 || !regexp.MustCompile(`^http port \d+$`).MatchString(first) || rest != want {
		t.Errorf("exit %d\n got %q\nwant %q\nstderr %s", code, out, want, errOut)
	}
	if !strings.Contains(errOut, "serve: the handler threw, answering 500: Error: handler failed") {
		t.Errorf("the handler's error must be logged to stderr: %q", errOut)
	}
}

func TestHTTPExampleNeedsAllowNet(t *testing.T) {
	_, errOut, code := tsv(t, "run", "examples/http.tsv")
	if code == 0 || !strings.Contains(errOut, `net access to "127.0.0.1:0" (listen) denied; run with --allow-net=127.0.0.1`) {
		t.Errorf("exit %d stderr %q", code, errOut)
	}
}

func TestAllowNetFlagIsValidated(t *testing.T) {
	_, errOut, code := tsv(t, "run", "--allow-net=host:99999", "examples/fib.tsv")
	if code == 0 || !strings.Contains(errOut, `--allow-net: "host:99999" has an invalid port (use 0-65535)`) {
		t.Errorf("exit %d stderr %q", code, errOut)
	}
}

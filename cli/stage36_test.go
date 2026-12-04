package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTSV(t *testing.T, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app.tsv")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServeH3WithoutTLSFailsAtServe(t *testing.T) {
	p := writeTSV(t, `import { serve } from "tsv:http"
serve({ port: 0, protocols: ["http/1.1", "h3"] }, (req: Request): Response => new Response("x"))
`)
	_, errOut, code := tsv(t, "run", "--allow-net=127.0.0.1", p)
	if code == 0 || !strings.Contains(errOut, "HTTP/3 needs a certificate") {
		t.Errorf("exit %d stderr %q", code, errOut)
	}
}

func TestServeStaticNeedsAllowRead(t *testing.T) {
	dir := t.TempDir()
	p := writeTSV(t, `import { serveStatic } from "tsv:http"
serveStatic(`+"`"+dir+"`"+`)
console.log("ok")
`)
	_, errOut, code := tsv(t, "run", p)
	if code == 0 || !strings.Contains(errOut, "read access to") || !strings.Contains(errOut, "--allow-read=") {
		t.Errorf("without --allow-read: exit %d stderr %q", code, errOut)
	}
	out, errOut, code := tsv(t, "run", "--allow-read="+dir, p)
	if code != 0 || out != "ok\n" {
		t.Errorf("with --allow-read: exit %d out %q stderr %q", code, out, errOut)
	}
}

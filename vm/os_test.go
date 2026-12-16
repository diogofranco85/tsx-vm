package vm_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

const osProg = `
import { hostname, cpus, loadavg, totalmem, freemem, uptime, userInfo, homedir, tmpdir, release, version, networkInterfaces, getPriority, platform, arch, EOL, constants } from "tsv:os"
console.log(platform().length > 0, arch().length > 0, EOL === "\n", constants.signals.SIGKILL, constants.errno.ENOENT, constants.priority.PRIORITY_HIGHEST)
console.log(hostname().length > 0, cpus().length > 0, cpus()[0].times.idle >= 0, loadavg().length, totalmem() > 0, freemem() <= totalmem(), uptime() > 0)
console.log(userInfo().username.length > 0, homedir() === "/h", tmpdir() === "/t", release().length > 0, version().length > 0, networkInterfaces().size > 0, getPriority() >= -20)
`

func TestOsAllowed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux values")
	}
	h := &vm.Host{Perms: vm.Permissions{Sys: []string{""}}, Env: func(n string) (string, bool) {
		return map[string]string{"HOME": "/h", "TMPDIR": "/t/"}[n], n == "HOME" || n == "TMPDIR"
	}}
	got, err := runHost(t, osProg, h)
	if err != nil || got != "true true true 9 2 -20\ntrue true true 3 true true true\ntrue true true true true true true\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestOsDeniedAndScoped(t *testing.T) {
	src := `
import { hostname, cpus, platform, EOL } from "tsv:os"
console.log(platform().length > 0)
console.log(hostname().length > 0)
try { cpus() } catch (e) { console.log(e.name, e.message) }
`
	got, err := runHost(t, src, &vm.Host{Perms: vm.Permissions{Sys: []string{"hostname"}}, Manifest: "tsv.package.json"})
	want := "true\ntrue\nPermissionDenied sys access to \"cpus\" denied; run with --allow-sys=cpus or add it to permissions.sys in tsv.package.json\n"
	if err != nil || got != want {
		t.Errorf("err %v got %q", err, got)
	}
	// Nothing granted: even hostname is denied; --allow-all covers it.
	if _, err := runHost(t, src, &vm.Host{}); err == nil || !strings.Contains(err.Error(), `sys access to "hostname" denied; run with --allow-sys=hostname`) {
		t.Errorf("default deny: %v", err)
	}
	if _, err := runHost(t, src, &vm.Host{Perms: vm.AllowAll()}); err != nil {
		t.Errorf("all: %v", err)
	}
}

func TestOsPriorityErrors(t *testing.T) {
	src := `
import { setPriority, getPriority, OsError } from "tsv:os"
try { setPriority(20) } catch (e) { console.log(e.message) }
try { setPriority(1.5) } catch (e) { console.log(e.message) }
try { getPriority(2147483000) } catch (e) { if (e instanceof OsError) { console.log(e.name, e.code) } }
`
	got, err := runHost(t, src, &vm.Host{Perms: vm.AllowAll()})
	want := "The value of \"priority\" is out of range. It must be >= -20 && <= 19. Received 20\n" +
		"The value of \"priority\" is out of range. It must be an integer. Received 1.5\n" + "OsError ESRCH\n"
	if runtime.GOOS == "linux" && (err != nil || got != want) {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestSysScopes(t *testing.T) {
	if vm.ValidateSysScopes([]string{"", "hostname", "userInfo"}) != nil || vm.ValidateSysScopes([]string{"nope"}) == nil {
		t.Error("ValidateSysScopes")
	}
	var p vm.Permissions
	p.Grant("sys", []string{"cpus"})
	if len(p.Sys) != 1 {
		t.Error("Grant")
	}
	if c, s, ok := vm.ParsePermissionFlag("--allow-sys=a,b"); !ok || c != "sys" || len(s) != 2 {
		t.Error("ParsePermissionFlag")
	}
}

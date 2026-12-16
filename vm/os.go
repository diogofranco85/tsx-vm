package vm

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// tsv:os (spec/decisions.md, "tsv:os and --allow-sys"). Every native that
// reveals the host passes Host.CheckSys(<Node function name>); the ones in
// osFree are build-time constants and need nothing.

// osFree are the Os natives that need no permission.
var osFree = map[string]bool{"arch": true, "platform": true, "type": true,
	"machine": true, "endianness": true, "parallelism": true}

// sysScopes are the names --allow-sys and permissions.sys accept: the gated
// functions of tsv:os.
var sysScopes = []string{"cpus", "freemem", "getPriority", "homedir", "hostname", "loadavg",
	"networkInterfaces", "release", "setPriority", "tmpdir", "totalmem", "uptime", "userInfo", "version"}

// ValidateSysScopes reports the first --allow-sys name that is not a function
// of tsv:os; "" (the bare flag) is fine.
func ValidateSysScopes(scopes []string) error {
	for _, s := range scopes {
		if s != "" && !contains(sysScopes, s) {
			return fmt.Errorf("--allow-sys: unknown name %q (use one of: %s)", s, strings.Join(sysScopes, ", "))
		}
	}
	return nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// osError is the OsError of a failed system call (stdlib/modules/os.tsv):
// code is the errno name, the message is Node's SystemError text.
func osError(call string, err error) error {
	if ke, ok := err.(*kindError); ok {
		return ke
	}
	code, text := "EIO", err.Error()
	if en, ok := err.(syscall.Errno); ok {
		text = strings.ToLower(en.Error())
		for name, v := range errnoTable() {
			if v == float64(en) {
				code = name
				break
			}
		}
	}
	return &kindError{kind: "OsError", code: code, plain: true,
		msg: fmt.Sprintf("A system error occurred: uv_os_%s returned %s (%s)", call, code, text)}
}

// sysNative wraps a gated native: the check comes first, then do.
func sysNative(key string, do func(m *Machine, a []Value) (Value, error)) NativeFunc {
	return func(m *Machine, a []Value) (Value, error) {
		if err := m.host.CheckSys(key); err != nil {
			return Null, err
		}
		return do(m, a)
	}
}

func readProc(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

// procField reads "Key:   value kB" from a /proc file, in bytes for kB.
func procNumber(path, key string) (float64, bool) {
	for _, line := range strings.Split(readProc(path), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			return 0, false
		}
		n, err := strconv.ParseFloat(f[0], 64)
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		return n, err == nil
	}
	return 0, false
}

func unsupported(call string) error {
	return &kindError{kind: "OsError", code: "ENOSYS", plain: true,
		msg: fmt.Sprintf("A system error occurred: uv_os_%s returned ENOSYS (%s is not supported on %s)", call, call, platformName())}
}

func numbers(xs ...float64) []float64 { return xs }

// osMemory reads /proc/meminfo (Linux); free is MemAvailable, as libuv.
func osMemory(key string) (float64, error) {
	if runtime.GOOS != "linux" {
		return 0, unsupported(key)
	}
	n, ok := procNumber("/proc/meminfo", key)
	if !ok {
		return 0, unsupported(key)
	}
	return n, nil
}

func cpuInfo() (models []string, nums []float64) {
	var speeds []float64
	for _, line := range strings.Split(readProc("/proc/cpuinfo"), "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch strings.TrimSpace(k) {
		case "model name", "Model":
			models = append(models, strings.TrimSpace(v))
		case "cpu MHz":
			f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
			speeds = append(speeds, float64(int64(f)))
		}
	}
	n := 0
	for _, line := range strings.Split(readProc("/proc/stat"), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || !strings.HasPrefix(f[0], "cpu") || f[0] == "cpu" {
			continue
		}
		t := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v * 10 } // USER_HZ 100: ms
		for len(speeds) <= n {
			speeds = append(speeds, 0)
		}
		nums = append(nums, speeds[n], t(1), t(2), t(3), t(4), t(6)) // speed, user, nice, sys, idle, irq
		n++
	}
	if n == 0 { // no /proc: one entry per CPU, no times
		n = runtime.NumCPU()
		nums = make([]float64, 6*n)
	}
	for len(models) < n {
		models = append(models, "unknown")
	}
	return models[:n], nums
}

// ifaceRecords lists, per address, 8 strings: name, address, netmask, family,
// mac, internal ("1"/"0"), cidr, scopeid ("" for IPv4).
func ifaceRecords() ([]string, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		mac := "00:00:00:00:00:00"
		if len(ifc.HardwareAddr) > 0 {
			mac = ifc.HardwareAddr.String()
		}
		internal := "0"
		if ifc.Flags&net.FlagLoopback != 0 {
			internal = "1"
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			family, scope := "IPv6", "0"
			ip := ipn.IP
			if v4 := ip.To4(); v4 != nil {
				ip, family, scope = v4, "IPv4", ""
			} else if ip.IsLinkLocalUnicast() {
				scope = strconv.Itoa(ifc.Index)
			}
			ones, _ := ipn.Mask.Size()
			out = append(out, ifc.Name, ip.String(), net.IP(ipn.Mask).String(), family, mac, internal,
				ip.String()+"/"+strconv.Itoa(ones), scope)
		}
	}
	return out, nil
}

// userRecord is username, uid, gid, homedir and shell ("" when unknown).
func userRecord(m *Machine) ([]string, error) {
	u, err := user.Current()
	if err != nil {
		return nil, osError("get_passwd", syscall.ENOENT)
	}
	shell := ""
	for _, line := range strings.Split(readProc("/etc/passwd"), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 7 && f[2] == u.Uid {
			shell = f[6]
			break
		}
	}
	return []string{u.Username, u.Uid, u.Gid, u.HomeDir, shell}, nil
}

func osArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}

func osMachine() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "386":
		return "i686"
	case "arm64":
		if runtime.GOOS == "linux" {
			return "aarch64"
		}
		return "arm64"
	case "arm":
		return "armv7l"
	}
	return runtime.GOARCH
}

func osType() string {
	switch runtime.GOOS {
	case "linux":
		return "Linux"
	case "darwin":
		return "Darwin"
	case "windows":
		return "Windows_NT"
	}
	return runtime.GOOS
}

func strArr(m *Machine, xs []string) Value { return m.strsValue(xs) }

func init() {
	register(map[string]NativeFunc{
		"Os.arch":        func(_ *Machine, _ []Value) (Value, error) { return Str(osArch()), nil },
		"Os.platform":    func(_ *Machine, _ []Value) (Value, error) { return Str(platformName()), nil },
		"Os.type":        func(_ *Machine, _ []Value) (Value, error) { return Str(osType()), nil },
		"Os.machine":     func(_ *Machine, _ []Value) (Value, error) { return Str(osMachine()), nil },
		"Os.parallelism": func(_ *Machine, _ []Value) (Value, error) { return Num(float64(runtime.NumCPU())), nil },
		"Os.endianness": func(_ *Machine, _ []Value) (Value, error) {
			if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
				return Str("LE"), nil
			}
			return Str("BE"), nil
		},
		"Os.hostname": sysNative("hostname", func(_ *Machine, _ []Value) (Value, error) {
			h, err := os.Hostname()
			if err != nil {
				return Null, osError("gethostname", err)
			}
			return Str(h), nil
		}),
		"Os.release": sysNative("release", func(_ *Machine, _ []Value) (Value, error) {
			if runtime.GOOS == "linux" {
				return Str(readProc("/proc/sys/kernel/osrelease")), nil
			}
			return Str(""), nil
		}),
		"Os.version": sysNative("version", func(_ *Machine, _ []Value) (Value, error) {
			if runtime.GOOS == "linux" {
				return Str(readProc("/proc/sys/kernel/version")), nil
			}
			return Str(""), nil
		}),
		"Os.uptime": sysNative("uptime", func(_ *Machine, _ []Value) (Value, error) {
			f := strings.Fields(readProc("/proc/uptime"))
			if len(f) == 0 {
				return Null, unsupported("uptime")
			}
			n, _ := strconv.ParseFloat(f[0], 64)
			return Num(n), nil
		}),
		"Os.loadavg": sysNative("loadavg", func(m *Machine, _ []Value) (Value, error) {
			f := strings.Fields(readProc("/proc/loadavg"))
			out := numbers(0, 0, 0)
			for i := 0; i < 3 && i < len(f); i++ {
				out[i], _ = strconv.ParseFloat(f[i], 64)
			}
			return m.numsValue(out), nil
		}),
		"Os.freemem": sysNative("freemem", func(_ *Machine, _ []Value) (Value, error) {
			n, err := osMemory("MemAvailable")
			return Num(n), err
		}),
		"Os.totalmem": sysNative("totalmem", func(_ *Machine, _ []Value) (Value, error) {
			n, err := osMemory("MemTotal")
			return Num(n), err
		}),
		"Os.cpuModels": sysNative("cpus", func(m *Machine, _ []Value) (Value, error) {
			models, _ := cpuInfo()
			return strArr(m, models), nil
		}),
		"Os.cpuTimes": sysNative("cpus", func(m *Machine, _ []Value) (Value, error) {
			_, nums := cpuInfo()
			return m.numsValue(nums), nil
		}),
		"Os.networkInterfaces": sysNative("networkInterfaces", func(m *Machine, _ []Value) (Value, error) {
			recs, err := ifaceRecords()
			if err != nil {
				return Null, osError("interface_addresses", err)
			}
			return strArr(m, recs), nil
		}),
		"Os.homedir": sysNative("homedir", func(m *Machine, _ []Value) (Value, error) {
			if h, ok := m.host.lookupEnv("HOME"); ok && h != "" {
				return Str(h), nil
			}
			u, err := userRecord(m)
			if err != nil {
				return Null, err
			}
			return Str(u[3]), nil
		}),
		"Os.tmpdir": sysNative("tmpdir", func(m *Machine, _ []Value) (Value, error) {
			for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
				if v, ok := m.host.lookupEnv(k); ok && v != "" {
					if len(v) > 1 {
						v = strings.TrimSuffix(v, "/")
					}
					return Str(v), nil
				}
			}
			return Str("/tmp"), nil
		}),
		"Os.userInfo": sysNative("userInfo", func(m *Machine, _ []Value) (Value, error) {
			u, err := userRecord(m)
			if err != nil {
				return Null, err
			}
			return strArr(m, u), nil
		}),
		"Os.getPriority": sysNative("getPriority", func(_ *Machine, a []Value) (Value, error) {
			n, err := getPriority(int(asNum(a[0])))
			if err != nil {
				return Null, osError("get_priority", err)
			}
			return Num(float64(n)), nil
		}),
	}, true)
	register(map[string]NativeFunc{
		"Os.setPriority": sysNative("setPriority", func(_ *Machine, a []Value) (Value, error) {
			if err := setPriority(int(asNum(a[0])), int(asNum(a[1]))); err != nil {
				return Null, osError("set_priority", err)
			}
			return Null, nil
		}),
	}, false)
}

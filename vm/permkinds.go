package vm

import "strings"

// NativePermission says which permission a native needs: "read", "write",
// "env" or "net", and "" when it needs none. It mirrors where the natives
// call Host.CheckPath, CheckEnv and CheckNet; `tsv permissions check` uses it
// (stage 26a). TestNativePermissionTable keeps it honest for fs.
func NativePermission(name string) string {
	switch name {
	case "Process.env", "Process.envKeys", "Process.hasEnv", "Process.setEnv", "Process.deleteEnv", "Dotenv.expand":
		return "env"
	case "Http.staticRoot", "Http.staticOpen":
		return "read"
	case "Db.open":
		return "write" // read, and write unless the DSN says mode=ro: an upper bound
	case "Net.connect", "Net.listen", "Http.fetch", "Http.serve":
		return "net"
	}
	if op, ok := strings.CutPrefix(name, "FsP."); ok {
		return fsKind(op)
	}
	if op, ok := strings.CutPrefix(name, "Fs."); ok {
		return fsKind(op)
	}
	return ""
}

func fsKind(op string) string {
	o, ok := fsOps[op]
	switch {
	case !ok:
		return ""
	case o.write:
		return "write"
	}
	return "read"
}

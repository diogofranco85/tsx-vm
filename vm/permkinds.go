package vm

import "strings"

// NativePermission says which permission a native needs: "read", "write",
// "env", "net", "sys" or "run", and "" when it needs none; the first of NativePermissions.
func NativePermission(name string) string {
	if k := NativePermissions(name); len(k) > 0 {
		return k[0]
	}
	return ""
}

// NativePermissions lists every kind a native may need. It mirrors where the
// natives call Host.CheckPath, CheckEnv, CheckNet and CheckSys; `tsv permissions check`
// uses it (stage 26a), so it is an upper bound: serve reads its certificates
// and fetch its `tls.ca` file through CheckPath. TestNativePermissionTable
// keeps it honest for fs.
func NativePermissions(name string) []string {
	switch name {
	case "Process.env", "Process.envKeys", "Process.hasEnv", "Process.setEnv", "Process.deleteEnv", "Dotenv.expand":
		return []string{"env"}
	case "Http.staticRoot", "Http.staticOpen":
		return []string{"read"}
	case "Db.open":
		return []string{"read", "write"} // write unless the DSN says mode=ro: an upper bound
	case "Http.fetch", "Http.serve":
		return []string{"net", "read"} // read: certificate and CA files ({ path })
	case "Child.spawn", "Child.runSync":
		return []string{"run"}
	case "Net.connect":
		return []string{"net"}
	case "Net.startTls":
		return []string{"read"} // CA file ({ path }); the host was checked by connect
	case "Net.listen":
		return []string{"net", "read"} // read: certificate, key and CA files ({ path })
	}
	if fn, ok := strings.CutPrefix(name, "Os."); ok && !osFree[fn] {
		return []string{"sys"}
	}
	if op, ok := strings.CutPrefix(name, "FsP."); ok {
		return []string{fsKind(op)}
	}
	if op, ok := strings.CutPrefix(name, "Fs."); ok {
		return []string{fsKind(op)}
	}
	return nil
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

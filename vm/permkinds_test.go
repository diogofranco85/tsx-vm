package vm

import "testing"

func TestNativePermissionTable(t *testing.T) {
	for name, op := range fsOps {
		want := "read"
		if op.write {
			want = "write"
		}
		if NativePermission("Fs."+name) != want || NativePermission("FsP."+name) != want {
			t.Errorf("fs op %s should need %s", name, want)
		}
	}
	// Security P2: serve and fetch also read certificate and CA files.
	if k := NativePermissions("Http.serve"); len(k) != 2 || k[0] != "net" || k[1] != "read" {
		t.Errorf("Http.serve: %v", k)
	}
	if k := NativePermissions("Http.fetch"); len(k) != 2 || k[1] != "read" {
		t.Errorf("Http.fetch: %v", k)
	}
	if NativePermission("Os.hostname") != "sys" || NativePermission("Os.setPriority") != "sys" || NativePermission("Os.platform") != "" || NativePermission("Os.parallelism") != "" {
		t.Error("os natives")
	}
	if NativePermission("Process.env") != "env" || NativePermission("Http.fetch") != "net" || NativePermission("Math.abs") != "" {
		t.Error("table")
	}
}

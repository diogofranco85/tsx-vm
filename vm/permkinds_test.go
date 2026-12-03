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
	if NativePermission("Process.env") != "env" || NativePermission("Http.fetch") != "net" || NativePermission("Math.abs") != "" {
		t.Error("table")
	}
}

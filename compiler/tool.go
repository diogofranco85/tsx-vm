package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Tools (stage 59b): a project of "type": "tool" is an application with a
// "bin" ({"cmd": "./main.tsv"}, or one file named after the last segment of
// "name"). `tsv add --global` of one builds it, asks the user to approve the
// permissions its manifest declares, and installs ~/.tsv/bin/<cmd>: a
// symlink to the tsv binary, which sees its own name in argv[0] and runs
// ~/.tsv/tools/<cmd>/<cmd>.tsvc with exactly the approved permissions.

var toolCmdRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ToolBin is one command a tool installs.
type ToolBin struct {
	Cmd   string `json:"cmd"`
	Entry string `json:"entry"` // slash path relative to the manifest
}

func (m *Manifest) checkBin(file, src string) error {
	if len(m.Bin) == 0 {
		if m.Type != TypeTool {
			return nil
		}
		cmd := m.Name[strings.LastIndex(m.Name, "/")+1:]
		if m.Entrypoint == "" || cmd == "" {
			return keyErr(file, src, "type", `"type": "tool" needs a "bin": {"<command>": "./main.tsv"}, or an "entrypoint" and a "name" (the command is the last segment of the name)`)
		}
		return m.setBins(file, src, []ToolBin{{cmd, m.Entrypoint}})
	}
	if m.Type != TypeTool {
		return keyErr(file, src, "bin", `"bin" only applies to "type": "tool"; set it in %s`, file)
	}
	var list []ToolBin
	var one string
	if json.Unmarshal(m.Bin, &one) == nil {
		cmd := m.Name[strings.LastIndex(m.Name, "/")+1:]
		if cmd == "" {
			return keyErr(file, src, "bin", `a string "bin" takes the command name from "name", which is missing`)
		}
		list = []ToolBin{{cmd, one}}
	} else {
		var obj map[string]string
		if err := json.Unmarshal(m.Bin, &obj); err != nil || len(obj) == 0 {
			return keyErr(file, src, "bin", `"bin" must be a file or a non-empty object {"<command>": "<file>"}`)
		}
		for c, e := range obj {
			list = append(list, ToolBin{c, e})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Cmd < list[j].Cmd })
	}
	return m.setBins(file, src, list)
}

// setBins validates and records the commands.
func (m *Manifest) setBins(file, src string, list []ToolBin) error {
	for i, b := range list {
		if !toolCmdRe.MatchString(b.Cmd) || b.Cmd == "tsv" {
			return keyErr(file, src, "bin", "bin: %q is not a valid command name (lowercase letters, digits, . _ -; not \"tsv\")", b.Cmd)
		}
		if filepath.IsAbs(b.Entry) || !strings.HasSuffix(b.Entry, ".tsv") || !within(m.Dir, filepath.Join(m.Dir, filepath.FromSlash(b.Entry))) {
			return keyErr(file, src, "bin", "bin: %q must be a .tsv file inside the project", b.Entry)
		}
		list[i].Entry = filepath.ToSlash(filepath.Clean(b.Entry))
	}
	m.Bins = list
	return nil
}

// toolPermissions are the permissions the manifest declares for the tool: the
// base plus the profile called "default", if there is one. Relative path
// scopes stay relative: they mean the directory the tool is run from.
func (m *Manifest) toolPermissions() (vm.Permissions, error) {
	if len(m.TSV.Permissions) == 0 {
		return vm.Permissions{}, nil
	}
	data, err := os.ReadFile(filepath.Join(m.Dir, manifestFile))
	if err != nil {
		return vm.Permissions{}, err
	}
	p, err := parsePerms(m.File, string(data), "", m.TSV.Permissions)
	if err != nil {
		return vm.Permissions{}, err
	}
	spec := p.Base
	if d, ok := p.profile("default"); ok {
		spec = spec.Add(d)
	}
	return spec.VM(), nil
}

// DescribePerms lists the permissions for a person to read.
func DescribePerms(p vm.Permissions) []string {
	if p.All {
		return []string{"all: EVERYTHING (read, write, env, net, sys, run)"}
	}
	var out []string
	for _, c := range []struct {
		name   string
		scopes []string
	}{{"read", p.Read}, {"write", p.Write}, {"env", p.Env}, {"net", p.Net}, {"sys", p.Sys}, {"run", p.Run}} {
		switch {
		case len(c.scopes) == 0:
		case contains(c.scopes, ""):
			out = append(out, c.name+": everything")
		default:
			out = append(out, c.name+": "+strings.Join(c.scopes, ", "))
		}
	}
	if len(out) == 0 {
		out = []string{"none (the tool runs with no access to files, environment or network)"}
	}
	return out
}

// PermsGrow reports whether next asks for anything old does not already grant.
func PermsGrow(old, next vm.Permissions) bool {
	if old.All {
		return false
	}
	if next.All {
		return true
	}
	for _, c := range [][2][]string{{old.Read, next.Read}, {old.Write, next.Write}, {old.Env, next.Env}, {old.Net, next.Net}, {old.Sys, next.Sys}, {old.Run, next.Run}} {
		if contains(c[0], "") {
			continue
		}
		for _, s := range c[1] {
			if !contains(c[0], s) {
				return true
			}
		}
	}
	return false
}

// ToolRecord is what is stored in ~/.tsv/tools/<cmd>/tool.json: the install
// and the permissions the user approved, which are all the tool ever gets.
type ToolRecord struct {
	Cmd     string         `json:"cmd"`
	Module  string         `json:"module"` // module path, or the absolute directory of a local install
	Version string         `json:"version"`
	Image   string         `json:"image"`
	SHA256  string         `json:"sha256"` // of the image
	Perms   vm.Permissions `json:"permissions"`
	Dir     string         `json:"-"`
}

func toolsDir() string {
	if h := tsvHome(); h != "" {
		return filepath.Join(h, "tools")
	}
	return ""
}

// ToolBinDir is where the launchers are (~/.tsv/bin).
func ToolBinDir() string {
	if h := tsvHome(); h != "" {
		return filepath.Join(h, "bin")
	}
	return ""
}

func readToolRecord(cmd string) (*ToolRecord, error) {
	if !toolCmdRe.MatchString(cmd) || toolsDir() == "" {
		return nil, os.ErrNotExist
	}
	dir := filepath.Join(toolsDir(), cmd)
	data, err := os.ReadFile(filepath.Join(dir, "tool.json"))
	if err != nil {
		return nil, err
	}
	var r ToolRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, errorf("%s: %v", filepath.Join(dir, "tool.json"), err)
	}
	r.Dir = dir
	return &r, nil
}

// IsTool reports whether cmd is an installed tool.
func IsTool(cmd string) bool {
	_, err := readToolRecord(cmd)
	return err == nil
}

// LoadTool reads an installed tool for running. It refuses a tool whose files
// belong to someone else or can be changed by others, and an image that is not
// the one that was approved.
func LoadTool(cmd string) (*ToolRecord, []byte, error) {
	r, err := readToolRecord(cmd)
	if err != nil {
		return nil, nil, errorf("tool %q is not installed", cmd)
	}
	img := filepath.Join(r.Dir, filepath.Base(r.Image))
	for _, p := range []string{r.Dir, filepath.Join(r.Dir, "tool.json"), img} {
		st, err := os.Stat(p)
		if err != nil {
			return nil, nil, err
		}
		if st.Mode().Perm()&0o022 != 0 || !ownedByMe(st) {
			return nil, nil, errorf("tool %q: refusing to run: %s is writable by others or not owned by you; reinstall it with tsv add --global", cmd, p)
		}
	}
	data, err := os.ReadFile(img)
	if err != nil {
		return nil, nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != r.SHA256 {
		return nil, nil, errorf("tool %q: the image does not match the installed checksum; reinstall it with tsv add --global", cmd)
	}
	r.Perms.DenyWrite = append(r.Perms.DenyWrite, r.Dir)
	return r, data, nil
}

// InstalledTools lists the installed tools by command name.
func InstalledTools() []*ToolRecord {
	ents, _ := os.ReadDir(toolsDir())
	var out []*ToolRecord
	for _, e := range ents {
		if r, err := readToolRecord(e.Name()); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// RemoveTool uninstalls the tools whose command, module or module@version is
// name, and returns their commands. The downloaded sources stay in the shared
// ~/.tsv/vendor.
func RemoveTool(name string) ([]string, error) {
	var gone []string
	for _, r := range InstalledTools() {
		if name != r.Cmd && name != r.Module && name != r.Module+"@"+r.Version {
			continue
		}
		link := filepath.Join(ToolBinDir(), r.Cmd)
		if st, err := os.Lstat(link); err == nil && st.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(link); err != nil {
				return gone, err
			}
		}
		removeTree(r.Dir)
		gone = append(gone, r.Cmd)
	}
	if len(gone) == 0 {
		return nil, errorf("no installed tool matches %q (tools: %s)", name, toolNames())
	}
	return gone, nil
}

func toolNames() string {
	var n []string
	for _, r := range InstalledTools() {
		n = append(n, r.Cmd)
	}
	if len(n) == 0 {
		return "none"
	}
	return strings.Join(n, ", ")
}

// ToolPlan is a tool that was downloaded and is ready to be approved and
// installed.
type ToolPlan struct {
	Module, Version string
	Bins            []ToolBin
	Perms           vm.Permissions // what its manifest asks for
	tree            string
	man             *Manifest
}

func isLocalPath(arg string) bool {
	return arg == "." || arg == ".." || strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, "../") || filepath.IsAbs(arg)
}

// PrepareTool downloads arg (a module, or a local directory such as ".") and
// returns its plan when it is a tool; nil, nil when it is another kind of
// package. A local directory that is not a tool is an error.
func PrepareTool(arg, ver string) (*ToolPlan, error) {
	if isLocalPath(arg) {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return nil, err
		}
		m, err := loadManifest(filepath.Join(abs, manifestFile), manifestFile)
		if err != nil {
			return nil, err
		}
		if m.Type != TypeTool {
			return nil, errorf("%s is not a tool: %s %s", abs, m.Path(), m.declared())
		}
		v := m.Version
		if v == "" {
			v = "local"
		}
		return newToolPlan(abs, v, abs, m)
	}
	// Resolve in a scratch project, so the current project's manifest is untouched.
	tmp, err := os.MkdirTemp("", "tsv-tool-")
	if err != nil {
		return nil, err
	}
	defer removeTree(tmp)
	if err := os.WriteFile(filepath.Join(tmp, manifestFile), []byte("{}\n"), 0o600); err != nil {
		return nil, err
	}
	mod, _, err := normalizeModuleArg(arg)
	if err != nil {
		return nil, err
	}
	got, _, err := AddWith(tmp, mod, ver, SecDeps, AddOptions{Global: true})
	if err != nil {
		return nil, err
	}
	at := strings.LastIndex(got, "@")
	mod, ver = got[:at], got[at+1:]
	tree := filepath.Join(globalVendor(), filepath.FromSlash(mod)+"@"+ver)
	m, err := loadManifest(filepath.Join(tree, manifestFile), mod+"@"+ver+"/"+manifestFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if m.Type != TypeTool {
		return nil, nil
	}
	return newToolPlan(mod, ver, tree, m)
}

func newToolPlan(mod, ver, tree string, m *Manifest) (*ToolPlan, error) {
	for _, b := range m.Bins {
		if st, err := os.Stat(filepath.Join(tree, filepath.FromSlash(b.Entry))); err != nil || !st.Mode().IsRegular() {
			return nil, errorf("%s: bin %q: the file %s does not exist", m.File, b.Cmd, b.Entry)
		}
	}
	perms, err := m.toolPermissions()
	if err != nil {
		return nil, err
	}
	return &ToolPlan{Module: mod, Version: ver, Bins: m.Bins, Perms: perms, tree: tree, man: m}, nil
}

// Previous is the permissions already approved for the plan's commands, when
// the same module is installed (ok false when it is a first install).
func (p *ToolPlan) Previous() (old vm.Permissions, ok bool, err error) {
	for _, b := range p.Bins {
		r, rerr := readToolRecord(b.Cmd)
		if rerr != nil {
			continue
		}
		if r.Module != p.Module {
			return old, false, errorf("the command %q is already installed from %s; run tsv remove --global %s first", b.Cmd, r.Module, b.Cmd)
		}
		if !ok {
			old, ok = r.Perms, true
		} else {
			old = mergePerms(old, r.Perms)
		}
	}
	return old, ok, nil
}

func mergePerms(a, b vm.Permissions) vm.Permissions {
	a.All = a.All || b.All
	a.Read, a.Write, a.Env = append(a.Read, b.Read...), append(a.Write, b.Write...), append(a.Env, b.Env...)
	a.Net, a.Sys, a.Run = append(a.Net, b.Net...), append(a.Sys, b.Sys...), append(a.Run, b.Run...)
	return a
}

// copyToolTree copies the regular files of src, leaving out version control
// and build caches.
func copyToolTree(src, dest string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if n := d.Name(); rel != "." && (n == ".git" || n == ".tsv-cache") {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dest, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, rel), data, 0o644)
	})
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// checkPrivateDir creates dir (0700 for tools, 0755 for bin) and refuses one
// other users could write to.
func checkPrivateDir(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0o022 != 0 || !ownedByMe(st) {
		return errorf("%s is writable by others or not owned by you; refusing to install tools there", dir)
	}
	return nil
}

// Install builds each command of the plan, stores the approved permissions
// and puts the launcher (a symlink to exe, the tsv binary) in ~/.tsv/bin. The
// caller has had the permissions approved. It returns the commands installed.
func (p *ToolPlan) Install(exe string) ([]string, error) {
	if toolsDir() == "" {
		return nil, errorf("no home directory for ~/.tsv/tools; set TSV_HOME")
	}
	if _, _, err := p.Previous(); err != nil {
		return nil, err
	}
	if err := checkPrivateDir(toolsDir(), 0o700); err != nil {
		return nil, err
	}
	if err := checkPrivateDir(ToolBinDir(), 0o755); err != nil {
		return nil, err
	}
	var done []string
	for _, b := range p.Bins {
		link := filepath.Join(ToolBinDir(), b.Cmd)
		if st, err := os.Lstat(link); err == nil && (st.Mode()&os.ModeSymlink == 0 || !IsTool(b.Cmd)) {
			return done, errorf("%s exists and was not installed by tsv; move it away first", link)
		}
		if err := p.installBin(b, exe, link); err != nil {
			return done, err
		}
		done = append(done, b.Cmd)
	}
	return done, nil
}

func (p *ToolPlan) installBin(b ToolBin, exe, link string) error {
	dir := filepath.Join(toolsDir(), b.Cmd)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	src := filepath.Join(dir, "src.tmp")
	removeTree(src)
	defer removeTree(src)
	if err := copyToolTree(p.tree, src); err != nil {
		return err
	}
	if len(p.man.TSV.Dependencies) > 0 {
		if _, err := InstallWith(src, false, true, true); err != nil {
			return err
		}
	}
	prog, err := BuildFile(filepath.Join(src, filepath.FromSlash(b.Entry)))
	if err != nil {
		return err
	}
	image, err := prog.Marshal()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(image)
	rec := ToolRecord{Cmd: b.Cmd, Module: p.Module, Version: p.Version, Image: b.Cmd + ".tsvc", SHA256: hex.EncodeToString(sum[:]), Perms: p.Perms}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, rec.Image), image, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "tool.json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	tmp := link + ".tmp"
	os.Remove(tmp)
	if err := os.Symlink(exe, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

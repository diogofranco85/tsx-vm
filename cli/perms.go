package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Permissions of a run (stage 26a; spec/permissions.md): the manifest base,
// plus a profile, overridden kind by kind by the command line.

var permClasses = []string{"read", "write", "env", "net"}

// permFlags is what the command line said about permissions.
type permFlags struct {
	scopes  map[string][]string // class (and "import") -> scopes; presence replaces the manifest's grant
	all     bool
	profile string
}

// take consumes a permission flag, reporting whether arg was one.
func (f *permFlags) take(arg string) (bool, error) {
	if arg == "--allow-all" {
		f.all = true
		return true, nil
	}
	if p, ok := strings.CutPrefix(arg, "--permission-profile="); ok {
		if p == "" {
			return true, errors.New("--permission-profile needs a name: --permission-profile=<name>")
		}
		f.profile = p
		return true, nil
	}
	if arg == "--permission-profile" {
		return true, errors.New("--permission-profile needs a name: --permission-profile=<name>")
	}
	class, scopes, ok := vm.ParsePermissionFlag(arg)
	if !ok {
		switch {
		case arg == "--allow-import":
			class, scopes, ok = "import", []string{""}, true
		case strings.HasPrefix(arg, "--allow-import="):
			class, ok = "import", true
			for _, s := range strings.Split(arg[len("--allow-import="):], ",") {
				if s != "" {
					scopes = append(scopes, s)
				}
			}
		}
	}
	if !ok {
		return false, nil
	}
	if class == "net" {
		if err := vm.ValidateNetScopes(scopes); err != nil {
			return true, err
		}
	}
	if f.scopes == nil {
		f.scopes = map[string][]string{}
	}
	f.scopes[class] = append(f.scopes[class], scopes...)
	return true, nil
}

// resolved is the effective permission set of a run.
type resolved struct {
	perms    vm.Permissions
	imp      compiler.ImportPolicy
	manifest *compiler.Manifest
	profile  string
	all      bool
}

func (r *resolved) host(h *vm.Host) {
	h.Perms = r.perms
	if r.manifest != nil {
		h.Manifest = r.manifest.Path()
	}
}

func (r *resolved) build() compiler.BuildOptions { return compiler.BuildOptions{Import: &r.imp} }

// resolvePerms applies the precedence: manifest base, the profile (the one
// asked for, or defProfile when it exists), then the flags per kind. dir is
// where the manifest is looked for; "" skips the manifest (bytecode images).
func resolvePerms(dir string, f *permFlags, defProfile string) (*resolved, error) {
	r := &resolved{}
	var spec compiler.PermSpec
	if dir != "" {
		proj, err := compiler.FindProject(dir)
		if err != nil {
			return nil, err
		}
		r.manifest = proj.Manifest
	}
	profile := f.profile
	if profile == "" && r.manifest.HasProfile(defProfile) {
		profile = defProfile
	}
	spec, err := r.manifest.Effective(profile)
	if err != nil {
		return nil, err
	}
	r.profile = profile
	r.perms = spec.VM()
	r.imp = spec.ImportPolicy()
	r.all = spec.All
	if r.all {
		r.perms = vm.Permissions{Read: []string{""}, Write: []string{""}, Env: []string{""}, Net: []string{""}}
	}
	for class, scopes := range f.scopes {
		r.all = false
		switch class {
		case "import":
			r.imp = compiler.ImportPolicy{Restrict: true, Hosts: scopes}
			if contains(scopes, "") {
				r.imp = compiler.ImportPolicy{}
			}
		default:
			var empty vm.Permissions
			empty.Grant(class, scopes)
			set(&r.perms, class, &empty)
		}
	}
	if f.all {
		r.all = true
		r.perms = vm.AllowAll()
		r.imp = compiler.ImportPolicy{}
	}
	return r, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// set copies one class of from into p.
func set(p *vm.Permissions, class string, from *vm.Permissions) {
	switch class {
	case "read":
		p.Read = from.Read
	case "write":
		p.Write = from.Write
	case "env":
		p.Env = from.Env
	case "net":
		p.Net = from.Net
	}
}

func grantOf(p vm.Permissions, class string) []string {
	switch class {
	case "read":
		return p.Read
	case "write":
		return p.Write
	case "env":
		return p.Env
	}
	return p.Net
}

func describeGrant(scopes []string) string {
	if len(scopes) == 0 {
		return "none"
	}
	if contains(scopes, "") {
		return "all"
	}
	return strings.Join(scopes, ", ")
}

func (r *resolved) granted(class string) bool {
	return r.perms.All || len(grantOf(r.perms, class)) > 0
}

// show is the stable, readable form `tsv permissions show` prints.
func (r *resolved) show() string {
	var b strings.Builder
	if r.manifest != nil {
		fmt.Fprintf(&b, "manifest: %s\n", r.manifest.Path())
	} else {
		b.WriteString("manifest: none\n")
	}
	prof := r.profile
	if prof == "" {
		prof = "none"
	}
	fmt.Fprintf(&b, "profile: %s\n", prof)
	for _, c := range permClasses {
		g := "all"
		if !r.perms.All {
			g = describeGrant(grantOf(r.perms, c))
		}
		fmt.Fprintf(&b, "%s: %s\n", c, g)
	}
	switch {
	case !r.imp.Restrict:
		b.WriteString("import: all (no restriction)\n")
	default:
		fmt.Fprintf(&b, "import: %s\n", describeGrant(r.imp.Hosts))
	}
	return b.String()
}

const permDescribe = `Permissions are denied by default. Grant them with flags or in the "permissions" object of tsv.package.json (under "tsv"); flags replace the manifest's grant of that kind.

  read    --allow-read[=path,...]     fs reads; manifest "read": true | ["./data"]
  write   --allow-write[=path,...]    fs writes; manifest "write"
  env     --allow-env[=NAME,...]      process.env; manifest "env"
  net     --allow-net[=host[:port],...]  net, fetch, serve; manifest "net"
  import  --allow-import[=host,...]   remote module hosts (github.com); manifest "import".
          With no "import" key, every package listed in the manifest is allowed.
  all     --allow-all                 everything; manifest "all": true

Profiles: "profiles": { "dev": { ... } } add to the base. --permission-profile=<name>
chooses one; tsv test uses "test" and tsv dev uses "dev" when they exist.
`

func cmdPermissions(args []string) error {
	const use = "usage: tsv permissions list | show [flags] | describe | check [flags] <file.tsv>"
	if len(args) == 0 {
		return errors.New(use)
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "describe":
		fmt.Print(permDescribe)
		return nil
	case "list":
		proj, err := compiler.FindProject(".")
		if err != nil {
			return err
		}
		if proj.Manifest == nil {
			fmt.Println("no tsv.package.json")
			return nil
		}
		names := proj.Manifest.ProfileNames()
		fmt.Printf("manifest: %s\n", proj.Manifest.File)
		if len(names) == 0 {
			fmt.Println("profiles: none")
		}
		for _, n := range names {
			fmt.Printf("profile: %s\n", n)
		}
		return nil
	case "show", "check":
		var f permFlags
		file := ""
		for _, a := range args {
			ok, err := f.take(a)
			if err != nil {
				return err
			}
			switch {
			case ok:
			case strings.HasPrefix(a, "-"):
				return fmt.Errorf("unknown flag %q\n%s", a, use)
			case file != "" || sub == "show":
				return errors.New(use)
			default:
				file = a
			}
		}
		if sub == "check" && file == "" {
			return errors.New(use)
		}
		dir := "."
		if file != "" {
			dir = filepath.Dir(file)
		}
		r, err := resolvePerms(dir, &f, "")
		if err != nil {
			return err
		}
		if sub == "show" {
			fmt.Print(r.show())
			return nil
		}
		return permCheck(r, file)
	}
	return fmt.Errorf("unknown subcommand %q\n%s", sub, use)
}

// permCheck compiles file and reports the gated natives it links, per kind.
// The natives of a linked module count even when the program never calls
// them: it is an upper bound, not a trace (ponytail: per-call-site tracing
// would need the checker's call graph).
func permCheck(r *resolved, file string) error {
	p, err := compiler.BuildFile(file, r.build())
	if err != nil {
		return err
	}
	used := map[string][]string{}
	for _, n := range p.Natives {
		if c := vm.NativePermission(n.Name); c != "" {
			used[c] = append(used[c], n.Name)
		}
	}
	missing := false
	for _, c := range permClasses {
		names := used[c]
		if len(names) == 0 {
			continue
		}
		sort.Strings(names)
		state := "granted"
		if !r.granted(c) {
			state = "not granted (--allow-" + c + " or permissions." + c + " in tsv.package.json)"
			missing = true
		}
		fmt.Printf("uses %s: %s; %s\n", c, strings.Join(names, ", "), state)
	}
	if len(used) == 0 {
		fmt.Println("uses no permissions")
	}
	if missing {
		return errors.New("some permissions the program can reach are not granted")
	}
	return nil
}

// entryDir is where the manifest of a program is looked for.
func entryDir(file string) string {
	if strings.HasSuffix(file, ".tsvc") {
		return ""
	}
	return filepath.Dir(file)
}

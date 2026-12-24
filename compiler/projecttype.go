package compiler

import "strings"

// Project types (stage 59): the top-level "type" of tsv.package.json says
// what a project is, and so which commands apply to it.
const (
	TypeApplication = "application" // the default when "type" is missing
	TypeLibrary     = "library"
	TypeTool        = "tool"
	TypeWorkspace   = "workspace"
)

var projectTypes = []string{TypeApplication, TypeLibrary, TypeTool, TypeWorkspace}

// ProjectType is the declared type, "application" when the key is missing.
func (m *Manifest) ProjectType() string {
	if m == nil || m.Type == "" {
		return TypeApplication
	}
	return m.Type
}

func (m *Manifest) checkType(file, src string) error {
	if m.Type == "" {
		return nil
	}
	if !contains(projectTypes, m.Type) {
		return keyErr(file, src, "type", "unknown project type %q; use one of: %s", m.Type, strings.Join(projectTypes, ", "))
	}
	return nil
}

// declared says how the manifest got its type, for diagnostics.
func (m *Manifest) declared() string {
	if m.Type == "" {
		return `has no "type", which means "application"`
	}
	return `declares "type": "` + m.Type + `"`
}

// RequireLibrary is the check of `tsv build --lib` and `tsv publish`: only a
// library may produce a compiled package. A nil manifest (loose files) passes.
func (m *Manifest) RequireLibrary(cmd string) error {
	if m == nil || m.ProjectType() == TypeLibrary {
		return nil
	}
	if m.ProjectType() == TypeWorkspace {
		return errorf("%s: %s declares \"type\": \"workspace\", which has no code of its own; run the command inside a member project", cmd, m.Path())
	}
	return errorf("%s: %s %s, so it is not a library; to build or publish it as one, add \"type\": \"library\" to %s", cmd, m.Path(), m.declared(), m.Path())
}

// RequireProgram is the check of the commands that produce or start
// executable bytecode (`tsv build` without --lib, `run`, `dev`): a library
// has no entry point and a workspace has no code.
func (m *Manifest) RequireProgram(cmd string) error {
	if m == nil {
		return nil
	}
	switch m.ProjectType() {
	case TypeLibrary:
		return errorf("%s: %s declares \"type\": \"library\", which is built with tsv build --lib and has no executable; to run files of this project, change the type to \"application\" (examples with their own tsv.package.json are separate projects)", cmd, m.Path())
	case TypeWorkspace:
		return errorf("%s: %s declares \"type\": \"workspace\", which has no code of its own; run the command inside a member project", cmd, m.Path())
	}
	return nil
}

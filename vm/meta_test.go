package vm

import (
	"strings"
	"testing"
)

// metaProgram is one class "Animal" at type 1 and an interface at 2, with a
// metadata table naming both.
func metaProgram(mut func(*Program)) *Program {
	p := &Program{
		Files:     []string{"", "a.tsv"},
		Types:     []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "Animal"}, {Kind: TypeInterface, Name: "Named"}},
		Functions: []*Function{{Name: "<module>", Code: asm(OpRet)}},
		Classes: []ClassMeta{{
			Type: 1,
			Ctor: []CtorParam{
				{Name: "n", Type: TypeRefInfo{Name: "Named", Kind: RefInterface, Class: 2}},
				{Name: "xs", Type: TypeRefInfo{Name: "Array", Kind: RefArray, Nullable: true,
					Args: []TypeRefInfo{{Name: "Animal", Kind: RefClass, Class: 1}}}},
			},
			Fields: []FieldMeta{
				{Name: "age", Readonly: true, Type: TypeRefInfo{Name: "number", Kind: RefPrimitive}},
				{Name: "friend", Type: TypeRefInfo{Name: "Animal", Kind: RefClass, Nullable: true, Class: 1}},
			},
			Sites: []DecoratorSite{
				{Target: SiteClass, Name: "controller", File: 1, Line: 3, Col: 1},
				{Target: SiteMethod, Member: "list", Static: true, Name: "get", File: 1, Line: 5, Col: 3},
				{Target: SiteParam, Member: "list", Param: 1, Name: "q", File: 1, Line: 5, Col: 12},
			},
		}},
	}
	if mut != nil {
		mut(p)
	}
	return p
}

func TestMetadataTableRoundTripsAndDisassembles(t *testing.T) {
	image, err := metaProgram(nil).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := p.Marshal()
	if string(image) != string(again) {
		t.Error("marshal is not stable across a round trip")
	}
	got := p.Disassemble()
	for _, want := range []string{
		"metadata:",
		"@1   Animal",
		"constructor(n: Named, xs: Array<Animal> | null)",
		"field readonly age: number",
		"field friend: Animal | null",
		"@controller on class  (a.tsv:3:1)",
		"@get on method static list  (a.tsv:5:3)",
		"@q on param list[1]  (a.tsv:5:12)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, got)
		}
	}
}

func TestLoaderValidatesTheMetadataTable(t *testing.T) {
	deep := TypeRefInfo{Name: "x"}
	for i := 0; i <= MaxTypeRefDepth+1; i++ {
		deep = TypeRefInfo{Name: "x", Args: []TypeRefInfo{deep}}
	}
	cases := []struct {
		name string
		mut  func(*Program)
		want string
	}{
		{"not a class", func(p *Program) { p.Classes[0].Type = 2 }, "names type 2, which is not a class"},
		{"past the type table", func(p *Program) { p.Classes[0].Type = 9 }, "names type 9, which is not a class"},
		{"repeated class", func(p *Program) { p.Classes = append(p.Classes, p.Classes[0]) }, "repeats type 1"},
		{"unknown descriptor kind", func(p *Program) { p.Classes[0].Ctor[0].Type.Kind = 20 }, "unknown type descriptor kind 20"},
		{"class on a non-class kind", func(p *Program) { p.Classes[0].Ctor[1].Type.Class = 1 }, "is not a class or interface descriptor"},
		{"interface descriptor names a class", func(p *Program) { p.Classes[0].Ctor[0].Type.Class = 1 }, "names type 1, which is not an interface"},
		{"descriptor class is an interface", func(p *Program) {
			p.Classes[0].Ctor[1].Type.Args[0].Class = 2
		}, "names type 2, which is not a class"},
		{"repeated field", func(p *Program) { p.Classes[0].Fields[1].Name = "age" }, `repeats field "age"`},
		{"bad field type", func(p *Program) { p.Classes[0].Fields[0].Type.Kind = 20 }, "unknown type descriptor kind 20"},
		{"field class is an interface", func(p *Program) { p.Classes[0].Fields[1].Type.Class = 2 }, "names type 2, which is not a class"},
		{"unknown target", func(p *Program) { p.Classes[0].Sites[0].Target = 9 }, "unknown target 9"},
		{"unknown file", func(p *Program) { p.Classes[0].Sites[0].File = 7 }, "file index 7 out of range"},
		{"unnamed site", func(p *Program) { p.Classes[0].Sites[0].Name = "" }, "has no name"},
		{"class site with a member", func(p *Program) { p.Classes[0].Sites[0].Member = "m" }, "only a class site has no member"},
		{"member site without a member", func(p *Program) { p.Classes[0].Sites[1].Member = "" }, "only a class site has no member"},
		{"index on a method", func(p *Program) { p.Classes[0].Sites[1].Param = 2 }, "only a parameter site has an index"},
		{"static class site", func(p *Program) { p.Classes[0].Sites[0].Static = true }, "a class site cannot be static"},
		{"too deep a descriptor", func(p *Program) { p.Classes[0].Ctor[0].Type = deep }, "nested deeper than"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			image, err := metaProgram(tc.mut).Marshal()
			if err != nil {
				t.Fatal(err)
			}
			_, err = Unmarshal(image)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Unmarshal error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMetadataTableRefusesATruncatedImage(t *testing.T) {
	image, _ := metaProgram(nil).Marshal()
	if _, err := Unmarshal(image[:len(image)-3]); err == nil {
		t.Error("a truncated metadata table was accepted")
	}
}

func providerProgram(mut func(*Program)) *Program {
	return metaProgram(func(p *Program) {
		p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "Repo"})
		p.Classes[0].Provider = &ProviderInfo{Lifecycle: LifeScoped, Scope: "request", Name: "svc", Tags: []string{"a", "b"},
			Provides: []uint32{2},
			Deps:     []Dep{{Kind: DepInterface, Type: 2}, {Kind: DepName, Name: "PORT", Optional: true}}}
		if mut != nil {
			mut(p)
		}
	})
}

func TestProvidersTableRoundTripsAndDisassembles(t *testing.T) {
	image, err := providerProgram(nil).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := p.Marshal()
	if string(image) != string(again) {
		t.Error("marshal is not stable across a round trip")
	}
	got := p.Disassemble()
	for _, want := range []string{
		`provider scoped(request) name="svc" tags=a,b`,
		"provides Named",
		"dep[0] interface Named",
		"dep[1] name PORT optional",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, got)
		}
	}
}

func TestProvidersTableRefusesBadEntries(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Program)
		want string
	}{
		{"unknown lifecycle", func(p *Program) { p.Classes[0].Provider.Lifecycle = 9 }, "unknown lifecycle 9"},
		{"scope on a singleton", func(p *Program) { p.Classes[0].Provider.Lifecycle = LifeSingleton }, "only a scoped provider has a scope"},
		{"eager scoped", func(p *Program) { p.Classes[0].Provider.Eager = true }, "a scoped provider cannot be eager"},
		{"provides a class", func(p *Program) { p.Classes[0].Provider.Provides = []uint32{3} }, "which is not an interface"},
		{"missing dependency", func(p *Program) { p.Classes[0].Provider.Deps = p.Classes[0].Provider.Deps[:1] }, "1 dependencies for 2 constructor parameters"},
		{"unknown dependency kind", func(p *Program) { p.Classes[0].Provider.Deps[0].Kind = 7 }, "unknown kind 7"},
		{"class dependency on an interface", func(p *Program) { p.Classes[0].Provider.Deps[0].Kind = DepClass }, "not of the kind it asks for"},
		{"named dependency without a name", func(p *Program) { p.Classes[0].Provider.Deps[1].Name = "" }, "by name must have a name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			image, err := providerProgram(tc.mut).Marshal()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Unmarshal(image); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Unmarshal error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestProvidersTableRefusesATruncatedImage(t *testing.T) {
	image, _ := providerProgram(nil).Marshal()
	if _, err := Unmarshal(image[:len(image)-2]); err == nil {
		t.Error("a truncated providers table was accepted")
	}
}

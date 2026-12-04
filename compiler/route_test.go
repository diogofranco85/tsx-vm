package compiler

import "testing"

const routeHead = `import { http } from "tsv:http"
`

func TestRouteParamsAccept(t *testing.T) {
	for _, body := range []string{
		`http.get("/u/:id", (c) => c.text(c.params.id))`,
		`http.get("/u/:id/:n?", (c) => { const n: string | null = c.params.n; return c.text(c.params.id + String(n)) })`,
		`http.get("/u/:id(\\d+)/files/*rest", (c) => c.text(c.params.id + c.params.rest))`,
		`http.get("/static", (c) => c.text("x"))`,
		`http.get("/a/:x((a|b)/c)", (c) => c.text(c.params.x))`,
		`http.group("/orgs/:org", (g) => { g.get("/u/:id", (c) => c.text(c.params.org + c.params.id)); g.group("/t/:team", (t) => { t.get("/", async (c) => c.text(c.params.org + c.params.team)) }) })`,
	} {
		if got := buildEvents(t, routeHead+body); got != "" {
			t.Errorf("%s\n  %s", body, got)
		}
	}
}

func TestRouteParamsReject(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`http.get("/u/:id", (c) => c.text(c.params.nope))`, `a.tsv:2:43: property 'nope' does not exist on type { id: string }`},
		{`http.get("/u/:id", (c) => c.text(c.params.id + 1))`, ``},
		{`http.get("/u/:id/:n?", (c) => { const n: string = c.params.n; return c.text(n) })`, ``},
		{`const r: string = "/u"; http.get(r, (c) => c.text("x"))`, `a.tsv:2:34: a route must be a string literal so that its parameters can be typed, found string`},
		{`http.get("/u/:id?/x", (c) => c.text("x"))`, ``},
		{`http.get("/u/:id/:id", (c) => c.text("x"))`, ``},
		{`http.get("/u/*rest/x", (c) => c.text("x"))`, ``},
		{`http.get("/u/:id", (c) => null)`, ``},
		{`http.get("/u/:id", (c) => "text")`, ``},
		{`http.group("/g/:id", (g) => { g.get("/:id", (c) => c.text("x")) })`, ``},
		{`http.group("/g/:id", (g) => { g.get("/x", (c) => c.text(c.params.other)) })`, ``},
	} {
		got := buildEvents(t, routeHead+c.body)
		if got == "" {
			t.Errorf("%s: accepted", c.body)
		} else if c.want != "" && got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestRouteParamsList(t *testing.T) {
	ps, bad := routeParams("/a/:id(\\d+)/:opt(x/y)?")
	if bad != "" || len(ps) != 2 || ps[0].name != "id" || ps[0].optional || ps[1].name != "opt" || !ps[1].optional {
		t.Errorf("got %v %q", ps, bad)
	}
	for _, r := range []string{"/a/:", "/a/:1x", "/a/b:c", "/a/*", "/a/*x/y", "/a/:x?/y", "/a/:x(", "/a/:x)", "/a/:x/:x"} {
		if _, bad := routeParams(r); bad == "" {
			t.Errorf("%q accepted", r)
		}
	}
}

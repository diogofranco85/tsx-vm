package compiler

import "testing"

const onHead = `import { OnEvent, EventEmitter } from "tsv:events"
interface Ev { add: (a: number, b: number) => void; tick: () => void }
`

func TestOnEventAccepts(t *testing.T) {
	for _, body := range []string{
		`class S { @OnEvent<Ev>("add") f(a: number, b: number): void {} @OnEvent<Ev>("tick", { once: true }) g(): void {} }`,
		`class S { @OnEvent<Ev>("add") f(a: number): void {} }`, // fewer parameters are fine
		`class S { @OnEvent<Ev>("tick") g(): void {} } const u = new EventEmitter<Ev>().subscribe(new S()); u()`,
	} {
		if got := buildEvents(t, onHead+body); got != "" {
			t.Errorf("%s\n  %s", body, got)
		}
	}
}

func TestOnEventRejects(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`class S { @OnEvent<Ev>("nope") f(): void {} }`, `a.tsv:3:24: "nope" is not an event of Ev`},
		{`class S { @OnEvent<Ev>("add") f(a: string, b: number): void {} }`, `a.tsv:3:11: parameter 1 of method f is string, but event "add" of Ev gives a number`},
		{`class S { @OnEvent<Ev>("tick") f(a: number): void {} }`, `a.tsv:3:11: method f takes 1 parameter(s) but event "tick" of Ev gives only 0: () => void`},
		{`@OnEvent<Ev>("tick") class S {}`, `a.tsv:3:1: @OnEvent can only decorate a method`},
		{`class S { @OnEvent<Ev>("tick") x: number = 1 }`, `a.tsv:3:11: @OnEvent can only decorate a method`},
		{`class S { @OnEvent<Ev>("tick") static f(): void {} }`, `a.tsv:3:11: @OnEvent cannot decorate the static method f: a handler needs an instance`},
		{`class S { @OnEvent("tick") f(): void {} }`, `a.tsv:3:11: @OnEvent needs the event map it belongs to: @OnEvent<AppEvents>("name")`},
	} {
		got := buildEvents(t, onHead+c.body)
		if got != c.want {
			t.Errorf("%s\n  got  %q\n  want %q", c.body, got, c.want)
		}
	}
}

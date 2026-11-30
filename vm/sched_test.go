package vm

import (
	"strings"
	"testing"
	"time"
)

// The scheduler's host side is tested from inside the package: the clock, the
// completion queue and the step budget are not reachable from a program.

func TestVirtualClockJumpsAndRealClockSleeps(t *testing.T) {
	v := NewVirtualClock()
	v.WaitUntil(250, nil)
	if v.Now() != 250 {
		t.Errorf("virtual clock at %v, want 250", v.Now())
	}
	v.Tick()
	if v.Now() != 251 {
		t.Errorf("after a tick: %v", v.Now())
	}
	r := NewRealClock()
	start := time.Now()
	r.WaitUntil(r.Now()+15, nil)
	if time.Since(start) < 10*time.Millisecond {
		t.Error("the real clock did not wait")
	}
}

// A host operation completes on another goroutine, but its result is applied
// by the scheduler between turns, on the machine's own goroutine.
func TestHostCompletionResolvesAPromiseOnTheSchedulerThread(t *testing.T) {
	m := &Machine{}
	m.completions = make(chan func(*Machine), 4)
	m.ioPromises = map[*Promise]struct{}{}
	m.heap = newHeap()
	m.errorClasses = map[string]int{}
	m.origins = map[*Object]*Trap{}
	m.cur = &Fiber{}
	p, done := m.beginAsync()
	if m.pendingIO != 1 {
		t.Fatalf("pendingIO = %d", m.pendingIO)
	}
	go done("hello", nil)
	m.clock = NewVirtualClock()
	fn := m.clock.WaitUntil(0, m.completions)
	fn(m)
	if p.state != promiseFulfilled || !strictEqual(p.value, Str("hello")) || m.pendingIO != 0 {
		t.Errorf("state %v value %v pending %d", p.state, p.value, m.pendingIO)
	}
}

func TestInspectPromise(t *testing.T) {
	cases := []struct {
		p    *Promise
		want string
	}{
		{&Promise{}, "Promise { <pending> }"},
		{&Promise{state: promiseFulfilled, value: Num(1)}, "Promise { 1 }"},
		{&Promise{state: promiseFulfilled, value: Str("s")}, "Promise { 's' }"},
		{&Promise{state: promiseRejected, value: Str("plain")}, "Promise { <rejected> 'plain' }"},
	}
	for _, c := range cases {
		if got := Inspect(Ref(c.p)); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestAwaitModeIsValidatedAndDisassembled(t *testing.T) {
	p := &Program{Functions: []*Function{{Name: "<module>", Async: false, Code: asm(OpPushNull, OpAwait, 1, OpRet)}}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(back.Disassemble(), "wait for the outcome, never throw") {
		t.Errorf("disassembly:\n%s", back.Disassemble())
	}
}

func TestAsyncFlagRoundTrips(t *testing.T) {
	p := &Program{Functions: []*Function{{Name: "<module>", Code: asm(OpRet)}, {Name: "f", Async: true, Code: asm(OpRet)}}}
	image, _ := p.Marshal()
	back, err := Unmarshal(image)
	if err != nil || !back.Functions[1].Async || back.Functions[0].Async {
		t.Fatalf("%v %+v", err, back.Functions)
	}
	if !strings.Contains(back.Disassemble(), "function f/0  locals=0 maxStack=0 async") {
		t.Errorf("disassembly:\n%s", back.Disassemble())
	}
}

// SPAWN takes a closure value, so its arity is checked at run time, as
// CALL_CLOSURE does.
func TestSpawnTrapsOnWrongArgumentCount(t *testing.T) {
	module := &Function{Name: "<module>", MaxStack: 3, Code: asm(
		OpMakeClosure, u32b(1), OpPushConst, u32b(0), OpPushConst, u32b(0), OpSpawn, byte(2), OpRet)}
	f := &Function{Name: "f", ParamCount: 1, LocalCount: 1, Code: asm(OpRet)}
	got := runErr(t, load(t, []Constant{num(1)}, nil, module, f))
	if want := `"f" takes 1 argument(s), spawned with 2`; !strings.Contains(got, want) {
		t.Errorf("got %q, want it to contain %q", got, want)
	}
}

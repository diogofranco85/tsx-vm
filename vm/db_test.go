package vm

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm/sqlite"
)

func TestParamConversion(t *testing.T) {
	cases := []struct {
		in   Value
		kind sqlite.Kind
	}{
		{Null, sqlite.Null}, {Bool(true), sqlite.Int}, {Num(3), sqlite.Int}, {Num(1.5), sqlite.Float}, {Str("x"), sqlite.Text},
	}
	for _, c := range cases {
		got, err := param(c.in)
		if err != nil || got.Kind != c.kind {
			t.Errorf("param(%v) = %+v, %v; want kind %d", Inspect(c.in), got, err, c.kind)
		}
	}
	if c, _ := param(Bool(true)); c.I != 1 {
		t.Error("true must bind as 1")
	}
}

// Stopping the machine joins every connection goroutine, even one that is busy.
func TestStopDBJoinsGoroutines(t *testing.T) {
	if !sqlite.Available() {
		t.Skip("built without sqlite")
	}
	before := runtime.NumGoroutine()
	m := &Machine{db: newDBState()}
	for i := 0; i < 5; i++ {
		c := startConn()
		m.db.conns[m.db.id()] = c
		c.submit(func() {
			db, err := sqlite.Open(":memory:", false)
			if err != nil {
				t.Error(err)
				return
			}
			c.setDB(db)
			db.Exec("with recursive r(n) as (select 1 union all select n+1 from r) select count(*) from r") // runs until interrupted
		})
	}
	time.Sleep(50 * time.Millisecond)
	done := make(chan struct{})
	go func() { m.stopDB(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stopDB did not interrupt the running statements")
	}
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("goroutines leaked: %d before, %d after", before, after)
	}
}

// interrupt stops the statement a token started, never another one, and a job
// canceled while queued does not start.
func TestInterruptByToken(t *testing.T) {
	if !sqlite.Available() {
		t.Skip("built without sqlite")
	}
	c := startConn()
	defer func() { c.shut(); <-c.done }()
	opened := make(chan struct{})
	c.submit(func() {
		db, _ := sqlite.Open(":memory:", false)
		c.setDB(db)
		close(opened)
	})
	<-opened
	slow := "with recursive r(n) as (select 1 union all select n+1 from r) select count(*) from r"
	res := make(chan error, 2)
	started := make(chan struct{})
	c.submit(func() {
		st, _ := c.db.Prepare(slow)
		ok := c.begin(7)
		close(started)
		if !ok {
			res <- nil
			return
		}
		_, err := st.RunLimit(nil, nil, 0, 0)
		c.end()
		res <- err
	})
	<-started
	time.Sleep(30 * time.Millisecond)
	c.interrupt(8) // another token: must not stop it
	select {
	case <-res:
		t.Fatal("a foreign token interrupted the statement")
	case <-time.After(100 * time.Millisecond):
	}
	c.interrupt(7)
	select {
	case err := <-res:
		var se *sqlite.Error
		if !errors.As(err, &se) || se.Code != "SQLITE_INTERRUPT" {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the token did not interrupt")
	}
	c.interrupt(9) // canceled before it starts
	if c.begin(9) {
		t.Fatal("a canceled token must not start")
	}
}

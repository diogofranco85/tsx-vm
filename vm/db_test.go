package vm

import (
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

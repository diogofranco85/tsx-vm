package compiler

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// TestEveryCompiledProgramVerifies is the verifier's self-check: whatever the
// compiler produces for the examples, the benchmarks and the compiler's own
// test programs must pass vm.Verify, and survive a trip through the file
// format.
func TestEveryCompiledProgramVerifies(t *testing.T) {
	var files []string
	for _, root := range []string{"../examples", "../bench", "testdata"} {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".tsv") && !strings.HasSuffix(path, ".test.tsv") &&
				!strings.Contains(path, "teste-diogo") && !strings.Contains(path, "fmt/") && !strings.Contains(path, "/errors/") {
				files = append(files, path)
			}
			return nil
		})
	}
	checked := 0
	for _, path := range files {
		p, err := BuildFile(path)
		if err != nil {
			continue // a program that is meant not to compile
		}
		checked++
		if err := vm.Verify(p); err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		image, err := p.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		q, err := vm.Unmarshal(image)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if err := vm.Verify(q); err != nil {
			t.Errorf("%s (after Marshal): %v", path, err)
		}
	}
	if checked < 20 {
		t.Fatalf("only %d programs compiled; the walk is broken", checked)
	}
	t.Logf("verified %d programs", checked)
}

// FuzzVerifiedImagesDoNotPanic flips a byte of a compiled image, reseals the
// checksum, and requires that an image the verifier accepts runs without a
// Go panic (a trap or an error is fine). The seeds run in every `go test`.
func FuzzVerifiedImagesDoNotPanic(f *testing.F) {
	for _, path := range []string{"../examples/unions.tsv", "../examples/closures.tsv", "../examples/inventory.tsv"} {
		p, err := BuildFile(path)
		if err != nil {
			f.Fatal(err)
		}
		image, err := p.Release().Marshal()
		if err != nil {
			f.Fatal(err)
		}
		f.Add(image, len(image)/2, byte(1))
		f.Add(image, len(image)/3, byte(0xa5))
	}
	f.Fuzz(func(t *testing.T, data []byte, at int, val byte) {
		data = append([]byte(nil), data...)
		if len(data) <= vm.ChecksumSize || at < 0 || at >= len(data)-vm.ChecksumSize {
			return
		}
		data[at] = val
		sum := sha256.Sum256(data[:len(data)-vm.ChecksumSize])
		copy(data[len(data)-vm.ChecksumSize:], sum[:])
		start := time.Now()
		p, err := vm.Unmarshal(data)
		if err != nil || vm.Verify(p) != nil {
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("loading and verifying took %v", d)
			}
			return
		}
		var stop atomic.Bool
		timer := time.AfterFunc(2*time.Second, func() { stop.Store(true) })
		defer timer.Stop()
		var out strings.Builder
		_ = vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock(), MemoryLimit: 64 << 20, Interrupt: &stop})
	})
}

func BenchmarkVerify(b *testing.B) {
	for _, path := range []string{"../examples/http_app.tsv", "../examples/interpreter/main.tsv", "../bench/numeric.tsv"} {
		p, err := BuildFile(path)
		if err != nil {
			b.Skip(err)
		}
		size := 0
		for _, f := range p.Functions {
			size += len(f.Code)
		}
		b.Run(filepath.Base(path), func(b *testing.B) {
			b.ReportMetric(float64(size), "codebytes")
			for i := 0; i < b.N; i++ {
				if err := vm.Verify(p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

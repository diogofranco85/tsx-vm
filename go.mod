module github.com/diogofranco85/tsx-vm

// 1.21 is the floor: the code uses the min/max builtins and
// binary.LittleEndian.Append*. Nothing newer is required, so any Go from 1.21
// on can build this without downloading a toolchain.
go 1.21

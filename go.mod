module github.com/diogofranco85/tsx-vm

// 1.26 is the floor because quic-go v0.66 asks for it (the code itself needs
// only 1.21). The build uses GOTOOLCHAIN=local, so Go 1.26 or newer must be
// installed; no toolchain is downloaded.
go 1.26.0

require (
	github.com/quic-go/quic-go v0.66.0
	golang.org/x/crypto v0.54.0
	golang.org/x/net v0.56.0
)

require (
	github.com/quic-go/qpack v0.6.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/text v0.40.0 // indirect
)

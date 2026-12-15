package compiler

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"runtime"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Signatures of compiled libraries (stage 39c, spec/decisions.md "Stage 39c").

const (
	pubPrefix  = "ed25519:"
	privPrefix = "tsv-ed25519-private:"
)

// KeyString is the manifest's form of a public key.
func KeyString(pub ed25519.PublicKey) string { return pubPrefix + hex.EncodeToString(pub) }

func parsePublicKey(s string) (ed25519.PublicKey, error) {
	h, ok := strings.CutPrefix(s, pubPrefix)
	b, err := hex.DecodeString(h)
	if !ok || err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errorf("%q is not a public key (ed25519:<64 hex digits>)", s)
	}
	return ed25519.PublicKey(b), nil
}

// GenerateKey writes a new private key to path (mode 0600, never overwriting)
// and returns its public key.
func GenerateKey(path string) (ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(privPrefix + hex.EncodeToString(priv.Seed()) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	return pub, nil
}

// readPrivateKey reads a key written by GenerateKey. A file that group or
// others can read is refused (Unix), as ssh does.
func readPrivateKey(path string) (ed25519.PrivateKey, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, errorf("%s: the private key is readable by other users; run chmod 600 on it", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	h, ok := strings.CutPrefix(strings.TrimSpace(string(data)), privPrefix)
	seed, err := hex.DecodeString(h)
	if !ok || err != nil || len(seed) != ed25519.SeedSize {
		return nil, errorf("%s is not a tsv private key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// SignLibrary signs the .tsvl at path in place with the key file and returns
// the key id.
func SignLibrary(path, keyFile string) (string, error) {
	priv, err := readPrivateKey(keyFile)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil {
		return "", errorf("%s: %v", path, err)
	}
	if err := lib.Sign(priv); err != nil {
		return "", err
	}
	if data, err = lib.Marshal(); err != nil {
		return "", err
	}
	return lib.KeyID, os.WriteFile(path, data, 0o644)
}

// checkSignature applies the root manifest's policy to a library read from
// path. The error text has no position; the caller places it at the import.
func (l *loader) checkSignature(lib *vm.Library, path string) error {
	man := l.local.man
	if len(lib.Sig) == 0 {
		if man != nil && man.TSV.RequireSigned {
			return errorf("the library %s is not signed and %s sets requireSigned", lib.Name, man.File)
		}
		return nil
	}
	if man != nil {
		for _, k := range man.TSV.TrustedKeys {
			pub, err := parsePublicKey(k)
			if err != nil || vm.KeyID(pub) != lib.KeyID {
				continue
			}
			if !lib.SignatureValid(pub) {
				return errorf("the signature of the library %s by key %s is not valid: the file was modified", lib.Name, lib.KeyID)
			}
			return l.checkDeclFile(lib, path)
		}
	}
	return errorf("the library %s is signed by key %s, which is not in tsv.trustedKeys of the project's tsv.package.json", lib.Name, lib.KeyID)
}

// checkDeclFile refuses a .d.tsv next to a signed library whose text is not
// the signed one: the editor would show declarations that are not the library's.
func (l *loader) checkDeclFile(lib *vm.Library, path string) error {
	decl := strings.TrimSuffix(path, LibSuffix) + DeclSuffix
	if data, err := l.read(decl); err == nil && string(data) != lib.Decl {
		return errorf("%s differs from the declarations signed inside %s", decl, path)
	}
	return nil
}

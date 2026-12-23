package vm

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
)

func init() {
	register(map[string]NativeFunc{"Crypto.signJwtData": jwtData, "Crypto.verifyJwtData": jwtData}, true)
}

func jwtData(m *Machine, a []Value) (Value, error) {
	alg := asStr(a[0])
	signing := len(a) == 3
	if alg != "RS256" && alg != "EdDSA" {
		return Null, plainError(KindError, "unsupported JWT signature algorithm")
	}
	block, rest := pem.Decode([]byte(asStr(a[1])))
	if block == nil || len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return Null, plainError(KindError, "expected one unencrypted PEM key")
	}
	var key any
	var err error
	switch {
	case signing && block.Type == "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case signing && block.Type == "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case !signing && block.Type == "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	case !signing && block.Type == "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	}
	if err != nil || key == nil {
		return Null, plainError(KindError, "invalid JWT PEM key for operation")
	}
	data := []byte(asStr(a[2]))
	switch k := key.(type) {
	case ed25519.PrivateKey:
		if alg == "EdDSA" {
			return ownBytes(m, ed25519.Sign(k, data))
		}
	case ed25519.PublicKey:
		if alg == "EdDSA" {
			return Bool(ed25519.Verify(k, data, bytesOf(a[3]).B)), nil
		}
	case *rsa.PrivateKey:
		if alg == "RS256" && k.N.BitLen() >= 2048 {
			d := sha256.Sum256(data)
			sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, d[:])
			if err != nil {
				return Null, plainError(KindError, "RSA signing failed: %v", err)
			}
			return ownBytes(m, sig)
		}
	case *rsa.PublicKey:
		if alg == "RS256" && k.N.BitLen() >= 2048 {
			d := sha256.Sum256(data)
			return Bool(rsa.VerifyPKCS1v15(k, crypto.SHA256, d[:], bytesOf(a[3]).B) == nil), nil
		}
	}
	return Null, plainError(KindError, "expected Ed25519 for EdDSA or RSA >= 2048 bits for RS256")
}

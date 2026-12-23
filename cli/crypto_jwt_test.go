package main_test

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestJwtData(t *testing.T) {
	const data = "header.payload"
	for _, alg := range []string{"RS256", "EdDSA"} {
		t.Run(alg, func(t *testing.T) {
			var k crypto.Signer
			var err error
			var sig []byte
			if alg == "RS256" {
				k, err = rsa.GenerateKey(rand.Reader, 2048)
			} else {
				_, k, err = ed25519.GenerateKey(rand.Reader)
			}
			if err != nil {
				t.Fatal(err)
			}
			if alg == "RS256" {
				d := sha256.Sum256([]byte(data))
				sig, err = k.Sign(rand.Reader, d[:], crypto.SHA256)
			} else {
				sig, err = k.Sign(rand.Reader, []byte(data), crypto.Hash(0))
			}
			if err != nil {
				t.Fatal(err)
			}
			priv, err := x509.MarshalPKCS8PrivateKey(k)
			if err != nil {
				t.Fatal(err)
			}
			pub, err := x509.MarshalPKIXPublicKey(k.Public())
			if err != nil {
				t.Fatal(err)
			}
			src := fmt.Sprintf(`import { signJwtData, verifyJwtData } from "tsv:crypto"
const alg = %q
const pub = %q
const sig: Buffer = signJwtData(alg, %q, %q)
console.log(sig.toString("hex"), verifyJwtData(alg, pub, %q, sig), verifyJwtData(alg, pub, "different", sig))`, alg, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}), data, data)
			path := filepath.Join(t.TempDir(), "jwt.tsv")
			if err := os.WriteFile(path, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			if got, want := runOK(t, "run", "--verify", path), fmt.Sprintf("%x true false\n", sig); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

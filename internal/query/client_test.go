package query

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestHostKeyFingerprintPaddingIsCanonicalized(t *testing.T) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	fp := hostKeyFingerprintSHA256(pub)
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("Fingerprint ohne SHA256-Praefix: %q", fp)
	}
	// SHA256 ist 32 Bytes lang — Base64 endet daher immer mit einem
	// Padding-Zeichen. ssh-keygen/ssh-keyscan zeigen denselben Wert
	// ohne dieses "=" an; beide Formen muessen zum selben Pin passen.
	if !strings.HasSuffix(fp, "=") {
		t.Fatalf("Testvoraussetzung ungueltig: %q hat kein Base64-Padding", fp)
	}
	unpadded := strings.TrimSuffix(fp, "=")
	if !hostKeyEqualSHA256(fp, unpadded) {
		t.Errorf("gepaddeter Fingerprint %q matcht ungepaddeten Pin %q nicht", fp, unpadded)
	}
	if !hostKeyEqualSHA256(unpadded, fp) {
		t.Errorf("ungepaddeter Fingerprint %q matcht gepaddeten Pin %q nicht", unpadded, fp)
	}
	if !hostKeyEqualSHA256("  "+unpadded+"\n", fp) {
		t.Error("Whitespace um den konfigurierten Fingerprint muss ignoriert werden")
	}
	if hostKeyEqualSHA256(fp, "SHA256:AAAA") {
		t.Error("falscher Fingerprint darf nicht matchen")
	}
}

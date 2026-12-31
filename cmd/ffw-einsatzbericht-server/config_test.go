package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOriginAndListener(t *testing.T) {
	for _, c := range []struct {
		input string
		valid bool
	}{
		{"https://berichte.example.org", true}, {"http://127.0.0.1:8080", true}, {"http://[::1]:8080", true}, {"http://localhost:8080", true}, {"http://berichte.example.org", false}, {"https://berichte.example.org/base", false}, {"https://a.example?", false}, {"https://u@a.example", false}, {"https://a.example#", false},
	} {
		_, err := origin(c.input)
		if (err == nil) != c.valid {
			t.Errorf("origin(%q): %v", c.input, err)
		}
	}
	for _, c := range []struct {
		input string
		valid bool
	}{{"127.0.0.1:8080", true}, {"[::1]:80", true}, {"0.0.0.0:80", false}, {":8080", false}, {"127.0.0.1:0", false}, {"127.0.0.1:65536", false}} {
		if err := listen(c.input); (err == nil) != c.valid {
			t.Errorf("listen(%q): %v", c.input, err)
		}
	}
}

func TestStableKeyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "totp.key")
	if _, err := readKey(p); err == nil {
		t.Fatal("missing file must not create a replacement")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("unexpected file after read: %v", err)
	}
	value := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if err := os.WriteFile(p, []byte(value+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := readKey(p)
	if err != nil || len(a) != 32 {
		t.Fatalf("valid key: %d bytes, %v", len(a), err)
	}
	if err = os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readKey(p); err == nil {
		t.Fatal("world-readable key accepted")
	}
}

func TestKeygenProducesDistinctKeys(t *testing.T) {
	var a, b strings.Builder
	if err := keygen(&a); err != nil {
		t.Fatal(err)
	}
	if err := keygen(&b); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.String()))
	if err != nil || len(decoded) != 32 || a.String() == b.String() {
		t.Fatal("keygen did not generate independent 32 byte keys")
	}
}

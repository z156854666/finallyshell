package sshx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForgetHostKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	file := "example.com ssh-ed25519 AAAAa\n" +
		"example.com,10.0.0.1 ssh-rsa AAAAb\n" +
		"other.com ssh-ed25519 AAAAc\n" +
		"# a comment\n" +
		"[example.com]:2222 ssh-ed25519 AAAAd\n" +
		"@revoked example.com ssh-rsa AAAAf\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ForgetHostKey(path, "example.com:22"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "10.0.0.1 ssh-rsa AAAAb\n" +
		"other.com ssh-ed25519 AAAAc\n" +
		"# a comment\n" +
		"[example.com]:2222 ssh-ed25519 AAAAd\n"
	if string(data) != want {
		t.Errorf("file %q, want %q", data, want)
	}
}

func TestForgetHostKeyNothingToForget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	file := "[example.com]:2222 ssh-ed25519 AAAAa"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ForgetHostKey(path, "example.com:22"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != file {
		t.Errorf("file changed: %q", data)
	}
	if err := ForgetHostKey(filepath.Join(t.TempDir(), "missing"), "example.com:22"); err != nil {
		t.Errorf("missing file: %v", err)
	}
}

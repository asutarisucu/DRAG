package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPasswordsAreSavedProtected(t *testing.T) {
	dir := t.TempDir()
	s := NewPasswords(dir)
	if err := s.Set("1", "hunter2-secret"); err != nil {
		t.Fatal(err)
	}
	s.Set("2", "other")
	b, err := os.ReadFile(filepath.Join(dir, "passwords.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("hunter2")) {
		t.Fatal("パスワードがそのまま書かれている")
	}
	if pw, err := NewPasswords(dir).Get("1"); err != nil || pw != "hunter2-secret" {
		t.Fatalf("%q %v", pw, err)
	}
	// 空を渡すと消える。無いものを消しても何も書かない
	s.Set("1", "")
	if pw, _ := s.Get("1"); pw != "" {
		t.Fatalf("消したパスワードが読めた %q", pw)
	}
	if pw, _ := s.Get("2"); pw != "other" {
		t.Fatalf("ほかのパスワードが消えた %q", pw)
	}
	empty := NewPasswords(t.TempDir())
	if err := empty.Set("9", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(empty.path); !os.IsNotExist(err) {
		t.Fatal("消すだけでファイルを作った")
	}
}

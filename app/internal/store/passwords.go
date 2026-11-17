package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// Passwords は、保存済みのサーバーのログインのパスワード。サーバーの ID ごとに持ち、
// ファイルごと DPAPI で守って passwords.dat に置く。servers.json には書かない
type Passwords struct {
	path string
	mu   sync.Mutex
}

func NewPasswords(dir string) *Passwords {
	return &Passwords{path: filepath.Join(dir, "passwords.dat")}
}

func (s *Passwords) load() (map[string]string, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if b, err = unprotect(b); err != nil {
		return nil, err
	}
	m := map[string]string{}
	return m, json.Unmarshal(b, &m)
}

func (s *Passwords) save(m map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if b, err = protect(b); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Get は、保存したパスワード。無ければ空
func (s *Passwords) Get(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	return m[id], err
}

// Set はパスワードを保存する。空なら消す
func (s *Passwords) Set(id, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return err
	}
	if _, ok := m[id]; !ok && password == "" {
		return nil
	}
	if password == "" {
		delete(m, id)
	} else {
		m[id] = password
	}
	return s.save(m)
}

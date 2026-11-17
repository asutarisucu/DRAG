package main

import (
	"testing"

	"github.com/asutarisucu/DRAG/app/internal/store"
)

// 保存したパスワードは、ホスト・ポート・ユーザー・VPN が同じ保存済みのサーバーにだけ使う
func TestSavedPassword(t *testing.T) {
	dir := t.TempDir()
	a := &App{core: &core{saved: store.NewServers(dir), passwords: store.NewPasswords(dir)}}
	id, _ := a.saved.Put(store.Server{Name: "home", Host: "10.0.0.4", Port: 22, User: "asuta", Auth: "pass", SavePassword: true})
	a.passwords.Set(id, "pw")
	off, _ := a.saved.Put(store.Server{Name: "off", Host: "10.0.0.5", Port: 22, User: "asuta", Auth: "pass"})
	a.passwords.Set(off, "stale")
	base := ConnectRequest{Host: "10.0.0.4", Port: 22, User: "asuta", Auth: "pass"}
	if pw := a.savedPassword(base); pw != "pw" {
		t.Fatalf("%q", pw)
	}
	for name, req := range map[string]ConnectRequest{
		"ポート":  {Host: "10.0.0.4", Port: 2222, User: "asuta"},
		"ユーザー": {Host: "10.0.0.4", Port: 22, User: "root"},
		"VPN":  {Host: "10.0.0.4", Port: 22, User: "asuta", VPN: "1"},
		"保存を選んでいないサーバー": {Host: "10.0.0.5", Port: 22, User: "asuta"},
	} {
		if pw := a.savedPassword(req); pw != "" {
			t.Errorf("%s が違うのに %q を使った", name, pw)
		}
	}
	// 保存したパスワードが無ければ、つなぎに行かずに入力を求める
	r := a.Connect(ConnectRequest{Host: "10.0.0.9", Port: 22, User: "asuta", Auth: "pass", SavePassword: true})
	if r.Error != "保存したパスワードがありません。パスワードを入力してください" {
		t.Fatalf("%+v", r)
	}
	// 保存済みのサーバーを消すと、パスワードも消える
	if err := a.RemoveSavedServer(id); err != nil {
		t.Fatal(err)
	}
	if pw, _ := a.passwords.Get(id); pw != "" {
		t.Fatalf("%q", pw)
	}
}

package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// client は、動いている DRAG のエージェントの窓口を呼ぶ。窓口のポートと合言葉は、設定フォルダの agent.json にある
type client struct {
	addr, token string
}

// helloProof は、DRAG が合言葉を知っていることを示す値。DRAG の agent.go の helloProof と同じ
func helloProof(token, nonce string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("DRAG agent " + nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// open は agent.json を読む。dev なら開発用の DRAG (wails dev) の設定フォルダを見る
func open(dev bool) (*client, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	name := "DRAG"
	if dev {
		name = "DRAG-dev"
	}
	b, err := os.ReadFile(filepath.Join(dir, name, "agent.json"))
	if err != nil {
		return nil, errors.New("DRAG が動いていません。PC で DRAG を起動してください")
	}
	var info struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(b, &info); err != nil || info.Port == 0 {
		return nil, errors.New("agent.json を読めません。DRAG を起動し直してください")
	}
	return &client{addr: "127.0.0.1:" + strconv.Itoa(info.Port), token: info.Token}, nil
}

// call は DRAG のメソッドを呼び、戻り値を out に読む
func (c *client) call(out any, method string, args ...any) error {
	if args == nil {
		args = []any{}
	}
	body, err := json.Marshal(map[string]any{"m": method, "a": args})
	if err != nil {
		return err
	}
	unreachable := errors.New("DRAG につながりません。PC で DRAG が動いているか確かめてください")
	conn, err := net.DialTimeout("tcp", c.addr, 5*time.Second)
	if err != nil {
		return unreachable
	}
	defer conn.Close()
	br := bufio.NewReader(conn)
	// 合言葉やパスワードを送る前に、同じ接続で、待っているのが DRAG かを確かめる。
	// DRAG が終わったあとに、同じポートをほかのプロセスが取っているかもしれない
	nonce := rand.Text()
	hello, _ := http.NewRequest("GET", "http://"+c.addr+"/hello", nil)
	hello.Header.Set("X-Drag-Nonce", nonce)
	if hello.Write(conn) != nil {
		return unreachable
	}
	hr, err := http.ReadResponse(br, hello)
	if err != nil {
		return unreachable
	}
	io.Copy(io.Discard, hr.Body)
	hr.Body.Close()
	if !hmac.Equal([]byte(hr.Header.Get("X-Drag-Proof")), []byte(helloProof(c.token, nonce))) {
		return errors.New("agent.json のポートで待っているのは、いま動いている DRAG ではありません。DRAG を起動し直したなら、dragctl も起動し直してください")
	}
	req, err := http.NewRequest("POST", "http://"+c.addr+"/call", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if req.Write(conn) != nil {
		return unreachable
	}
	res, err := http.ReadResponse(br, req)
	if err != nil {
		return unreachable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("DRAG が断りました (%s)。DRAG を起動し直すと agent.json が新しくなります", res.Status)
	}
	var r struct {
		R json.RawMessage `json:"r"`
		E string          `json:"e"`
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return err
	}
	if r.E != "" {
		return errors.New(r.E)
	}
	if out != nil {
		return json.Unmarshal(r.R, out)
	}
	return nil
}

// serverInfo は DRAG がつないでいるサーバー1台
type serverInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	User string `json:"user"`
	Host string `json:"host"`
	Home string `json:"home"`
}

// savedServer は DRAG に保存してあるサーバー1台
type savedServer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Auth    string `json:"auth"`
	KeyFile string `json:"keyFile"`
	VPN     string `json:"vpn"`
	// SavePassword なら、DRAG にパスワードを保存してあり、渡さなくてもつなげる
	SavePassword bool `json:"savePassword"`
}

// server は、ID (s1 など)・名前・user@host・ホストのどれかから、つないでいるサーバーの ID を探す
func (c *client) server(ref string) (string, error) {
	var list []serverInfo
	if err := c.call(&list, "Servers"); err != nil {
		return "", err
	}
	for _, match := range []func(serverInfo) bool{
		func(s serverInfo) bool { return s.ID == ref },
		func(s serverInfo) bool { return s.Name == ref },
		func(s serverInfo) bool { return s.User+"@"+s.Host == ref },
		func(s serverInfo) bool { return s.Host == ref },
	} {
		for _, s := range list {
			if match(s) {
				return s.ID, nil
			}
		}
	}
	names := []string{}
	for _, s := range list {
		names = append(names, s.ID+" ("+s.Name+")")
	}
	if len(names) == 0 {
		return "", fmt.Errorf("%s につながっていません。いまつないでいるサーバーはありません", ref)
	}
	return "", fmt.Errorf("%s につながっていません。つないでいるのは %s です", ref, strings.Join(names, ", "))
}

// saved は、名前・ホスト・user@host のどれかに合う保存済みのサーバー。無ければ nil
func (c *client) saved(name string) (*savedServer, error) {
	var saved []savedServer
	if err := c.call(&saved, "SavedServers"); err != nil {
		return nil, err
	}
	for i, s := range saved {
		if s.Name == name || s.Host == name || s.User+"@"+s.Host == name {
			return &saved[i], nil
		}
	}
	return nil, nil
}

// connect は保存済みのサーバーに、名前かホストでつなぐ。初めてのサーバーなら、鍵の指紋を返して止まる。
// fresh を渡すと、保存済みに無いときはその設定でつなぎ、DRAG に保存する
func (c *client) connect(name, password, trust string, fresh *savedServer) (any, error) {
	hit, err := c.saved(name)
	if err != nil {
		return nil, err
	}
	if hit == nil && fresh != nil && fresh.Host != "" {
		hit = fresh
		if hit.Name == "" {
			hit.Name = name
		}
		if hit.Port == 0 {
			hit.Port = 22
		}
		if hit.Auth == "" {
			hit.Auth = "pass"
		}
	}
	if hit == nil {
		return nil, fmt.Errorf("保存済みのサーバーに %s がありません。host と user を渡すと新しくつなげます", name)
	}
	if hit.Auth == "pass" && password == "" && !hit.SavePassword {
		return nil, fmt.Errorf("%s はパスワードでつなぐサーバーです。パスワードを渡してください", hit.Name)
	}
	var r struct {
		ID      string `json:"id"`
		Home    string `json:"home"`
		Error   string `json:"error"`
		HostKey *struct {
			Fingerprint string `json:"fingerprint"`
			KeyType     string `json:"keyType"`
		} `json:"hostKey"`
	}
	req := map[string]any{"name": hit.Name, "host": hit.Host, "port": hit.Port, "user": hit.User, "auth": hit.Auth,
		"password": password, "keyFile": hit.KeyFile, "vpn": hit.VPN, "trust": trust, "savePassword": hit.SavePassword}
	if err := c.call(&r, "Connect", req); err != nil {
		return nil, err
	}
	if r.HostKey != nil && r.Error == "" {
		return nil, fmt.Errorf("%s は初めてのサーバーです。鍵の指紋 %s (%s) を利用者に確かめてもらい、trust に渡してつなぎ直してください",
			hit.Name, r.HostKey.Fingerprint, r.HostKey.KeyType)
	}
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	return map[string]string{"server": r.ID, "name": hit.Name, "home": r.Home}, nil
}

// status は、スマホの待ち受けの様子と、つないでいるサーバー
func (c *client) status() (any, error) {
	var phone, servers any
	if err := c.call(&phone, "PhoneState"); err != nil {
		return nil, err
	}
	if err := c.call(&servers, "Servers"); err != nil {
		return nil, err
	}
	return map[string]any{"phone": phone, "servers": servers}, nil
}

// listen は、スマホの待ち受け (lan か public) を切り替える。public の port が 0 なら、いまの設定のまま
func (c *client) listen(route string, on bool, port int) (any, error) {
	var st struct {
		Settings struct {
			PublicPort int `json:"publicPort"`
		} `json:"settings"`
	}
	var out any
	switch route {
	case "lan":
		return out, c.call(&out, "SetPhoneLAN", on)
	case "public":
		if port == 0 {
			if err := c.call(&st, "PhoneState"); err != nil {
				return nil, err
			}
			port = st.Settings.PublicPort
		}
		return out, c.call(&out, "SetPhonePublic", on, port)
	}
	return nil, errors.New(`route は "public" か "lan" です`)
}

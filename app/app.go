package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/asutarisucu/DRAG/app/internal/phone"
	"github.com/asutarisucu/DRAG/app/internal/remote"
	"github.com/asutarisucu/DRAG/app/internal/store"
	"github.com/asutarisucu/DRAG/app/internal/vpn"
	"github.com/asutarisucu/DRAG/app/internal/vpn/tsvpn"
)

// App は画面から呼ばれる窓口。サーバーとシェルを番号で持つ。
// PC の画面とスマホの画面で core を共有し、dev で呼んだ端末を分ける
type App struct {
	*core
	dev string // 呼んだ端末。PC の画面なら空
}

type core struct {
	ctx       context.Context
	saved     *store.Servers
	passwords *store.Passwords
	vpns      *store.VPNs
	phone     *phone.Server
	tray      *tray        // 通知領域に置かないときは nil
	agent     *http.Server // AI エージェントの窓口。開けなかったときは nil

	mu       sync.Mutex
	next     int
	servers  map[string]*conn
	shells   map[string]*openShell
	fs       *fileState
	tunnels  tunnels
	tsLogins tsLogins
	cfLogins cfLogins
	asks     agentAsks
}

// openShell は開いているシェル1つと、それを開いた端末。ほかの端末から続きを操作するときに一覧に出す
type openShell struct {
	*remote.Shell
	server string
	dev    string
}

// conn はつないでいるサーバー1台。再接続に使うので、接続の設定 (パスワードを含む) をメモリーにだけ持つ
type conn struct {
	req    ConnectRequest
	server *remote.Server
	info   *remote.Info
	vpn    string // 通している VPN の名前。VPN なしなら空
	// つなぎ直しは PC とスマホの両方から来るので、1つずつにする
	redial sync.Mutex
	hist   *store.History
}

func NewApp() *App {
	return &App{core: &core{
		saved:     store.NewServers(configDir()),
		passwords: store.NewPasswords(configDir()),
		vpns:      store.NewVPNs(configDir()),
		servers:   map[string]*conn{},
		shells:    map[string]*openShell{},
		tunnels:   tunnels{m: map[string]*tunnel{}},
		tsLogins:  tsLogins{m: map[string]*tsvpn.Node{}},
		cfLogins:  cfLogins{m: map[string]string{}},
		asks:      agentAsks{m: map[string]chan bool{}},
	}}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	startVPNLog()
	a.startPhone()
	a.startAgent()
	a.startTray()
}

func (a *App) shutdown(ctx context.Context) {
	a.stopTray()
	a.stopAgent()
	a.phone.Stop()
	a.closeFiles()
	a.mu.Lock()
	for _, c := range a.servers {
		c.server.Close()
	}
	a.mu.Unlock()
	a.closeTunnels()
}

func (a *App) newID(prefix string) string {
	a.next++
	return prefix + strconv.Itoa(a.next)
}

// configDir は DRAG の設定と記録を置くフォルダ。Windows では %AppData%\DRAG
func configDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, configName)
}

type ConnectRequest struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Auth     string `json:"auth"` // "pass" か "key"
	Password string `json:"password"`
	KeyFile  string `json:"keyFile"`
	VPN      string `json:"vpn"` // 通す VPN の番号。VPN なしなら空
	// 利用者が画面で確かめたサーバーの鍵の指紋。未登録の鍵を登録するときに渡す
	Trust string `json:"trust"`
	// SavePassword なら、つながったときにパスワードを保存する。Password が空なら、保存したものでつなぐ。
	// false でつながると、保存していたパスワードを消す
	SavePassword bool `json:"savePassword"`
}

type HostKey struct {
	Fingerprint string `json:"fingerprint"`
	KeyType     string `json:"keyType"`
	Mismatch    bool   `json:"mismatch"`
}

type ConnectResult struct {
	ID      string       `json:"id"`
	Home    string       `json:"home"`
	Info    *remote.Info `json:"info"`
	Error   string       `json:"error"`
	HostKey *HostKey     `json:"hostKey"`
	Sudo    bool         `json:"sudo"` // つなぎ直したあとも sudo モードが ON か
}

// checkKeyFile は鍵のファイルのパスを確かめる。PC の画面のほか (スマホとエージェント) からは、保存済みのサーバーにある鍵だけを使える。
// スマホから PC のほかのファイルを鍵として読ませたり、\\host\share のパスで Windows の資格情報をほかのホストへ送らせたりしないため
func (a *App) checkKeyFile(req ConnectRequest) error {
	if req.Auth != "key" {
		return nil
	}
	if p := req.KeyFile; !filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return errors.New("鍵のファイルは、この PC のドライブの絶対パスで指定してください")
	}
	if a.dev == "" {
		return nil
	}
	list, _ := a.saved.List()
	if slices.ContainsFunc(list, func(s store.Server) bool { return s.Auth == "key" && s.KeyFile == req.KeyFile }) {
		return nil
	}
	return errors.New("PC の画面のほかからは、保存済みのサーバーの鍵だけを使えます")
}

func (a *App) dial(req ConnectRequest) (*remote.Server, ConnectResult) {
	if req.Port == 0 {
		req.Port = 22
	}
	keyFile := ""
	if req.Auth == "key" {
		keyFile = req.KeyFile
	}
	cfg := remote.Config{Host: req.Host, Port: req.Port, User: req.User, Password: req.Password, KeyFile: keyFile}
	if req.VPN != "" {
		t, err := a.useTunnel(req.VPN, req.Host)
		if err != nil {
			return nil, ConnectResult{Error: "VPN: " + err.Error()}
		}
		cfg.Dial = t.DialContext
	}
	s, err := remote.Dial(cfg, filepath.Join(configDir(), "known_hosts"), req.Trust)
	if err != nil {
		var he *remote.HostKeyError
		if errors.As(err, &he) {
			return nil, ConnectResult{Error: he.Error(), HostKey: &HostKey{Fingerprint: he.Fingerprint, KeyType: he.KeyType, Mismatch: he.Mismatch}}
		}
		if req.VPN != "" {
			vpn.Logf("VPN を通した SSH で %s@%s:%d へつなげません: %v", req.User, req.Host, req.Port, err)
		}
		return nil, ConnectResult{Error: err.Error()}
	}
	home, err := s.Home()
	if err != nil {
		s.Close()
		return nil, ConnectResult{Error: err.Error()}
	}
	return s, ConnectResult{Home: home}
}

// watch は接続が切れたら "server:closed" を送る。切断や再接続で入れ替えたあとの古い接続では送らない
func (a *App) watch(id string, s *remote.Server) {
	s.Wait(15*time.Second, 10*time.Second)
	s.Close()
	a.mu.Lock()
	c := a.servers[id]
	current := c != nil && c.server == s
	a.mu.Unlock()
	if current {
		a.emit("server:closed", id)
	}
}

// emit は PC の画面とスマホの画面の両方にイベントを送る
func (a *App) emit(name string, args ...any) {
	runtime.EventsEmit(a.ctx, name, args...)
	a.phone.Broadcast(name, args...)
}

// emitOthers は、呼んだ端末を除いた画面にイベントを送る
func (a *App) emitOthers(name string, args ...any) {
	if a.dev != "" {
		runtime.EventsEmit(a.ctx, name, args...)
	}
	a.phone.BroadcastExcept(a.dev, name, args...)
}

// ServerInfo はつないでいるサーバー1台。スマホの画面が開いたときに、PC でつないだサーバーを並べるのに使う
type ServerInfo struct {
	ID   string       `json:"id"`
	Name string       `json:"name"`
	User string       `json:"user"`
	Host string       `json:"host"`
	Home string       `json:"home"`
	Info *remote.Info `json:"info"`
	VPN  string       `json:"vpn"` // 通している VPN の名前
}

func serverInfo(id string, c *conn) ServerInfo {
	home, _ := c.server.Home()
	return ServerInfo{ID: id, Name: c.req.Name, User: c.req.User, Host: c.req.Host, Home: home, Info: c.info, VPN: c.vpn}
}

// Servers はつないでいるサーバーを、つないだ順に返す
func (a *App) Servers() []ServerInfo {
	a.mu.Lock()
	conns := maps.Clone(a.servers)
	a.mu.Unlock()
	out := []ServerInfo{}
	for _, id := range slices.SortedFunc(maps.Keys(conns), func(x, y string) int { return cmp.Compare(idNum(x), idNum(y)) }) {
		out = append(out, serverInfo(id, conns[id]))
	}
	return out
}

// idNum は "s12" のような番号の数の部分
func idNum(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "abcdefghijklmnopqrstuvwxyz"))
	return n
}

// Connect はサーバーにつなぎ、保存済みのサーバーに書く。
// 鍵が未登録なら HostKey を返すので、画面で確かめてから Trust を付けて呼び直す
func (a *App) Connect(req ConnectRequest) ConnectResult {
	if err := a.checkKeyFile(req); err != nil {
		return ConnectResult{Error: err.Error()}
	}
	if req.Port == 0 {
		req.Port = 22
	}
	if req.SavePassword && req.Password == "" {
		req.Password = a.savedPassword(req)
		if req.Password == "" && req.Auth != "key" {
			return ConnectResult{Error: "保存したパスワードがありません。パスワードを入力してください"}
		}
	}
	s, r := a.dial(req)
	if s == nil {
		return r
	}
	c := &conn{req: req, server: s}
	if req.VPN != "" {
		a.holdTunnel(req.VPN)
		if v, err := a.vpns.Get(req.VPN); err == nil {
			c.vpn = v.Name
		}
	}
	a.mu.Lock()
	id := a.newID("s")
	a.servers[id] = c
	a.mu.Unlock()
	go a.watch(id, s)
	a.startMetrics(id, c, s)
	// ほかの端末の画面にもタブを足す。開いた端末は、接続の手順を見せてから自分で足す
	a.emitOthers("server:opened", serverInfo(id, c))
	savedID, err := a.saved.Put(store.Server{Name: req.Name, Host: req.Host, Port: req.Port, User: req.User, Auth: req.Auth, KeyFile: req.KeyFile, VPN: req.VPN, SavePassword: req.SavePassword})
	if err != nil {
		runtime.LogWarningf(a.ctx, "保存済みのサーバーに書けません: %v", err)
	} else {
		pw := ""
		if req.SavePassword {
			pw = req.Password
		}
		if err := a.passwords.Set(savedID, pw); err != nil {
			runtime.LogWarningf(a.ctx, "パスワードを保存できません: %v", err)
		}
	}
	r.ID = id
	return r
}

// savedPassword は、同じホスト・ポート・ユーザー・VPN の保存済みのサーバーに保存したパスワード。無ければ空。
// VPN もそろえるのは、別の VPN の先にある同じアドレスのホストへ送らないため
func (a *App) savedPassword(req ConnectRequest) string {
	list, _ := a.saved.List()
	i := slices.IndexFunc(list, func(s store.Server) bool {
		return s.SavePassword && s.Host == req.Host && s.Port == req.Port && s.User == req.User && s.VPN == req.VPN
	})
	if i < 0 {
		return ""
	}
	pw, err := a.passwords.Get(list[i].ID)
	if err != nil {
		runtime.LogWarningf(a.ctx, "保存したパスワードを読めません: %v", err)
	}
	return pw
}

// Probe は、つないだサーバーの OS と使える機能を調べる
func (a *App) Probe(id string) (remote.Info, error) {
	s, err := a.server(id)
	if err != nil {
		return remote.Info{}, err
	}
	info, err := s.Probe()
	if err == nil {
		a.mu.Lock()
		if c := a.servers[id]; c != nil {
			c.info = &info
		}
		a.mu.Unlock()
	}
	return info, err
}

// Reconnect は、切れたサーバーに同じ設定でつなぎ直す。番号はそのまま使う。
// ほかの端末が先につなぎ直していれば、その接続を使う
func (a *App) Reconnect(id string) ConnectResult {
	a.mu.Lock()
	c := a.servers[id]
	a.mu.Unlock()
	if c == nil {
		return ConnectResult{Error: "サーバーにつながっていません"}
	}
	c.redial.Lock()
	defer c.redial.Unlock()
	if !c.server.Closed() {
		home, _ := c.server.Home()
		return ConnectResult{ID: id, Home: home, Info: c.info, Sudo: c.server.As(a.dev).Sudo()}
	}
	req := c.req
	req.Trust = ""
	s, r := a.dial(req)
	if s == nil {
		return r
	}
	// sudo モードは、切れる前に ON だった端末ごとに、同じパスワードで ON に戻す。パスワードが変わっていたら OFF のまま
	for dev, pw := range c.server.SudoPasswords() {
		ok := s.As(dev).EnableSudo(pw) == nil
		if dev == a.dev {
			r.Sudo = ok
		}
	}
	a.mu.Lock()
	old := c.server
	c.server = s
	a.mu.Unlock()
	old.Close()
	go a.watch(id, s)
	a.startMetrics(id, c, s)
	r.ID = id
	return r
}

// EnableSudo はサーバーの sudo モードを ON にする。パスワードは PC アプリのメモリーにだけ持つ
func (a *App) EnableSudo(id, password string) error {
	s, err := a.server(id)
	if err != nil {
		return err
	}
	return s.EnableSudo(password)
}

// DisableSudo はサーバーの sudo モードを OFF にする
func (a *App) DisableSudo(id string) error {
	s, err := a.server(id)
	if err != nil {
		return err
	}
	s.DisableSudo()
	return nil
}

func (a *App) server(id string) (*remote.Server, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.servers[id]
	if !ok {
		return nil, errors.New("サーバーにつながっていません")
	}
	return c.server.As(a.dev), nil
}

func (a *App) Disconnect(id string) {
	a.mu.Lock()
	c := a.servers[id]
	delete(a.servers, id)
	a.mu.Unlock()
	if c != nil {
		c.server.Close()
		if c.req.VPN != "" {
			a.dropTunnel(c.req.VPN)
		}
		a.emitOthers("server:removed", id)
	}
}

func (a *App) SavedServers() ([]store.Server, error) {
	return a.saved.List()
}

func (a *App) RemoveSavedServer(id string) error {
	if err := a.saved.Remove(id); err != nil {
		return err
	}
	return a.passwords.Set(id, "")
}

func (a *App) ListDir(serverID, dir string) ([]remote.Entry, error) {
	s, err := a.server(serverID)
	if err != nil {
		return nil, err
	}
	return s.ListDir(dir)
}

// OpenShell はシェルを開き、その番号を返す。
// 出力は "shell:out" (番号, base64, 通算の位置)、前面のコマンドが変わったら "shell:fg" (番号, コマンド)、
// 終わったら "shell:exit" (番号, 接続が切れたか) のイベントで送る
func (a *App) OpenShell(serverID string, cols, rows int, cwd string) (string, error) {
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	id := a.newID("t")
	a.mu.Unlock()
	sh, err := s.OpenShell(cols, rows, cwd, remote.ShellEvents{
		// UTF-8 の途中で切れたバイト列も壊さずに渡すため、base64 にする
		Output: func(p []byte, end int64) {
			a.emit("shell:out", id, base64.StdEncoding.EncodeToString(p), end)
		},
		Foreground: func(cmdline string) { a.emit("shell:fg", id, cmdline) },
		Exit: func(lost bool) {
			a.mu.Lock()
			delete(a.shells, id)
			a.mu.Unlock()
			a.emit("shell:exit", id, lost)
		},
	})
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.shells[id] = &openShell{Shell: sh, server: serverID, dev: a.dev}
	a.mu.Unlock()
	return id, nil
}

// ShellInfo は、ほかの端末で開いているシェル1つ。Owner はそのシェルを開いた端末の名前
type ShellInfo struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	Fg    string `json:"fg"`
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
}

// OtherShells は、serverID で、呼んだ端末とは別の端末が開いているシェル。
// PC で開いていたターミナルを、スマホから続けて操作するのに使う
func (a *App) OtherShells(serverID string) []ShellInfo {
	names := map[string]string{"": "PC", agentDev: "AI エージェント"}
	for _, d := range a.phone.Devices() {
		names[d.ID] = d.Name
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []ShellInfo{}
	for _, id := range slices.SortedFunc(maps.Keys(a.shells), func(x, y string) int { return cmp.Compare(idNum(x), idNum(y)) }) {
		sh := a.shells[id]
		if sh.server != serverID || sh.dev == a.dev {
			continue
		}
		cols, rows := sh.Size()
		out = append(out, ShellInfo{ID: id, Owner: names[sh.dev], Fg: sh.Foreground(), Cols: cols, Rows: rows})
	}
	return out
}

type Replay struct {
	Data string `json:"data"` // base64
	End  int64  `json:"end"`
}

// ShellReplay は、残しておいたシェルの出力を返す。ウィンドウへ移したときに、新しい画面に描き直すのに使う。
// fromIdle なら、移したコマンドを打った行から後ろだけを返す
func (a *App) ShellReplay(id string, fromIdle bool) (Replay, error) {
	sh := a.shell(id)
	if sh == nil {
		return Replay{}, errors.New("シェルが終わっています")
	}
	data, end := sh.Replay(fromIdle)
	return Replay{Data: base64.StdEncoding.EncodeToString(data), End: end}, nil
}

// ShellCwd はシェルの作業中のフォルダ。ウィンドウへ移したあと、同じフォルダで新しいシェルを開くのに使う
func (a *App) ShellCwd(id string) (string, error) {
	sh := a.shell(id)
	if sh == nil {
		return "", errors.New("シェルが終わっています")
	}
	return sh.Cwd()
}

// NewEntry は dir の中に空のファイルかフォルダを作る。name が使われていれば番号を足し、作ったパスを返す
func (a *App) NewEntry(serverID, dir, name string, isDir bool) (string, error) {
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	p := path.Join(dir, s.UniqueName(dir, name, false))
	if isDir {
		return p, s.Mkdir(p)
	}
	return p, s.CreateFile(p)
}

// RenameEntry は名前を変え、新しいパスを返す
func (a *App) RenameEntry(serverID, from, name string) (string, error) {
	if name == "" || strings.Contains(name, "/") {
		return "", errors.New("名前に / は使えません")
	}
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	to := path.Join(path.Dir(from), name)
	return to, s.Rename(from, to)
}

// PasteEntry は from を dir の中へ複製するか移す。同じ名前があれば名前を変えて置き、置いたパスを返す
func (a *App) PasteEntry(serverID, from, dir string, move bool) (string, error) {
	if dir == from || strings.HasPrefix(dir, from+"/") {
		return "", errors.New("フォルダをその中へは移せません")
	}
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	if move && path.Dir(from) == dir {
		return from, nil
	}
	to := path.Join(dir, s.UniqueName(dir, path.Base(from), !move))
	if move {
		return to, s.Rename(from, to)
	}
	return to, s.Copy(from, to)
}

func (a *App) TrashEntry(serverID, p string) (remote.TrashItem, error) {
	s, err := a.server(serverID)
	if err != nil {
		return remote.TrashItem{}, err
	}
	it, err := s.Trash(p)
	if err == nil {
		a.emit("trash:changed", serverID)
	}
	return it, err
}

// ゴミ箱に入れる・戻す・消すと、"trash:changed" (serverID) をすべての画面に送る。開いているゴミ箱の窓を読み直すため

// TrashList はゴミ箱の中の一覧
func (a *App) TrashList(serverID string) ([]remote.TrashEntry, error) {
	s, err := a.server(serverID)
	if err != nil {
		return nil, err
	}
	return s.TrashList()
}

// TrashDelete はゴミ箱の中のものを完全に削除する。names が空ならゴミ箱を空にする
func (a *App) TrashDelete(serverID string, names []string) error {
	s, err := a.server(serverID)
	if err != nil {
		return err
	}
	if err := s.TrashDelete(names); err != nil {
		return err
	}
	a.emit("trash:changed", serverID)
	return nil
}

func (a *App) RestoreEntry(serverID string, item remote.TrashItem) (string, error) {
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	p, err := s.Restore(item)
	if err == nil {
		a.emit("trash:changed", serverID)
	}
	return p, err
}

// progress は送った量を "transfer:progress" (key, done, total) のイベントで送る。多すぎないよう 0.1 秒に1回まで
func (a *App) progress(key string) remote.Progress {
	var last time.Time
	return func(done, total int64) {
		if done < total && time.Since(last) < 100*time.Millisecond {
			return
		}
		last = time.Now()
		a.emit("transfer:progress", key, done, total)
	}
}

// PickUploadFiles は、アップロードするファイルを PC から選ぶ窓を出す
func (a *App) PickUploadFiles() ([]string, error) {
	return runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{})
}

type LocalEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// LocalEntries は、ドロップされたり選ばれたりした PC のファイルの名前と大きさを返す
func (a *App) LocalEntries(paths []string) ([]LocalEntry, error) {
	out := make([]LocalEntry, 0, len(paths))
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		size, err := remote.LocalSize(p)
		if err != nil {
			return nil, err
		}
		out = append(out, LocalEntry{Path: p, Name: filepath.Base(p), Dir: fi.IsDir(), Size: size})
	}
	return out, nil
}

// Upload は PC のファイルかフォルダを dir へ送り、置いたパスを返す。keep なら同じ名前を避け、そうでなければ上書きする
func (a *App) Upload(serverID, local, dir string, keep bool, key string) (string, error) {
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	return s.Upload(local, dir, keep, a.progress(key))
}

// Download は保存先を PC で選んでもらい、そこへ書く。フォルダは zip にする。やめたら空を返す
func (a *App) Download(serverID, p, key string) (string, error) {
	s, err := a.server(serverID)
	if err != nil {
		return "", err
	}
	props, err := s.Stat(p)
	if err != nil {
		return "", err
	}
	name := path.Base(p)
	if strings.HasPrefix(props.Mode, "d") {
		name += ".zip"
	}
	local, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{DefaultFilename: name})
	if err != nil || local == "" {
		return "", err
	}
	return local, s.Download(p, local, a.progress(key))
}

func (a *App) Stat(serverID, p string) (remote.Props, error) {
	s, err := a.server(serverID)
	if err != nil {
		return remote.Props{}, err
	}
	return s.Stat(p)
}

// DirUsage はフォルダの中のファイルの大きさの合計と数
func (a *App) DirUsage(serverID, p string) (remote.Usage, error) {
	s, err := a.server(serverID)
	if err != nil {
		return remote.Usage{}, err
	}
	return s.DirUsage(p)
}

// Sessions は screen と tmux のセッションの一覧
func (a *App) Sessions(serverID string) ([]remote.Session, error) {
	s, err := a.server(serverID)
	if err != nil {
		return nil, err
	}
	return s.Sessions()
}

func (a *App) shell(id string) *remote.Shell {
	a.mu.Lock()
	defer a.mu.Unlock()
	if sh := a.shells[id]; sh != nil {
		return sh.Shell
	}
	return nil
}

func (a *App) ShellInput(id, data string) {
	if sh := a.shell(id); sh != nil {
		sh.Write([]byte(data))
	}
}

// ShellResize は PTY の大きさを変え、"shell:size" (番号, 桁数, 行数) を送る。
// ほかの端末で同じシェルを見ている画面は、この大きさに合わせて描く
func (a *App) ShellResize(id string, cols, rows int) {
	if sh := a.shell(id); sh != nil {
		sh.Resize(cols, rows)
		a.emit("shell:size", id, cols, rows)
	}
}

func (a *App) CloseShell(id string) {
	if sh := a.shell(id); sh != nil {
		sh.Close()
	}
}

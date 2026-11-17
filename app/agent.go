package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/asutarisucu/DRAG/app/internal/phone"
	"github.com/asutarisucu/DRAG/app/internal/remote"
)

// AI エージェントの窓口。dragctl (MCP とコマンド) が、この PC で動いている DRAG を呼ぶ。
// 127.0.0.1 の空いているポートで待ち受け、ポートと合言葉を設定フォルダの agent.json に置く。
// 設定フォルダはこの利用者のものなので、同じ利用者のプロセスだけが合言葉を読める

// agentDev は、エージェントを1台の端末として扱うときの名前。sudo モードはこの端末のものになる
const agentDev = "agent"

// agentMethods は、エージェントから呼べるメソッド。PC の画面でできる操作をそろえる。
// 入れないのは、エージェントの頼みへの答えと確かめの切り替え (AnswerAgent, SetAgentAsk)、
// PC に窓を出すもの (PickUploadFiles, Download。代わりに Upload にパスを渡し、DownloadTo を使う)、
// PC の画面のための登録の QR (NewPairing。代わりに AgentPair)、通知領域の言語 (SetLanguage)
var agentMethods = map[string]bool{
	"AgentPair": true, "PhoneState": true, "PhoneDevices": true, "PhoneHistory": true, "RevokePhone": true,
	"SetPhoneLAN": true, "SetPhonePublic": true,
	"Servers": true, "SavedServers": true, "RemoveSavedServer": true, "Connect": true, "Reconnect": true, "Probe": true, "Disconnect": true,
	"EnableSudo": true, "DisableSudo": true, "Sessions": true,
	"Exec": true, "ListDir": true, "Stat": true, "DirUsage": true, "OpenText": true, "WriteText": true, "SaveText": true, "ReadImage": true,
	"NewEntry": true, "RenameEntry": true, "PasteEntry": true, "TrashEntry": true, "TrashList": true, "TrashDelete": true, "RestoreEntry": true,
	"Upload": true, "DownloadTo": true,
	"OpenShell": true, "OtherShells": true, "ShellRead": true, "ShellCwd": true, "ShellInput": true, "ShellResize": true, "CloseShell": true,
	"LogTail": true, "LogFollow": true, "LogStream": true, "LogRead": true, "LogStop": true,
	"ArchiveOpen": true, "ArchiveRead": true, "ArchiveClose": true,
	"History": true, "Processes": true, "Mounts": true, "BigDirs": true, "Network": true,
	"Services": true, "ServiceAction": true, "Docker": true, "DockerAction": true, "DockerVolumeSizes": true, "DockerMounts": true, "DockerStats": true,
	"VPNs": true, "CheckVPN": true, "AddVPN": true, "VPNDetail": true, "UpdateVPN": true, "DeleteVPN": true, "ConnectVPN": true,
	"TailscaleLogin": true, "TailscaleWait": true, "CloudflareLogin": true,
}

// agentInfo は agent.json の中身。dragctl はこれを読んでつなぐ
type agentInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func agentInfoPath() string { return filepath.Join(configDir(), "agent.json") }

// startAgent はエージェントの窓口を開く
func (a *App) startAgent() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		runtime.LogWarningf(a.ctx, "エージェントの窓口を開けません: %v", err)
		return
	}
	info := agentInfo{Port: ln.Addr().(*net.TCPAddr).Port, Token: rand.Text(), PID: os.Getpid()}
	b, _ := json.Marshal(info)
	if err := os.MkdirAll(configDir(), 0o700); err == nil {
		err = os.WriteFile(agentInfoPath(), b, 0o600)
	}
	if err != nil {
		ln.Close()
		runtime.LogWarningf(a.ctx, "agent.json を書けません: %v", err)
		return
	}
	a.agent = &http.Server{Handler: a.agentHandler(info.Token), ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go a.agent.Serve(ln)
}

func (a *App) stopAgent() {
	if a.agent == nil {
		return
	}
	a.agent.Close()
	os.Remove(agentInfoPath())
}

// helloProof は、GET /hello で DRAG が合言葉を知っていることを示す値。dragctl の helloProof と同じ。
// 合言葉そのものは送らない
func helloProof(token, nonce string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("DRAG agent " + nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// agentHandler は POST /call で {"m": メソッド, "a": [引数]} を受け、{"r": 戻り値} か {"e": エラー} を返す。
// GET /hello は X-Drag-Nonce の値への helloProof を X-Drag-Proof で返す。dragctl は合言葉やパスワードを送る前に、
// 同じ接続でこれを確かめる。DRAG が終わったあとに同じポートを取ったほかのプロセスへ送らないため
func (a *App) agentHandler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) {
		nonce := r.Header.Get("X-Drag-Nonce")
		if len(nonce) < 16 || len(nonce) > 128 {
			http.Error(w, "bad nonce", http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Drag-Proof", helloProof(token, nonce))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /call", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			M string            `json:"m"`
			A []json.RawMessage `json:"a"`
		}
		// ファイルの書き込みで中身ごと届くので、上限は大きめにする
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.agentCall(req.M, req.A)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			json.NewEncoder(w).Encode(map[string]string{"e": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"r": res})
	})
	return mux
}

// agentCall は、エージェントからの呼び出しを、エージェントの端末の App のメソッドに渡す。
// スマホからの操作と同じものと、エージェントだけの操作 (agentNote) を、スマホの履歴に残す
func (a *App) agentCall(method string, raw []json.RawMessage) (any, error) {
	if !agentMethods[method] {
		return nil, fmt.Errorf("エージェントからは使えません: %s", method)
	}
	// シェルに打った行は、シェルに送る前に組み立てて確かめる
	lines := a.audit(phone.Device{ID: agentDev}, method, raw)
	res, err := invoke(&App{core: a.core, dev: agentDev}, method, raw)
	if err != nil {
		return nil, err
	}
	if r, ok := res.(ConnectResult); ok && r.Error != "" {
		return res, nil
	}
	// WireGuard と OpenVPN の設定には秘密鍵が入っているので、エージェントには渡さない。UpdateVPN は空なら今のままにする
	if in, ok := res.(VPNInput); ok {
		in.Config = ""
		res = in
	}
	if what := agentNote(method, raw); what != "" {
		lines = append(lines, what)
	}
	if a.phone != nil {
		for _, l := range lines {
			a.phone.Note("agent", "", l)
		}
	}
	return res, nil
}

// agentNote は、履歴に残すエージェントだけの操作の文。残さないものは空。スマホの登録 URL は AgentPair が自分で残す
func agentNote(method string, raw []json.RawMessage) string {
	arg := func(i int) string {
		var v any
		if i >= len(raw) || json.Unmarshal(raw[i], &v) != nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	onOff := map[string]string{"true": "ON", "false": "OFF"}
	switch method {
	case "RevokePhone":
		return "スマホを無効にする " + arg(0)
	case "SetPhoneLAN":
		return "LAN 内の待ち受けを " + onOff[arg(0)]
	case "SetPhonePublic":
		return "直接公開を " + onOff[arg(0)]
	case "Exec":
		return "コマンド " + arg(1)
	case "WriteText":
		return "保存 " + arg(1)
	case "Upload":
		return fmt.Sprintf("アップロード %s → %s", arg(1), arg(2))
	case "DownloadTo":
		return fmt.Sprintf("ダウンロード %s → %s", arg(1), arg(2))
	case "RemoveSavedServer":
		return "保存済みのサーバーを削除 " + arg(0)
	case "UpdateVPN":
		return "VPN を編集 " + arg(0)
	case "DeleteVPN":
		return "VPN を削除 " + arg(0)
	}
	return ""
}

// agentAsks は、エージェントの頼みのうち、PC の画面で利用者の答えを待っているもの
type agentAsks struct {
	mu   sync.Mutex
	next int
	m    map[string]chan bool
}

// askLimit は、エージェントの頼みに PC の画面で答えるのを待つ時間
const askLimit = 2 * time.Minute

// askPC は、エージェントの頼みを PC の画面に出し、利用者が許すまで待つ。kind は "pair" (登録 URL)、"public" か "lan" (待ち受けを ON)。
// エージェントが読んだファイルやコマンドの出力に仕込まれた指示で、利用者の知らないうちにスマホを登録させないため。
// 設定の AgentAsk が OFF なら聞かずに通す
func (a *App) askPC(kind, route string) error {
	if !loadPhoneSettings().AgentAsk {
		return nil
	}
	a.asks.mu.Lock()
	a.asks.next++
	id := "q" + strconv.Itoa(a.asks.next)
	ch := make(chan bool, 1)
	a.asks.m[id] = ch
	a.asks.mu.Unlock()
	defer func() {
		a.asks.mu.Lock()
		delete(a.asks.m, id)
		a.asks.mu.Unlock()
		runtime.EventsEmit(a.ctx, "agent:asked", id)
	}()
	a.showWindow()
	runtime.EventsEmit(a.ctx, "agent:ask", id, kind, route)
	select {
	case ok := <-ch:
		if !ok {
			return errors.New("PC の画面で断られました")
		}
		return nil
	case <-time.After(askLimit):
		return errors.New("PC の画面で 2 分のあいだに許されませんでした")
	}
}

// AnswerAgent は、エージェントの頼みに PC の画面で答える。スマホとエージェントからは呼べない
func (a *App) AnswerAgent(id string, ok bool) {
	a.asks.mu.Lock()
	ch := a.asks.m[id]
	a.asks.mu.Unlock()
	if ch != nil {
		select {
		case ch <- ok:
		default:
		}
	}
}

// AgentPairing は、エージェントに渡すスマホの登録 URL
type AgentPairing struct {
	URL     string `json:"url"`
	Expires int64  `json:"expires"` // Unix ミリ秒
	Route   string `json:"route"`
}

// AgentPair は、AI エージェントにスマホの登録 URL を出す。route は "public" (直接公開) か "lan"。
// PC の画面で利用者が許したときだけ出す。出したことはスマホの履歴に残し、PC の画面にも知らせる
func (a *App) AgentPair(route string) (AgentPairing, error) {
	if route != phone.RouteLAN && route != phone.RoutePublic {
		return AgentPairing{}, errors.New(`route は "public" か "lan" です`)
	}
	pairErr := func(err error) error {
		if route == phone.RoutePublic {
			return fmt.Errorf("直接公開の登録 URL を出せません。直接公開を ON にしてください: %w", err)
		}
		return err
	}
	// 出せないときは、PC の画面に聞く前に返す
	if st := a.phone.Status(route); !st.Running || st.URL == "" {
		return AgentPairing{}, pairErr(errors.New("スマホの待ち受けが止まっているか、まだ証明書を取っています"))
	}
	if err := a.askPC("pair", route); err != nil {
		return AgentPairing{}, err
	}
	u, exp, err := a.phone.NewPairURL(route)
	if err != nil {
		return AgentPairing{}, pairErr(err)
	}
	a.phone.Note("agent", route, "スマホの登録 URL を発行")
	a.emit("agent:pair", route)
	return AgentPairing{URL: u, Expires: exp.UnixMilli(), Route: route}, nil
}

// Exec は、サーバーで端末を使わずにコマンドを1つ実行する。timeoutSec は 1〜600 秒で、0 なら 60 秒
func (a *App) Exec(serverID, command string, timeoutSec int) (remote.ExecResult, error) {
	s, err := a.server(serverID)
	if err != nil {
		return remote.ExecResult{}, err
	}
	if timeoutSec <= 0 {
		timeoutSec = 60
	}
	return s.Exec(command, time.Duration(min(timeoutSec, 600))*time.Second)
}

// WriteText はテキストのファイルを書く。無ければ作り、あれば中身を置き換える
func (a *App) WriteText(serverID, p, text string) error {
	s, err := a.server(serverID)
	if err != nil {
		return err
	}
	_, err = s.WriteText(p, text, 0, true)
	return err
}

// DownloadTo は、サーバーのファイルを PC の local へ書く。フォルダなら zip にする。
// PC の画面の Download は保存先を聞く窓を出すので、エージェントはこちらでパスを渡す
func (a *App) DownloadTo(serverID, p, local string) error {
	if !filepath.IsAbs(local) {
		return errors.New("保存先は PC の絶対パスで指定してください")
	}
	s, err := a.server(serverID)
	if err != nil {
		return err
	}
	return s.Download(p, local, func(int64, int64) {})
}

// AgentText は、エージェントが読みに来るシェルとログの出力。エージェントはイベントを受けられないので、
// 通算の位置 (End) を渡し、次はそこから後ろを読みに来てもらう
type AgentText struct {
	Text  string `json:"text"`
	End   int64  `json:"end"`             // 次に読むときの from
	Lost  bool   `json:"lost,omitempty"`  // from より後ろの頭の部分が、残しておく量を超えて消えた
	Fg    string `json:"fg,omitempty"`    // シェルの前面のコマンド。シェル自身なら空
	Ended bool   `json:"ended,omitempty"` // ログの追従が止まった
	Error string `json:"error,omitempty"` // 止まった理由
}

// after は、通算の位置 end で終わる buf のうち、from より後ろを返す。lost は、その頭が buf に残っていないとき
func after(buf []byte, end, from int64) ([]byte, bool) {
	if from < 0 || from >= end {
		return nil, false
	}
	if n := end - from; n <= int64(len(buf)) {
		return buf[len(buf)-int(n):], false
	}
	return buf, true
}

// ShellRead は、シェルの出力のうち、通算の位置 from より後ろを、色などのエスケープの並びを除いた文字で返す。
// from が負なら、出力は返さずに位置だけを返す
func (a *App) ShellRead(id string, from int64) (AgentText, error) {
	sh := a.shell(id)
	if sh == nil {
		return AgentText{}, errors.New("シェルが終わっています")
	}
	data, end := sh.Replay(false)
	b, lost := after(data, end, from)
	return AgentText{Text: plainText(b), End: end, Lost: lost, Fg: sh.Foreground()}, nil
}

var escSeq = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[PX^_][^\x1b]*\x1b\\|[ -/]*[0-~])`)

// plainText は端末の出力から、エスケープの並びと制御文字を除く。
// 行の途中の \r は、そのあとの文字で行を書き直したものとして、最後の \r より後ろを残す
func plainText(b []byte) string {
	s := escSeq.ReplaceAllString(strings.ToValidUTF8(string(b), "?"), "")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		if j := strings.LastIndexByte(l, '\r'); j >= 0 {
			l = l[j+1:]
		}
		lines[i] = strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\t' || r == 0x7f {
				return -1
			}
			return r
		}, l)
	}
	return strings.Join(lines, "\n")
}

// agentLogLimit は、エージェントが始めたログの追従ごとに残しておく出力の量
const agentLogLimit = 256 * 1024

// agentLog は、エージェントが始めたログの追従の出力。LogRead で読みに来るまで残す
type agentLog struct {
	mu    sync.Mutex
	buf   []byte
	total int64
	ended bool
	err   string
}

func (l *agentLog) write(b []byte) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, b...)
	if over := len(l.buf) - agentLogLimit; over > 0 {
		l.buf = append(l.buf[:0:0], l.buf[over:]...)
	}
	l.total += int64(len(b))
}

func (l *agentLog) end(msg string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.ended, l.err = true, msg
	l.mu.Unlock()
}

// LogRead は、エージェントが LogFollow か LogStream で始めたログのうち、通算の位置 from より後ろを返す。
// 止まったあとも、LogStop を呼ぶまでは読める
func (a *App) LogRead(id string, from int64) (AgentText, error) {
	fs := a.files()
	fs.mu.Lock()
	l := fs.logs[id]
	fs.mu.Unlock()
	if l == nil {
		return AgentText{}, errors.New("このログの追従はありません")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b, lost := after(l.buf, l.total, from)
	return AgentText{Text: strings.ToValidUTF8(string(b), "?"), End: l.total, Lost: lost, Ended: l.ended, Error: l.err}, nil
}

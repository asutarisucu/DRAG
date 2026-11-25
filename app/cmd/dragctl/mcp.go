package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCP のサーバー。道具の使い方は modelcontextprotocol/go-sdk@v1.8.0 mcp/server.go の AddTool に合わせる。
// 引数の型の jsonschema タグが説明になり、omitempty の付いたものは省ける (google/jsonschema-go@v0.4.3)

const instructions = `DRAG は、SSH の先のサーバーを GUI で扱う PC アプリ。この道具で、PC で動いている DRAG を操作する。PC の画面でできる操作は、ここからもできる。
DRAG の操作を頼まれたら、DRAG の画面をスクリーンショットやマウス・キーボードの操作 (computer use など) で動かさず、この道具を使う。
この道具が遅延読み込みになっているときは、使う前に ToolSearch で "drag" を検索し、道具をまとめて読み込む。1つずつ読み込まない。
スマホを外から使うときは、直接公開 (route=public) の登録 URL を出して利用者に渡す。LAN の URL は家の中でしか開けない。
登録 URL は5分で切れ、1回しか使えない。開いた人が誰でも登録できるので、利用者本人にだけ渡す。
登録 URL を出すときと、待ち受けを ON にするときは、PC の画面で利用者が許すまで (最大2分) 待つ。利用者が DRAG の設定でこの確かめを省いていれば待たない。
サーバーは drag_servers の ID (s1 など) か名前で指す。
対話するコマンド (vim, top, パスワードの問い合わせなど) は drag_shell_open で開いたシェルで扱う。1回で終わるコマンドは drag_exec のほうが速い。
シェルとログの出力は、返ってきた end を次の from に渡して続きを読む。
ファイルの削除はゴミ箱へ移す (drag_trash)。ゴミ箱からの完全な削除は戻せない`

type noArgs struct{}

type routeArgs struct {
	Route string `json:"route,omitempty" jsonschema:"public (直接公開。出先のスマホから開ける) か lan (家の中だけ)。省くと public"`
}

type listenArgs struct {
	Route string `json:"route" jsonschema:"public (直接公開) か lan (LAN 内)"`
	On    bool   `json:"on" jsonschema:"true で待ち受ける"`
	Port  int    `json:"port,omitempty" jsonschema:"public のときのポート。省くといまの設定のまま"`
}

type idArgs struct {
	ID string `json:"id" jsonschema:"drag_phone_devices の端末の ID"`
}

type historyArgs struct {
	Limit int `json:"limit,omitempty" jsonschema:"新しいものから何件返すか。省くと 50"`
}

type connectArgs struct {
	Name     string `json:"name" jsonschema:"保存済みのサーバーの名前かホスト。新しいサーバーなら、保存するときの名前"`
	Password string `json:"password,omitempty" jsonschema:"パスワードでつなぐサーバーのパスワード。DRAG にパスワードを保存してあるサーバー (drag_servers の savePassword) では省ける"`
	Trust    string `json:"trust,omitempty" jsonschema:"初めてのサーバーのとき、利用者が確かめた鍵の指紋 (SHA256:...)"`
	Host     string `json:"host,omitempty" jsonschema:"新しいサーバーのホスト。保存済みに name が無いときだけ使う"`
	Port     int    `json:"port,omitempty" jsonschema:"新しいサーバーの SSH のポート。省くと 22"`
	User     string `json:"user,omitempty" jsonschema:"新しいサーバーのユーザー"`
	Auth     string `json:"auth,omitempty" jsonschema:"新しいサーバーの認証。pass (パスワード) か key (鍵)。省くと pass。key は、保存済みのサーバーで使っている鍵のファイルだけを使える"`
	KeyFile  string `json:"key_file,omitempty" jsonschema:"auth が key のときの、PC の鍵のファイルの絶対パス"`
	VPN      string `json:"vpn,omitempty" jsonschema:"新しいサーバーへの接続を通す VPN の ID (drag_vpns)"`
}

type savedArgs struct {
	Name string `json:"name" jsonschema:"保存済みのサーバーの名前かホスト"`
}

type serverArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
}

type sudoArgs struct {
	Server   string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	On       bool   `json:"on" jsonschema:"true で sudo モードを ON にする"`
	Password string `json:"password,omitempty" jsonschema:"ON にするときの sudo のパスワード"`
}

type execArgs struct {
	Server     string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Command    string `json:"command" jsonschema:"/bin/sh で実行するコマンド。端末は無く、標準入力は空"`
	TimeoutSec int    `json:"timeout_sec,omitempty" jsonschema:"時間切れまでの秒数 (1〜600)。省くと 60"`
}

type pathArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Path   string `json:"path" jsonschema:"サーバーの上の絶対パス"`
}

type writeArgs struct {
	Server  string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Path    string `json:"path" jsonschema:"サーバーの上の絶対パス"`
	Content string `json:"content" jsonschema:"書く中身。ファイルはこの中身に置き換わる"`
	ModTime int64  `json:"mod_time,omitempty" jsonschema:"drag_read_file で読んだときの modTime。渡すと、読んだあとにほかで変わっていたら書かずにエラーを返す。省くと確かめずに書く"`
}

type newArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Dir    string `json:"dir" jsonschema:"作る先のフォルダの絶対パス"`
	Name   string `json:"name" jsonschema:"作るファイルかフォルダの名前。使われていれば番号を足す"`
	Folder bool   `json:"folder,omitempty" jsonschema:"true でフォルダを作る。省くと空のファイル"`
}

type renameArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Path   string `json:"path" jsonschema:"名前を変えるファイルかフォルダの絶対パス"`
	Name   string `json:"name" jsonschema:"新しい名前。/ は使えない"`
}

type pasteArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	From   string `json:"from" jsonschema:"複製か移動するファイルかフォルダの絶対パス"`
	Dir    string `json:"dir" jsonschema:"置く先のフォルダの絶対パス。同じ名前があれば名前を変えて置く"`
	Move   bool   `json:"move,omitempty" jsonschema:"true で移動する。省くと複製"`
}

type restoreArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Name   string `json:"name" jsonschema:"drag_trash_list のゴミ箱の中での名前 (name)"`
	From   string `json:"from" jsonschema:"drag_trash_list の元のパス (from)"`
}

type trashDeleteArgs struct {
	Server string   `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Names  []string `json:"names,omitempty" jsonschema:"完全に削除する、ゴミ箱の中での名前"`
	All    bool     `json:"all,omitempty" jsonschema:"true でゴミ箱を空にする。names を省くときに要る"`
}

type uploadArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Local  string `json:"local" jsonschema:"送る PC のファイルかフォルダの絶対パス"`
	Dir    string `json:"dir" jsonschema:"置く先のサーバーのフォルダの絶対パス"`
	Keep   bool   `json:"keep,omitempty" jsonschema:"true なら同じ名前を避けて番号を足す。省くと上書きし、フォルダは中身を混ぜる"`
}

type downloadArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Path   string `json:"path" jsonschema:"サーバーのファイルかフォルダの絶対パス"`
	Local  string `json:"local" jsonschema:"書く先の PC のファイルの絶対パス。フォルダは zip にして書く"`
}

type shellOpenArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Cwd    string `json:"cwd,omitempty" jsonschema:"始めるフォルダの絶対パス。省くとホーム"`
	Cols   int    `json:"cols,omitempty" jsonschema:"端末の桁数。省くと 120"`
	Rows   int    `json:"rows,omitempty" jsonschema:"端末の行数。省くと 40"`
}

type shellArgs struct {
	Shell string `json:"shell" jsonschema:"シェルの ID (t1 など)"`
}

type shellSendArgs struct {
	Shell  string `json:"shell" jsonschema:"シェルの ID (t1 など)"`
	Input  string `json:"input" jsonschema:"送るキー。Enter は \\r、Ctrl+C は \\u0003、Ctrl+D は \\u0004、Esc は \\u001b"`
	WaitMs int    `json:"wait_ms,omitempty" jsonschema:"待つ上限のミリ秒 (最大 60000)。省くと 2000。打ったコマンドが終わってシェルに戻り、出力が止まったら上限より前に返す。vim や top のように終わらないものは上限まで待つ"`
}

type textReadArgs struct {
	ID     string `json:"id" jsonschema:"シェル (t1 など) かログの追従 (l1 など) の ID"`
	From   int64  `json:"from,omitempty" jsonschema:"前に返ってきた end。省くと残っている出力の頭から"`
	WaitMs int    `json:"wait_ms,omitempty" jsonschema:"新しい出力が無いとき、来るまで待つ上限のミリ秒 (最大 60000)。省くと待たない"`
}

type shellResizeArgs struct {
	Shell string `json:"shell" jsonschema:"シェルの ID (t1 など)"`
	Cols  int    `json:"cols" jsonschema:"桁数"`
	Rows  int    `json:"rows" jsonschema:"行数"`
}

type logTailArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Path   string `json:"path" jsonschema:"ログのファイルの絶対パス"`
	End    int64  `json:"end,omitempty" jsonschema:"この位置 (バイト) より前を読む。前に返ってきた start を渡すと、さらに前を読む。省くとファイルの末尾から"`
	Size   int64  `json:"size,omitempty" jsonschema:"読む量のバイト数 (最大 1048576)。省くと 65536"`
}

type logFollowArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Kind   string `json:"kind" jsonschema:"file (ファイルの追記)、journal (systemd のサービスのログ)、docker (コンテナのログ)"`
	Target string `json:"target" jsonschema:"file ならファイルの絶対パス、journal ならサービスの名前、docker ならコンテナの名前か ID"`
	From   int64  `json:"from,omitempty" jsonschema:"file のとき、追従を始める位置 (バイト)。省くとファイルの末尾から"`
}

type logArgs struct {
	Log string `json:"log" jsonschema:"ログの追従の ID (l1 など)"`
}

type archiveReadArgs struct {
	Archive string `json:"archive" jsonschema:"drag_archive_open の ID (a1 など)"`
	Entry   string `json:"entry" jsonschema:"中のファイルのパス (drag_archive_open の一覧のもの)"`
}

type archiveArgs struct {
	Archive string `json:"archive" jsonschema:"drag_archive_open の ID (a1 など)"`
}

type historySpanArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Span   string `json:"span,omitempty" jsonschema:"minute (1分ごとの 24 時間分) か hour (1時間ごとの 30 日分)。省くと minute"`
}

type bigDirsArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Dir    string `json:"dir,omitempty" jsonschema:"中の大きいフォルダを調べるフォルダの絶対パス。省くとディスクのファイルシステムごとに最上位から数える"`
}

type serviceActionArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Name   string `json:"name" jsonschema:"サービスの名前 (nginx.service など)"`
	Verb   string `json:"verb" jsonschema:"start、stop、restart のどれか。root の持ち物のサービスは sudo モードが要る"`
}

type dockerActionArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Verb   string `json:"verb" jsonschema:"コンテナは start・stop・restart・rm、イメージは rmi・pull、ボリュームは volume-rm"`
	Target string `json:"target" jsonschema:"操作するコンテナ・イメージ・ボリュームの名前か ID"`
}

type dockerNameArgs struct {
	Server string `json:"server" jsonschema:"サーバーの ID (s1 など) か名前"`
	Name   string `json:"name" jsonschema:"コンテナの名前か ID"`
}

// vpnInput は DRAG の VPNInput と同じ形
type vpnInput struct {
	Name     string `json:"name,omitempty" jsonschema:"表示する名前。省くとつなぎ先のホスト名"`
	Type     string `json:"type" jsonschema:"wg (WireGuard)、ovpn (OpenVPN)、ikev2、sstp、ac (AnyConnect 互換)、l2tp (L2TP/IPsec)、ts (Tailscale)、cf (Cloudflare One)"`
	Config   string `json:"config,omitempty" jsonschema:"wg は .conf、ovpn は .ovpn の中身。ts は drag_tailscale_login、cf は drag_cloudflare_login の ID。編集のときは省くと今のまま"`
	Server   string `json:"server,omitempty" jsonschema:"ikev2・sstp・ac・l2tp のつなぎ先"`
	CA       string `json:"ca,omitempty" jsonschema:"サーバーの証明書を確かめる CA (PEM)"`
	Group    string `json:"group,omitempty" jsonschema:"ac のグループ"`
	PSK      string `json:"psk,omitempty" jsonschema:"l2tp の事前共有キー。編集のときは省くと今のまま"`
	User     string `json:"user,omitempty" jsonschema:"ユーザー名"`
	Password string `json:"password,omitempty" jsonschema:"パスワード。編集のときは省くと今のまま"`
}

func (v vpnInput) args() map[string]string {
	return map[string]string{"name": v.Name, "type": v.Type, "config": v.Config, "server": v.Server, "ca": v.CA,
		"group": v.Group, "psk": v.PSK, "user": v.User, "password": v.Password}
}

type vpnIDArgs struct {
	ID string `json:"id" jsonschema:"drag_vpns の VPN の ID"`
}

type vpnUpdateArgs struct {
	ID string `json:"id" jsonschema:"drag_vpns の VPN の ID。この VPN でつないでいるサーバーがあると編集できない"`
	vpnInput
}

type vpnConnectArgs struct {
	ID   string `json:"id" jsonschema:"drag_vpns の VPN の ID"`
	Host string `json:"host" jsonschema:"この VPN を通してつなぐサーバーのホスト。張れたかを確かめるのに使う"`
}

type loginArgs struct {
	ID string `json:"id" jsonschema:"drag_tailscale_login の ID"`
}

type teamArgs struct {
	Team string `json:"team" jsonschema:"Cloudflare One の組織の名前 (<team>.cloudflareaccess.com の <team>)"`
}

// agentText は DRAG の AgentText と同じ形
type agentText struct {
	Text  string `json:"text"`
	End   int64  `json:"end"`
	Lost  bool   `json:"lost,omitempty"`
	Fg    string `json:"fg,omitempty"`
	Ended bool   `json:"ended,omitempty"`
	Error string `json:"error,omitempty"`
}

// waitText は read を from から呼び、新しい出力が来てから 0.5 秒止まるか、ログの追従が止まるか、wait が過ぎるまで待つ。
// シェルで前面にコマンドがいるあいだ (fg) は、出力が止まってもシェルに戻るまで待つ
func waitText(read func(from int64) (agentText, error), from int64, wait time.Duration) (agentText, error) {
	deadline := time.Now().Add(min(wait, time.Minute))
	var last int64 = -1
	var quiet time.Time
	for {
		t, err := read(from)
		if err != nil || t.Ended || !time.Now().Before(deadline) {
			return t, err
		}
		if t.End > from {
			if t.End != last {
				last, quiet = t.End, time.Now()
			} else if t.Fg == "" && time.Since(quiet) >= 500*time.Millisecond {
				return t, nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// tool は、引数を受けて DRAG を呼ぶ道具を1つ足す。
// 結果は JSON の文字で返し、structuredContent は付けない。配列や文字の structuredContent を読めない古いクライアントがあるため
func tool[In any](s *mcp.Server, name, desc string, run func(In) (any, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc}, func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := run(in)
		if err != nil {
			return nil, nil, err
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
	})
}

func newMCPServer(c *client, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "drag", Title: "DRAG", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	// 戻り値の無いメソッドは "ok" を返す
	call := func(method string, args ...any) (any, error) {
		var out any
		if err := c.call(&out, method, args...); err != nil {
			return nil, err
		}
		if out == nil {
			return "ok", nil
		}
		return out, nil
	}
	withServer := func(ref string, f func(id string) (any, error)) (any, error) {
		id, err := c.server(ref)
		if err != nil {
			return nil, err
		}
		return f(id)
	}
	// on は、サーバーを指す道具で、ID に直したサーバーを先頭の引数にしてメソッドを呼ぶ
	on := func(ref, method string, args ...any) (any, error) {
		return withServer(ref, func(id string) (any, error) { return call(method, append([]any{id}, args...)...) })
	}
	readText := func(method, id string) func(int64) (agentText, error) {
		return func(from int64) (agentText, error) {
			var t agentText
			return t, c.call(&t, method, id, from)
		}
	}

	// スマホ
	tool(s, "drag_status", "スマホの待ち受け (LAN 内と直接公開の URL・証明書) と、DRAG がつないでいるサーバーを返す",
		func(noArgs) (any, error) { return c.status() })
	tool(s, "drag_phone_pair_url", "スマホの登録 URL を出す。DRAG の設定で省いていなければ、PC の画面で利用者が許してから出す。5分で切れ、1回しか使えない。出したことは DRAG の履歴に残り、PC にも知らせが出る",
		func(a routeArgs) (any, error) {
			if a.Route == "" {
				a.Route = "public"
			}
			return call("AgentPair", a.Route)
		})
	tool(s, "drag_phone_listen", "スマホの待ち受けを切り替える。ON にするときは、DRAG の設定で省いていなければ、PC の画面で利用者が許してから切り替える。直接公開を ON にすると、Let's Encrypt で証明書を取ってから使えるようになる",
		func(a listenArgs) (any, error) { return c.listen(a.Route, a.On, a.Port) })
	tool(s, "drag_phone_devices", "登録済みのスマホの一覧",
		func(noArgs) (any, error) { return call("PhoneDevices") })
	tool(s, "drag_phone_revoke", "登録済みのスマホを無効にする。そのスマホの画面は切れる",
		func(a idArgs) (any, error) { return call("RevokePhone", a.ID) })
	tool(s, "drag_phone_history", "スマホの登録・ログイン・操作と、AI エージェントの操作の履歴を、新しい順に返す",
		func(a historyArgs) (any, error) {
			var list []any
			if err := c.call(&list, "PhoneHistory"); err != nil {
				return nil, err
			}
			if a.Limit <= 0 {
				a.Limit = 50
			}
			return list[:min(a.Limit, len(list))], nil
		})

	// 接続
	tool(s, "drag_servers", "DRAG がつないでいるサーバーと、保存済みのサーバー",
		func(noArgs) (any, error) {
			connected, err := call("Servers")
			if err != nil {
				return nil, err
			}
			saved, err := call("SavedServers")
			return map[string]any{"connected": connected, "saved": saved}, err
		})
	tool(s, "drag_connect", "サーバーにつなぐ。保存済みに name が無く host と user を渡したときは、新しくつないで DRAG に保存する。つないだサーバーは PC の DRAG の画面にもタブで出る",
		func(a connectArgs) (any, error) {
			return c.connect(a.Name, a.Password, a.Trust,
				&savedServer{Host: a.Host, Port: a.Port, User: a.User, Auth: a.Auth, KeyFile: a.KeyFile, VPN: a.VPN})
		})
	tool(s, "drag_reconnect", "切れたサーバーに同じ設定でつなぎ直す。ID はそのまま",
		func(a serverArgs) (any, error) {
			return withServer(a.Server, func(id string) (any, error) {
				var r struct {
					ID    string `json:"id"`
					Home  string `json:"home"`
					Sudo  bool   `json:"sudo"`
					Error string `json:"error"`
				}
				if err := c.call(&r, "Reconnect", id); err != nil {
					return nil, err
				}
				if r.Error != "" {
					return nil, errors.New(r.Error)
				}
				return r, nil
			})
		})
	tool(s, "drag_disconnect", "サーバーとの接続を切る。PC の DRAG の画面のタブも閉じる",
		func(a serverArgs) (any, error) { return on(a.Server, "Disconnect") })
	tool(s, "drag_forget_server", "保存済みのサーバーを DRAG から消す。つないでいる接続は切らない",
		func(a savedArgs) (any, error) {
			hit, err := c.saved(a.Name)
			if err != nil {
				return nil, err
			}
			if hit == nil {
				return nil, errors.New("保存済みのサーバーに " + a.Name + " がありません")
			}
			return call("RemoveSavedServer", hit.ID)
		})
	tool(s, "drag_probe", "サーバーの OS と、DRAG で使える機能 (systemd, docker など) を調べ直す",
		func(a serverArgs) (any, error) { return on(a.Server, "Probe") })
	tool(s, "drag_sudo", "そのサーバーでの AI エージェントの sudo モードを切り替える。ON の間はコマンドとファイルの操作を sudo で行う",
		func(a sudoArgs) (any, error) {
			if a.On {
				return on(a.Server, "EnableSudo", a.Password)
			}
			return on(a.Server, "DisableSudo")
		})
	tool(s, "drag_exec", "サーバーでコマンドを1つ実行し、標準出力・標準エラー・終了コードを返す。対話するコマンドは drag_shell_open で開いたシェルで使う",
		func(a execArgs) (any, error) { return on(a.Server, "Exec", a.Command, a.TimeoutSec) })

	// ファイル
	tool(s, "drag_list_dir", "サーバーのフォルダの中を返す",
		func(a pathArgs) (any, error) { return on(a.Server, "ListDir", a.Path) })
	tool(s, "drag_stat", "サーバーのファイルかフォルダのプロパティ (大きさ・権限・持ち主・更新時刻など)",
		func(a pathArgs) (any, error) { return on(a.Server, "Stat", a.Path) })
	tool(s, "drag_dir_usage", "サーバーのフォルダの中のファイルの大きさの合計と数",
		func(a pathArgs) (any, error) { return on(a.Server, "DirUsage", a.Path) })
	tool(s, "drag_read_file", "サーバーのテキストのファイルを読む。4 MiB まで。modTime は drag_write_file に渡すと、ほかでの書き換えとぶつからないか確かめられる",
		func(a pathArgs) (any, error) { return on(a.Server, "OpenText", a.Path) })
	tool(s, "drag_write_file", "サーバーのテキストのファイルを書く。無ければ作り、あれば中身を置き換える",
		func(a writeArgs) (any, error) {
			if a.ModTime != 0 {
				return on(a.Server, "SaveText", a.Path, a.Content, a.ModTime, false)
			}
			return on(a.Server, "WriteText", a.Path, a.Content)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "drag_read_image", Description: "サーバーの画像のファイルを読み、画像として返す。20 MiB まで"},
		func(_ context.Context, _ *mcp.CallToolRequest, a pathArgs) (*mcp.CallToolResult, any, error) {
			id, err := c.server(a.Server)
			if err != nil {
				return nil, nil, err
			}
			var b64 string
			if err := c.call(&b64, "ReadImage", id, a.Path); err != nil {
				return nil, nil, err
			}
			b, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, nil, err
			}
			// 中身で分からなければ拡張子で決める。SVG は中身からは text/xml になる
			mt := http.DetectContentType(b)
			if !strings.HasPrefix(mt, "image/") {
				mt = mime.TypeByExtension(path.Ext(a.Path))
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: b, MIMEType: mt}}}, nil, nil
		})
	tool(s, "drag_new", "サーバーに空のファイルかフォルダを作り、作ったパスを返す",
		func(a newArgs) (any, error) { return on(a.Server, "NewEntry", a.Dir, a.Name, a.Folder) })
	tool(s, "drag_rename", "サーバーのファイルかフォルダの名前を変え、新しいパスを返す",
		func(a renameArgs) (any, error) { return on(a.Server, "RenameEntry", a.Path, a.Name) })
	tool(s, "drag_paste", "サーバーのファイルかフォルダを、別のフォルダへ複製するか移し、置いたパスを返す",
		func(a pasteArgs) (any, error) { return on(a.Server, "PasteEntry", a.From, a.Dir, a.Move) })
	tool(s, "drag_trash", "サーバーのファイルかフォルダをゴミ箱 (~/.local/share/Trash) へ移す。drag_trash_restore で戻せる",
		func(a pathArgs) (any, error) { return on(a.Server, "TrashEntry", a.Path) })
	tool(s, "drag_trash_list", "サーバーのゴミ箱の中の一覧",
		func(a serverArgs) (any, error) { return on(a.Server, "TrashList") })
	tool(s, "drag_trash_restore", "ゴミ箱の中のものを元の場所へ戻し、戻したパスを返す",
		func(a restoreArgs) (any, error) {
			return on(a.Server, "RestoreEntry", map[string]string{"name": a.Name, "from": a.From})
		})
	tool(s, "drag_trash_delete", "ゴミ箱の中のものを完全に削除する。戻せない",
		func(a trashDeleteArgs) (any, error) {
			if len(a.Names) == 0 && !a.All {
				return nil, errors.New("消すものを names に渡してください。ゴミ箱を空にするときは all を true にしてください")
			}
			if a.Names == nil {
				a.Names = []string{}
			}
			return on(a.Server, "TrashDelete", a.Names)
		})
	tool(s, "drag_upload", "PC のファイルかフォルダをサーバーへ送り、置いたパスを返す",
		func(a uploadArgs) (any, error) { return on(a.Server, "Upload", a.Local, a.Dir, a.Keep, "agent") })
	tool(s, "drag_download", "サーバーのファイルかフォルダを PC へ落とす。フォルダは zip にする",
		func(a downloadArgs) (any, error) { return on(a.Server, "DownloadTo", a.Path, a.Local) })
	tool(s, "drag_archive_open", "サーバーの圧縮ファイル (zip, tar, tar.gz など) を、サーバーに展開せずに開き、中の一覧と ID を返す。読み終えたら drag_archive_close で閉じる",
		func(a pathArgs) (any, error) { return on(a.Server, "ArchiveOpen", a.Path) })
	tool(s, "drag_archive_read", "drag_archive_open で開いた圧縮ファイルの中のテキストのファイルを読む",
		func(a archiveReadArgs) (any, error) { return call("ArchiveRead", a.Archive, a.Entry) })
	tool(s, "drag_archive_close", "drag_archive_open で開いた圧縮ファイルを閉じ、PC の一時ファイルを消す",
		func(a archiveArgs) (any, error) { return call("ArchiveClose", a.Archive) })

	// シェル
	tool(s, "drag_shell_open", "サーバーで対話するシェル (端末つき) を開き、ID を返す。PC の DRAG の画面のターミナルとは別に開く。使い終えたら drag_shell_close で閉じる",
		func(a shellOpenArgs) (any, error) {
			if a.Cols <= 0 {
				a.Cols = 120
			}
			if a.Rows <= 0 {
				a.Rows = 40
			}
			return withServer(a.Server, func(id string) (any, error) {
				var sh string
				if err := c.call(&sh, "OpenShell", id, a.Cols, a.Rows, a.Cwd); err != nil {
					return nil, err
				}
				t, err := waitText(readText("ShellRead", sh), 0, 2*time.Second)
				return map[string]any{"shell": sh, "text": t.Text, "end": t.End}, err
			})
		})
	tool(s, "drag_shells", "PC やスマホで開いているそのサーバーのシェルの一覧。ID を drag_shell_send と drag_shell_read に渡すと、そのシェルを続けて操作できる",
		func(a serverArgs) (any, error) { return on(a.Server, "OtherShells") })
	tool(s, "drag_shell_send", "シェルにキーを送り、出力が止まるまで待って、そのあいだの出力を返す。色などのエスケープの並びは除く",
		func(a shellSendArgs) (any, error) {
			read := readText("ShellRead", a.Shell)
			before, err := read(-1)
			if err != nil {
				return nil, err
			}
			if _, err := call("ShellInput", a.Shell, a.Input); err != nil {
				return nil, err
			}
			wait := 2 * time.Second
			if a.WaitMs > 0 {
				wait = time.Duration(a.WaitMs) * time.Millisecond
			}
			return waitText(read, before.End, wait)
		})
	tool(s, "drag_shell_read", "シェルの出力を from から読む。fg は前面で動いているコマンド (シェル自身なら空)",
		func(a textReadArgs) (any, error) {
			return waitText(readText("ShellRead", a.ID), a.From, time.Duration(a.WaitMs)*time.Millisecond)
		})
	tool(s, "drag_shell_resize", "シェルの端末の大きさを変える。同じシェルを見ているほかの画面も、この大きさで描く",
		func(a shellResizeArgs) (any, error) { return call("ShellResize", a.Shell, a.Cols, a.Rows) })
	tool(s, "drag_shell_cwd", "シェルの作業中のフォルダ",
		func(a shellArgs) (any, error) { return call("ShellCwd", a.Shell) })
	tool(s, "drag_shell_close", "シェルを閉じる",
		func(a shellArgs) (any, error) { return call("CloseShell", a.Shell) })
	tool(s, "drag_sessions", "サーバーの screen と tmux のセッションの一覧。drag_shell_open で開いたシェルで screen -r や tmux attach を打つと入れる",
		func(a serverArgs) (any, error) { return on(a.Server, "Sessions") })

	// ログ
	tool(s, "drag_log_tail", "サーバーのログのファイルの末尾を、行の頭から読む。返った start を end に渡すと、さらに前を読める",
		func(a logTailArgs) (any, error) {
			if a.End == 0 {
				a.End = -1
			}
			if a.Size <= 0 {
				a.Size = 64 << 10
			}
			return on(a.Server, "LogTail", a.Path, a.End, a.Size)
		})
	tool(s, "drag_log_follow", "ログの追従を始め、ID を返す。出力は drag_log_read で読み、終えたら drag_log_stop で止める",
		func(a logFollowArgs) (any, error) {
			return withServer(a.Server, func(id string) (any, error) {
				switch a.Kind {
				case "file":
					if a.From == 0 {
						var p struct {
							Size int64 `json:"size"`
						}
						if err := c.call(&p, "Stat", id, a.Target); err != nil {
							return nil, err
						}
						a.From = p.Size
					}
					return call("LogFollow", id, a.Target, a.From)
				case "journal", "docker":
					return call("LogStream", id, a.Kind, a.Target)
				}
				return nil, errors.New(`kind は "file"、"journal"、"docker" のどれかです`)
			})
		})
	tool(s, "drag_log_read", "drag_log_follow で始めたログの出力を from から読む。ended なら追従は止まっている",
		func(a textReadArgs) (any, error) {
			return waitText(readText("LogRead", a.ID), a.From, time.Duration(a.WaitMs)*time.Millisecond)
		})
	tool(s, "drag_log_stop", "ログの追従を止める",
		func(a logArgs) (any, error) { return call("LogStop", a.Log) })

	// リソース
	tool(s, "drag_metrics_history", "サーバーの CPU・メモリ・ディスク・ネットワークの使用量の記録。DRAG がつないでいるあいだだけ記録する",
		func(a historySpanArgs) (any, error) {
			if a.Span == "" {
				a.Span = "minute"
			}
			return on(a.Server, "History", a.Span)
		})
	tool(s, "drag_processes", "サーバーのプロセスの一覧 (CPU とメモリの使用量つき)",
		func(a serverArgs) (any, error) { return on(a.Server, "Processes") })
	tool(s, "drag_mounts", "サーバーのディスク (マウント) ごとの使用量",
		func(a serverArgs) (any, error) { return on(a.Server, "Mounts") })
	tool(s, "drag_big_dirs", "フォルダの中の大きいフォルダを、大きい順に返す",
		func(a bigDirsArgs) (any, error) { return on(a.Server, "BigDirs", a.Dir) })
	tool(s, "drag_network", "サーバーのネットワークのインターフェース・接続・待ち受けているポート",
		func(a serverArgs) (any, error) { return on(a.Server, "Network") })

	// サービスと Docker
	tool(s, "drag_services", "サーバーの systemd のサービスの一覧",
		func(a serverArgs) (any, error) { return on(a.Server, "Services") })
	tool(s, "drag_service_action", "systemd のサービスを start・stop・restart する",
		func(a serviceActionArgs) (any, error) { return on(a.Server, "ServiceAction", a.Name, a.Verb) })
	tool(s, "drag_docker", "サーバーの Docker のコンテナ・イメージ・ボリュームの一覧",
		func(a serverArgs) (any, error) { return on(a.Server, "Docker") })
	tool(s, "drag_docker_action", "Docker のコンテナ・イメージ・ボリュームを操作する",
		func(a dockerActionArgs) (any, error) { return on(a.Server, "DockerAction", a.Verb, a.Target) })
	tool(s, "drag_docker_stats", "動いている Docker のコンテナごとの CPU とメモリの使用量",
		func(a serverArgs) (any, error) { return on(a.Server, "DockerStats") })
	tool(s, "drag_docker_volume_sizes", "Docker のボリュームごとの大きさ",
		func(a serverArgs) (any, error) { return on(a.Server, "DockerVolumeSizes") })
	tool(s, "drag_docker_mounts", "Docker のコンテナがマウントしているフォルダとボリューム",
		func(a dockerNameArgs) (any, error) { return on(a.Server, "DockerMounts", a.Name) })

	// VPN
	tool(s, "drag_vpns", "保存した VPN の一覧。鍵とパスワードは含まない",
		func(noArgs) (any, error) { return call("VPNs") })
	tool(s, "drag_vpn_check", "VPN の設定を保存せずに読み、要点 (つなぎ先など) を返す。読めなければ何が足りないかを返す",
		func(a vpnInput) (any, error) { return call("CheckVPN", a.args()) })
	tool(s, "drag_vpn_add", "VPN を保存する。サーバーにつなぐときに drag_connect の vpn に ID を渡すと、その接続だけを VPN に通す",
		func(a vpnInput) (any, error) { return call("AddVPN", a.args()) })
	tool(s, "drag_vpn_detail", "保存した VPN の設定。鍵・パスワード・事前共有キー・設定ファイルの中身は含まない",
		func(a vpnIDArgs) (any, error) { return call("VPNDetail", a.ID) })
	tool(s, "drag_vpn_update", "保存した VPN を書き換える。種類は変えられない。省いた config・password・psk は今のまま",
		func(a vpnUpdateArgs) (any, error) { return call("UpdateVPN", a.ID, a.vpnInput.args()) })
	tool(s, "drag_vpn_delete", "保存した VPN を消す。この VPN を使う保存済みのサーバーは VPN なしに戻る",
		func(a vpnIDArgs) (any, error) { return call("DeleteVPN", a.ID) })
	tool(s, "drag_vpn_connect", "VPN を張り、張れたかを確かめる。どのサーバーも使わなければ 30 秒で閉じる",
		func(a vpnConnectArgs) (any, error) { return call("ConnectVPN", a.ID, a.Host) })
	tool(s, "drag_tailscale_login", "DRAG を新しい端末として tailnet に加えるログインを始める。PC のブラウザでログインのページが開くので、利用者にログインしてもらう。返った url も同じページ",
		func(noArgs) (any, error) { return call("TailscaleLogin") })
	tool(s, "drag_tailscale_wait", "Tailscale のログインが済むまで待つ (最大 10 分)。済んだら、ID を type=ts の config に渡して drag_vpn_add で保存する",
		func(a loginArgs) (any, error) { return call("TailscaleWait", a.ID) })
	tool(s, "drag_cloudflare_login", "Cloudflare One の組織のログインのページを PC の DRAG の窓で開き、利用者がログインするまで待って、DRAG を組織の端末として登録する。返った ID を type=cf の config に渡して drag_vpn_add で保存する",
		func(a teamArgs) (any, error) { return call("CloudflareLogin", a.Team, "Cloudflare One") })
	return s
}

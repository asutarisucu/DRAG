# DRAG の PC アプリ

Wails v2 (Go) と React + TypeScript + Tailwind CSS で作っています。
画面の形と動きは `mock/` のモックに、見た目は `mock/v2/` のモックに合わせます。

## ビルド

Go と Node.js と Wails v2 の CLI が要ります。

```
wails build
```

`build/bin/DRAG.exe` ができます。

AI エージェント用の `dragctl.exe` は別に作ります。

```
go build -o build/bin/dragctl.exe ./cmd/dragctl
```

### インストーラー

NSIS の `makensis` を PATH に入れておき、`dragctl.exe` を作ってから `-nsis` を付けてビルドします。
NSIS は zip 版を展開したものでも動きます。

```
go build -o build/bin/dragctl.exe ./cmd/dragctl
wails build -nsis
```

`build/bin/DRAG-<バージョン>-amd64-installer.exe` ができます。バージョンは `wails.json` の `info.productVersion` です。
`DRAG.exe` と `dragctl.exe` を Program Files に入れ、スタートメニューとデスクトップにショートカットを作ります。
WebView2 が無い PC では、入れるときに Microsoft から取ってきます。
アンインストールしても、設定フォルダ (`%AppData%\DRAG`) は残ります。

`build/windows/installer/wails_tools.nsh` と `tmp/` は、`wails build -nsis` のたびに Wails が作り直すので、git に入れていません。

## AI エージェントから使う

`dragctl.exe` は、PC で動いている DRAG を AI エージェントから操作する道具です。
MCP のサーバーとして動かすか、同じ操作をコマンドで呼びます。
DRAG を起動すると、設定フォルダに窓口のポートと合言葉を書いた `agent.json` ができ、`dragctl.exe` はそれを読んでつなぎます。

Claude Code と Claude Desktop には、次のように MCP のサーバーとして登録します。
`setup remove` は、その `dragctl.exe` を指す登録だけを消します。
インストーラーは、最後の画面のチェックで `setup` を、アンインストールで `setup remove` を呼びます。

```
D:\dev\DRAG\app\build\bin\dragctl.exe setup
```

Claude Code には `claude mcp add --scope user` で登録します。
Claude Desktop には、見つかった `claude_desktop_config.json` の `mcpServers` に書きます。
Microsoft Store 版の Claude Desktop は、このファイルを `%LOCALAPPDATA%\Claude-Data\claude_*` に置いています。

MCP の道具では、PC の画面でできる操作をそろえています。
サーバーへの接続、ターミナル、ファイルの操作と転送、圧縮ファイル、ログ、リソース監視、サービスと Docker、VPN の設定と、スマホの登録・待ち受け・履歴です。
コマンドで呼べるのは、このうちスマホ、接続、コマンドの実行、ファイルの読み書き、sudo モードです。

エージェントからは呼べないものもあります。
エージェントの要求を PC で許す操作と、その確かめを OFF にする設定は、PC の画面だけでできます。
保存した VPN の設定ファイル (WireGuard と OpenVPN の秘密鍵が入っている) は、エージェントには渡しません。
編集のときに設定ファイルを省くと、今のまま残します。
ターミナルとログの追従は、エージェントが読みに来るまで 256 KiB ずつ残します。
エージェントの操作は、スマホの操作と同じくスマホの履歴に残ります。
エージェントが登録 URL を求めたときと、スマホの待ち受けを ON にするときは、PC の画面で許すまで待ちます (2 分まで)。
許すと URL がエージェントに渡り、スマホの履歴に残ります。
設定の「スマホ」で「AI エージェントの要求に PC で認証する」(既定は ON) を OFF にすると、許さずに通します。

出先のスマホから使うには、直接公開を ON、「AI エージェントの要求に PC で認証する」を OFF にしておき、エージェントに直接公開の登録 URL (`pair public`) を出してもらいます。
エージェントのリモート接続で届くのは会話だけで、スマホの通信は直接公開の経路を通ります。
OFF の間は、エージェントが読んだファイルやコマンドの出力に仕込まれた指示でも URL が出るので、出先から使うときだけ OFF にします。

コマンドの一覧は `dragctl.exe` を引数なしで動かすと出ます。

## 開発

```
wails dev
```

`http://localhost:34115` をブラウザーで開くと、Go の側とつながった画面をブラウザーでも触れます。

## テスト

`internal/remote` のテストは、検証用のサーバー (`dev/testserver`) を起動してから、接続先を渡して動かします。

```
cd dev/testserver && docker compose up -d --build
cd app && DRAG_TEST_SSH=127.0.0.1:2222 go test ./...
```

画面の通しの確認は、検証用のサーバーと `wails dev` を起動してから動かします。
接続が切れたときを試すため、途中で検証用のサーバーの sshd のプロセスを止めます。

```
cd app/frontend && node e2e/smoke.mjs
```

`dragctl` のテストは、`wails dev` を動かしたまま、開発用の DRAG に向けて動かします。

```
cd app && DRAG_TEST_AGENT=1 go test ./cmd/dragctl/
go build -o build/bin/dragctl.exe ./cmd/dragctl && cd frontend && node e2e/agent.mjs
```

## 置き場所

DRAG の設定と記録は `%AppData%\DRAG` に置きます。
サーバーの鍵は、そこの `known_hosts` に OpenSSH と同じ形で書きます。
保存済みのサーバーは `servers.json` に置き、パスワードは書きません。
保存を選んだパスワードは、サーバーの ID ごとに DPAPI で暗号化して `passwords.dat` に置きます。
画面とスマホとエージェントには渡さず、PC アプリがつなぐときにだけ読みます。
使うのは、ホスト・ポート・ユーザー・VPN が保存したときと同じ接続だけです。
画面の設定と区画の大きさは、画面の localStorage に置きます。

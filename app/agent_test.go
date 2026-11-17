package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// エージェントの窓口は、合言葉が合うときだけ、決めたメソッドを呼ぶ
func TestAgentHandler(t *testing.T) {
	a := NewApp()
	srv := httptest.NewServer(a.agentHandler("secret"))
	defer srv.Close()
	call := func(token, body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", srv.URL+"/call", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	// /hello は合言葉そのものを返さず、合言葉を知っていることだけを示す
	req, _ := http.NewRequest("GET", srv.URL+"/hello", nil)
	req.Header.Set("X-Drag-Nonce", "0123456789abcdef")
	if res, err := http.DefaultClient.Do(req); err != nil || res.Header.Get("X-Drag-Proof") != helloProof("secret", "0123456789abcdef") {
		t.Fatalf("hello %v", err)
	}
	if code, _ := call("", `{"m":"Servers","a":[]}`); code != http.StatusForbidden {
		t.Fatalf("合言葉なし %d", code)
	}
	if code, _ := call("wrong", `{"m":"Servers","a":[]}`); code != http.StatusForbidden {
		t.Fatalf("違う合言葉 %d", code)
	}
	if code, out := call("secret", `{"m":"Servers","a":[]}`); code != http.StatusOK || out["e"] != nil {
		t.Fatalf("%d %v", code, out)
	} else if list, ok := out["r"].([]any); !ok || len(list) != 0 {
		t.Fatalf("%v", out)
	}
	for body, want := range map[string]string{
		`{"m":"PickUploadFiles","a":[]}`:         "エージェントからは使えません",
		`{"m":"NewPairing","a":["lan"]}`:         "エージェントからは使えません",
		`{"m":"Download","a":["s1","/a","k"]}`:   "エージェントからは使えません",
		`{"m":"SetAgentAsk","a":[false]}`:        "エージェントからは使えません",
		`{"m":"AnswerAgent","a":["q1",true]}`:    "エージェントからは使えません",
		`{"m":"DownloadTo","a":["s1","/a","b"]}`: "絶対パス",
		`{"m":"LogRead","a":["l1",0]}`:           "このログの追従はありません",
		`{"m":"ShellRead","a":["t1",0]}`:         "シェルが終わっています",
		`{"m":"Docker","a":["s1"]}`:              "つながっていません",
		`{"m":"Exec","a":["s1","ls"]}`:           "引数の数",
		`{"m":"Exec","a":["s1","ls",5]}`:         "つながっていません",
		`{"m":"AgentPair","a":["wan"]}`:          `"public" か "lan"`,
	} {
		_, out := call("secret", body)
		if e, _ := out["e"].(string); !strings.Contains(e, want) {
			t.Errorf("%s: %s", body, e)
		}
	}
}

// after は、通算の位置で from より後ろを切り出し、残っていない頭があれば lost にする
func TestAfter(t *testing.T) {
	buf := []byte("cdef") // 通算 2〜6 バイト目
	for _, c := range []struct {
		from int64
		want string
		lost bool
	}{{-1, "", false}, {6, "", false}, {4, "ef", false}, {2, "cdef", false}, {0, "cdef", true}} {
		b, lost := after(buf, 6, c.from)
		if string(b) != c.want || lost != c.lost {
			t.Errorf("from %d: %q %v", c.from, b, lost)
		}
	}
}

// plainText は端末の色・タイトル・カーソルの並びを除き、\r で書き直した行は最後の分を残す
func TestPlainText(t *testing.T) {
	in := "\x1b]0;user@host: ~\x07\x1b[01;32muser@host\x1b[00m:~$ ls\r\n" +
		"a.txt  \x1b[01;34mdir\x1b[0m\r\n" +
		" 10%\r 50%\r100%\r\n" +
		"\x1b[?2004h\x1b=done\x1b>\a"
	want := "user@host:~$ ls\na.txt  dir\n100%\ndone"
	if got := plainText([]byte(in)); got != want {
		t.Fatalf("%q", got)
	}
}

// エージェントが始めたログの追従だけ出力を残し、残す量を超えたら古い分を捨てる
func TestAgentLog(t *testing.T) {
	var none *agentLog
	none.write([]byte("x")) // PC とスマホの追従では nil のまま呼ぶ
	none.end("")
	l := &agentLog{}
	l.write(make([]byte, agentLogLimit))
	l.write([]byte("tail"))
	l.end("closed")
	if l.total != agentLogLimit+4 || len(l.buf) != agentLogLimit || string(l.buf[len(l.buf)-4:]) != "tail" || !l.ended || l.err != "closed" {
		t.Fatalf("%d %d %v %q", l.total, len(l.buf), l.ended, l.err)
	}
}

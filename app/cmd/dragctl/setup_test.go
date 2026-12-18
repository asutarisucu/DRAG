package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readConf(t *testing.T, file string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// ほかのサーバーと設定を残して drag を足し、remove では自分を指す登録だけを消す
func TestSetupDesktop(t *testing.T) {
	file := filepath.Join(t.TempDir(), "claude_desktop_config.json")
	os.WriteFile(file, []byte("\xef\xbb\xbf"+`{"mcpServers":{"other":{"command":"x"}},"preferences":{"a":true}}`), 0o644)
	exe := `C:\Program Files\DRAG\dragctl.exe`

	if err := setupDesktop(file, exe, false); err != nil {
		t.Fatal(err)
	}
	m := readConf(t, file)
	servers := m["mcpServers"].(map[string]any)
	drag := servers["drag"].(map[string]any)
	if drag["command"] != exe || drag["args"].([]any)[0] != "mcp" || servers["other"] == nil || m["preferences"] == nil {
		t.Fatalf("%v", m)
	}

	if err := setupDesktop(file, `D:\other\dragctl.exe`, true); err != nil {
		t.Fatal(err)
	}
	if readConf(t, file)["mcpServers"].(map[string]any)["drag"] == nil {
		t.Fatal("ほかの dragctl を指す登録まで消した")
	}
	if err := setupDesktop(file, `c:\program files\drag\dragctl.exe`, true); err != nil {
		t.Fatal(err)
	}
	m = readConf(t, file)
	if m["mcpServers"].(map[string]any)["drag"] != nil || m["mcpServers"].(map[string]any)["other"] == nil {
		t.Fatalf("%v", m)
	}
}

// 設定ファイルが無ければ作る
func TestSetupDesktopNewFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "claude_desktop_config.json")
	if err := setupDesktop(file, `C:\DRAG\dragctl.exe`, false); err != nil {
		t.Fatal(err)
	}
	if readConf(t, file)["mcpServers"].(map[string]any)["drag"] == nil {
		t.Fatal("drag が無い")
	}
}

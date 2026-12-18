package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// setup は、この dragctl.exe を Claude Code と Claude Desktop に MCP のサーバー "drag" として登録する。
// remove のときは、この dragctl.exe を指している登録だけを消す。インストーラーから呼ぶ
func setup(remove bool) {
	exe, err := os.Executable()
	if err != nil {
		fail(err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		fail(err)
	}
	report("Claude Code", setupClaudeCode(exe, remove))
	files, err := desktopConfigs(!remove)
	if err != nil {
		report("Claude Desktop", err)
		return
	}
	for _, f := range files {
		report("Claude Desktop ("+f+")", setupDesktop(f, exe, remove))
	}
}

func report(target string, err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, target+":", err)
		return
	}
	fmt.Println(target + ": OK")
}

// setupClaudeCode は claude コマンドでユーザー全体 (--scope user) に登録する
func setupClaudeCode(exe string, remove bool) error {
	claude, err := exec.LookPath("claude")
	if err != nil {
		home, _ := os.UserHomeDir()
		claude = filepath.Join(home, ".local", "bin", "claude.exe")
		if _, err := os.Stat(claude); err != nil {
			return errors.New("claude コマンドが見つかりません")
		}
	}
	registered := claudeCodeCommand()
	if remove {
		if !samePath(registered, exe) {
			return nil
		}
		return runQuiet(claude, "mcp", "remove", "--scope", "user", "drag")
	}
	if registered != "" {
		if err := runQuiet(claude, "mcp", "remove", "--scope", "user", "drag"); err != nil {
			return err
		}
	}
	return runQuiet(claude, "mcp", "add", "--scope", "user", "drag", "--", exe, "mcp")
}

// claudeCodeCommand は ~/.claude.json に登録済みの drag の command。無ければ空
func claudeCodeCommand() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return ""
	}
	var c struct {
		MCPServers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.MCPServers["drag"].Command
}

func runQuiet(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// desktopConfigs は Claude Desktop の claude_desktop_config.json のうち、あるものを返す。
// create のときは、1つも無ければ Claude Desktop のデータのフォルダに作る場所を返す
func desktopConfigs(create bool) ([]string, error) {
	local := os.Getenv("LOCALAPPDATA")
	roaming, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	const name = "claude_desktop_config.json"
	// Microsoft Store 版は Claude-Data か Packages の下、それ以外は %APPDATA%\Claude に置く
	dataDirs, _ := filepath.Glob(filepath.Join(local, "Claude-Data", "claude_*"))
	pkgDirs, _ := filepath.Glob(filepath.Join(local, "Packages", "Claude_*", "LocalCache", "Roaming", "Claude"))
	dirs := append(append(dataDirs, pkgDirs...), filepath.Join(roaming, "Claude"))
	var files []string
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, name)); err == nil {
			files = append(files, filepath.Join(d, name))
		}
	}
	if len(files) > 0 || !create {
		return files, nil
	}
	if len(dataDirs) > 0 {
		return []string{filepath.Join(dataDirs[0], name)}, nil
	}
	if fi, err := os.Stat(filepath.Join(roaming, "Claude")); err == nil && fi.IsDir() {
		return []string{filepath.Join(roaming, "Claude", name)}, nil
	}
	return nil, errors.New("Claude Desktop が見つかりません")
}

// setupDesktop は claude_desktop_config.json の mcpServers.drag を書き換える。ほかの設定はそのまま残す
func setupDesktop(file, exe string, remove bool) error {
	conf := map[string]json.RawMessage{}
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &conf); err != nil {
			return fmt.Errorf("読めません: %w", err)
		}
	}
	servers := map[string]json.RawMessage{}
	if raw, ok := conf["mcpServers"]; ok {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return fmt.Errorf("mcpServers を読めません: %w", err)
		}
	}
	if remove {
		var cur struct {
			Command string `json:"command"`
		}
		if raw, ok := servers["drag"]; !ok || json.Unmarshal(raw, &cur) != nil || !samePath(cur.Command, exe) {
			return nil
		}
		delete(servers, "drag")
	} else {
		servers["drag"], _ = json.Marshal(map[string]any{"command": exe, "args": []string{"mcp"}})
	}
	if conf["mcpServers"], err = json.Marshal(servers); err != nil {
		return err
	}
	out, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(out, '\n'), 0o644)
}

func samePath(a, b string) bool {
	return a != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

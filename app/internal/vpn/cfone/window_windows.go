package cfone

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

// ログインのページは、ブラウザではなく DRAG の窓 (WebView2) で開き、ログインが済んだページが公式のアプリへ渡すリンクを読む。
// ブラウザで開くと、リンクの受け取り先を HKCU で DRAG に書き換えても、動いたままのブラウザは起動したときに覚えた
// 公式のアプリへ渡した (2026-11-03、Vivaldi。起動し直した Chrome は DRAG と答えた)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	registerClassEx  = user32.NewProc("RegisterClassExW")
	createWindowEx   = user32.NewProc("CreateWindowExW")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	showWindow       = user32.NewProc("ShowWindow")
	setForeground    = user32.NewProc("SetForegroundWindow")
	getMessage       = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	postMessage      = user32.NewProc("PostMessageW")
	postQuitMessage  = user32.NewProc("PostQuitMessage")
	loadCursor       = user32.NewProc("LoadCursorW")
	getDpiForSystem  = user32.NewProc("GetDpiForSystem")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
)

const (
	wmDestroy          = 0x0002
	wmSize             = 0x0005
	wmClose            = 0x0010
	wsOverlappedWindow = 0x00CF0000
	swShow             = 5
	idcArrow           = 32512
	className          = "DRAGCloudflareLogin"
)

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   windows.Handle
	icon       windows.Handle
	cursor     windows.Handle
	background windows.Handle
	menuName   *uint16
	className  *uint16
	iconSm     windows.Handle
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

// readLink は、ログインが済んだページの <meta http-equiv="refresh" content="0;url=com.cloudflare.warp://…"> を読んで Go へ送る。
// 読んだら読み込みを止め、公式のアプリを開くかを聞く窓を出さない
const readLink = `addEventListener('DOMContentLoaded', () => {
  const m = document.querySelector('meta[http-equiv="refresh" i]')
  const c = (m && m.getAttribute('content')) || ''
  const i = c.indexOf('` + Scheme + `://')
  if (i >= 0) { window.stop(); window.chrome.webview.postMessage(c.slice(i)) }
})`

var (
	classOnce sync.Once
	classErr  error
	loginMu   sync.Mutex
	// views は、窓ごとの WebView2。窓の大きさが変わったときに合わせる
	views sync.Map
)

func registerClass() error {
	classOnce.Do(func() {
		name, _ := windows.UTF16PtrFromString(className)
		cursor, _, _ := loadCursor.Call(0, idcArrow)
		wc := wndClassEx{wndProc: windows.NewCallback(wndProc), cursor: windows.Handle(cursor), className: name}
		wc.size = uint32(unsafe.Sizeof(wc))
		if r, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			classErr = err
		}
	})
	return classErr
}

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmSize:
		if v, ok := views.Load(hwnd); ok {
			v.(*edge.Chromium).Resize()
		}
	case wmClose:
		destroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		views.Delete(hwnd)
		postQuitMessage.Call(0)
		return 0
	}
	r, _, _ := defWindowProc.Call(hwnd, message, wParam, lParam)
	return r
}

// Login は、組織のログインのページを DRAG の窓で開き、ログインが済んだページのリンクを返す。
// 窓を閉じるか ctx が終わると、エラーを返す。dataDir は WebView2 の置き場所で、DRAG の画面とは分ける
func Login(ctx context.Context, team, title, dataDir string) (string, error) {
	if !loginMu.TryLock() {
		return "", errors.New("Cloudflare One のログインの窓が、もう開いています")
	}
	defer loginMu.Unlock()
	type result struct {
		link string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		// 窓とそのメッセージは、作ったスレッドでしか扱えない
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		link, err := runWindow(ctx, team, title, dataDir)
		done <- result{link, err}
	}()
	r := <-done
	return r.link, r.err
}

func runWindow(ctx context.Context, team, title, dataDir string) (string, error) {
	if err := registerClass(); err != nil {
		return "", err
	}
	dpi := uintptr(96)
	if r, _, _ := getDpiForSystem.Call(); r != 0 {
		dpi = r
	}
	w, h := 520*dpi/96, 760*dpi/96
	sw, _, _ := getSystemMetrics.Call(0)
	sh, _, _ := getSystemMetrics.Call(1)
	name, _ := windows.UTF16PtrFromString(className)
	caption, _ := windows.UTF16PtrFromString(title)
	hwnd, _, err := createWindowEx.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(caption)), wsOverlappedWindow,
		(sw-w)/2, (sh-h)/2, w, h, 0, 0, 0, 0)
	if hwnd == 0 {
		return "", err
	}
	showWindow.Call(hwnd, swShow)
	setForeground.Call(hwnd)

	var link string
	var wvErr error
	origin := "https://" + team + ".cloudflareaccess.com/"
	wv := edge.NewChromium()
	wv.DataPath = dataDir
	wv.SetErrorCallback(func(err error) {
		if wvErr == nil {
			wvErr = err
		}
	})
	wv.MessageCallback = func(message string, _ *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		// IdP のページも同じ窓で開くので、組織のページから来たリンクだけを使う
		src, _ := args.GetSource()
		if t, _, err := ParseCallback(message); err != nil || t != team || !strings.HasPrefix(src, origin) {
			return
		}
		link = message
		postMessage.Call(hwnd, wmClose, 0, 0)
	}
	if !wv.Embed(hwnd) || wvErr != nil {
		destroyWindow.Call(hwnd)
		return "", errors.Join(errors.New("ログインの窓を開けません"), wvErr)
	}
	views.Store(hwnd, wv)
	wv.Resize()
	wv.Init(readLink)
	wv.Navigate(LoginURL(team))

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			postMessage.Call(hwnd, wmClose, 0, 0)
		case <-stop:
		}
	}()
	var m msg
	for {
		if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	switch {
	case link != "":
		return link, nil
	case ctx.Err() != nil:
		return "", errors.New("ログインをやめました")
	}
	return "", errors.New("ログインの窓が閉じられました")
}

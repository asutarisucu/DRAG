package remote

import (
	"archive/zip"
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// countingGet は、ReadAt を同時にいくつ受けたかの最大を数える
type countingGet struct {
	inner sftp.FileReader
	mu    sync.Mutex
	now   int
	max   int
}

func (g *countingGet) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	ra, err := g.inner.Fileread(r)
	if err != nil {
		return nil, err
	}
	return readerAtFunc(func(p []byte, off int64) (int, error) {
		g.mu.Lock()
		g.now++
		g.max = max(g.max, g.now)
		g.mu.Unlock()
		// 往復に時間がかかる回線の代わり
		time.Sleep(2 * time.Millisecond)
		defer func() {
			g.mu.Lock()
			g.now--
			g.mu.Unlock()
		}()
		return ra.ReadAt(p, off)
	}), nil
}

type readerAtFunc func([]byte, int64) (int, error)

func (f readerAtFunc) ReadAt(p []byte, off int64) (int, error) { return f(p, off) }

// memSFTP は、メモリの SFTP サーバーにつないだ Server を返す
func memSFTP(t *testing.T) (*Server, *countingGet) {
	t.Helper()
	h := sftp.InMemHandler()
	get := &countingGet{inner: h.FileGet}
	h.FileGet = get
	cc, sc := net.Pipe()
	rs := sftp.NewRequestServer(sc, h)
	go rs.Serve()
	fc, err := sftp.NewClientPipe(cc, cc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fc.Close(); rs.Close() })
	return &Server{link: &link{sftp: fc}}, get
}

// 遠いサーバーでも遅くならないように、受け取るときは読み込みの要求を並べて出す
func TestDownloadReadsConcurrently(t *testing.T) {
	s, get := memSFTP(t)
	body := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1MB
	if err := s.fs().Mkdir("/d"); err != nil {
		t.Fatal(err)
	}
	f, err := s.fs().Create("/d/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	f.Write(body)
	f.Close()

	// ファイル
	local := filepath.Join(t.TempDir(), "big.bin")
	var last, total int64
	if err := s.Download("/d/big.bin", local, func(d, tot int64) { last, total = d, tot }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(local); !bytes.Equal(b, body) {
		t.Fatalf("中身が違う %d バイト", len(b))
	}
	if last != int64(len(body)) || total != int64(len(body)) {
		t.Fatalf("進み %d / %d", last, total)
	}
	if get.max < 2 {
		t.Fatalf("ファイルの読み込みが1つずつ %d", get.max)
	}

	// フォルダ
	get.max = 0
	zipPath := filepath.Join(t.TempDir(), "d.zip")
	if err := s.Download("/d", zipPath, func(d, tot int64) { last, total = d, tot }); err != nil {
		t.Fatal(err)
	}
	if last != int64(len(body)) || total != int64(len(body)) {
		t.Fatalf("zip の進み %d / %d", last, total)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	rc, err := zr.Open("d/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(b, body) {
		t.Fatalf("zip の中身が違う %d バイト", len(b))
	}
	if get.max < 2 {
		t.Fatalf("zip の読み込みが1つずつ %d", get.max)
	}
}

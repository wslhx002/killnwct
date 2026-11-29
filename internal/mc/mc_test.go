package mc

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLANResponseRoundTrip(t *testing.T) {
	w, ok := parseLANResponse(buildLANReply("我的测试世界", 51234))
	if !ok {
		t.Fatal("parse failed")
	}
	if w.MOTD != "我的测试世界" || w.Port != 51234 {
		t.Fatalf("got %+v", w)
	}
}

func TestLANResponseRejectsGarbage(t *testing.T) {
	if _, ok := parseLANResponse([]byte("hello")); ok {
		t.Fatal("should reject non-MOTD")
	}
	if _, ok := parseLANResponse([]byte("[MOTD]\x05abc")); ok {
		t.Fatal("should reject truncated")
	}
}

func TestFindLANPortInLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "latest.log")
	content := "[12:00:00] [Server thread/INFO]: Started serving on 51234\n" +
		"[12:01:00] [Server thread/INFO]: Started serving on 54321\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := FindLANPortInLog(path); p != 54321 {
		t.Fatalf("port = %d", p)
	}
	if p := FindLANPortInLog(filepath.Join(dir, "missing.log")); p != 0 {
		t.Fatalf("missing file port = %d", p)
	}
}

func TestWatchLANPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "latest.log")
	if err := os.WriteFile(path, []byte("[12:00:00] started\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := make(chan int, 4)
	done := make(chan struct{})
	go func() {
		WatchLANPort(t.Context(), path, func(p int) { got <- p })
		close(done)
	}()

	time.Sleep(200 * time.Millisecond)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("[12:00:05] [Server thread/INFO]: Started serving on 49876\n")
	_ = f.Close()

	select {
	case p := <-got:
		if p != 49876 {
			t.Fatalf("port = %d", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for lan port")
	}
}

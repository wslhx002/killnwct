package mc

import (
	"context"
	"io"
	"os"
	"regexp"
	"strconv"
	"time"
)

var lanPortPattern = regexp.MustCompile(`Started serving on (\d+)`)

const tailWindow = 256 * 1024

// FindLANPortInLog 在日志文件末尾查找最近一次「开放到局域网」的端口。
// 找不到时返回 0。
func FindLANPortInLog(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	start := st.Size() - tailWindow
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return 0
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return 0
	}
	matches := lanPortPattern.FindAllSubmatch(data, -1)
	if len(matches) == 0 {
		return 0
	}
	port, _ := strconv.Atoi(string(matches[len(matches)-1][1]))
	return port
}

// WatchLANPort 持续跟踪 latest.log，在检测到新的「Started serving on <port>」时回调。
// 该函数会阻塞直到 ctx 结束。
func WatchLANPort(ctx context.Context, path string, onChange func(port int)) {
	var offset int64 = -1
	for {
		if ctx.Err() != nil {
			return
		}
		f, err := os.Open(path)
		if err != nil {
			sleepCtx(ctx, 700*time.Millisecond)
			continue
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			sleepCtx(ctx, 700*time.Millisecond)
			continue
		}
		size := st.Size()
		if offset < 0 || size < offset {
			start := size - tailWindow
			if start < 0 {
				start = 0
			}
			offset = start
		}
		if size > offset {
			if _, err := f.Seek(offset, io.SeekStart); err == nil {
				data := make([]byte, size-offset)
				n, _ := io.ReadFull(f, data)
				offset += int64(n)
				for _, m := range lanPortPattern.FindAllSubmatch(data[:n], -1) {
					if p, err := strconv.Atoi(string(m[1])); err == nil && p > 0 {
						onChange(p)
					}
				}
			}
		}
		f.Close()
		sleepCtx(ctx, 500*time.Millisecond)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

package app

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// RingLog 是一个带容量上限的内存日志，供 CLI 与 Web 控制台共享。
type RingLog struct {
	mu    sync.Mutex
	lines []string
	max   int
}

// NewRingLog 创建最多保留 max 行的日志。
func NewRingLog(max int) *RingLog {
	if max <= 0 {
		max = 300
	}
	return &RingLog{max: max}
}

// Printf 写入一行日志。
func (r *RingLog) Printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	stamp := time.Now().Format("15:04:05")
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, part := range strings.Split(line, "\n") {
		part = strings.TrimRight(part, "\r")
		if part == "" {
			continue
		}
		r.lines = append(r.lines, stamp+"  "+part)
	}
	if len(r.lines) > r.max {
		r.lines = r.lines[len(r.lines)-r.max:]
	}
}

// Lines 返回当前日志快照。
func (r *RingLog) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.lines))
	copy(out, r.lines)
	return out
}

// Since 返回索引 index 之后的新日志。
func (r *RingLog) Since(index int) ([]string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if index < 0 || index > len(r.lines) {
		index = 0
	}
	out := make([]string, len(r.lines)-index)
	copy(out, r.lines[index:])
	return out, len(r.lines)
}

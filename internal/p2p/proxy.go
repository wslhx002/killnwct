package p2p

import (
	"io"
)

// Splice 在两个双向流之间双向拷贝数据，并在任一端结束时正确半关闭。
func Splice(a, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		closeWrite(a)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(b, a)
		closeWrite(b)
		done <- struct{}{}
	}()
	<-done
	<-done
	_ = a.Close()
	_ = b.Close()
}

func closeWrite(v io.ReadWriteCloser) {
	if cw, ok := v.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	// quic.Stream 的 Close 只关闭写方向。
	_ = v.Close()
}

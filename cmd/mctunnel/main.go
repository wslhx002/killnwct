package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/wslhx002/killnwct/internal/app"
	"github.com/wslhx002/killnwct/internal/ticket"
	"github.com/wslhx002/killnwct/internal/web"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "ui":
		cmdUI(os.Args[2:])
	case "host", "开房", "create":
		cmdHost(os.Args[2:])
	case "join", "加入":
		cmdJoin(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("MCTunnel %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`MCTunnel · 我的世界 Java 版 P2P 内网穿透联机工具

用法:
  mctunnel ui    [--addr 127.0.0.1:8765] [--no-open]
  mctunnel host  [--mc-dir DIR] [--mc-port 25565] [--auto-lan=true]
                 [--udp-port N] [--advertise ip:port] [--no-stun] [--answer CODE] [--qr=true]
  mctunnel join  [--offer CODE] [--local-port 25565] [--lan]
                 [--bind 127.0.0.1] [--udp-port N] [--advertise ip:port] [--no-stun] [--qr=true]
  mctunnel version

说明:
  ui    启动本地网页控制台（手机与电脑通用，推荐）
  host  在运行 Minecraft 的机器上创建房间
  join  在玩家机器上加入房间，并提供本地可直连的服务器地址

示例:
  mctunnel ui --addr 0.0.0.0:8765
  mctunnel host --mc-dir ~/.minecraft --auto-lan
  mctunnel join --offer MCTB-...
`)
}

func cmdUI(args []string) {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8765", "控制台监听地址")
	noOpen := fs.Bool("no-open", false, "不自动打开浏览器")
	_ = fs.Parse(args)

	srv := web.New(*addr, version)
	if !*noOpen && runtime.GOOS != "android" {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser("http://" + *addr)
		}()
	}
	if err := srv.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "控制台启动失败: %v\n", err)
		os.Exit(1)
	}
}

func cmdHost(args []string) {
	fs := flag.NewFlagSet("host", flag.ExitOnError)
	mcDir := fs.String("mc-dir", "", "Minecraft 目录（含 logs/latest.log）")
	mcPort := fs.Int("mc-port", 0, "Minecraft 端口；0 表示自动检测")
	autoLAN := fs.Bool("auto-lan", true, "自动监听日志中的局域网端口")
	udpPort := fs.Int("udp-port", 0, "打洞使用的本地 UDP 端口")
	advertise := fs.String("advertise", "", "手动公网候选地址，如 1.2.3.4:5000")
	noSTUN := fs.Bool("no-stun", false, "不使用 STUN（仅局域网/IPv6）")
	answer := fs.String("answer", "", "加入者的应答码（省略则从标准输入读取）")
	showQR := fs.Bool("qr", true, "在终端打印二维码")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logbuf := app.NewRingLog(500)
	cfg := app.HostConfig{
		MCDir:     *mcDir,
		MCPort:    *mcPort,
		AutoLAN:   *autoLAN,
		UDPPort:   *udpPort,
		UseSTUN:   !*noSTUN,
		Advertise: mustCandidates(*advertise),
	}
	sess := app.NewHostSession(cfg, logbuf)
	if err := sess.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "创建房间失败: %v\n", err)
		os.Exit(1)
	}
	defer sess.Stop()

	fmt.Println("\n===== 房主邀请码（Offer）=====")
	fmt.Println(sess.Offer())
	if *showQR {
		printQR(sess.Offer())
	}
	fmt.Println("请把上面的邀请码发给朋友，并让对方回传「应答码」。")

	code := strings.TrimSpace(*answer)
	if code == "" {
		fmt.Print("\n粘贴对方的应答码后回车（直接回车则等待 Ctrl+C 退出）: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err == nil {
			code = strings.TrimSpace(line)
		}
	}
	if code != "" {
		if err := sess.ApplyAnswer(code); err != nil {
			fmt.Fprintf(os.Stderr, "应答码无效: %v\n", err)
		}
	}

	streamLogs(ctx, logbuf, func() string { return sess.Status().State })
}

func cmdJoin(args []string) {
	fs := flag.NewFlagSet("join", flag.ExitOnError)
	offer := fs.String("offer", "", "房主的 Offer 邀请码")
	localPort := fs.Int("local-port", 0, "本地监听端口；0 表示从 25565 开始自动选择")
	bind := fs.String("bind", "", "本地监听地址；--lan 时默认 0.0.0.0")
	lan := fs.Bool("lan", false, "在同局域网广播房间，让其他玩家直接看到")
	udpPort := fs.Int("udp-port", 0, "打洞使用的本地 UDP 端口")
	advertise := fs.String("advertise", "", "手动公网候选地址")
	noSTUN := fs.Bool("no-stun", false, "不使用 STUN")
	showQR := fs.Bool("qr", true, "在终端打印二维码")
	_ = fs.Parse(args)

	code := strings.TrimSpace(*offer)
	if code == "" && fs.NArg() > 0 {
		code = strings.TrimSpace(fs.Arg(0))
	}
	if code == "" {
		fmt.Print("粘贴房主邀请码: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		code = strings.TrimSpace(line)
	}
	if code == "" {
		fmt.Fprintln(os.Stderr, "缺少邀请码")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logbuf := app.NewRingLog(500)
	sess := app.NewJoinSession(app.JoinConfig{
		Offer:     code,
		LocalPort: *localPort,
		Bind:      *bind,
		LANBridge: *lan,
		UDPPort:   *udpPort,
		Advertise: mustCandidates(*advertise),
		UseSTUN:   !*noSTUN,
	}, logbuf)
	if err := sess.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "加入失败: %v\n", err)
		os.Exit(1)
	}
	defer sess.Stop()

	fmt.Println("\n===== 加入者应答码（Answer）=====")
	fmt.Println(sess.Answer())
	if *showQR {
		printQR(sess.Answer())
	}
	fmt.Printf("\n本地服务器地址: %s\n", sess.LocalAddr())
	fmt.Println("把应答码发回房主；打通后在游戏里添加上述地址即可。")

	streamLogs(ctx, logbuf, func() string { return sess.Status().State })
}

func streamLogs(ctx context.Context, logbuf *app.RingLog, state func() string) {
	idx := 0
	lastState := ""
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("\n已退出。")
			return
		case <-ticker.C:
			lines, next := logbuf.Since(idx)
			idx = next
			for _, l := range lines {
				fmt.Println(l)
			}
			if s := state(); s != lastState {
				fmt.Printf(">>> 状态: %s\n", s)
				lastState = s
			}
		}
	}
}

func mustCandidates(s string) []ticket.Candidate {
	c, err := app.ParseCandidates(s)
	if err != nil {
		fmt.Fprintf(os.Stderr, "候选地址错误: %v\n", err)
		os.Exit(2)
	}
	return c
}

func printQR(text string) {
	if text == "" {
		return
	}
	qr, err := qrcode.New(text, qrcode.Low)
	if err != nil {
		return
	}
	fmt.Println(qr.ToSmallString(false))
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

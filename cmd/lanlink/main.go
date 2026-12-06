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
	"github.com/wslhx002/killnwct/internal/rules"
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
	case "ui", "web":
		cmdUI(os.Args[2:])
	case "host", "开房", "create":
		cmdHost(os.Args[2:])
	case "join", "加入":
		cmdJoin(os.Args[2:])
	case "presets", "preset", "列表":
		cmdPresets()
	case "version", "-v", "--version":
		fmt.Printf("LanLink %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`LanLink · 通用局域网联机 P2P 穿透（我的世界 / 泰拉瑞亚 / 帕鲁 / CS2 …）

用法:
  lanlink ui      [--addr 127.0.0.1:8765] [--no-open]
  lanlink host    --preset <游戏ID> [--tcp 7777] [--udp 27015-27020]
                  [--discovery 4445] [--app 名称]
                  [--mc-dir DIR] [--mc-port 25565] [--auto-lan=true]
                  [--udp-port N] [--advertise ip:port] [--no-stun] [--answer CODE]
  lanlink join    [--offer CODE] [--lan] [--bind 0.0.0.0]
                  [--udp-port N] [--advertise ip:port] [--no-stun] [--qr=true]
  lanlink presets
  lanlink version

说明:
  ui      启动本地网页控制台（手机与电脑通用，推荐）
  host    在运行游戏/服务端的机器上创建房间
  join    在玩家机器上加入房间，自动映射所有端口
  presets 列出内置游戏预设

示例:
  lanlink ui
  lanlink host --preset minecraft-java --mc-dir ~/.minecraft --auto-lan
  lanlink host --preset terraria
  lanlink host --tcp 8080,9000 --udp 7777-7778
  lanlink join --offer "LNK..."
`)
}

func cmdPresets() {
	fmt.Println("内置预设（ID\t分类\t名称\t端口）:")
	for _, p := range rules.Presets {
		fmt.Printf("  %-22s %-6s %-24s %s\n", p.ID, p.Category, p.Name, strings.Join(p.Ports, " "))
	}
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
	preset := fs.String("preset", "", "游戏预设 ID（用 lanlink presets 查看）")
	tcpPorts := fs.String("tcp", "", "TCP 端口，如 25565 或 7000-7010")
	udpPorts := fs.String("udp", "", "UDP 端口，如 19132 或 7777-7778")
	discovery := fs.String("discovery", "", "局域网发现广播端口（UDP）")
	appName := fs.String("app", "", "显示名称")
	mcDir := fs.String("mc-dir", "", "Minecraft 目录（用于自动检测局域网端口）")
	mcPort := fs.Int("mc-port", 0, "Minecraft 端口覆盖")
	autoLAN := fs.Bool("auto-lan", true, "自动监听 Minecraft 日志中的局域网端口")
	udpPort := fs.Int("udp-port", 0, "打洞使用的本地 UDP 端口")
	advertise := fs.String("advertise", "", "手动公网候选地址，如 1.2.3.4:5000")
	noSTUN := fs.Bool("no-stun", false, "不使用 STUN（仅局域网/IPv6）")
	answer := fs.String("answer", "", "加入者的应答码（省略则从标准输入读取）")
	showQR := fs.Bool("qr", true, "在终端打印二维码")
	_ = fs.Parse(args)

	presetID := strings.TrimSpace(*preset)
	if presetID == "" && (*mcDir != "" || *mcPort > 0) {
		presetID = "minecraft-java"
	}

	rs, disc, name, mcTargets, err := rules.Compose(presetID, *tcpPorts, *udpPorts, *discovery, *appName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "端口配置错误: %v\n\n", err)
		usage()
		os.Exit(2)
	}
	if presetID == "minecraft-java" && *mcPort > 0 {
		for i := range rs {
			if rs[i].Proto == rules.TCP {
				rs[i].Port = uint16(*mcPort)
				break
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logbuf := app.NewRingLog(500)
	sess := app.NewHostSession(app.HostConfig{
		App:              name,
		Rules:            rs,
		Discovery:        disc,
		MulticastTargets: mcTargets,
		MCDir:            *mcDir,
		MCPort:           *mcPort,
		AutoLAN:          *autoLAN,
		UDPPort:          *udpPort,
		UseSTUN:          !*noSTUN,
		Advertise:        mustCandidates(*advertise),
	}, logbuf)
	if err := sess.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "创建房间失败: %v\n", err)
		os.Exit(1)
	}
	defer sess.Stop()

	fmt.Printf("\n===== %s · 房主邀请码（Offer）=====\n", name)
	fmt.Println(sess.Offer())
	if *showQR {
		printQR(sess.Offer())
	}
	fmt.Println("端口：", rules.Summary(rs))
	if len(disc) > 0 {
		fmt.Println("局域网发现端口：", disc)
	}
	fmt.Println("请把邀请码发给朋友，并让对方回传「应答码」。")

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
	bind := fs.String("bind", "", "本地 TCP 监听地址；--lan 时默认 0.0.0.0")
	lan := fs.Bool("lan", false, "启用局域网发现广播并允许同网设备连接")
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
		Bind:      *bind,
		LANBridge: *lan,
		UDPPort:   *udpPort,
		UseSTUN:   !*noSTUN,
		Advertise: mustCandidates(*advertise),
	}, logbuf)
	if err := sess.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "加入失败: %v\n", err)
		os.Exit(1)
	}
	defer sess.Stop()

	st := sess.Status()
	fmt.Printf("\n===== %s · 加入者应答码（Answer）=====\n", st.App)
	fmt.Println(sess.Answer())
	if *showQR {
		printQR(sess.Answer())
	}
	fmt.Println("\n本地映射：")
	for _, f := range st.Forwards {
		if f.OK {
			fmt.Printf("  %-9s 对方端口 %-5d → 本地 %s\n", f.Proto, f.HostPort, f.LocalAddr)
		} else {
			fmt.Printf("  %-9s 对方端口 %-5d → 失败: %s\n", f.Proto, f.HostPort, f.Error)
		}
	}
	if st.PrimaryAddr != "" {
		fmt.Printf("\n游戏内连接地址：%s\n", st.PrimaryAddr)
	}
	fmt.Println("把应答码发回房主；打通后即可进入游戏。")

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

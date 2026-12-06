// Package web 提供本地响应式控制台（手机浏览器 / WebView 使用）。
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/wslhx002/killnwct/internal/app"
	"github.com/wslhx002/killnwct/internal/mc"
	"github.com/wslhx002/killnwct/internal/rules"
)

//go:embed assets/index.html
var assets embed.FS

// Server 是控制台 HTTP 服务。
type Server struct {
	addr    string
	version string
	log     *app.RingLog

	mu   sync.Mutex
	host *app.HostSession
	join *app.JoinSession
}

// New 创建控制台服务。
func New(addr, version string) *Server {
	return &Server{addr: addr, version: version, log: app.NewRingLog(400)}
}

// Log 返回共享日志。
func (s *Server) Log() *app.RingLog { return s.log }

// Run 启动 HTTP 服务，阻塞直到出错。
func (s *Server) Run() error {
	srv := &http.Server{
		Addr:              s.addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	s.log.Printf("控制台已启动：http://%s", s.addr)
	return srv.ListenAndServe()
}

// Handler 返回路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/host/start", s.handleHostStart)
	mux.HandleFunc("/api/host/answer", s.handleHostAnswer)
	mux.HandleFunc("/api/join/start", s.handleJoinStart)
	mux.HandleFunc("/api/stop", s.handleStop)
	mux.HandleFunc("/api/qr", s.handleQR)
	mux.HandleFunc("/api/mc/status", s.handleMCStatus)
	mux.HandleFunc("/api/presets", s.handlePresets)
	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	b, err := assets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "界面资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

type statusResponse struct {
	Version string          `json:"version"`
	Mode    string          `json:"mode"`
	Host    *app.HostStatus `json:"host,omitempty"`
	Join    *app.JoinStatus `json:"join,omitempty"`
	Logs    []string        `json:"logs"`
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	resp := statusResponse{Version: s.version, Mode: "idle", Logs: s.log.Lines()}
	if s.host != nil {
		st := s.host.Status()
		resp.Mode = "host"
		resp.Host = &st
	} else if s.join != nil {
		st := s.join.Status()
		resp.Mode = "join"
		resp.Join = &st
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

type hostStartReq struct {
	Preset         string `json:"preset"`
	TCPPorts       string `json:"tcpPorts"`
	UDPPorts       string `json:"udpPorts"`
	DiscoveryPorts string `json:"discoveryPorts"`
	AppName        string `json:"appName"`
	MCDir          string `json:"mcDir"`
	MCPort         int    `json:"mcPort"`
	AutoLAN        bool   `json:"autoLan"`
	UDPPort        int    `json:"udpPort"`
	Advertise      string `json:"advertise"`
	UseSTUN        *bool  `json:"useSTUN"`
}

func (s *Server) handleHostStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req hostStartReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	extra, err := app.ParseCandidates(req.Advertise)
	if err != nil {
		writeError(w, err)
		return
	}
	rs, disc, appName, mcTargets, err := buildRules(req)
	if err != nil {
		writeError(w, err)
		return
	}
	useSTUN := true
	if req.UseSTUN != nil {
		useSTUN = *req.UseSTUN
	}

	s.stopAll()
	sess := app.NewHostSession(app.HostConfig{
		App:              appName,
		Rules:            rs,
		Discovery:        disc,
		MulticastTargets: mcTargets,
		MCDir:            strings.TrimSpace(req.MCDir),
		MCPort:           req.MCPort,
		AutoLAN:          req.AutoLAN,
		UDPPort:          req.UDPPort,
		Advertise:        extra,
		UseSTUN:          useSTUN,
	}, s.log)
	s.log.Printf("===== 创建房间 =====")
	if err := sess.Start(context.Background()); err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.host = sess
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, sess.Status())
}

func buildRules(req hostStartReq) ([]rules.Rule, []uint16, string, map[uint16][]string, error) {
	rs, disc, appName, mcTargets, err := rules.Compose(
		req.Preset, req.TCPPorts, req.UDPPorts, req.DiscoveryPorts, req.AppName)
	if err != nil {
		return nil, nil, "", nil, err
	}
	if req.Preset == "minecraft-java" && req.MCPort > 0 {
		for i := range rs {
			if rs[i].Proto == rules.TCP {
				rs[i].Port = uint16(req.MCPort)
				break
			}
		}
	}
	return rs, disc, appName, mcTargets, nil
}

func (s *Server) handlePresets(w http.ResponseWriter, _ *http.Request) {
	type presetDTO struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Category  string   `json:"category"`
		Ports     []string `json:"ports"`
		Discovery []uint16 `json:"discovery,omitempty"`
		Note      string   `json:"note,omitempty"`
	}
	out := make([]presetDTO, 0, len(rules.Presets))
	for _, p := range rules.Presets {
		out = append(out, presetDTO{
			ID: p.ID, Name: p.Name, Category: p.Category,
			Ports: p.Ports, Discovery: p.Discovery, Note: p.Note,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type answerReq struct {
	Code string `json:"code"`
}

func (s *Server) handleHostAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req answerReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	sess := s.host
	s.mu.Unlock()
	if sess == nil {
		writeError(w, errors.New("当前没有进行中的房间"))
		return
	}
	if err := sess.ApplyAnswer(req.Code); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess.Status())
}

type joinStartReq struct {
	Offer     string `json:"offer"`
	LANBridge bool   `json:"lanBridge"`
	Bind      string `json:"bind"`
	UDPPort   int    `json:"udpPort"`
	Advertise string `json:"advertise"`
	UseSTUN   *bool  `json:"useSTUN"`
}

func (s *Server) handleJoinStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req joinStartReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	extra, err := app.ParseCandidates(req.Advertise)
	if err != nil {
		writeError(w, err)
		return
	}
	useSTUN := true
	if req.UseSTUN != nil {
		useSTUN = *req.UseSTUN
	}
	s.stopAll()
	sess := app.NewJoinSession(app.JoinConfig{
		Offer:     req.Offer,
		Bind:      req.Bind,
		LANBridge: req.LANBridge,
		UDPPort:   req.UDPPort,
		Advertise: extra,
		UseSTUN:   useSTUN,
	}, s.log)
	s.log.Printf("===== 加入房间 =====")
	if err := sess.Start(context.Background()); err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.join = sess
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, sess.Status())
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.stopAll()
	s.log.Printf("已停止当前会话")
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (s *Server) stopAll() {
	s.mu.Lock()
	host, join := s.host, s.join
	s.host, s.join = nil, nil
	s.mu.Unlock()
	if host != nil {
		host.Stop()
	}
	if join != nil {
		join.Stop()
	}
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 4096 {
		http.Error(w, "bad text", http.StatusBadRequest)
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 360)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

func (s *Server) handleMCStatus(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("addr")
	if addr == "" {
		addr = "127.0.0.1:25565"
	}
	if _, _, err := splitHostPort(addr); err != nil {
		writeError(w, err)
		return
	}
	st, err := mc.Probe(addr, 3*time.Second)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"version":  st.Version,
		"protocol": st.Protocol,
		"online":   st.Online,
		"max":      st.Max,
		"motd":     st.MOTD,
		"latency":  st.Latency.Milliseconds(),
	})
}

func splitHostPort(addr string) (string, int, error) {
	i := strings.LastIndex(addr, ":")
	if i <= 0 {
		return "", 0, fmt.Errorf("地址应形如 ip:port")
	}
	p, err := strconv.Atoi(addr[i+1:])
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, fmt.Errorf("端口非法")
	}
	return addr[:i], p, nil
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("请求体为空")
		}
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

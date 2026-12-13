//go:build windows

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"codex-proxy-launcher/internal/launcher"
	settings "codex-proxy-launcher/internal/options"
)

// HandshakeInfo 是 Daemon 启动后向 stdout 打印的单行握手信息，供 WPF GUI 建立连接。
type HandshakeInfo struct {
	ControlAddr string `json:"controlAddr"`
	RelayPort   uint16 `json:"relayPort"`
	Token       string `json:"token"`
	PID         int    `json:"pid"`
}

type Server struct {
	token       string
	manager     *SessionManager
	relay       *TCPRelay
	listener    net.Listener
	httpServer  *http.Server
	controlAddr string

	guardMu      sync.Mutex
	guardWatcher GuardController
}

// GuardController 解耦 Phase 3 的 DirectGuard 防直连控制器，避免循环依赖。
type GuardController interface {
	Configure(enabled bool, patterns []string, watch bool, onAlert func(string)) GuardStatus
	Status() GuardStatus
	ApplyElevated() (GuardStatus, error)
	Close()
}

type GuardStatus struct {
	Enabled    bool     `json:"enabled"`
	Monitoring bool     `json:"monitoring"`
	Active     int      `json:"active"`
	Pending    int      `json:"pending"`
	Patterns   []string `json:"patterns"`
	Matched    []string `json:"matched"`
	Error      string   `json:"error,omitempty"`
}

func NewServer(guardController GuardController) (*Server, error) {
	manager := NewSessionManager()
	relay, err := NewTCPRelay(manager)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		relay.Close()
		return nil, fmt.Errorf("listen control API: %w", err)
	}

	s := &Server{
		token:        generateRandomHex(24),
		manager:      manager,
		relay:        relay,
		listener:     ln,
		controlAddr:  ln.Addr().String(),
		guardWatcher: guardController,
	}

	mux := http.NewServeMux()
	// Hook DLL 内部回环接口
	mux.HandleFunc("/hook/fakeip", s.requireToken(s.handleHookFakeIP))
	mux.HandleFunc("/hook/register", s.requireToken(s.handleHookRegister))
	mux.HandleFunc("/hook/diag", s.requireToken(s.handleHookDiag))

	// WPF GUI 控制接口
	mux.HandleFunc("/api/health", s.requireToken(s.handleHealth))
	mux.HandleFunc("/api/timezones", s.requireToken(s.handleTimezones))
	mux.HandleFunc("/api/validate", s.requireToken(s.handleValidate))
	mux.HandleFunc("/api/test-proxy", s.requireToken(s.handleTestProxy))
	mux.HandleFunc("/api/launch", s.requireToken(s.handleLaunch))
	mux.HandleFunc("/api/attach", s.requireToken(s.handleAttach))
	mux.HandleFunc("/api/processes", s.requireToken(s.handleProcesses))
	mux.HandleFunc("/api/processes/running-by-path", s.requireToken(s.handleRunningByPath))
	mux.HandleFunc("/api/processes/terminate", s.requireToken(s.handleTerminate))
	mux.HandleFunc("/api/logs", s.requireToken(s.handleLogs))
	mux.HandleFunc("/api/logs/clear", s.requireToken(s.handleClearLogs))
	mux.HandleFunc("/api/events", s.requireToken(s.handleEvents))
	mux.HandleFunc("/api/guard/status", s.requireToken(s.handleGuardStatus))
	mux.HandleFunc("/api/guard/configure", s.requireToken(s.handleGuardConfigure))
	mux.HandleFunc("/api/guard/apply", s.requireToken(s.handleGuardApply))
	mux.HandleFunc("/api/shutdown", s.requireToken(s.handleShutdown))

	s.httpServer = &http.Server{Handler: mux}
	return s, nil
}

func (s *Server) Handshake() HandshakeInfo {
	return HandshakeInfo{
		ControlAddr: s.controlAddr,
		RelayPort:   s.relay.Port(),
		Token:       s.token,
		PID:         os.Getpid(),
	}
}

func (s *Server) Serve() error {
	err := s.httpServer.Serve(s.listener)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) Shutdown() {
	s.guardMu.Lock()
	if s.guardWatcher != nil {
		s.guardWatcher.Close()
	}
	s.guardMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.httpServer.Shutdown(ctx)
	_ = s.relay.Close()
}

// RunDaemon 启动常驻 Go 引擎，打印握手 JSON 后阻塞服务直到收到关闭指令或父 GUI 退出。
func RunDaemon(parentPID uint32, guardController GuardController) error {
	server, err := NewServer(guardController)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(server.Handshake()); err != nil {
		server.Shutdown()
		return err
	}
	if parentPID != 0 {
		go waitForParentExit(parentPID, func() {
			server.Shutdown()
		})
	}
	return server.Serve()
}

func (s *Server) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CPL-Token") != s.token && r.URL.Query().Get("token") != s.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"relayPort": s.relay.Port(),
		"pid":       os.Getpid(),
	})
}

func (s *Server) handleTimezones(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"timezones": settings.Timezones()})
}

func (s *Server) handleValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy                string   `json:"proxy"`
		Timezone             string   `json:"timezone"`
		Language             string   `json:"language"`
		StrictChildInjection *bool    `json:"strictChildInjection"`
		Chromium             bool     `json:"chromium"`
		Arguments            []string `json:"arguments"`
		FakeIPCIDR           string   `json:"fakeIpCidr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的校验请求"})
		return
	}
	if strings.TrimSpace(req.FakeIPCIDR) != "" {
		if _, _, err := ParseFakeIPCIDR(req.FakeIPCIDR); err != nil {
			writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
			return
		}
	}
	validated, err := launcher.ValidateGUIValues(req.Proxy, req.Timezone, req.Language, req.StrictChildInjection, req.Chromium, req.Arguments)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": validated})
}

func (s *Server) handleTestProxy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy     string `json:"proxy"`
		ProbeHost string `json:"probeHost"`
		ProbePort uint16 `json:"probePort"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的代理测试请求"})
		return
	}
	result := TestProxyConnectivity(r.Context(), req.Proxy, req.ProbeHost, req.ProbePort)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	var cfg SessionConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的启动请求"})
		return
	}

	// 软代理模式继续走轻量原生启动链路，不占用透明中继 Session
	if !strings.EqualFold(cfg.ProxyMode, "transparent") {
		proxyVal := cfg.Proxy
		if strings.EqualFold(cfg.ProxyMode, "off") {
			proxyVal = ""
		}
		errCode, err := launcher.LaunchFromGUI(
			cfg.Executable,
			cfg.PackageAppID,
			proxyVal,
			cfg.Timezone,
			cfg.Language,
			cfg.StrictChildInjection,
			cfg.Chromium,
			cfg.Arguments,
		)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error(), "errorCode": errCode})
			return
		}
		s.manager.EmitLog("info", "daemon", 0, "",
			fmt.Sprintf("launched %s in soft mode (proxy=%s)", filepath.Base(cfg.Executable), displayProxy(proxyVal)))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	// 透明代理模式：先检查是否已有运行实例（除非调用方要求直接启动）
	if cfg.PackageAppID == "" && cfg.Executable != "" {
		if running, err := FindRunningByPath(cfg.Executable); err == nil && len(running) > 0 {
			pids := make([]uint32, 0, len(running))
			for _, p := range running {
				pids = append(pids, p.PID)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"error":     fmt.Sprintf("目标应用已在运行 (PID %d)", running[0].PID),
				"errorCode": "target_already_running",
				"pids":      pids,
			})
			return
		}
	}

	sess, err := s.manager.CreateSession(cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	pid, err := LaunchTransparentExecutable(cfg, sess, s.controlAddr, s.token, s.relay.Port(), s.manager)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pid": pid, "sessionId": sess.ID})
}

func (s *Server) handleAttach(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIDs   []uint32      `json:"pids"`
		Config SessionConfig `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.PIDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请指定要热接管的进程 PID"})
		return
	}
	req.Config.ProxyMode = "transparent"
	req.Config.HotAttached = true
	sess, err := s.manager.CreateSession(req.Config)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	attached := 0
	var errs []string
	for _, pid := range req.PIDs {
		if err := HotAttachProcess(pid, req.Config, sess, s.controlAddr, s.token, s.relay.Port(), s.manager); err != nil {
			errs = append(errs, fmt.Sprintf("pid %d: %v", pid, err))
		} else {
			attached++
		}
	}
	if attached == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": strings.Join(errs, "; ")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"attached":  attached,
		"sessionId": sess.ID,
		"warnings":  errs,
	})
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	includeSystem := r.URL.Query().Get("system") == "1"
	resp := map[string]any{
		"managed": s.manager.SnapshotProcesses(),
	}
	if includeSystem {
		sysProcs, err := ListSystemProcesses(s.manager)
		if err != nil {
			resp["error"] = err.Error()
		} else {
			resp["system"] = sysProcs
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRunningByPath(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if strings.TrimSpace(path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing path"})
		return
	}
	running, err := FindRunningByPath(path)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": running})
}

func (s *Server) handleTerminate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIDs []uint32 `json:"pids"`
		All  bool     `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的结束进程请求"})
		return
	}
	pids := req.PIDs
	if req.All {
		for _, proc := range s.manager.SnapshotProcesses() {
			pids = append(pids, proc.PID)
		}
	}
	count, err := TerminatePIDs(pids)
	resp := map[string]any{"terminated": count}
	if err != nil {
		resp["warning"] = err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.manager.SnapshotLogs()})
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	s.manager.ClearLogs()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch := s.manager.Subscribe()
	defer s.manager.Unsubscribe(ch)

	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case evt, open := <-ch:
			if !open {
				return
			}
			if err := enc.Encode(evt); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleHookFakeIP(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	pidVal, _ := strconv.ParseUint(r.URL.Query().Get("pid"), 10, 32)
	if sid == "" || host == "" {
		http.Error(w, "missing sid or host", http.StatusBadRequest)
		return
	}
	sess, ok := s.manager.GetSession(sid)
	if !ok {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	ip := sess.FakeIP.Allocate(host)
	s.manager.EmitLog("info", "dns", uint32(pidVal), sid, fmt.Sprintf("FakeIP %s -> %s", host, ip.String()))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(ip.String()))
}

func (s *Server) handleHookRegister(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	pidVal, _ := strconv.ParseUint(r.URL.Query().Get("pid"), 10, 32)
	ppidVal, _ := strconv.ParseUint(r.URL.Query().Get("ppid"), 10, 32)
	arch := r.URL.Query().Get("arch")
	if sid == "" || pidVal == 0 {
		http.Error(w, "invalid register", http.StatusBadRequest)
		return
	}
	imagePath, detectedArch := queryProcessImageAndArch(uint32(pidVal))
	if arch == "" {
		arch = detectedArch
	}
	s.manager.RegisterProcess(sid, uint32(pidVal), uint32(ppidVal), arch, imagePath)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleHookDiag(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	pidVal, _ := strconv.ParseUint(r.URL.Query().Get("pid"), 10, 32)
	stage := r.URL.Query().Get("stage")
	errCode := r.URL.Query().Get("err")
	detail := r.URL.Query().Get("detail")
	level := "info"
	if errCode != "" && errCode != "0" {
		level = "error"
	}
	s.manager.EmitLog(level, "hook", uint32(pidVal), sid, fmt.Sprintf("stage=%s error=%s %s", stage, errCode, detail))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleGuardStatus(w http.ResponseWriter, r *http.Request) {
	s.guardMu.Lock()
	ctrl := s.guardWatcher
	s.guardMu.Unlock()
	if ctrl == nil {
		writeJSON(w, http.StatusOK, GuardStatus{})
		return
	}
	writeJSON(w, http.StatusOK, ctrl.Status())
}

func (s *Server) handleGuardConfigure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled  bool     `json:"enabled"`
		Patterns []string `json:"patterns"`
		Watch    bool     `json:"watch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的防直连配置"})
		return
	}
	s.guardMu.Lock()
	ctrl := s.guardWatcher
	s.guardMu.Unlock()
	if ctrl == nil {
		writeJSON(w, http.StatusOK, GuardStatus{})
		return
	}
	status := ctrl.Configure(req.Enabled, req.Patterns, req.Watch, func(msg string) {
		s.manager.BroadcastGuardAlert(msg)
	})
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleGuardApply(w http.ResponseWriter, r *http.Request) {
	s.guardMu.Lock()
	ctrl := s.guardWatcher
	s.guardMu.Unlock()
	if ctrl == nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": "DirectGuard 未初始化"})
		return
	}
	status, err := ctrl.ApplyElevated()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": status, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "ok": true})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Shutdown()
	}()
}

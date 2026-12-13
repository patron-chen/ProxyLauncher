package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const maxRetainedLogs = 2000

// SessionConfig 定义单个应用/热接管会话的网络与环境代理配置。
type SessionConfig struct {
	AppName              string   `json:"appName"`
	PresetName           string   `json:"presetName"`
	Executable           string   `json:"executable"`
	PackageAppID         string   `json:"packageAppId,omitempty"`
	ProxyMode            string   `json:"proxyMode"` // "soft" | "transparent" | "off"
	Proxy                string   `json:"proxy"`
	Timezone             string   `json:"timezone"`
	Language             string   `json:"language"`
	StrictChildInjection bool     `json:"strictChildInjection"`
	Chromium             bool     `json:"chromium"`
	Arguments            []string `json:"arguments,omitempty"`
	RemoteDnsFakeIP      bool     `json:"remoteDnsFakeIp"`
	BlockUDP             bool     `json:"blockUdp"`
	BlockIPv6            bool     `json:"blockIpv6"`
	FakeIPCIDR           string   `json:"fakeIpCidr,omitempty"`
	HotAttached          bool     `json:"hotAttached"`
}

// ManagedProcess 描述一个正在运行并受常驻引擎跟踪的进程。
type ManagedProcess struct {
	PID         uint32 `json:"pid"`
	ParentPID   uint32 `json:"parentPid"`
	SessionID   string `json:"sessionId"`
	AppName     string `json:"appName"`
	PresetName  string `json:"presetName"`
	Proxy       string `json:"proxy"`
	ProxyMode   string `json:"proxyMode"`
	ImagePath   string `json:"imagePath"`
	Arch        string `json:"arch"`
	HotAttached bool   `json:"hotAttached"`
	ActiveConns int64  `json:"activeConns"`
	TotalConns  int64  `json:"totalConns"`
	BytesUp     int64  `json:"bytesUp"`
	BytesDown   int64  `json:"bytesDown"`
	StartedAt   string `json:"startedAt"`
}

// LogEntry 为连接/FakeIP/Hook 诊断统一日志结构。
type LogEntry struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`    // "info" | "warn" | "error"
	Category  string `json:"category"` // "tcp" | "dns" | "hook" | "guard" | "relay" | "daemon"
	PID       uint32 `json:"pid"`
	SessionID string `json:"sessionId,omitempty"`
	Message   string `json:"message"`
}

// DaemonEvent 是推送给 GUI 的实时事件封包。
type DaemonEvent struct {
	Type      string           `json:"type"` // "log" | "processes" | "guard"
	Log       *LogEntry        `json:"log,omitempty"`
	Processes []ManagedProcess `json:"processes,omitempty"`
	GuardMsg  string           `json:"guardMsg,omitempty"`
}

type Session struct {
	ID         string
	Config     SessionConfig
	FakeIP     *FakeIPPool
	CreatedAt  time.Time

	mu          sync.Mutex
	pids        map[uint32]*ManagedProcess
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64
}

func (s *Session) AddConnection(pid uint32, delta int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if proc, ok := s.pids[pid]; ok {
		proc.ActiveConns += delta
		if proc.ActiveConns < 0 {
			proc.ActiveConns = 0
		}
		if delta > 0 {
			proc.TotalConns += delta
		}
	}
}

func (s *Session) AddBytes(up, down int64) {
	if up > 0 {
		s.bytesUp.Add(up)
	}
	if down > 0 {
		s.bytesDown.Add(down)
	}
}

type SessionManager struct {
	mu          sync.RWMutex
	sessions    map[string]*Session
	pidToSess   map[uint32]string
	logs        []LogEntry
	logSeq      atomic.Uint64
	subscribers map[chan DaemonEvent]struct{}
	subMu       sync.Mutex
}

func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions:    make(map[string]*Session),
		pidToSess:   make(map[uint32]string),
		logs:        make([]LogEntry, 0, 256),
		subscribers: make(map[chan DaemonEvent]struct{}),
	}
}

func generateRandomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func (m *SessionManager) CreateSession(cfg SessionConfig) (*Session, error) {
	pool, err := NewFakeIPPool(cfg.FakeIPCIDR)
	if err != nil {
		return nil, err
	}
	sess := &Session{
		ID:        generateRandomHex(12),
		Config:    cfg,
		FakeIP:    pool,
		CreatedAt: time.Now(),
		pids:      make(map[uint32]*ManagedProcess),
	}
	m.mu.Lock()
	m.sessions[sess.ID] = sess
	m.mu.Unlock()
	return sess, nil
}

func (m *SessionManager) GetSession(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	return s, ok
}

func (m *SessionManager) RegisterProcess(sessionID string, pid, parentPID uint32, arch, imagePath string) {
	if pid == 0 {
		return
	}
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return
	}
	sess.mu.Lock()
	if existing, exists := sess.pids[pid]; exists {
		if arch != "" {
			existing.Arch = arch
		}
		if imagePath != "" {
			existing.ImagePath = imagePath
		}
		sess.mu.Unlock()
		m.mu.Unlock()
		m.BroadcastProcesses()
		return
	}
	proc := &ManagedProcess{
		PID:         pid,
		ParentPID:   parentPID,
		SessionID:   sessionID,
		AppName:     sess.Config.AppName,
		PresetName:  sess.Config.PresetName,
		Proxy:       sess.Config.Proxy,
		ProxyMode:   sess.Config.ProxyMode,
		ImagePath:   imagePath,
		Arch:        arch,
		HotAttached: sess.Config.HotAttached,
		StartedAt:   time.Now().Format("15:04:05"),
	}
	sess.pids[pid] = proc
	sess.mu.Unlock()
	m.pidToSess[pid] = sessionID
	m.mu.Unlock()

	m.BroadcastProcesses()
	go m.watchProcessExit(sessionID, pid)
}

func (m *SessionManager) UnregisterProcess(sessionID string, pid uint32) {
	m.mu.Lock()
	delete(m.pidToSess, pid)
	if sess, ok := m.sessions[sessionID]; ok {
		sess.mu.Lock()
		delete(sess.pids, pid)
		empty := len(sess.pids) == 0
		sess.mu.Unlock()
		// 会话下所有进程都已退出时回收 Session（保留短窗口避免子进程交接竞态）
		if empty {
			go m.reapSessionIfEmpty(sessionID, 15*time.Second)
		}
	}
	m.mu.Unlock()
	m.BroadcastProcesses()
}

func (m *SessionManager) reapSessionIfEmpty(sessionID string, delay time.Duration) {
	time.Sleep(delay)
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return
	}
	sess.mu.Lock()
	empty := len(sess.pids) == 0
	sess.mu.Unlock()
	if empty {
		delete(m.sessions, sessionID)
	}
}

func (m *SessionManager) SnapshotProcesses() []ManagedProcess {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]ManagedProcess, 0, len(m.pidToSess))
	for _, sess := range m.sessions {
		sess.mu.Lock()
		up := sess.bytesUp.Load()
		down := sess.bytesDown.Load()
		for _, proc := range sess.pids {
			copyProc := *proc
			copyProc.BytesUp = up
			copyProc.BytesDown = down
			result = append(result, copyProc)
		}
		sess.mu.Unlock()
	}
	return result
}

func (m *SessionManager) IsPIDManaged(pid uint32) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.pidToSess[pid]
	return ok
}

func (m *SessionManager) EmitLog(level, category string, pid uint32, sessionID, message string) {
	entry := LogEntry{
		Seq:       m.logSeq.Add(1),
		Timestamp: time.Now().Format("15:04:05.000"),
		Level:     level,
		Category:  category,
		PID:       pid,
		SessionID: sessionID,
		Message:   message,
	}
	m.mu.Lock()
	if len(m.logs) >= maxRetainedLogs {
		copy(m.logs, m.logs[1:])
		m.logs[len(m.logs)-1] = entry
	} else {
		m.logs = append(m.logs, entry)
	}
	m.mu.Unlock()

	m.publish(DaemonEvent{Type: "log", Log: &entry})
}

func (m *SessionManager) SnapshotLogs() []LogEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]LogEntry, len(m.logs))
	copy(out, m.logs)
	return out
}

func (m *SessionManager) ClearLogs() {
	m.mu.Lock()
	m.logs = m.logs[:0]
	m.mu.Unlock()
}

func (m *SessionManager) BroadcastProcesses() {
	m.publish(DaemonEvent{
		Type:      "processes",
		Processes: m.SnapshotProcesses(),
	})
}

func (m *SessionManager) BroadcastGuardAlert(message string) {
	m.EmitLog("warn", "guard", 0, "", message)
	m.publish(DaemonEvent{Type: "guard", GuardMsg: message})
}

func (m *SessionManager) Subscribe() chan DaemonEvent {
	ch := make(chan DaemonEvent, 128)
	m.subMu.Lock()
	m.subscribers[ch] = struct{}{}
	m.subMu.Unlock()
	return ch
}

func (m *SessionManager) Unsubscribe(ch chan DaemonEvent) {
	m.subMu.Lock()
	delete(m.subscribers, ch)
	m.subMu.Unlock()
	close(ch)
}

func (m *SessionManager) publish(evt DaemonEvent) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for ch := range m.subscribers {
		select {
		case ch <- evt:
		default:
			// 订阅者消费滞后时丢弃旧推送，避免阻塞转发热路径
		}
	}
}

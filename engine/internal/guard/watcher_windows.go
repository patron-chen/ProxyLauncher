//go:build windows

package guard

import (
	"fmt"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"codex-proxy-launcher/internal/daemon"
)

const (
	fileNotifyChangeFileName = 0x00000001
	fileNotifyChangeDirName  = 0x00000002
)

var (
	procFindFirstChangeNotificationW = kernel32.NewProc("FindFirstChangeNotificationW")
	procFindNextChangeNotification   = kernel32.NewProc("FindNextChangeNotification")
	procFindCloseChangeNotification  = kernel32.NewProc("FindCloseChangeNotification")
	procCreateEventW                 = kernel32.NewProc("CreateEventW")
	procSetEvent                     = kernel32.NewProc("SetEvent")
	procWaitForMultipleObjects       = kernel32.NewProc("WaitForMultipleObjects")
)

// Controller 实现 daemon.GuardController，负责规则管理、差异计算与目录更新监听。
type Controller struct {
	mu           sync.Mutex
	enabled      bool
	watch        bool
	patterns     []string
	matched      []string
	watchRoots   []string
	activeRules  map[string]bool
	lastError    string
	onAlert      func(string)

	stopEvent    syscall.Handle
	watchDone    chan struct{}
}

func NewController() *Controller {
	return &Controller{
		activeRules: map[string]bool{},
	}
}

func (c *Controller) Configure(enabled bool, patterns []string, watch bool, onAlert func(string)) daemon.GuardStatus {
	c.mu.Lock()
	c.stopWatcherLocked()

	c.enabled = enabled
	c.watch = watch
	c.patterns = append([]string(nil), patterns...)
	c.onAlert = onAlert
	c.lastError = ""
	c.matched, c.watchRoots = ExpandPatterns(c.patterns)
	c.mu.Unlock()

	c.refreshActiveRules()

	c.mu.Lock()
	if c.enabled && c.watch && len(c.watchRoots) > 0 {
		c.startWatcherLocked(c.watchRoots)
	}
	status := c.buildStatusLocked()
	c.mu.Unlock()
	return status
}

func (c *Controller) Status() daemon.GuardStatus {
	c.refreshActiveRules()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.matched, _ = ExpandPatterns(c.patterns)
	return c.buildStatusLocked()
}

func (c *Controller) ApplyElevated() (daemon.GuardStatus, error) {
	c.mu.Lock()
	c.matched, c.watchRoots = ExpandPatterns(c.patterns)
	plan := GuardApplyPlan{
		Enabled:    c.enabled,
		BlockPaths: append([]string(nil), c.matched...),
	}
	c.mu.Unlock()

	err := LaunchElevatedGuardApply(plan)
	c.refreshActiveRules()

	c.mu.Lock()
	if err != nil {
		c.lastError = err.Error()
	} else {
		c.lastError = ""
	}
	status := c.buildStatusLocked()
	c.mu.Unlock()
	return status, err
}

func (c *Controller) Close() {
	c.mu.Lock()
	c.stopWatcherLocked()
	c.mu.Unlock()
}

func (c *Controller) refreshActiveRules() {
	rules, err := QueryActiveRuleNames()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.lastError = err.Error()
		return
	}
	c.activeRules = rules
}

func (c *Controller) buildStatusLocked() daemon.GuardStatus {
	activeCount := 0
	pendingCount := 0
	if c.enabled {
		desired := map[string]bool{}
		for _, p := range c.matched {
			name := RuleNameForPath(p)
			desired[name] = true
			if c.activeRules[name] {
				activeCount++
			} else {
				pendingCount++
			}
		}
		for existing := range c.activeRules {
			if !desired[existing] {
				pendingCount++
			}
		}
	} else {
		activeCount = len(c.activeRules)
		pendingCount = len(c.activeRules)
	}

	return daemon.GuardStatus{
		Enabled:    c.enabled,
		Monitoring: c.stopEvent != 0,
		Active:     activeCount,
		Pending:    pendingCount,
		Patterns:   append([]string(nil), c.patterns...),
		Matched:    append([]string(nil), c.matched...),
		Error:      c.lastError,
	}
}

func (c *Controller) startWatcherLocked(roots []string) {
	ev, _, _ := procCreateEventW.Call(0, 1, 0, 0)
	if ev == 0 {
		return
	}
	c.stopEvent = syscall.Handle(ev)
	done := make(chan struct{})
	c.watchDone = done

	rootsCopy := append([]string(nil), roots...)
	go c.watchLoop(c.stopEvent, rootsCopy, done)
}

func (c *Controller) stopWatcherLocked() {
	if c.stopEvent == 0 {
		return
	}
	ev := c.stopEvent
	done := c.watchDone
	c.stopEvent = 0
	c.watchDone = nil
	_, _, _ = procSetEvent.Call(uintptr(ev))
	c.mu.Unlock()
	if done != nil {
		<-done
	}
	_ = syscall.CloseHandle(ev)
	c.mu.Lock()
}

func (c *Controller) watchLoop(stopEvent syscall.Handle, roots []string, done chan struct{}) {
	defer close(done)

	handles := make([]syscall.Handle, 0, len(roots)+1)
	handles = append(handles, stopEvent)
	notifHandles := make([]syscall.Handle, 0, len(roots))

	for _, dir := range roots {
		// WaitForMultipleObjects 最多等待 64 个句柄
		if len(handles) >= 64 {
			break
		}
		ptr, err := syscall.UTF16PtrFromString(dir)
		if err != nil {
			continue
		}
		h, _, _ := procFindFirstChangeNotificationW.Call(
			uintptr(unsafe.Pointer(ptr)),
			1, // watch subtree
			fileNotifyChangeFileName|fileNotifyChangeDirName,
		)
		if h != 0 && h != uintptr(syscall.InvalidHandle) {
			handles = append(handles, syscall.Handle(h))
			notifHandles = append(notifHandles, syscall.Handle(h))
		}
	}
	defer func() {
		for _, h := range notifHandles {
			_, _, _ = procFindCloseChangeNotification.Call(uintptr(h))
		}
	}()

	if len(notifHandles) == 0 {
		return
	}

	for {
		res, _, _ := procWaitForMultipleObjects.Call(
			uintptr(len(handles)),
			uintptr(unsafe.Pointer(&handles[0])),
			0, // bWaitAll = FALSE
			syscall.INFINITE,
		)
		if res == 0 { // stopEvent triggered
			return
		}
		idx := int(res)
		if idx <= 0 || idx >= len(handles) {
			return
		}
		_, _, _ = procFindNextChangeNotification.Call(uintptr(handles[idx]))
		c.handleDirectoryChanged()
	}
}

func (c *Controller) handleDirectoryChanged() {
	c.mu.Lock()
	patterns := append([]string(nil), c.patterns...)
	prev := map[string]bool{}
	for _, p := range c.matched {
		prev[p] = true
	}
	onAlert := c.onAlert
	c.mu.Unlock()

	newMatched, _ := ExpandPatterns(patterns)
	added := make([]string, 0)
	for _, p := range newMatched {
		if !prev[p] {
			added = append(added, p)
		}
	}
	if len(added) == 0 {
		return
	}

	c.mu.Lock()
	c.matched = newMatched
	c.mu.Unlock()

	if onAlert != nil {
		names := make([]string, 0, len(added))
		for _, p := range added {
			names = append(names, filepath.Base(p))
		}
		onAlert(fmt.Sprintf("DirectGuard 检测到匹配目录新增程序 (%d 个): %s，请点击「应用防直连规则」授权写入防火墙", len(added), filepath.Join(names...)))
	}
}

package launcher

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const launcherLogFileName = "launcher-debug.log"

var logDebugMu sync.Mutex

func logDebug(format string, args ...interface{}) {
	logDebugMu.Lock()
	defer logDebugMu.Unlock()

	path := launcherLogPath()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()

	line := fmt.Sprintf(format, args...)
	fmt.Fprintf(file, "%s %s\n", time.Now().Format("2006-01-02 15:04:05.000"), line)
}

func launcherLogPath() string {
	if executable, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(executable), launcherLogFileName)
	}
	if cwd, err := os.Getwd(); err == nil {
		return filepath.Join(cwd, launcherLogFileName)
	}
	return launcherLogFileName
}

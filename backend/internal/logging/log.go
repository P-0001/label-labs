// Package logging writes <userData>/logs/YYYY-MM-DD.log with 30-day
// retention. The backend and the renderer (through LogWrite) share one file
// per day.
package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	logRetention   = 30 * 24 * time.Hour
	dateLayout     = "2006-01-02"
	lineDateLayout = "2006-01-02 15:04:05.000"
	logDirName     = "logs"
	logPerm        = 0755
	logFilePerm    = 0644
	lineLayout     = "[%s] [%s] [%s] %s\n"
)

var (
	mu      sync.Mutex
	logDir  string
	curDate string
	file    *os.File
)

// Init sets the log directory under userDataPath and prunes expired logs.
func Init(userDataPath string) {
	mu.Lock()
	defer mu.Unlock()
	logDir = filepath.Join(userDataPath, logDirName)
	_ = os.MkdirAll(logDir, logPerm)
	cleanupOldLogs()
}

func cleanupOldLogs() {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-logRetention)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".log" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(logDir, e.Name()))
		}
	}
}

func ensureFile() {
	today := time.Now().Format(dateLayout)
	if file != nil && curDate == today {
		return
	}
	if file != nil {
		_ = file.Close()
		file = nil
	}
	curDate = today
	f, err := os.OpenFile(filepath.Join(logDir, today+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, logFilePerm)
	if err == nil {
		file = f
	}
}

func write(level, category, msg string) {
	mu.Lock()
	defer mu.Unlock()
	if logDir == "" {
		return
	}
	ensureFile()
	line := fmt.Sprintf(lineLayout, time.Now().Format(lineDateLayout), level, category, msg)
	if file != nil {
		_, _ = file.WriteString(line)
	}
}

// Debug appends a DEBUG line to today's log file.
func Debug(cat, msg string) { write("DEBUG", cat, msg) }

// Info appends an INFO line to today's log file.
func Info(cat, msg string) { write("INFO", cat, msg) }

// Warn appends a WARN line to today's log file.
func Warn(cat, msg string) { write("WARN", cat, msg) }

// Error appends an ERROR line to today's log file.
func Error(cat, msg string) { write("ERROR", cat, msg) }

// Dir returns the log directory, or "" before Init.
func Dir() string { return logDir }

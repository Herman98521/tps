package main

import (
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type logEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

var (
	logMu  sync.Mutex
	logBuf []logEntry
)

const logCap = 1000

var secretParamRe = regexp.MustCompile(`(?i)(sign|token|key|cookie|password|passwd|uid|seid|cid|kid|authorization|apikey)=([^&\s"']+)`)
var bearerRe = regexp.MustCompile(`(?i)(bearer|apikey)\s+[A-Za-z0-9._\-]+`)
var urlCredRe = regexp.MustCompile(`(://[^:/@\s]+):([^@\s]+)@`)

// sanitizeLog masks secrets: URL params, bearer tokens, and known secret values.
func sanitizeLog(s string) string {
	s = secretParamRe.ReplaceAllString(s, "$1=***")
	s = bearerRe.ReplaceAllString(s, "$1 ***")
	s = urlCredRe.ReplaceAllString(s, "$1:***@")
	for _, v := range []string{appPassword, os.Getenv("TPDB_API_KEY"), os.Getenv("PROXY_PASSWORD"), os.Getenv("QBITTORRENT_PASSWORD")} {
		if len(v) >= 6 {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	if pool != nil {
		for _, v := range []string{getSetting("tpdb_key", ""), cookie115(), getSettingDB("proxy_pass"), getSettingDB("qb_pass")} {
			if len(v) >= 6 {
				s = strings.ReplaceAll(s, v, "***")
			}
		}
	}
	return s
}

func appLog(level, format string, args ...any) {
	msg := sanitizeLog(fmt.Sprintf(format, args...))
	e := logEntry{Time: time.Now().Format("2006-01-02 15:04:05"), Level: level, Msg: msg}
	logMu.Lock()
	logBuf = append(logBuf, e)
	if len(logBuf) > logCap {
		logBuf = logBuf[len(logBuf)-logCap:]
	}
	logMu.Unlock()
	log.Printf("[%s] %s", level, msg)
}

func logInfo(format string, args ...any)  { appLog("INFO", format, args...) }
func logWarn(format string, args ...any)  { appLog("WARN", format, args...) }
func logError(format string, args ...any) { appLog("ERROR", format, args...) }

func recentLogs() []logEntry {
	logMu.Lock()
	defer logMu.Unlock()
	out := make([]logEntry, len(logBuf))
	copy(out, logBuf)
	return out
}

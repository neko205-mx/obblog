package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"obblog/internal/gitsync"
)

const gitLogLimit = 20
const maxGitLogDetail = 20 * 1024

var gitLogMu sync.Mutex

type gitLogEntry struct {
	Time      time.Time `json:"time"`
	Operation string    `json:"operation"`
	Detail    string    `json:"detail"`
}

func readGitLogs(dir string) ([]gitLogEntry, error) {
	entries := []gitLogEntry{}
	f, err := os.Open(filepath.Join(dir, "git-diagnostics.json"))
	if os.IsNotExist(err) {
		return entries, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	if len(entries) > gitLogLimit {
		entries = entries[:gitLogLimit]
	}
	return entries, nil
}

func saveGitLog(dir, operation, detail string) {
	if detail == "" {
		return
	}
	gitLogMu.Lock()
	defer gitLogMu.Unlock()
	if err := appendGitLog(dir, gitLogEntry{time.Now().UTC(), operation, detail}); err != nil {
		log.Printf("保存 Git 诊断失败: %v", err)
	}
}

func appendGitLog(dir string, entry gitLogEntry) error {
	entries, err := readGitLogs(dir)
	if err != nil {
		return err
	}
	entries = append([]gitLogEntry{entry}, entries...)
	if len(entries) > gitLogLimit {
		entries = entries[:gitLogLimit]
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".git-diagnostics-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = json.NewEncoder(f).Encode(entries); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "git-diagnostics.json"))
}

func collectGitDiagnostic(detail *string) func(string) {
	return func(message string) {
		if len(*detail)+len(message)+2 > maxGitLogDetail {
			if !strings.HasSuffix(*detail, "[诊断已截断]") {
				*detail += "\n[诊断已截断]"
			}
			return
		}
		if *detail != "" {
			*detail += "\n\n"
		}
		*detail += message
	}
}

func (a *App) observeGit(w http.ResponseWriter, r *http.Request, next http.Handler) {
	operations := map[string]string{
		"/admin/api/git": "检查远端", "/admin/api/git/pull": "拉取", "/admin/api/git/push": "推送",
		"/admin/api/note": "笔记读写", "/admin/api/asset": "附件读写", "/admin/api/publication": "发布",
		"/admin/api/publications/batch": "批量发布", "/admin/api/publications/refresh": "刷新发布副本", "/admin/api/import/typecho/apply": "导入 Typecho",
	}
	operation := operations[r.URL.Path]
	if a.git == nil || operation == "" {
		next.ServeHTTP(w, r)
		return
	}
	var detail string
	defer func() { saveGitLog(a.dataDir, operation, detail) }()
	next.ServeHTTP(w, r.WithContext(gitsync.WithDiagnostics(r.Context(), collectGitDiagnostic(&detail))))
}

func (a *App) gitLogs(w http.ResponseWriter, r *http.Request) {
	gitLogMu.Lock()
	entries, err := readGitLogs(a.dataDir)
	gitLogMu.Unlock()
	if err != nil {
		fail(w, 500, "无法读取 Git 诊断")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/export") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="ob-vault-git.log"`)
		for _, e := range entries {
			fmt.Fprintf(w, "%s · %s\n%s\n\n", e.Time.Format(time.RFC3339), e.Operation, e.Detail)
		}
		return
	}
	respond(w, struct {
		Logs []gitLogEntry `json:"logs"`
	}{entries})
}

func (a *App) gitLogRoutes(mux *http.ServeMux) {
	for _, path := range []string{"/admin/api/git/logs", "/admin/api/git/logs/export"} {
		mux.Handle("GET "+path, a.gate(http.HandlerFunc(a.gitLogs)))
	}
}

package web

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"obblog/internal/updater"
	"obblog/internal/version"
)

// updateInstall downloads, verifies and stages a release. Restarting is a
// separate call so a failed restart does not read as a failed download.
func (a *App) updateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "方法不允许")
		return
	}
	if !a.updateInstallEnabled() {
		fail(w, http.StatusConflict, "当前运行模式不支持安装更新")
		return
	}

	a.installMu.Lock()
	if a.installing {
		a.installMu.Unlock()
		fail(w, http.StatusConflict, "更新正在进行中")
		return
	}
	a.installing = true
	a.installMu.Unlock()
	defer func() {
		a.installMu.Lock()
		a.installing = false
		a.installMu.Unlock()
	}()

	release, err := a.updates.Latest(r.Context())
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if !version.Newer(release.Tag, version.Version) {
		fail(w, http.StatusConflict, "当前已是最新版本")
		return
	}

	installer := &updater.Installer{Dir: a.updateDir()}
	path, err := installer.Install(r.Context(), release)
	if err != nil {
		log.Printf("update install: %v", err)
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	log.Printf("update staged: %s at %s", release.Tag, path)
	respond(w, map[string]any{"ok": true, "version": release.Tag, "path": path, "restartRequired": true})
}

// The launcher and the installer share the same data volume.
func (a *App) updateDir() string { return filepath.Join(a.dataDir, "bin") }

func (a *App) updateInstallEnabled() bool {
	return !a.testMode && a.vault != nil && a.dataDir != ""
}

// updateRestart replaces the current process with the staged binary.
func (a *App) updateRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "方法不允许")
		return
	}
	if !a.updateInstallEnabled() {
		fail(w, http.StatusConflict, "当前运行模式不支持安装更新")
		return
	}
	path := updateBinaryPath(a.updateDir())
	if path == "" {
		fail(w, http.StatusConflict, "没有待启动的更新包")
		return
	}

	exe, err := os.Executable()
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法定位当前程序")
		return
	}
	args := append([]string{path}, os.Args[1:]...)
	env := os.Environ()

	respond(w, map[string]any{"ok": true, "restarting": true})
	// Flush before exec: the response must reach the browser, because this
	// process is about to stop existing.
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(time.Second)
		log.Printf("restarting into %s (from %s)", path, exe)
		if err := syscall.Exec(path, args, env); err != nil {
			log.Printf("exec %s: %v", path, err)
		}
	}()
}

// updateBinaryPath returns the staged binary if it looks runnable.
func updateBinaryPath(dir string) string {
	path := filepath.Join(dir, "obblog")
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return ""
	}
	return path
}

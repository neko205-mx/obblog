package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"obblog/internal/account"
	"obblog/internal/config"
)

const (
	recoveryTTL      = 10 * time.Minute
	maxPending       = 128
	maxAccountIPs    = 1024
	maxAccountWork   = 4
	recoveryPath     = "/admin/recover"
	recoveryCookie   = "obvault_recovery"
	recoveryReset    = "reset-password"
	recoveryEnroll   = "enroll-recovery-key"
	passwordChanged  = "change-password"
	recoveryDisabled = "disable-recovery-key"
)

type accountState struct {
	proxy    netip.Addr
	pending  map[string]recoveryChallenge
	attempts map[netip.Addr]accountAttempts
	busy     int
}

type accountAttempts struct {
	until   time.Time
	public  int
	private int
}

type recoveryChallenge struct {
	settings    *config.Config // immutable snapshot; replaced by every configuration commit
	kind        string
	key         config.RecoverySettings
	fingerprint string
	binding     [32]byte
	expires     time.Time
	text        string
}

type recoveryResponse struct {
	ChallengeID string    `json:"challengeId"`
	Challenge   string    `json:"challenge"`
	Command     string    `json:"command"`
	Fingerprint string    `json:"fingerprint"`
	Origin      string    `json:"origin"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// SetTrustedRecoveryProxy adds one proxy peer to the loopback proxies. Call
// before serving when a private container bridge changes the actual peer IP.
func (rt *Runtime) SetTrustedRecoveryProxy(ip netip.Addr) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.account.proxy = ip.Unmap()
}

func (rt *Runtime) accountRoutes(w http.ResponseWriter, r *http.Request) bool {
	method := http.MethodPost
	var handler http.HandlerFunc
	switch r.URL.Path {
	case recoveryPath:
		method = http.MethodGet
		handler = rt.recoveryPage
	case "/admin/recover.js", "/admin/recover.css", "/admin/recovery-controls.mjs":
		method = http.MethodGet
		handler = func(w http.ResponseWriter, r *http.Request) {
			(&App{}).static(w, r, strings.TrimPrefix(r.URL.Path, "/admin/"))
		}
	case recoveryPath + "/challenge":
		handler = rt.beginPasswordRecovery
	case recoveryPath + "/complete":
		handler = rt.completePasswordRecovery
	case "/admin/api/account/password":
		handler = rt.changePassword
	case "/admin/api/account/recovery/challenge":
		handler = rt.beginRecoveryEnrollment
	case "/admin/api/account/recovery/complete":
		handler = rt.completeRecoveryEnrollment
	case "/admin/api/account/recovery":
		method = http.MethodDelete
		handler = rt.disableRecovery
	default:
		return false
	}
	if r.Method != method && !(method == http.MethodGet && r.Method == http.MethodHead) {
		w.Header().Set("Allow", method)
		fail(w, http.StatusMethodNotAllowed, "方法不允许")
		return true
	}
	handler(w, r)
	return true
}

func (rt *Runtime) recoveryPage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := rt.accountSnapshot(w, r, false); ok {
		(&App{}).static(w, r, "recover.html")
	}
}

func (rt *Runtime) accountSnapshot(w http.ResponseWriter, r *http.Request, private bool) (*config.Config, [32]byte, bool) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if rt.closed {
		fail(w, http.StatusServiceUnavailable, "服务已关闭")
		return nil, [32]byte{}, false
	}
	if private {
		if rt.app == nil || !rt.app.authenticated(r) {
			fail(w, http.StatusUnauthorized, "请先登录后台")
			return nil, [32]byte{}, false
		}
		return rt.settings, cookieBinding(r, rt.app.sessionCookieName()), true
	}
	if rt.settings == nil {
		fail(w, http.StatusNotFound, "密码恢复不可用")
		return nil, [32]byte{}, false
	}
	return rt.settings, cookieBinding(r, rt.recoveryCookieName()), true
}

func cookieBinding(r *http.Request, name string) [32]byte {
	if cookie, err := r.Cookie(name); err == nil && len(cookie.Value) <= 128 {
		return sha256.Sum256([]byte(cookie.Value))
	}
	return [32]byte{}
}

func (rt *Runtime) recoveryCookieName() string {
	if rt.origins.secureAdmin() {
		if rt.testMode {
			return "__Host-" + recoveryCookie + "_test"
		}
		return "__Host-" + recoveryCookie
	}
	if rt.testMode {
		return recoveryCookie + "_test"
	}
	return recoveryCookie
}

func (rt *Runtime) setRecoveryCookie(w http.ResponseWriter, origin, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: rt.recoveryCookieName(), Value: value, Path: rt.origins.cookiePath(recoveryPath),
		MaxAge: age, Secure: strings.HasPrefix(origin, "https://"), HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

func peerAddress(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

// Caller holds rt.mu. Do not trust forwarded headers from arbitrary peers.
func (rt *Runtime) trustedAccountProxy(peer netip.Addr) bool {
	return peer.IsLoopback() || (peer.IsValid() && peer == rt.account.proxy)
}

func (rt *Runtime) requireRecoveryOrigin(w http.ResponseWriter, r *http.Request, pinned string) string {
	rt.mu.RLock()
	trusted := rt.trustedAccountProxy(peerAddress(r))
	rt.mu.RUnlock()
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := r.Header.Values("X-Forwarded-Proto"); trusted && len(proto) > 0 {
		// A malformed or ambiguous proxy header must not fall back to HTTP.
		if len(proto) != 1 {
			fail(w, http.StatusForbidden, "无法确定恢复站点协议")
			return ""
		}
		scheme = strings.ToLower(strings.TrimSpace(proto[0]))
	}
	origin := config.RecoveryOrigin(scheme, r.Host)
	values := r.Header.Values("Origin")
	if origin == "" || len(values) != 1 || values[0] != origin || (pinned != "" && pinned != origin) {
		fail(w, http.StatusForbidden, "站点地址不匹配，请核对协议、域名和端口")
		return ""
	}
	return origin
}

// A bounded per-IP budget limits current-password guesses and challenge abuse.
// A separate global concurrency cap bounds expensive PGP and PBKDF2 work.
func (rt *Runtime) accountWork(w http.ResponseWriter, r *http.Request, private bool) (func(), bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := time.Now()
	peer := peerAddress(r)
	if rt.trustedAccountProxy(peer) && r.TLS == nil {
		if forwarded := r.Header.Values("X-Forwarded-For"); len(forwarded) > 0 {
			last := forwarded[len(forwarded)-1]
			if ip, err := netip.ParseAddr(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])); err == nil && ip.Zone() == "" {
				peer = ip.Unmap()
			}
		}
	}
	if peer.Is6() {
		// Privacy addresses from one IPv6 network share one budget.
		peer = netip.PrefixFrom(peer, 64).Masked().Addr()
	}
	for ip, a := range rt.account.attempts {
		if !now.Before(a.until) {
			delete(rt.account.attempts, ip)
		}
	}
	a, exists := rt.account.attempts[peer]
	if rt.account.busy >= maxAccountWork || (!exists && len(rt.account.attempts) >= maxAccountIPs) ||
		(private && a.private >= 10) || (!private && a.public >= 24) {
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusTooManyRequests, "账户操作过于频繁，请稍后再试")
		return nil, false
	}
	if !exists {
		a.until = now.Add(time.Minute)
	}
	if private {
		a.private++
	} else {
		a.public++
	}
	if rt.account.attempts == nil {
		rt.account.attempts = make(map[netip.Addr]accountAttempts)
	}
	rt.account.attempts[peer] = a
	rt.account.busy++
	return func() {
		rt.mu.Lock()
		rt.account.busy--
		rt.mu.Unlock()
	}, true
}

func randomRecoveryValue() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (rt *Runtime) issueRecovery(w http.ResponseWriter, r *http.Request, settings *config.Config, key config.RecoverySettings, fingerprint, kind string, previous [32]byte) {
	id := randomRecoveryValue()
	now := time.Now()
	expires := now.Add(recoveryTTL).UTC().Truncate(time.Second)
	var browserToken string
	binding := previous
	if kind == recoveryReset {
		browserToken = randomRecoveryValue()
		binding = sha256.Sum256([]byte(browserToken))
	}
	challenge := fmt.Sprintf("OBVAULT-PASSWORD-RECOVERY/v1\noperation: %s\norigin: %s\nfingerprint: %s\nnonce: %s\nexpires-at: %s",
		kind, key.Origin, fingerprint, id, expires.Format(time.RFC3339))
	var command strings.Builder
	command.WriteString("printf '%s\\n'")
	for line := range strings.SplitSeq(challenge, "\n") {
		command.WriteByte(' ')
		command.WriteString(shellWord(line))
	}
	command.WriteString(" | gpg --local-user " + shellWord(fingerprint) + " --digest-algo SHA512 --clearsign --output -")

	rt.mu.Lock()
	if rt.closed || rt.settings != settings || (kind == recoveryEnroll && !rt.app.authenticated(r)) {
		rt.mu.Unlock()
		fail(w, http.StatusConflict, "账户状态已变化，请重试")
		return
	}
	for nonce, pending := range rt.account.pending {
		if !now.Before(pending.expires) || pending.settings != settings ||
			(pending.kind == kind && previous != [32]byte{} && pending.binding == previous) {
			delete(rt.account.pending, nonce)
		}
	}
	if len(rt.account.pending) >= maxPending {
		rt.mu.Unlock()
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusTooManyRequests, "恢复请求过多，请稍后再试")
		return
	}
	if rt.account.pending == nil {
		rt.account.pending = make(map[string]recoveryChallenge)
	}
	rt.account.pending[id] = recoveryChallenge{settings: settings, kind: kind, key: key, fingerprint: fingerprint, binding: binding, expires: expires, text: challenge}
	rt.mu.Unlock()

	if kind == recoveryReset {
		rt.setRecoveryCookie(w, key.Origin, browserToken, int(recoveryTTL/time.Second))
	}
	respond(w, recoveryResponse{ChallengeID: id, Challenge: challenge, Command: command.String(), Fingerprint: fingerprint, Origin: key.Origin, ExpiresAt: expires})
}

func (rt *Runtime) beginPasswordRecovery(w http.ResponseWriter, r *http.Request) {
	settings, previous, ok := rt.accountSnapshot(w, r, false)
	if !ok {
		return
	}
	key := settings.Recovery
	if key.PublicKey == "" {
		fail(w, http.StatusNotFound, "此站点未启用 PGP 密码恢复")
		return
	}
	if rt.requireRecoveryOrigin(w, r, key.Origin) == "" {
		return
	}
	var input struct{}
	if !decodeSettingsJSON(w, r, &input, 1024, "无效的恢复请求") {
		return
	}
	done, ok := rt.accountWork(w, r, false)
	if !ok {
		return
	}
	defer done()
	_, fingerprint, err := account.NormalizeRecoveryPublicKey(key.PublicKey)
	if err != nil {
		fail(w, http.StatusInternalServerError, "恢复公钥不可用")
		return
	}
	rt.issueRecovery(w, r, settings, key, fingerprint, recoveryReset, previous)
}

func (rt *Runtime) beginRecoveryEnrollment(w http.ResponseWriter, r *http.Request) {
	settings, binding, ok := rt.accountSnapshot(w, r, true)
	if !ok {
		return
	}
	origin := rt.requireRecoveryOrigin(w, r, "")
	if origin == "" {
		return
	}
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		PublicKey       string `json:"publicKey"`
	}
	if !decodeSettingsJSON(w, r, &input, 6*account.MaxRecoveryPublicKey+8<<10, "无效的恢复公钥请求") {
		return
	}
	done, ok := rt.accountWork(w, r, true)
	if !ok {
		return
	}
	defer done()
	if !verifyCurrentPassword(w, settings, input.CurrentPassword) {
		return
	}
	key, fingerprint, err := account.NormalizeRecoveryPublicKey(input.PublicKey)
	if err != nil {
		fail(w, http.StatusBadRequest, "请输入一把有效的 OpenPGP 公钥（不是私钥）")
		return
	}
	rt.issueRecovery(w, r, settings, config.RecoverySettings{PublicKey: key, Origin: origin}, fingerprint, recoveryEnroll, binding)
}

func verifyCurrentPassword(w http.ResponseWriter, settings *config.Config, password string) bool {
	if !account.Verify(settings.PasswordHash, password) {
		fail(w, http.StatusForbidden, "当前密码不正确")
		return false
	}
	return true
}

type recoveryProof struct {
	ChallengeID   string `json:"challengeId"`
	SignedMessage string `json:"signedMessage"`
}

func (rt *Runtime) checkRecovery(w http.ResponseWriter, settings *config.Config, binding [32]byte, origin, kind string, proof recoveryProof) (recoveryChallenge, bool) {
	rt.mu.RLock()
	pending, ok := rt.account.pending[proof.ChallengeID]
	rt.mu.RUnlock()
	now := time.Now()
	if !ok || binding == ([32]byte{}) || subtle.ConstantTimeCompare(pending.binding[:], binding[:]) != 1 ||
		pending.settings != settings || !now.Before(pending.expires) || pending.kind != kind || pending.key.Origin != origin {
		fail(w, http.StatusBadRequest, "挑战无效、已过期或不属于当前浏览器，请重新申请")
		return recoveryChallenge{}, false
	}
	if err := account.VerifyRecoverySignature(pending.key.PublicKey, pending.text, proof.SignedMessage, now); err != nil {
		fail(w, http.StatusForbidden, "PGP 签名或签名文本无效，请签署本次挑战")
		return recoveryChallenge{}, false
	}
	return pending, true
}

func (rt *Runtime) completeRecoveryEnrollment(w http.ResponseWriter, r *http.Request) {
	settings, binding, ok := rt.accountSnapshot(w, r, true)
	if !ok {
		return
	}
	origin := rt.requireRecoveryOrigin(w, r, "")
	if origin == "" {
		return
	}
	var proof recoveryProof
	if !decodeSettingsJSON(w, r, &proof, 6*account.MaxRecoverySignedMessage+4096, "无效的签名请求") {
		return
	}
	done, ok := rt.accountWork(w, r, true)
	if !ok {
		return
	}
	defer done()
	pending, ok := rt.checkRecovery(w, settings, binding, origin, recoveryEnroll, proof)
	if !ok {
		return
	}
	next := *settings
	next.Recovery = pending.key
	if rt.saveAccount(w, r, settings, &next, recoveryEnroll, proof.ChallengeID, pending) {
		respond(w, map[string]any{"ok": true, "fingerprint": pending.fingerprint, "origin": origin})
	}
}

func (rt *Runtime) completePasswordRecovery(w http.ResponseWriter, r *http.Request) {
	settings, binding, ok := rt.accountSnapshot(w, r, false)
	if !ok {
		return
	}
	if settings.Recovery.PublicKey == "" {
		fail(w, http.StatusNotFound, "此站点未启用 PGP 密码恢复")
		return
	}
	origin := rt.requireRecoveryOrigin(w, r, settings.Recovery.Origin)
	if origin == "" {
		return
	}
	var input struct {
		recoveryProof
		NewPassword  string `json:"newPassword"`
		Confirmation string `json:"confirmation"`
	}
	if !decodeSettingsJSON(w, r, &input, 6*account.MaxRecoverySignedMessage+16<<10, "无效的密码恢复请求") ||
		!checkNewPassword(w, input.NewPassword, input.Confirmation) {
		return
	}
	done, ok := rt.accountWork(w, r, false)
	if !ok {
		return
	}
	defer done()
	pending, ok := rt.checkRecovery(w, settings, binding, origin, recoveryReset, input.recoveryProof)
	if ok {
		rt.replacePassword(w, r, settings, input.NewPassword, recoveryReset, input.ChallengeID, pending)
	}
}

func (rt *Runtime) changePassword(w http.ResponseWriter, r *http.Request) {
	settings, _, ok := rt.accountSnapshot(w, r, true)
	if !ok {
		return
	}
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
		Confirmation    string `json:"confirmation"`
	}
	if !decodeSettingsJSON(w, r, &input, 20<<10, "无效的密码请求") ||
		!checkNewPassword(w, input.NewPassword, input.Confirmation) {
		return
	}
	done, ok := rt.accountWork(w, r, true)
	if !ok {
		return
	}
	defer done()
	if verifyCurrentPassword(w, settings, input.CurrentPassword) {
		rt.replacePassword(w, r, settings, input.NewPassword, passwordChanged, "", recoveryChallenge{})
	}
}

func checkNewPassword(w http.ResponseWriter, password, confirmation string) bool {
	if password != confirmation {
		fail(w, http.StatusBadRequest, "两次输入的密码不一致")
		return false
	}
	if err := account.ValidatePassword(password); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (rt *Runtime) replacePassword(w http.ResponseWriter, r *http.Request, settings *config.Config, password, kind, challengeID string, pending recoveryChallenge) {
	hash, err := account.Hash(password)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法生成密码摘要")
		return
	}
	next := *settings
	next.PasswordHash = hash
	if rt.saveAccount(w, r, settings, &next, kind, challengeID, pending) {
		if kind == recoveryReset {
			rt.setRecoveryCookie(w, pending.key.Origin, "", -1)
		}
		respond(w, map[string]any{"ok": true, "redirect": "/admin/login"})
	}
}

func (rt *Runtime) disableRecovery(w http.ResponseWriter, r *http.Request) {
	settings, _, ok := rt.accountSnapshot(w, r, true)
	if !ok || rt.requireRecoveryOrigin(w, r, "") == "" {
		return
	}
	var input struct {
		CurrentPassword string `json:"currentPassword"`
	}
	if !decodeSettingsJSON(w, r, &input, 8<<10, "无效的移除请求") {
		return
	}
	done, ok := rt.accountWork(w, r, true)
	if !ok {
		return
	}
	defer done()
	if !verifyCurrentPassword(w, settings, input.CurrentPassword) {
		return
	}
	next := *settings
	next.Recovery = config.RecoverySettings{}
	if rt.saveAccount(w, r, settings, &next, recoveryDisabled, "", recoveryChallenge{}) {
		respond(w, map[string]bool{"ok": true})
	}
}

// Writes share configure's lock and lock order. Recheck the snapshot and
// proof under the write lock, and change in-memory authentication only after
// the atomic save succeeds. A failed save leaves the proof retryable.
func (rt *Runtime) saveAccount(w http.ResponseWriter, r *http.Request, previous, next *config.Config, kind, challengeID string, pending recoveryChallenge) bool {
	if !rt.installMu.TryLock() {
		fail(w, http.StatusConflict, "配置保存中，请稍候")
		return false
	}
	defer rt.installMu.Unlock()
	unlock, ok := rt.lockConfiguration(w)
	if !ok {
		return false
	}
	defer unlock()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed || rt.settings != previous {
		fail(w, http.StatusConflict, "账户状态已变化，请重新操作")
		return false
	}
	if kind != recoveryReset && !rt.app.authenticated(r) {
		fail(w, http.StatusUnauthorized, "请先登录后台")
		return false
	}
	if challengeID != "" && (rt.account.pending[challengeID] != pending || !time.Now().Before(pending.expires)) {
		fail(w, http.StatusConflict, "挑战已失效，请重新申请")
		return false
	}
	if err := config.Save(rt.dir, next, false); err != nil {
		log.Printf("save administrator account: %v", err)
		fail(w, http.StatusInternalServerError, "账户配置保存失败，请检查目录权限或磁盘空间")
		return false
	}
	rt.settings = next
	clear(rt.account.pending)
	if kind == recoveryReset || kind == passwordChanged {
		a := rt.app
		a.auth.mu.Lock()
		a.auth.passwordHash = next.PasswordHash
		clear(a.auth.sessions)
		a.auth.failed = 0
		a.auth.window = time.Time{}
		a.auth.mu.Unlock()
		a.clearSessionCookie(w, r)
	}
	log.Printf("administrator account: %s succeeded", kind)
	return true
}

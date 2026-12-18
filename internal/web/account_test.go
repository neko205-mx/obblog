package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	openpgp "github.com/ProtonMail/go-crypto/openpgp/v2"

	"obblog/internal/account"
	"obblog/internal/config"
)

const testRecoveryOrigin = "https://vault.example.test"
const recoveredPassword = "recovered-password-123"

type recoverySigner struct {
	public string
	key    *packet.PrivateKey
}

func newRecoverySigner(t *testing.T) recoverySigner {
	t.Helper()
	entity, err := openpgp.NewEntity("Recovery test", "", "recovery@example.test", &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	w, err := armor.Encode(&b, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := entity.Serialize(w); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return recoverySigner{public: b.String(), key: entity.PrivateKey}
}

func (s recoverySigner) sign(t *testing.T, text string) string {
	t.Helper()
	var b strings.Builder
	w, err := clearsign.Encode(&b, s.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func requestAccount(rt *Runtime, method, endpoint string, cookie *http.Cookie, body any, change ...func(*http.Request)) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, testRecoveryOrigin+endpoint, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", testRecoveryOrigin)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for _, f := range change {
		f(r)
	}
	w := httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, r)
	return w
}

func beginEnrollment(t *testing.T, rt *Runtime, cookie *http.Cookie, s recoverySigner) recoveryResponse {
	t.Helper()
	w := requestAccount(rt, "POST", "/admin/api/account/recovery/challenge", cookie, map[string]string{"currentPassword": testPassword, "publicKey": s.public})
	return decodePageResponse[recoveryResponse](t, w, 200)
}

func enrollRecovery(t *testing.T, rt *Runtime, cookie *http.Cookie, s recoverySigner) recoveryResponse {
	t.Helper()
	challenge := beginEnrollment(t, rt, cookie, s)
	w := requestAccount(rt, "POST", "/admin/api/account/recovery/complete", cookie, recoveryProof{ChallengeID: challenge.ChallengeID, SignedMessage: s.sign(t, challenge.Challenge)})
	if w.Code != 200 {
		t.Fatalf("bind recovery key: %d %s", w.Code, w.Body.String())
	}
	return challenge
}

func beginRecovery(t *testing.T, rt *Runtime, previous *http.Cookie) (recoveryResponse, *http.Cookie) {
	t.Helper()
	w := requestAccount(rt, "POST", recoveryPath+"/challenge", previous, struct{}{})
	challenge := decodePageResponse[recoveryResponse](t, w, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != rt.recoveryCookieName() || cookies[0].Path != recoveryPath ||
		!cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Domain != "" || cookies[0].MaxAge <= 0 {
		t.Fatalf("unsafe recovery cookie: %+v", cookies)
	}
	if challenge.ChallengeID == "" || challenge.Fingerprint == "" || challenge.Origin != testRecoveryOrigin ||
		!challenge.ExpiresAt.After(time.Now()) || strings.Contains(challenge.Command, "\n") ||
		!strings.Contains(challenge.Command, "--clearsign") || !strings.Contains(challenge.Command, challenge.Fingerprint) {
		t.Fatalf("challenge lacks a usable terminal command: %+v", challenge)
	}
	return challenge, cookies[0]
}

func resetBody(challenge recoveryResponse, signed string) map[string]string {
	return map[string]string{"challengeId": challenge.ChallengeID, "signedMessage": signed, "newPassword": recoveredPassword, "confirmation": recoveredPassword}
}

func TestRecoveryEnrollmentRequiresCurrentPasswordAndSameSession(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	signer := newRecoverySigner(t)
	if w := requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{}); w.Code != 404 {
		t.Fatal("recovery enabled by default", w.Code)
	}
	cookie, otherSession := testSession(rt.app), testSession(rt.app)
	for _, tc := range []struct {
		cookie   *http.Cookie
		password string
		want     int
	}{{nil, testPassword, 401}, {cookie, "not-the-current-password", 403}} {
		w := requestAccount(rt, "POST", "/admin/api/account/recovery/challenge", tc.cookie, map[string]string{"currentPassword": tc.password, "publicKey": signer.public})
		if w.Code != tc.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	challenge := beginEnrollment(t, rt, cookie, signer)
	if c, err := config.Load(rt.dir); err != nil || c.Recovery.PublicKey != "" {
		t.Fatal("an unproved recovery key was persisted", err)
	}
	proof := recoveryProof{ChallengeID: challenge.ChallengeID, SignedMessage: signer.sign(t, challenge.Challenge)}
	for _, session := range []*http.Cookie{nil, otherSession} {
		if w := requestAccount(rt, "POST", "/admin/api/account/recovery/complete", session, proof); w.Code == 200 {
			t.Fatal("another session enrolled a key")
		}
	}
	var w *httptest.ResponseRecorder
	w = requestAccount(rt, "POST", "/admin/api/account/recovery/complete", cookie, proof)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestAccount(rt, "GET", "/admin/api/settings", cookie, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), challenge.Fingerprint) || strings.Contains(w.Body.String(), "PGP PUBLIC KEY BLOCK") {
		t.Fatal("unexpected settings metadata", w.Code, w.Body.String())
	}
	reset, browser := beginRecovery(t, rt, nil)
	// Capture what the copyable shell command sends to GPG without accessing
	// any of the user's real local keyrings during this test.
	printed, err := exec.Command("sh", "-c", "gpg() { cat; }\n"+reset.Command).Output()
	if err != nil || string(printed) != reset.Challenge+"\n" {
		t.Fatalf("copyable command did not feed the exact challenge to GPG: %v", err)
	}
	w = requestAccount(rt, "DELETE", "/admin/api/account/recovery", cookie, map[string]string{"currentPassword": testPassword})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := requestAccount(rt, "POST", recoveryPath+"/complete", browser, resetBody(reset, signer.sign(t, reset.Challenge))); w.Code != 404 {
		t.Fatal("removing the key did not revoke outstanding challenges", w.Code)
	}
}

func TestRecoveryKeyRotationHonorsConfigLock(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	cookie := testSession(rt.app)
	first, replacement := newRecoverySigner(t), newRecoverySigner(t)
	enrollRecovery(t, rt, cookie, first)
	stale, browser := beginRecovery(t, rt, nil)
	before := *rt.settings
	challenge := beginEnrollment(t, rt, cookie, replacement)
	proof := recoveryProof{ChallengeID: challenge.ChallengeID, SignedMessage: replacement.sign(t, challenge.Challenge)}
	finish := func() *httptest.ResponseRecorder {
		return requestAccount(rt, "POST", "/admin/api/account/recovery/complete", cookie, proof)
	}
	unlock, ok := rt.lockConfiguration(httptest.NewRecorder())
	if !ok {
		t.Fatal("could not reserve config lock")
	}
	w := finish()
	if w.Code != http.StatusConflict {
		t.Fatalf("expected configuration lock conflict, got %d", w.Code)
	}
	if c, err := config.Load(rt.dir); err != nil || *c != before || *rt.settings != before {
		t.Fatal("blocked key rotation modified account state", err)
	}
	if _, err := os.Stat(filepath.Join(rt.dir, "setup.lock")); err != nil {
		t.Fatal("key rotation removed another writer's lock", err)
	}
	unlock()
	if w := finish(); w.Code != 200 {
		t.Fatal("failed to retry after releasing the lock", w.Code)
	}
	if w := requestAccount(rt, "POST", recoveryPath+"/complete", browser, resetBody(stale, first.sign(t, stale.Challenge))); w.Code != 400 {
		t.Fatal("old challenge survived key rotation", w.Code)
	}
	fresh, _ := beginRecovery(t, rt, nil)
	if fresh.Fingerprint != challenge.Fingerprint || fresh.Fingerprint == stale.Fingerprint {
		t.Fatal("new recovery challenge does not use the replacement key")
	}
}

func TestPGPRecoveryProofIsBrowserBoundExpiresAndCommitsOnce(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	oldSession, otherSession := testSession(rt.app), testSession(rt.app)
	signer := newRecoverySigner(t)
	enrollRecovery(t, rt, oldSession, signer)
	first, browser := beginRecovery(t, rt, nil)
	other, secondBrowser := beginRecovery(t, rt, nil)
	proof := resetBody(first, signer.sign(t, first.Challenge))
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
		body   map[string]string
		want   int
	}{
		{"no cookie", nil, proof, 400},
		{"different browser", secondBrowser, proof, 400},
		{"wrong challenge text", browser, resetBody(first, signer.sign(t, other.Challenge)), 403},
		{"wrong signing key", browser, resetBody(first, newRecoverySigner(t).sign(t, first.Challenge)), 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := requestAccount(rt, "POST", recoveryPath+"/complete", tc.cookie, tc.body)
			if w.Code != tc.want {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
	rt.mu.Lock()
	expired := rt.account.pending[first.ChallengeID]
	expired.expires = time.Now().Add(-time.Second)
	rt.account.pending[first.ChallengeID] = expired
	rt.mu.Unlock()
	if w := requestAccount(rt, "POST", recoveryPath+"/complete", browser, proof); w.Code != 400 {
		t.Fatal("expired proof accepted", w.Code)
	}
	otherProof := resetBody(other, signer.sign(t, other.Challenge))
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			results <- requestAccount(rt, "POST", recoveryPath+"/complete", secondBrowser, otherProof)
		}()
	}
	close(start)
	var success int
	for range 2 {
		w := <-results
		if w.Code == 200 {
			success++
			for _, c := range w.Result().Cookies() {
				if c.MaxAge >= 0 || c.Value != "" {
					t.Fatal("recovery minted a login or kept a challenge", c)
				}
			}
		} else if w.Code != 400 && w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if success != 1 {
		t.Fatalf("same proof had %d successful commits", success)
	}
	if w := requestAccount(rt, "POST", recoveryPath+"/complete", secondBrowser, otherProof); w.Code != 400 {
		t.Fatal("replay was accepted", w.Code)
	}
	for _, c := range []*http.Cookie{oldSession, otherSession} {
		if w := runtimeRequest(rt, "GET", "/admin/api/settings", c, nil); w.Code != 401 {
			t.Fatal("old login session still authorized", w.Code)
		}
	}
	if w := runtimeRequest(rt, "POST", "/admin/api/login", nil, map[string]string{"password": testPassword}); w.Code != 401 {
		t.Fatal("old password still authorized", w.Code)
	}
	runtimeLogin(t, rt, recoveredPassword)
}

func TestPasswordRecoveryWorksWithoutVaultAndRetriesAfterSaveFailure(t *testing.T) {
	data, vault := filepath.Join(t.TempDir(), "data"), t.TempDir()
	rt := configuredRuntime(t, vault, data)
	const credentials = "git-test-recovery-credential"
	if w := runtimeRequest(rt, "POST", "/admin/api/settings", testSession(rt.app), setupInput{Mode: "existing", Vault: vault, Token: credentials}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	const note = "# Published before losing the vault\n"
	if err := os.WriteFile(filepath.Join(vault, "before.md"), []byte(note), 0600); err != nil {
		t.Fatal(err)
	}
	article := publishForTest(t, rt.app, "before.md", nil)
	signer := newRecoverySigner(t)
	enrollRecovery(t, rt, testSession(rt.app), signer)
	stale, staleBrowser := beginRecovery(t, rt, nil)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(vault, vault+"-unmounted"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Rename(vault+"-unmounted", vault); err != nil {
			t.Error(err)
		}
	})
	broken, err := OpenRuntime(data)
	if err != nil || broken.problem == "" || broken.app.vault != nil {
		t.Fatalf("did not start in missing-vault state: %v", err)
	}
	t.Cleanup(func() { broken.Close() })
	if w := requestAccount(broken, "GET", recoveryPath, nil, nil); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
		w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
		t.Fatal("the public recovery entry disappeared", w.Code, w.Header())
	}
	if w := requestAccount(broken, "POST", recoveryPath+"/complete", staleBrowser, resetBody(stale, signer.sign(t, stale.Challenge))); w.Code != 400 {
		t.Fatal("pre-restart challenge was reusable", w.Code)
	}
	challenge, browser := beginRecovery(t, broken, nil)
	proof := resetBody(challenge, signer.sign(t, challenge.Challenge))
	before := *broken.settings
	if err := os.Rename(data, data+"-offline"); err != nil {
		t.Fatal(err)
	}
	w := requestAccount(broken, "POST", recoveryPath+"/complete", browser, proof)
	if err := os.Rename(data+"-offline", data); err != nil {
		t.Fatal(err)
	}
	if w.Code != 500 {
		t.Fatal("disk failure reported success", w.Code, w.Body.String())
	}
	oldSession := runtimeLogin(t, broken, testPassword)
	w = requestAccount(broken, "POST", recoveryPath+"/complete", browser, proof)
	if w.Code != 200 {
		t.Fatal("proof was not retryable after write failure", w.Code, w.Body.String())
	}
	after, err := config.Load(data)
	if err != nil || !account.Verify(after.PasswordHash, recoveredPassword) {
		t.Fatal("new password was not persisted", err)
	}
	if before.PasswordHash == after.PasswordHash {
		t.Fatal("password hash was not replaced")
	}
	before.PasswordHash = after.PasswordHash
	if before != *after || after.Credentials.Token != credentials {
		t.Fatal("reset modified recovery, Git credentials, or other settings")
	}
	if w := runtimeRequest(broken, "GET", "/admin/api/settings", oldSession, nil); w.Code != 401 {
		t.Fatal("old session still works after successful retry", w.Code)
	}
	cookie := runtimeLogin(t, broken, recoveredPassword)
	if w := runtimeRequest(broken, "GET", "/admin/settings", cookie, nil); w.Code != 200 || broken.problem == "" || broken.app.vault != nil {
		t.Fatal("password reset disrupted the missing-vault workbench", w.Code)
	}
	if w := runtimeRequest(broken, "GET", article.URL, nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Published before losing the vault") {
		t.Fatal("reset disrupted the published copy", w.Code)
	}
	if current, err := os.ReadFile(filepath.Join(vault+"-unmounted", "before.md")); err != nil || string(current) != note {
		t.Fatal("reset touched the source note", err)
	}
}

func TestHTTPRecoveryRoundTrip(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	server := httptest.NewServer(rt.Handler())
	defer server.Close()
	client := server.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.Jar = jar
	request := func(method, path string, input any, want int) recoveryResponse {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", server.URL)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d, want %d", path, res.StatusCode, want)
		}
		for _, c := range res.Cookies() {
			if c.Name == rt.recoveryCookieName() && (c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != recoveryPath) {
				t.Fatal("incorrect recovery cookie over HTTP")
			}
		}
		var data recoveryResponse
		if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	signer := newRecoverySigner(t)
	request("POST", "/admin/api/login", map[string]string{"password": testPassword}, 200)
	enroll := request("POST", "/admin/api/account/recovery/challenge", map[string]string{"currentPassword": testPassword, "publicKey": signer.public}, 200)
	if enroll.Origin != server.URL || !strings.Contains(enroll.Challenge, "origin: "+server.URL+"\n") {
		t.Fatal("HTTP enrollment did not bind the browser origin")
	}
	request("POST", "/admin/api/account/recovery/complete", recoveryProof{enroll.ChallengeID, signer.sign(t, enroll.Challenge)}, 200)
	saved, err := config.Load(rt.dir)
	if err != nil || saved.Recovery.Origin != server.URL {
		t.Fatal("HTTP binding was not persisted", err)
	}
	// Recovery begins without an administrator session.
	request("POST", "/admin/api/logout", struct{}{}, 200)
	challenge := request("POST", recoveryPath+"/challenge", struct{}{}, 200)
	if challenge.Origin != server.URL {
		t.Fatal("HTTP recovery lost the binding")
	}
	request("POST", recoveryPath+"/complete", resetBody(challenge, signer.sign(t, challenge.Challenge)), 200)
	request("POST", "/admin/api/login", map[string]string{"password": testPassword}, 401)
	request("POST", "/admin/api/login", map[string]string{"password": recoveredPassword}, 200)
	request("DELETE", "/admin/api/account/recovery", map[string]string{"currentPassword": recoveredPassword}, 200)
	request("POST", recoveryPath+"/challenge", struct{}{}, 404)
}

func TestRecoveryRejectsUntrustedForwardingAndWrongOrigin(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	enrollRecovery(t, rt, testSession(rt.app), newRecoverySigner(t))
	proxy := func(r *http.Request) {
		r.TLS = nil
		r.RemoteAddr = "192.0.2.5:37892"
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	w := requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{}, proxy)
	if w.Code != 403 {
		t.Fatal("request trusted spoofed proxy header", w.Code)
	}
	rt.SetTrustedRecoveryProxy(netip.MustParseAddr("192.0.2.5"))
	w = requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{}, proxy)
	if w.Code != 200 {
		t.Fatal("trusted proxy transport refused", w.Code, w.Body.String())
	}
	for name, alter := range map[string]func(*http.Request){
		"cross-origin": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"different host": func(r *http.Request) {
			r.Host = "other.example.test"
			r.Header.Set("Origin", "https://other.example.test")
		},
		"missing origin":         func(r *http.Request) { r.Header.Del("Origin") },
		"mismatched host":        func(r *http.Request) { r.Host = "other.example.test" },
		"HTTP with HTTPS origin": func(r *http.Request) { r.TLS = nil },
		"HTTP on HTTPS binding": func(r *http.Request) {
			r.TLS = nil
			r.Header.Set("Origin", "http://"+r.Host)
		},
		"ambiguous forwarding": func(r *http.Request) {
			proxy(r)
			r.Header.Add("X-Forwarded-Proto", "http")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{}, alter)
			if w.Code != 403 {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

func TestPasswordChangeRejectsOldSettingsEntryAndPreservesRecovery(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	cookie := testSession(rt.app)
	w := runtimeRequest(rt, "POST", "/admin/api/settings", cookie, map[string]string{"mode": "existing", "vault": rt.settings.Vault, "password": recoveredPassword, "confirmation": recoveredPassword})
	if w.Code != 400 {
		t.Fatal("old settings endpoint still permits changing the password", w.Code)
	}
	signer := newRecoverySigner(t)
	enrollRecovery(t, rt, cookie, signer)
	stale, browser := beginRecovery(t, rt, nil)
	key := rt.settings.Recovery
	input := map[string]string{"currentPassword": "wrong", "newPassword": recoveredPassword, "confirmation": recoveredPassword}
	w = runtimeRequest(rt, "POST", "/admin/api/account/password", cookie, input)
	if w.Code != 403 {
		t.Fatal("valid session without current password changed password", w.Code)
	}
	input["currentPassword"] = testPassword
	w = runtimeRequest(rt, "POST", "/admin/api/account/password", cookie, input)
	if w.Code != 200 || rt.settings.Recovery != key {
		t.Fatal("normal password change did not retain recovery configuration", w.Code)
	}
	if w := requestAccount(rt, "POST", recoveryPath+"/complete", browser, resetBody(stale, signer.sign(t, stale.Challenge))); w.Code != 400 {
		t.Fatal("normal password change did not revoke old recovery proof", w.Code)
	}
	fresh := runtimeLogin(t, rt, recoveredPassword)
	w = runtimeRequest(rt, "POST", "/admin/api/settings", fresh, setupInput{Mode: "existing", Vault: t.TempDir()})
	if w.Code != 200 || rt.settings.Recovery != key {
		t.Fatal("changing the vault lost the recovery certificate", w.Code, w.Body.String())
	}
}

func TestPublicRecoveryRateLimit(t *testing.T) {
	rt := configuredRuntime(t, t.TempDir(), t.TempDir())
	enrollRecovery(t, rt, testSession(rt.app), newRecoverySigner(t))
	for range 24 {
		w := requestAccount(rt, "POST", recoveryPath+"/complete", nil, map[string]string{"newPassword": recoveredPassword, "confirmation": recoveredPassword})
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{})
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("public attempts not throttled", w.Code, w.Header())
	}
	w = requestAccount(rt, "POST", recoveryPath+"/challenge", nil, struct{}{}, func(r *http.Request) { r.RemoteAddr = "192.0.2.10:1234" })
	if w.Code != 200 {
		t.Fatal("one IP exhausted other clients' attempt budget", w.Code, w.Body.String())
	}
}

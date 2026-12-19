package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const readerHost = "https://blog.example.test"
const managerHost = "https://manage.example.test"

func originCall(rt *Runtime, site, method, path, origin string, cookie *http.Cookie, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, site+path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, r)
	return w
}

func managerLogin(t *testing.T, rt *Runtime) *http.Cookie {
	t.Helper()
	w := originCall(rt, managerHost, "POST", "/admin/api/login", managerHost, nil, map[string]string{"password": testPassword})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c := w.Result().Cookies()[0]
	if !strings.HasPrefix(c.Name, "__Host-") || c.Path != "/" || c.Domain != "" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("bad session scope")
	}
	return c
}

func TestSplitOrigins(t *testing.T) {
	rt, _ := runtimeForTest(t)
	for _, pair := range [][2]string{{readerHost, ""}, {readerHost, readerHost + ":8443"}, {"http://blog.example.test", "http://admin.example.test"}, {readerHost + "/", managerHost}, {readerHost + "#x", managerHost}, {"https://user@blog.example.test", managerHost}, {"https://blog.example.test.", managerHost}, {"http://127.0.0.1:8080", "http://127.0.0.1:8081"}} {
		if rt.ConfigureOrigins(pair[0], pair[1], "") == nil {
			t.Fatal(pair)
		}
	}
	if err := rt.ConfigureOrigins(readerHost, managerHost, ""); err != nil {
		t.Fatal(err)
	}
	if w := originCall(rt, readerHost, "GET", "/install/api/state", "", nil, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := originCall(rt, managerHost, "GET", "/install/api/state", "", nil, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	cfg := installInput{setupInput: setupInput{Mode: "existing", Vault: t.TempDir()}, Password: testPassword, Confirmation: testPassword}
	for _, bad := range []string{"", readerHost, "null", "http://manage.example.test"} {
		if w := originCall(rt, managerHost, "POST", "/install/api/configure", bad, nil, cfg); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w := originCall(rt, managerHost, "POST", "/install/api/configure", managerHost, nil, cfg); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c := managerLogin(t, rt)
	for _, path := range []string{"/admin/", "/admin/api/vault", "/admin/login", "/admin/recover", "/admin/api/account/recovery", "/install/api/state", "/admin/theme-preview/default", "/admin/api/test/stop", "/admin/api/settings", "/admin/api/themes"} {
		for _, method := range []string{"GET", "POST"} {
			if w := originCall(rt, readerHost, method, path, readerHost, c, nil); w.Code != 404 || len(w.Result().Cookies()) != 0 {
				t.Fatal(method, path, w.Code)
			}
		}
	}
	for _, bad := range []string{"", readerHost, "null", "https://manage.example.test:8443"} {
		if w := originCall(rt, managerHost, "POST", "/admin/api/logout", bad, c, nil); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w := originCall(rt, managerHost, "GET", "/admin/api/vault", "", c, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := originCall(rt, readerHost, "GET", "/", "", nil, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := originCall(rt, managerHost, "GET", "/archives?tag=go", "", c, nil); w.Code != 303 || w.Header().Get("Location") != readerHost+"/archives?tag=go" {
		t.Fatal(w.Code, w.Header())
	}
	for _, site := range []string{"https://unknown.test", "http://manage.example.test", "https://blog.example.test:8443"} {
		if w := originCall(rt, site, "GET", "/admin/", "", c, nil); w.Code != 421 {
			t.Fatal(site, w.Code)
		}
	}
}

func TestSplitOriginProxy(t *testing.T) {
	rt, _ := runtimeForTest(t)
	if err := rt.ConfigureOrigins(readerHost, managerHost, "192.0.2.7"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		peer, proto string
		want        int
	}{{"192.0.2.7", "https", 200}, {"192.0.2.8", "https", 421}, {"127.0.0.1", "http,https", 421}, {"127.0.0.1", "https", 200}} {
		r := httptest.NewRequest("GET", "http://manage.example.test/install/api/state", nil)
		r.RemoteAddr = tc.peer + ":6000"
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		w := httptest.NewRecorder()
		rt.Handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
}

package gitsync

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"unicode"
)

type diagnosticKey struct{}

// WithDiagnostics collects sanitized failures in the calling operation.
func WithDiagnostics(ctx context.Context, sink func(string)) context.Context {
	return context.WithValue(ctx, diagnosticKey{}, sink)
}

type diagnosticBuffer struct {
	text      []byte
	truncated bool
}

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	n := min(len(p), 16*1024-len(b.text))
	b.text = append(b.text, p[:n]...)
	b.truncated = b.truncated || n < len(p)
	return len(p), nil
}

var (
	diagnosticURL    = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s<>"']+`)
	diagnosticSecret = regexp.MustCompile(`(?i)(?:gh[pousr]_[a-z0-9_]+|github_pat_[a-z0-9_]+|(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|password|token)\s*[:=].*)`)
)

func (c Credentials) diagnosticText(raw string) string {
	if c.Token != "" {
		user := c.Username
		if user == "" {
			user = "x-access-token"
		}
		for _, secret := range []string{base64.StdEncoding.EncodeToString([]byte(user + ":" + c.Token)), url.PathEscape(c.Token), url.QueryEscape(c.Token), c.Token} {
			raw = strings.ReplaceAll(raw, secret, "[已隐藏]")
		}
	}
	raw = diagnosticURL.ReplaceAllStringFunc(raw, func(value string) string {
		u, err := url.Parse(value)
		if err != nil || u.Host == "" {
			return "[URL 已隐藏]"
		}
		u.User = nil
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		return u.String()
	})
	raw = diagnosticSecret.ReplaceAllString(raw, "[已隐藏]")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, raw))
}

func (c Credentials) reportFailure(ctx context.Context, name string, err error, stderr diagnosticBuffer) {
	sink, ok := ctx.Value(diagnosticKey{}).(func(string))
	if !ok || err == nil {
		return
	}
	// These exit statuses are expected predicates, not failed commands.
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 && (name == "merge-base" || name == "check-ignore") {
		return
	}
	reason := err.Error()
	if ctx.Err() != nil {
		reason = ctx.Err().Error()
	}
	raw := string(stderr.text)
	if stderr.truncated {
		if end := strings.LastIndexByte(raw, '\n'); end >= 0 {
			raw = raw[:end]
		} else {
			raw = ""
		}
	}
	detail := c.diagnosticText(raw)
	if stderr.truncated {
		detail += "\n[输出已截断]"
	}
	if detail == "" {
		sink(fmt.Sprintf("git %s: %s", name, c.diagnosticText(reason)))
		return
	}
	sink(fmt.Sprintf("git %s: %s\n%s", name, c.diagnosticText(reason), detail))
}

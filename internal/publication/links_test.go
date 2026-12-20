package publication

import (
	"strings"
	"testing"
)

func TestValidLink(t *testing.T) {
	const base = "https://blog.example/"
	limit := base + strings.Repeat("x", 2048-len(base))
	for _, s := range []string{limit, base + "旅行?q=山间#photo", "https://[::1]:65535/a%20b", "https://blog.example:1"} {
		if !ValidLink(s, false) || !ValidLink(s, true) {
			t.Errorf("valid HTTPS URL rejected: %q", s)
		}
	}
	for _, s := range []string{"/", "/archives?tag=Go#tags", "/pages/intro", "/图片/山间.png"} {
		if !ValidLink(s, true) || ValidLink(s, false) {
			t.Errorf("unexpected local link policy: %q", s)
		}
	}
	for _, s := range []string{
		"", "relative", "http://blog.example", "https://", "https://user@blog.example/", "javascript:void(0)",
		"//blog.example", "/%2Fblog.example", "/%5Cfoo", "/a%0Db", "/a\nb", "/a\u3000b", "/a\\b",
		"https://blog.example:", "https://blog.example:0", "https://blog.example:65536", "https://blog.example:abc",
		base + "bad%", base + "\xff", base + "%5c", base + "%00", limit + "x", "/" + strings.Repeat("文", 683),
	} {
		if ValidLink(s, true) || ValidLink(s, false) {
			t.Errorf("invalid link accepted: %q", s)
		}
	}
}

package markdown

import (
	"fmt"
	"strings"
	"testing"
)

func TestPublicFieldsLiteralBoundary(t *testing.T) {
	m, err := ExtractPublicationFrontMatter([]byte(`---
cover: '[[private.png]]'
series: Private
publicFields:
  summary: Some summary
  sticky: true
  format: image
  cover: {publishAttachment: img/photo.png}
  series: Go
  score: 4.5
  show: false
---
`))
	if err != nil || m.Summary != "Some summary" || !m.Sticky || m.Format != "image" || m.CoverAttachment != "img/photo.png" || len(m.Fields) != 3 || m.Fields["series"] != "Go" || m.Fields["score"] != 4.5 || m.Fields["show"] != false {
		t.Fatal(m, err)
	}
	for _, value := range []string{`*secret`, `{series: *secret}`, `{<<: *secret}`, `{cover: {publishAttachment: *secret}}`, `{cover: {publishAttachment: photo.png, other: 1}}`, `{summary: hi, summary: duplicate}`, `{format: mystery}`, `{sticky: "true"}`, `{series: [one, two]}`, `{score: .inf}`, `{constructor: x}`, `{summary: ` + strings.Repeat("a", 1025) + `}`, "{}\npublicFields: {}"} {
		if _, err := ExtractPublicationFrontMatter([]byte("---\nprivate: &secret secret.png\npublicFields: " + value + "\n---\n")); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
}

func TestPublicFieldsCount(t *testing.T) {
	var input strings.Builder
	input.WriteString("---\npublicFields:\n  sticky: false\n")
	for i := range 129 {
		fmt.Fprintf(&input, "  field%d: true\n", i)
		if i < 127 {
			continue
		}
		meta, err := ExtractPublicationFrontMatter([]byte(input.String() + "---\n"))
		if i == 127 && (err != nil || len(meta.Fields) != 128) || i == 128 && err == nil {
			t.Fatal(i, err)
		}
	}
}

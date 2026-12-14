package markdown

import (
	"strings"
	"testing"
)

func TestMarkdownMath(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want, reject []string
	}{
		{"inline and wiki", `Euler: $e^{i\pi}+1=0$ and [[Link]] together.`, []string{"Euler:", "<math", "<msup>", `class="internal-link"`, "together."}, nil},
		{"display", "Before\n\n$$\n\\frac{a}{b}\n$$\n\nAfter", []string{"Before", `class="math-block"`, `display="block"`, "<mfrac>", "After"}, nil},
		{"single line block", "$$a^2+b^2=c^2$$", []string{`display="block"`, "<msup>"}, nil},
		{"list", "- First $a$\n- Second $b$", []string{"<li>", "<mi>a</mi>", "<mi>b</mi>"}, nil},
		{"currency and inline code", "Price $5 and $6; code `$x^2$`.", []string{"$5", "$6", "<code>$x^2$</code>"}, []string{"<math", "math-error"}},
		{"unclosed", "An unclosed $formula stays text.", []string{"$formula"}, []string{"<math"}},
		{"fenced code", "```\n$x^2$\n```", []string{"$x^2$"}, []string{"<math"}},
		{"escaped dollar", `Costs \$5 total.`, []string{"$5"}, []string{"<math"}},
		{"error source", `Broken $\frac{a}{b$ here.`, []string{"math-error", `\frac{a}{b`}, nil},
		{"escaped formula", `$\text{<script>alert(1)</script>}$`, []string{"&lt;script&gt;"}, []string{"<script>"}},
		{"escaped error", `$x^{<script>$`, []string{"math-error", "&lt;script&gt;"}, []string{"<script>"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Render([]byte(tc.source), "欢迎.md", snapshot())
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.want {
				if !strings.Contains(result.HTML, part) {
					t.Errorf("missing %q in %s", part, result.HTML)
				}
			}
			for _, part := range tc.reject {
				if strings.Contains(result.HTML, part) {
					t.Errorf("unexpected %q in %s", part, result.HTML)
				}
			}
		})
	}
}

func TestFormulaDoesNotCreateGraphEdges(t *testing.T) {
	metadata := Extract([]byte(`$\text{[[notalink]] #nottag}$`))
	if len(metadata.Links) != 0 || len(metadata.Tags) != 0 {
		t.Fatalf("unexpected graph metadata: %+v", metadata)
	}
}

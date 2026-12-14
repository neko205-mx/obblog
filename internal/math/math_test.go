package math

import (
	"strings"
	"testing"
)

func TestRenderMathML(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   []string
	}{
		{"x", []string{`<math xmlns="http://www.w3.org/1998/Math/MathML"><mrow><mi>x</mi></mrow></math>`}},
		{"abc", []string{"<mi>a</mi><mi>b</mi><mi>c</mi>"}},
		{`\sin x`, []string{"<mo>sin</mo>"}},
		{"x^2", []string{"<msup>", "<mn>2</mn>"}},
		{"x_i", []string{"<msub>", "<mi>i</mi>"}},
		{"x_i^2", []string{"<msubsup>", "<mi>i</mi>", "<mn>2</mn>"}},
		{"x^{2}_{i}", []string{"<msubsup>", "<mi>i</mi>", "<mn>2</mn>"}},
		{"x^{2n}", []string{"<msup>", "<mn>2</mn>", "<mi>n</mi>"}},
		// A multi-letter base needs a single mrow, or the browser drops the exponent.
		{"mc^2", []string{"<msup><mrow><mi>m</mi><mi>c</mi></mrow><mn>2</mn></msup>"}},
		{`\frac{a}{b}`, []string{"<mfrac>", "<mi>a</mi>", "<mi>b</mi>"}},
		{`\binom{n}{k}`, []string{`linethickness="0"`}},
		{`\sqrt{x}`, []string{"<msqrt>"}},
		{`\sqrt[3]{x}`, []string{"<mroot>", "<mn>3</mn>"}},
		{`\sum_{i=1}^{n} i`, []string{"<munderover>", `<mo movablelimits="true">∑</mo>`, "<mrow><mi>i</mi><mo>=</mo><mn>1</mn></mrow>"}},
		{`\left( \frac{a}{b} \right)`, []string{`fence="true"`, `stretchy="true"`, "(</mo>", "<mfrac>", ")</mo>"}},
		{`\left. x \right|`, []string{"&#8203;"}},
		{`a \, b`, []string{`<mspace width="0.1667em"></mspace>`}},
		{`\notacommand`, []string{`\notacommand`}},
		{`\mathcal{L}`, []string{"<mi>ℒ</mi>"}},
		{`\text{for } x \in \mathbb{R}`, []string{"<mtext>for </mtext>", "<mo>∈</mo>", "<mi>ℝ</mi>"}},
		{`\alpha\beta\pi\Omega\varepsilon\varphi`, []string{"<mi>α</mi>", "<mi>β</mi>", "<mi>π</mi>", "<mi>Ω</mi>", "<mi>ε</mi>", "<mi>φ</mi>"}},
		{`a \times b \leq c \neq d \to e \cdot f`, []string{"<mo>×</mo>", "<mo>≤</mo>", "<mo>≠</mo>", "<mo>→</mo>", "<mo>⋅</mo>"}},
	} {
		t.Run(tc.source, func(t *testing.T) {
			out, err := Render(tc.source, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
		})
	}
}

func TestRenderEscapesTextAndOperators(t *testing.T) {
	out, err := Render(`\text{<script> & "quote"} a < b`, false)
	if err != nil || strings.Contains(out, "<script>") || strings.Contains(out, "<mo><</mo>") ||
		!strings.Contains(out, "&lt;script&gt; &amp; &#34;quote&#34;") || strings.Count(out, "&lt;") != 2 {
		t.Fatalf("incorrect escaping: %s (%v)", out, err)
	}
}

func TestRenderRejectsMalformedInput(t *testing.T) {
	for _, source := range []string{
		"", "x^{2", "x^2}", `\left( x`, `x \right)`, `\frac{a}`, `\frac`, `\sqrt`, `\text`, "x^2^3", "x_i_j",
		strings.Repeat("{", maxDepth+5) + "x" + strings.Repeat("}", maxDepth+5), strings.Repeat("x", maxSource+1),
	} {
		if _, err := Render(source, false); err == nil {
			t.Errorf("unexpectedly accepted %.64q", source)
		}
	}
}

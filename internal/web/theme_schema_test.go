package web

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const themeSchemaExample = `{"groups":[
  {"id":"home","title":"首页","fields":[
    {"id":"isEnabled","label":"启用","type":"boolean","default":true},
    {"id":"message","label":"公告","type":"text","default":"welcome"},
    {"id":"body","label":"介绍","type":"textarea","default":"ab\ncd"},
    {"id":"ratio","label":"透明度","type":"number","min":0,"max":1,"default":0.5},
    {"id":"mode","label":"布局","type":"select","choices":[{"value":"","label":"空"},{"value":"card","label":"卡片"}],"default":"card"},
    {"id":"accent","label":"主题色","type":"color","default":"#0Fd123"},
    {"id":"link","label":"链接","type":"url","default":"/pages/about?q=1#start"},
    {"id":"logo","label":"标志","type":"image","default":"icons/logo.png"}
  ]},
  {"id":"feed","title":"推荐","fields":[
    {"id":"cards","label":"卡片","type":"repeater","maxItems":2,"fields":[
      {"id":"image","label":"图片","type":"image","default":"icons/logo.png"},
      {"id":"title","label":"标题","type":"text","default":"title"}
    ],"default":[{"title":"first"},{}]}
  ]}
]}`

func themeSchemaFixture(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"assets/icons", "config"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"config/settings.json":  themeSchemaExample,
		"assets/icons/logo.png": "image",
		"assets/style.css":      "body{}",
		"assets/icon.svg":       "<svg/>",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func TestThemeSchemaDefaultsAndProjection(t *testing.T) {
	root, _ := themeSchemaFixture(t)
	s, err := new(layoutCache).settings(root, "config/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	values, options, err := s.resolve(root, "test-blog", nil)
	if err != nil {
		t.Fatal(err)
	}
	const image = "icons/logo.png"
	const public = "/theme-assets/test-blog/icons/logo.png"
	if values["logo"] != image || options["logo"] != public || values["ratio"] != 0.5 || options["isEnabled"] != true {
		t.Fatal(values, options)
	}
	want := []any{map[string]any{"image": image, "title": "first"}, map[string]any{"image": image, "title": "title"}}
	if !reflect.DeepEqual(s.Groups[1].Fields[0].Default, want) || !reflect.DeepEqual(values["cards"], want) {
		t.Fatal("partial defaults were not completed for the editor", values)
	}
	out := options["cards"].([]any)[0].(map[string]any)
	if out["image"] != public {
		t.Fatal(out)
	}
	out["title"] = "changed"
	if !reflect.DeepEqual(values["cards"], want) || !reflect.DeepEqual(s.Groups[1].Fields[0].Default, want) {
		t.Fatal("template rows alias the declaration or editable values")
	}
	var submitted map[string]any
	if err := json.Unmarshal([]byte(`{"isEnabled":false,"message":"","mode":"","ratio":0,"link":"","logo":"","cards":[]}`), &submitted); err != nil {
		t.Fatal(err)
	}
	values, options, err = s.resolve(root, "test-blog", submitted)
	if err != nil {
		t.Fatal(err)
	}
	for key, v := range submitted {
		if !reflect.DeepEqual(values[key], v) || !reflect.DeepEqual(options[key], v) {
			t.Errorf("explicit %s lost: %v %v", key, values, options)
		}
	}
	row := map[string]any{"title": ""}
	submitted = map[string]any{"cards": []any{row}, "link": "https://example.org/a%20b", "logo": "https://example.org/img"}
	values, options, err = s.resolve(root, "test-blog", submitted)
	if err != nil || values["accent"] != "#0Fd123" || options["logo"] != submitted["logo"] || options["link"] != submitted["link"] {
		t.Fatal(values, options, err)
	}
	got := options["cards"].([]any)[0].(map[string]any)
	if got["title"] != "" || got["image"] != public || len(row) != 1 {
		t.Fatal(got, row)
	}
}

func TestThemeSchemaBuiltinAndEmpty(t *testing.T) {
	for _, raw := range []string{`{"groups":[]}`, `{"groups":[{"id":"home","title":"Home","fields":[{"id":"name","type":"text","label":"Name","default":"A"}]}]}`} {
		s, err := parseThemeSettingsSchema(nil, []byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		values, options, err := s.resolve(nil, defaultPublicTheme, nil)
		if err != nil || values == nil || options == nil || len(values) != len(s.Groups) || !reflect.DeepEqual(values, options) {
			t.Fatal(values, options, err)
		}
	}
	if _, _, err := (themeSettingsSchema{}).resolve(nil, "", map[string]any{"unknown": true}); err == nil {
		t.Fatal("empty schema accepted an unknown field")
	}
}

func TestThemeSchemaRejectsSubmittedValues(t *testing.T) {
	root, _ := themeSchemaFixture(t)
	s, err := new(layoutCache).settings(root, "config/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	for field, cases := range map[string][]any{
		"unknown": {false}, "isEnabled": {nil, 1.0, "true"},
		"message": {nil, false, strings.Repeat("x", 1025)}, "body": {strings.Repeat("x", 16385)},
		"ratio": {"1", -0.1, 1.01, math.NaN(), math.Inf(1)}, "mode": {true, "absent"},
		"accent": {"", "#abc", "#FF0000;", "red"},
		"link":   {"relative", "//other.test", "///other.test", `\other.test`, `/\other.test`, "/%2Fother.test", "https:", "http://host", "javascript:alert(1)", "https://user@example.org", "https://x:99999", "https://x/y\nz", "/" + strings.Repeat("x", 2048)},
		"logo":   {"style.css", "icon.svg", "none.png", "../logo.png", "icons/../logo.png", "/icons/logo.png", "http://example.org/image.png"},
		"cards":  {nil, "", []any{nil}, []any{1.0}, []any{map[string]any{"unknown": true}}, []any{map[string]any{"title": 1.0}}, []any{map[string]any{}, map[string]any{}, map[string]any{}}},
	} {
		for i, value := range cases {
			if v, o, err := s.resolve(root, "test", map[string]any{field: value}); err == nil || v != nil || o != nil {
				t.Errorf("accepted %s case %d", field, i)
			}
		}
	}
}

func TestThemeSchemaInvalidDeclarations(t *testing.T) {
	const field = `{"id":"test","label":"Test","type":"text","default":""}`
	const group = `{"id":"home","title":"Home","fields":[` + field + `]}`
	const schema = `{"groups":[` + group + `]}`
	invalid := []string{
		`{}`, `{"groups":null}`, `{"groups":[],"extra":1}`, `{"groups":[],"groups":[]}`, schema + `{}`, "\xff",
		`{"groups":[` + group + `,` + group + `]}`, `{"groups":[` + group + `,` + strings.Replace(group, "home", "other", 1) + `]}`,
		strings.Replace(schema, `"title":"Home"`, `"title":"  "`, 1), strings.Replace(schema, field, "", 1),
	}
	for _, id := range []string{"", "Test", "a-b", "a.b", "__proto__", "constructor", "prototype", "toString", "hasOwnProperty", strings.Repeat("x", 65)} {
		invalid = append(invalid, strings.Replace(schema, `"test"`, fmt.Sprintf("%q", id), 1))
	}
	for _, props := range []string{
		`"type":"text"`, `"type":"text","default":null`, `"type":"text","default":"","extra":1`, `"type":"text","default":"","min":0`,
		`"type":"text","default":"","fields":[]`, `"type":"text","default":"","choices":[]`, `"type":"html","default":""`,
		`"type":"number","min":2,"max":1,"default":1`, `"type":"boolean","default":1`,
		`"type":"select","default":"a","choices":[{"value":"b","label":"B"}]`,
		`"type":"select","default":"","choices":[{"label":"B"}]`,
		`"type":"select","default":"a","choices":[{"value":"a","label":"A"},{"value":"a","label":"B"}]`,
		`"type":"repeater","default":[],"fields":[` + field + `]`, `"type":"repeater","default":[],"maxItems":0,"fields":[` + field + `]`,
		`"type":"repeater","default":[],"maxItems":2,"fields":[` + field + `,` + field + `]`,
		`"type":"repeater","default":[],"maxItems":2,"fields":[{"id":"rows","label":"Rows","type":"repeater","default":[],"maxItems":1,"fields":[` + field + `]}]`,
		`"type":"repeater","default":[{"unknown":true}],"maxItems":1,"fields":[` + field + `]`,
	} {
		invalid = append(invalid, strings.Replace(schema, `"type":"text","default":""`, props, 1))
	}
	for i, raw := range invalid {
		if _, err := parseThemeSettingsSchema(nil, []byte(raw)); err == nil {
			t.Errorf("accepted case %d: %s", i, raw)
		}
	}
}

func TestThemeSchemaPathAndSizeLimits(t *testing.T) {
	root, dir := themeSchemaFixture(t)
	for link, target := range map[string]string{"alias.json": "config/settings.json", "link": "config", "assets/link.png": "icons/logo.png", "assets/alias": "icons"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "large.json"), []byte(`{"groups":[]}`+strings.Repeat(" ", maxThemeFile)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "/config/settings.json", "../settings.json", "./config/settings.json", "config/../config/settings.json", "alias.json", "link/settings.json", "large.json"} {
		if _, err := new(layoutCache).settings(root, name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"link.png", "alias/logo.png", "missing.png"} {
		if _, err := parseThemeSettingsSchema(root, []byte(strings.ReplaceAll(themeSchemaExample, "icons/logo.png", name))); err == nil {
			t.Errorf("accepted invalid default image %q", name)
		}
	}
	field := `{"id":"body","label":"Body","type":"textarea","default":"` + strings.Repeat("x", 16<<10) + `"}`
	raw := `{"groups":[{"id":"g","title":"G","fields":[{"id":"rows","label":"Rows","type":"repeater","maxItems":24,"default":[],"fields":[` + field + `]}]}]}`
	s, err := parseThemeSettingsSchema(nil, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var rows []any
	for range 16 {
		rows = append(rows, map[string]any{})
	}
	if _, _, err := s.resolve(nil, "test", map[string]any{"rows": rows}); err == nil {
		t.Fatal("accepted oversized expanded input")
	}
	if _, err := parseThemeSettingsSchema(nil, []byte(strings.Replace(raw, "[]", "["+strings.Repeat("{},", 15)+"{}]", 1))); err == nil {
		t.Fatal("accepted oversized expanded defaults")
	}
}

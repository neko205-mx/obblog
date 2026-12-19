package web

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path"
	"slices"
	"sync"
)

// One declaration per application. A different theme or a changed manifest
// replaces the slot. In-flight renders keep their own immutable copy.
type themeCache struct {
	mu       sync.Mutex
	manifest []byte
	theme    publicTheme
}

func (c *themeCache) declaration(root *os.Root, id string) (publicTheme, error) {
	raw, err := readThemeFile(root, "theme.json", maxThemeFile)
	if err != nil {
		return publicTheme{info: publicThemeInfo{ID: id, Name: id}}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.theme.info.ID == id && bytes.Equal(raw, c.manifest) {
		return c.theme, nil
	}
	t, err := parseDeclaration(id, raw)
	if err == nil {
		c.theme, c.manifest = t, raw
	}
	return t, err
}

var errMissingView = errors.New("主题未提供该视图")

// A broken entry point must not invalidate unrelated views. Each layout uses
// the common partials plus only its own document and optional page fragment.
type layoutCache struct {
	mu          sync.Mutex
	settingsRaw []byte
	schema      themeSettingsSchema
	partials    []partialSource
	base        *template.Template
	entries     map[[2]string]compiledLayout
}
type partialSource struct{ name, body string }

type compiledLayout struct {
	document, fragment string
	tmpl               *template.Template
}

func (a *App) layout(t publicTheme, name, fragment string, q *PublicQuery) (*template.Template, error) {
	root, err := a.openTheme(t.info.ID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := readThemeFile(root, name, maxThemeFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", name, errMissingView)
	}
	if err != nil {
		return nil, err
	}
	src := compiledLayout{document: string(raw)}
	if fragment != "" {
		raw, err := readThemeFile(root, fragment, maxThemeFile)
		if err != nil {
			return nil, err
		}
		src.fragment = string(raw)
	}
	var parts []partialSource
	dir, err := openThemeDir(root, "partials")
	if err == nil {
		files, err := fs.ReadDir(dir.FS(), ".")
		dir.Close()
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			key := file.Name()
			if path.Ext(key) != ".html" || file.IsDir() {
				continue
			}
			if isViewFile(key) {
				return nil, fmt.Errorf("partials 不可使用入口模板名 %s", key)
			}
			raw, err := readThemeFile(root, "partials/"+key, maxThemeFile)
			if err != nil {
				return nil, err
			}
			parts = append(parts, partialSource{key, string(raw)})
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	tmpl, err := t.layouts.compile(t.info.ID, name, fragment, parts, src)
	if err != nil {
		return nil, err
	}
	q.postFields = t.postFields
	return tmpl.Option("missingkey=error").Funcs(queryFunctions(q)), nil
}

func (c *layoutCache) compile(id, name, fragment string, parts []partialSource, src compiledLayout) (*template.Template, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.base == nil || !slices.Equal(c.partials, parts) {
		base := template.New("public").Funcs(themeFunctions(id)).Funcs(queryFunctions(nil))
		for _, part := range parts {
			if _, err := base.New(part.name).Parse(part.body); err != nil {
				return nil, err
			}
		}
		c.base, c.partials, c.entries = base, parts, map[[2]string]compiledLayout{}
	}
	key := [2]string{name, fragment}
	if old, ok := c.entries[key]; ok && old.document == src.document && old.fragment == src.fragment {
		return old.tmpl.Clone()
	}
	tmpl, err := c.base.Clone()
	if err != nil {
		return nil, err
	}
	if _, err = tmpl.New(name).Parse(src.document); err != nil {
		return nil, err
	}
	if fragment != "" {
		if _, err = tmpl.New(fragment).Parse(src.fragment); err != nil {
			return nil, err
		}
	}
	src.tmpl = tmpl
	c.entries[key] = src
	return tmpl.Clone()
}

func (c *layoutCache) settings(root *os.Root, name string) (themeSettingsSchema, error) {
	if !validAssetPath(name) || path.Ext(name) != ".json" {
		return themeSettingsSchema{}, errors.New("主题设置声明必须是主题目录内的 .json 文件")
	}
	raw, err := readThemeFile(root, name, maxThemeFile)
	if err != nil {
		return themeSettingsSchema{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.settingsRaw != nil && bytes.Equal(raw, c.settingsRaw) {
		return c.schema, nil
	}
	schema, err := parseThemeSettingsSchema(root, raw)
	if err == nil {
		c.settingsRaw, c.schema = raw, schema
	}
	return schema, err
}

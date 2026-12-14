package graph

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"obblog/internal/vault"
)

func buildFixture(t *testing.T) (*vault.Vault, *vault.Snapshot) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"A.md":        "---\ntags: [topic]\nrelated: '[[folder/B]]'\n---\n[[folder/B#heading]] [[folder/B#^block]] ![[photo.png]] [[Missing]] [[Missing.md#x]] [[A#self]] [[.secret]]\n`[[Code]]`\n%% [[Comment]] %%\n",
		"folder/B.md": "[back](../A.md) #topic\n", "Orphan.md": "no links", "photo.png": "image",
		".hidden.md": "[[Hidden]]", ".git/private.md": "[[Private]]",
	} {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	s, err := v.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return v, s
}

func TestBuild(t *testing.T) {
	v, snapshot := buildFixture(t)
	result, err := Build(context.Background(), v, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Nodes) != 6 || len(result.Edges) != 6 || len(result.Warnings) != 0 {
		t.Fatalf("unexpected graph: %+v", result)
	}
	nodes := map[string]*Node{}
	for _, node := range result.Nodes {
		if nodes[node.ID] != nil {
			t.Fatalf("duplicate node %q", node.ID)
		}
		nodes[node.ID] = node
	}
	if nodes["file:Orphan.md"].Degree != 0 || nodes["file:A.md"].Degree != 4 || nodes["file:folder/B.md"].Incoming != 1 || nodes["tag:topic"].Incoming != 2 {
		t.Fatalf("incorrect node degrees: %+v", nodes)
	}
	for _, edge := range result.Edges {
		if edge.Source == edge.Target || nodes[edge.Source] == nil || nodes[edge.Target] == nil || edge.Count < 1 {
			t.Fatalf("invalid edge: %+v", edge)
		}
		if edge.Source == "file:A.md" && edge.Target == "file:folder/B.md" && edge.Count != 3 {
			t.Fatalf("header/block/property links should aggregate: %+v", edge)
		}
		if edge.Target == "unresolved:Missing" && edge.Count != 2 {
			t.Fatalf("unresolved paths should aggregate: %+v", edge)
		}
	}
	again, err := Build(context.Background(), v, snapshot)
	if err != nil || !reflect.DeepEqual(result, again) {
		t.Fatal("graph output should be deterministic")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, v, snapshot); err == nil {
		t.Fatal("canceled requests must stop indexing")
	}
}

func TestGraphWarnings(t *testing.T) {
	v, _ := buildFixture(t)
	for name, body := range map[string]string{"bad.md": "---\ntags: [bad\n---\n[[B]]", "other/B.md": ""} {
		full := filepath.Join(v.Path, name)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := v.Scan()
	if err != nil {
		t.Fatal(err)
	}
	g, err := Build(context.Background(), v, s)
	if err != nil || len(g.Warnings) != 2 {
		t.Fatalf("expected invalid YAML and ambiguous link warnings: %+v, %v", g, err)
	}
}

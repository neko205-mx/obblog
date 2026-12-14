import assert from "node:assert/strict";
import test from "node:test";
import { NoteEditor } from "../internal/web/static/editor.js";
import { GraphView } from "../internal/web/static/graph.js";
import { initPages } from "../internal/web/static/pages.js";

const settle = () => new Promise(resolve => setImmediate(resolve));
const notes = ["中文.md", "目录/中国.md"].map(path => ({ path, name: path, kind: "note" }));

// Exercise the real DOM handlers and module entry points, without a browser dependency.
class Element extends EventTarget {
  value = "";
  dataset = {};
  children = [];
  attrs = new Map();
  classList = { add() {}, remove() {}, toggle() {} };
  focus() {}
  select() {}
  getContext() { return {}; }
  querySelector() { return new Element(); }
  querySelectorAll() { return []; }
  setCustomValidity() {}
  setAttribute(key, value) { this.attrs.set(key, value); }
  removeAttribute(key) { this.attrs.delete(key); }
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  replaceChildren(...children) { this.children = children; }
  showModal() { this.open = true; }
  close(result) { this.returnValue = result; this.open = false; this.dispatchEvent(new Event("close")); }
  setSelectionRange(from, to = from) { this.selectionStart = from; this.selectionEnd = to; }
  setRangeText(text, from, to) {
    assert.ok(from <= to, "invalid replacement range");
    this.value = this.value.slice(0, from) + text + this.value.slice(to);
    this.setSelectionRange(from + text.length);
  }
  type(value, cursor) {
    this.value = value;
    this.setSelectionRange(cursor);
    this.dispatchEvent(new Event("input"));
  }
  key(key, modifiers = {}) {
    const event = Object.assign(new Event("keydown", { cancelable: true }), { key, ...modifiers });
    this.dispatchEvent(event);
    return event.defaultPrevented;
  }
}

function browser(t, fetch) {
  const nodes = new Map();
  const get = id => {
    if (!nodes.has(id)) nodes.set(id, new Element());
    return nodes.get(id);
  };
  get("attachment-preview").hidden = get("editor-view").hidden = true;
  const location = new URL("https://example.test/admin/");
  const navigate = (_, __, url) => { location.href = new URL(url, location).href; };
  const document = Object.assign(new Element(), {
    getElementById: get, querySelector: selector => get(selector.replace(/^#/, "")),
    createElement: () => new Element(), createElementNS: () => new Element(), documentElement: new Element(),
  });
  for (const [name, value] of Object.entries({
    document, location, fetch, navigator: { onLine: true }, history: { pushState: navigate, replaceState: navigate },
    window: Object.assign(new EventTarget(), { matchMedia: () => new EventTarget() }),
    ResizeObserver: class { observe() {} }, requestAnimationFrame() {},
  })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, configurable: true });
    t.after(() => previous ? Object.defineProperty(globalThis, name, previous) : delete globalThis[name]);
  }
  t.mock.timers.enable({ apis: ["setTimeout"] }); // Keep previews and toast timers out of these interactions.
  return get;
}

for (const mode of ["note", "page"]) {
  test(`${mode}: moved caret, selection and stale pointer cannot replace unrelated text`, async t => {
    const get = browser(t, assert.fail);
    if (mode === "page") {
      const pages = initPages({ request: async () => ({ pages: [], limit: 12, linkableNotes: notes }), toast: assert.fail, profileReady: () => true });
      pages.showTab(true);
      await settle();
      get("page-create").onclick();
    } else {
      new NoteEditor({ notes: () => notes }).open({ path: "a.md", source: "" });
    }
    const area = get("note-editor"), list = get("wiki-completions");
    const text = "前文 [[中\n\n必须保留的正文";
    const end = text.indexOf("\n");
    area.type(text, end);
    assert.equal(list.hidden, false);
    area.key("End", { ctrlKey: true });
    area.setSelectionRange(text.length);
    // The next keydown can arrive before the asynchronous selectionchange event.
    assert.equal(area.key("Enter"), false);
    assert.equal(area.value, text);
    assert.equal(list.hidden, true);
    assert.equal(area.attrs.has("aria-activedescendant"), false);

    area.type(text, end);
    const oldChoice = list.children[0];
    area.setSelectionRange(0);
    oldChoice.onclick();
    assert.equal(area.value, text);
    area.type(text, end);
    area.setSelectionRange(end, text.length);
    area.dispatchEvent(new Event("selectionchange"));
    assert.equal(list.hidden, true);
    assert.equal(area.key("Tab"), true);
    assert.equal(area.value, "    前文 [[中\n    \n    必须保留的正文");
  });
}

test("completion keeps the selected item, existing brackets, IME and ordinary selection keys", t => {
  const get = browser(t, assert.fail);
  const editor = new NoteEditor({ notes: () => notes });
  editor.open({ path: "a.md" });
  const area = get("note-editor"), list = get("wiki-completions");
  area.type("![[中]] 结尾", 4);
  area.dispatchEvent(new Event("compositionstart"));
  assert.equal(area.key("Enter", { isComposing: true }), false);
  assert.equal(list.hidden, true);
  area.dispatchEvent(new Event("compositionend"));
  assert.equal(area.key("ArrowDown"), true);
  area.dispatchEvent(new Event("selectionchange"));
  assert.equal(area.key("Tab"), true);
  assert.equal(editor.draft.text, "![[目录/中国]] 结尾");
  area.type("[[中", 3);
  assert.equal(area.key("ArrowUp", { shiftKey: true }), false);
  const previousChoice = list.children[1];
  area.type("[[中文", 4);
  previousChoice.onclick();
  assert.equal(editor.draft.text, "[[中文");
  list.children[0].onclick();
  assert.equal(editor.draft.text, "[[中文]]");
  area.type("[[中", 3);
  area.value = "abc"; // same cursor but not the original token
  assert.equal(area.key("Enter"), false);
  assert.equal(area.value, "abc");
});

let workspaceID = 0;
async function workspace(t, delayedEdit) {
  const checks = [];
  const response = data => ({ ok: true, json: async () => data });
  const get = browser(t, async url => {
    if (url === "/admin/api/preferences") return response([
      { key: "editor.autoPreview", value: true }, { key: "editor.confirmDiscard", value: true },
      { key: "editor.spellcheck", value: false }, { key: "graph.hoverPreview", value: true },
    ]);
    if (url === "/admin/api/vault") return response({ name: "vault", saveMode: "git", notes, tree: notes });
    if (url.startsWith("/admin/api/note?")) {
      const path = new URL(url, location).searchParams.get("path");
      if (delayedEdit) await delayedEdit;
      return response({ path, title: path, source: "已有笔记", revision: "v1", gitHead: "base", headings: [], words: 4 });
    }
    assert.equal(url, "/admin/api/git");
    return new Promise(resolve => checks.push((data = { canWrite: true, head: "base" }) => resolve(response(data))));
  });
  if (delayedEdit) location.search = new URLSearchParams({ note: notes[0].path, edit: "1" });
  t.mock.method(GraphView.prototype, "show", async () => {}); // Only the workspace transition matters here.
  await import(`../internal/web/static/app.js?workspace=${++workspaceID}`);
  await settle();
  async function create(path) {
    get("new-note-button").onclick();
    assert.equal(get("new-note-dialog").open, true);
    get("new-note-path").value = path;
    get("new-note-form").onsubmit({ submitter: { value: "create" } });
    get("new-note-dialog").close("create");
    await settle();
  }
  return { get, create, checks };
}

for (const first of [0, 1]) {
  test(`workspace: only the latest create may open (Git check ${first + 1} finishes first)`, async t => {
    const { get, create, checks } = await workspace(t);
    await create("old");
    await create("new");
    assert.equal(checks.length, 2);
    checks[first]();
    await settle();
    if (first === 0) assert.equal(get("editor-view").hidden, true);
    else get("note-editor").type("继续编辑", 4);
    checks[1 - first]();
    await settle();
    assert.equal(get("editor-path").value, "new.md");
    assert.equal(get("note-editor").value, first === 0 ? "# new\n\n" : "继续编辑");
    assert.equal(location.searchParams.get("note"), "new.md");
  });
}

test("workspace: a delayed URL edit must not supersede a newer create", async t => {
  let finishRead;
  const { get, create, checks } = await workspace(t, new Promise(resolve => { finishRead = resolve; }));
  await create("latest");
  finishRead();
  await settle();
  assert.equal(checks.length, 1, "a superseded edit should not even start its Git check");
  checks[0]();
  await settle();
  assert.equal(get("editor-path").value, "latest.md");
});

test("workspace: a pending create cannot replace the graph or a later note", async t => {
  const { get, create, checks } = await workspace(t);
  await create("old");
  await get("graph-button").onclick();
  checks[0]();
  await settle();
  assert.equal(get("graph-view").hidden, false);
  assert.equal(get("editor-view").hidden, true);
  assert.equal(location.searchParams.get("view"), "graph");
  await create("from-graph");
  await get("file-tree").children[1].children[0].onclick();
  checks[1]();
  await settle();
  assert.equal(get("editor-view").hidden, true);
  assert.equal(location.searchParams.get("note"), notes[1].path);
  get("edit-button").onclick();
  await settle();
  checks[2]();
  await settle();
  assert.equal(get("note-editor").value, "已有笔记");
});

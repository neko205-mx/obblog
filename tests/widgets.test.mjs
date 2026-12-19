import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { initWidgets } from "../internal/web/static/widgets.mjs";

const markup = readFileSync(new URL("../internal/web/static/settings.html", import.meta.url), "utf8");
const catalog = [
  {
    id: "author", label: "作者简介", description: "Author", defaultTitle: "关于作者",
    fields: [{ id: "name", label: "名称", type: "text", default: "" }, { id: "bio", label: "简介", type: "textarea", default: "" }],
  },
  {
    id: "recent-posts", label: "最近文章", description: "Recent", defaultTitle: "最近文章",
    fields: [{ id: "count", label: "篇数", type: "number", default: 5, min: 1, max: 20 }, { id: "showDate", label: "显示日期", type: "boolean", default: true }],
  },
];

function requestData() {
  return {
    theme: "journal", revision: "rev1", areas: [{ id: "sidebar", label: "侧栏" }, { id: "post.after", label: "文章底部" }],
    widgets: { sidebar: [], "post.after": [] }, catalog, limits: { areas: 16, widgetsPerArea: 8, widgets: 32 },
  };
}

function descendants(node) {
  return [node, ...(node.children || []).flatMap(descendants)];
}

function classHas(node, name) {
  return Boolean(node.className?.split(/\s+/).includes(name));
}

function matches(node, selector) {
  if (selector.includes(",")) return selector.split(",").some(part => matches(node, part.trim()));
  const parts = selector.trim().split(/\s+/);
  if (parts.length === 2) {
    if (!matches(node, parts[1])) return false;
    for (let parent = node.parent; parent; parent = parent.parent) if (classHas(parent, parts[0].slice(1))) return true;
    return false;
  }
  if (selector.startsWith(".")) return classHas(node, selector.slice(1));
  return node.tag === selector;
}

function fakeElement(tag, className = "", textContent = "") {
  const node = {
    tag, className, textContent, children: [], parent: null, value: "", checked: false, disabled: false, hidden: false,
    dataset: {}, validationMessage: "", classList: { toggle(name, on) { node[name] = Boolean(on); } },
    append(...children) {
      for (const child of children) {
        child.parent = node;
        node.children.push(child);
      }
    },
    replaceChildren(...children) {
      node.children = [];
      node.append(...children);
    },
    setAttribute(name, value) { node[name] = value; },
    removeAttribute(name) { delete node[name]; },
    setCustomValidity(message) { node.validationMessage = message; },
    focus() { node.focused = true; },
    select() {},
    reportValidity() { return !node.validationMessage; },
    get lastElementChild() { return node.children.at(-1); },
    querySelector(selector) { return descendants(node).slice(1).find(child => matches(child, selector)); },
    querySelectorAll(selector) { return descendants(node).slice(1).filter(child => matches(child, selector)); },
  };
  return node;
}

function setup(t) {
  const originalWindow = globalThis.window;
  globalThis.window = { confirm: () => true };
  t.after(() => {
    if (originalWindow === undefined) delete globalThis.window;
    else globalThis.window = originalWindow;
  });
  const nodes = new Map(), writes = [];
  let data = requestData(), handle;
  const el = (tag, className, textContent) => fakeElement(tag, className, textContent);
  const $ = id => {
    assert.ok(markup.includes(`id="${id}"`), `missing ${id}`);
    if (!nodes.has(id)) nodes.set(id, fakeElement(id));
    return nodes.get(id);
  };
  const widgets = initWidgets({
    $, el,
    request: async (path, options) => {
      assert.equal(path, "/admin/api/widgets");
      if (handle) return handle(options, data);
      if (options) {
        writes.push(structuredClone(options.body));
        data = { ...data, widgets: structuredClone(options.body.widgets), revision: `rev${writes.length + 1}` };
      }
      return data;
    },
  });
  const areas = () => $("widgets-areas").children;
  const cards = area => areas()[area].querySelector(".theme-items").children;
  const title = card => card.children[1].children[1];
  const setting = (card, index) => card.children[index].children[1];
  const action = (card, index) => card.children[0].children[1].children[index];
  return {
    $, widgets, writes, areas, cards, title, setting, action,
    async load() { await widgets.showTab(true); },
    add(area, type) {
      const section = areas()[area];
      section.querySelector(".widget-add select").value = type;
      section.querySelector(".widget-add button").onclick();
    },
    failure(fn) { handle = fn; },
  };
}

test("widget drafts add, reorder and save site-owned settings", async t => {
  const ui = setup(t);
  await ui.load();
  assert.equal(ui.widgets.dirty, false);
  ui.add(0, "author");
  let card = ui.cards(0)[0];
  assert.equal(ui.title(card).value, "关于作者");
  const bio = ui.setting(card, 3);
  bio.value = "**hello**";
  bio.oninput();
  ui.add(0, "recent-posts");
  assert.equal(ui.cards(0).length, 2);
  ui.action(ui.cards(0)[1], 0).onclick(); // move recent above author
  assert.equal(ui.widgets.dirty, true);
  await ui.$("widgets-save").onclick();
  assert.equal(ui.writes.length, 1);
  const body = ui.writes[0];
  assert.equal(body.theme, "journal");
  assert.equal(body.revision, "rev1");
  assert.equal(body.widgets.sidebar.length, 2);
  assert.equal(body.widgets.sidebar[0].type, "recent-posts");
  assert.equal(body.widgets.sidebar[1].type, "author");
  assert.equal(body.widgets.sidebar[1].settings.bio, "**hello**");
  assert.equal(ui.widgets.dirty, false);
  assert.equal(ui.$("widgets-state").textContent, "已同步");
});

test("widget removal keeps counts and a failed save preserves the draft", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "author");
  ui.add(1, "recent-posts");
  assert.equal(ui.cards(0).length, 1);
  ui.action(ui.cards(0)[0], 2).onclick(); // remove author
  assert.equal(ui.cards(0).length, 0);
  ui.failure(async () => {
    const error = new Error("stale");
    error.status = 409;
    throw error;
  });
  await ui.$("widgets-save").onclick();
  assert.equal(ui.widgets.dirty, true);
  assert.equal(ui.$("widgets-state").textContent, "版本冲突");
  assert.match(ui.$("widgets-error").textContent, /草稿已保留/);
  assert.equal(ui.$("widgets-save").disabled, true);
});

test("theme changes discard stale areas and reload on the next tab visit", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "author");
  await ui.widgets.themeChanged();
  assert.equal(ui.widgets.dirty, false);
  assert.equal(ui.areas().length, 2);
});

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
    fields: [{ id: "count", label: "篇数", type: "number", integer: true, min: 1, max: 20, default: 5 }, { id: "showDate", label: "显示日期", type: "boolean", default: true }],
  },
  {
    id: "plugin:testplugin:cards", label: "歌单卡片", description: "Plugin card", defaultTitle: "歌单",
    plugin: "testplugin", capability: "cards", fields: [],
  },
  {
    id: "plugin:testplugin:offline", label: "停用卡片", description: "Offline", defaultTitle: "停用卡片",
    plugin: "testplugin", capability: "offline", fields: [], unavailable: "插件已停用",
  },
  {
    id: "plugin:testplugin:typed", label: "类型卡片", description: "Typed", defaultTitle: "类型卡片",
    plugin: "testplugin", capability: "typed",
    fields: [{ id: "limit", label: "数量", type: "number", integer: true, min: 1, max: 20, default: 5 }],
  },
];

function requestData(overrides = {}) {
  return {
    theme: "journal", active: "journal", effective: "journal", revision: "rev1",
    areas: [{ id: "sidebar", label: "侧栏" }, { id: "post.after", label: "文章底部" }],
    widgets: { sidebar: [], "post.after": [] }, catalog, limits: { areas: 16, widgetsPerArea: 8, widgets: 32 },
    warnings: [], unavailable: {}, runtimeErrors: {}, usage: { visible: 0, other: 0, total: 0 },
    ...overrides,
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
    dataset: {}, validationMessage: "", step: "any", classList: { toggle(name, on) { node[name] = Boolean(on); } },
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

function setup(t, initial = requestData()) {
  const originalWindow = globalThis.window;
  globalThis.window = { confirm: () => true };
  t.after(() => {
    if (originalWindow === undefined) delete globalThis.window;
    else globalThis.window = originalWindow;
  });
  const nodes = new Map(), writes = [];
  let data = initial, handle;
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
      return structuredClone(data);
    },
  });
  const areas = () => $("widgets-areas").children;
  const cards = area => areas()[area].querySelector(".theme-items").children;
  const title = card => card.children[1].children[1];
  const setting = (card, index) => card.children[index].children[1];
  const action = (card, index) => card.children[0].children[1].children[index];
  const controls = (root = $("widgets-areas")) => descendants(root).filter(node => ["input", "select", "textarea"].includes(node.tag));
  const addButtons = () => descendants($("widgets-areas")).filter(node => node.tag === "button" && node.textContent === "添加小工具");
  const fieldsets = () => descendants($("widgets-areas")).filter(node => node.tag === "fieldset");
  const text = () => descendants($("widgets-areas")).map(node => node.textContent).join(" ");
  return {
    $, widgets, writes, areas, cards, title, setting, action, controls, addButtons, fieldsets, text,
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

test("saving locks every editor field until the response arrives", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "author");
  const bio = ui.setting(ui.cards(0)[0], 3);
  bio.value = "before";
  bio.oninput();
  let resolveResponse, sent;
  ui.failure(options => new Promise(resolve => {
    sent = structuredClone(options.body);
    resolveResponse = resolve;
  }));
  const saving = ui.$("widgets-save").onclick();
  assert.equal(ui.widgets.busy, true);
  assert.ok(ui.fieldsets().every(fieldset => fieldset.disabled), "areas must be disabled while saving");
  assert.equal(ui.$("widgets-save").disabled, true);
  assert.equal(ui.$("widgets-reload").disabled, true);
  ui.action(ui.cards(0)[0], 2).onclick();
  assert.equal(ui.cards(0).length, 1);
  await ui.widgets.showTab(false);
  await ui.widgets.showTab(true);
  assert.equal(sent.widgets.sidebar[0].settings.bio, "before");
  resolveResponse(requestData({ widgets: sent.widgets, revision: "rev2" }));
  await saving;
  assert.equal(ui.setting(ui.cards(0)[0], 3).value, "before");
  assert.equal(ui.widgets.dirty, false);
  assert.equal(ui.widgets.busy, false);
  assert.ok(ui.fieldsets().every(fieldset => !fieldset.disabled));
});

test("site-wide quota includes widgets kept by other themes and updates every add button", async t => {
  const ui = setup(t, requestData({ usage: { visible: 0, other: 30, total: 30 } }));
  await ui.load();
  assert.match(ui.$("widget-limits").textContent, /其他主题保留的 30 个/);
  assert.ok(ui.addButtons().every(button => !button.disabled));
  ui.add(0, "author");
  assert.ok(ui.addButtons().every(button => !button.disabled), "31 widgets must still allow one more");
  ui.add(1, "author");
  assert.ok(ui.addButtons().every(button => button.disabled), "32 widgets is the site limit");
  // Deleting one widget frees quota for every area, not only the edited one.
  ui.action(ui.cards(1)[0], 2).onclick();
  assert.ok(ui.addButtons().every(button => !button.disabled), "deleting one widget must refresh every add button");
  await ui.$("widgets-save").onclick();
  assert.equal(ui.writes[0].widgets.sidebar.length, 1);
  assert.equal(ui.writes[0].widgets["post.after"].length, 0);
});

test("parameterless plugin widgets can be added, saved, reloaded and deleted", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "plugin:testplugin:cards");
  const card = ui.cards(0)[0];
  assert.equal(ui.title(card).value, "歌单");
  assert.match([...descendants(card)].map(node => node.textContent).join(" "), /此组件没有可配置项/);
  assert.equal(ui.widgets.dirty, true);
  await ui.$("widgets-save").onclick();
  assert.equal(ui.writes[0].widgets.sidebar[0].type, "plugin:testplugin:cards");
  assert.deepEqual(ui.writes[0].widgets.sidebar[0].settings, {});
  assert.equal(ui.widgets.dirty, false);
  // A reload keeps the saved composition and can delete the card again.
  await ui.$("widgets-reload").onclick();
  assert.equal(ui.cards(0).length, 1);
  ui.action(ui.cards(0)[0], 2).onclick();
  assert.equal(ui.widgets.dirty, true);
  await ui.$("widgets-save").onclick();
  assert.equal(ui.writes[1].widgets.sidebar.length, 0);
});

test("unavailable plugin widgets explain recovery instead of asking for deletion", async t => {
  const ui = setup(t, requestData({
    unavailable: { "w-offline": "插件已停用" },
    runtimeErrors: { "w-failed": "插件调用超时" },
    widgets: {
      sidebar: [
        { id: "w-offline", type: "plugin:testplugin:offline", title: "停用卡片", settings: {} },
        { id: "w-failed", type: "plugin:testplugin:cards", title: "失败卡片", settings: {} },
      ],
      "post.after": [],
    },
  }));
  await ui.load();
  const pageText = ui.text();
  assert.match(pageText, /插件当前不可用：插件已停用/);
  assert.match(pageText, /恢复插件后可继续使用原配置/);
  assert.match(pageText, /最近公开调用失败：插件调用超时/);
  assert.doesNotMatch(pageText, /请删除后重新添加/);
  // A plugin type missing from the catalog stays editable in title and removable,
  // but the UI no longer tells the site owner that recovery requires deletion.
  const ui2 = setup(t, requestData({
    widgets: { sidebar: [{ id: "w-missing", type: "plugin:testplugin:missing", title: "Missing", settings: {} }], "post.after": [] },
  }));
  await ui2.load();
  assert.match(ui2.text(), /插件不可用或已移除/);
  assert.match(ui2.text(), /恢复插件后可继续使用原配置/);
});

test("theme fallback state and directory warnings are visible in the widgets tab", async t => {
  const ui = setup(t, requestData({
    active: "broken", effective: "journal", fallbackReason: "已配置主题无法加载：theme.json: bad",
    warnings: ["无法读取插件目录：权限不足"], usage: { visible: 1, other: 2, total: 3 },
    widgets: { sidebar: [{ id: "w-author", type: "author", title: "About", settings: {} }], "post.after": [] },
  }));
  await ui.load();
  assert.match(ui.$("widgets-theme").textContent, /已配置：broken/);
  assert.match(ui.$("widgets-theme").textContent, /实际生效：journal/);
  assert.match(ui.$("widgets-theme").textContent, /theme\.json: bad/);
  assert.equal(ui.$("widgets-warnings").hidden, false);
  assert.match(ui.$("widgets-warnings").textContent, /无法读取插件目录：权限不足/);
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

test("quantity fields use integer steps while ordinary numbers stay decimal", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "recent-posts");
  const count = ui.setting(ui.cards(0)[0], 2);
  assert.equal(count.step, "1");
  assert.equal(count.type, "number");
  count.value = "2.7";
  count.oninput();
  assert.match(ui.text(), /篇数/);
});

test("theme switch locks the editor, cancel preserves the draft, success reloads", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "author");
  assert.equal(ui.widgets.beginThemeChange(), true);
  assert.ok(ui.fieldsets().every(fieldset => fieldset.disabled));
  assert.equal(ui.$("widgets-state").textContent, "切换主题中…");
  assert.equal(ui.$("widgets-save").disabled, true);
  assert.equal(ui.$("widgets-reload").disabled, true);
  await ui.widgets.endThemeChange(false);
  assert.equal(ui.widgets.dirty, true);
  assert.ok(ui.fieldsets().every(fieldset => !fieldset.disabled));
  const count = ui.writes.length;
  assert.equal(ui.widgets.beginThemeChange(), true);
  await ui.widgets.endThemeChange(true);
  assert.equal(ui.widgets.dirty, false);
  assert.equal(ui.areas().length, 2);
  assert.equal(ui.writes.length, count);
  globalThis.window.confirm = () => false;
  ui.add(0, "author");
  assert.equal(ui.widgets.beginThemeChange(), false);
  assert.equal(ui.widgets.dirty, true);
  assert.ok(ui.fieldsets().every(fieldset => !fieldset.disabled));
});

test("schema-mismatched plugin widgets keep original settings without new controls", async t => {
  const ui = setup(t, requestData({
    unavailable: { "w-mismatch": "组件设置与插件当前声明不符" },
    widgets: {
      sidebar: [{ id: "w-mismatch", type: "plugin:testplugin:typed", title: "Old title", settings: { legacy: true } }],
      "post.after": [],
    },
  }));
  await ui.load();
  const card = ui.cards(0)[0];
  const numberInputs = descendants(card).filter(node => node.tag === "input" && node.type === "number");
  assert.equal(numberInputs.length, 0, "mismatched schema must not draw required controls");
  assert.match(descendants(card).map(node => node.textContent).join(" "), /原参数已保留/);
  const titleInput = descendants(card).find(node => node.tag === "input" && node.type !== "checkbox");
  titleInput.value = "Renamed";
  titleInput.oninput();
  await ui.$("widgets-save").onclick();
  assert.equal(ui.writes.length, 1);
  assert.deepEqual(ui.writes[0].widgets.sidebar[0].settings, { legacy: true });
  assert.equal(ui.writes[0].widgets.sidebar[0].title, "Renamed");
});

test("failed writes and reloads unlock the editor without discarding a draft", async t => {
  const ui = setup(t);
  await ui.load();
  ui.add(0, "author");
  for (const id of ["widgets-save", "widgets-reload"]) {
    let reject;
    ui.failure(() => new Promise((_, fail) => { reject = fail; }));
    const pending = ui.$(id).onclick();
    assert.ok(ui.fieldsets().every(field => field.disabled));
    reject(Object.assign(new Error("offline"), { status: 500 }));
    await pending;
    assert.equal(ui.widgets.dirty, true);
    assert.equal(ui.cards(0).length, 1);
    assert.ok(ui.fieldsets().every(field => !field.disabled));
    assert.equal(ui.$("widgets-error").hidden, false);
    assert.equal(ui.$("widgets-reload").disabled, false);
  }
  ui.failure(null);
  await ui.$("widgets-reload").onclick();
  assert.equal(ui.widgets.dirty, false);
  assert.equal(ui.cards(0).length, 0);
});

test("removing the eighth widget frees the area without requiring a reload", async t => {
  const ui = setup(t);
  await ui.load();
  for (let i = 0; i < 8; i++) ui.add(0, "author");
  assert.deepEqual(ui.addButtons().map(button => button.disabled), [true, false]);
  ui.action(ui.cards(0)[7], 2).onclick();
  assert.deepEqual(ui.addButtons().map(button => button.disabled), [false, false]);
});

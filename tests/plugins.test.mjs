import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { initPlugins } from "../internal/web/static/plugins.mjs";

const markup = readFileSync(new URL("../internal/web/static/settings.html", import.meta.url), "utf8");

function pluginView() {
  return {
    id: "testplugin", name: "测试插件", version: "1.2.3", description: "用于验证插件管理界面。",
    apiVersion: 1, timeoutMs: 500,
    capabilities: [{ id: "cards", kind: "cards.list", version: 1, label: "测试卡片", description: "卡片", input: [] }],
    config: [
      { id: "label", label: "站点标签", type: "text", default: "default-label" },
      { id: "eventMode", label: "事件模式", type: "select", default: "ok", choices: [{ value: "ok", label: "正常" }, { value: "crash", label: "崩溃" }] },
    ],
    secrets: [{ id: "token", label: "访问令牌", description: "仅传给插件进程。" }],
    events: [{ type: "post.published", capability: "record" }],
    api: [{ id: "cards", capability: "cards" }],
    authorized: false, enabled: false,
    values: { label: "default-label", eventMode: "ok" },
    secretsSet: { token: false },
    revision: "rev1", warnings: [], running: false,
  };
}

function fakeElement(tag, className = "", textContent = "") {
  const node = {
    tag, className, textContent, children: [], parent: null, value: "", checked: false, disabled: false, hidden: false,
    type: "", placeholder: "", maxLength: 0, autocomplete: "", dataset: {}, validationMessage: "",
    classList: { toggle(name, on) { node[name] = Boolean(on); } },
    append(...children) {
      for (const child of children) {
        child.parent = node;
        node.children.push(child);
        if (node.tag === "select" && child.tag === "option" && !node.selectDefaultSet) {
          node.value = child.value;
          node.selectDefaultSet = true;
        }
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
    get lastElementChild() { return node.children.at(-1); },
  };
  return node;
}

function descendants(node) {
  return [node, ...(node.children || []).flatMap(descendants)];
}

function setup(t, initial = pluginView()) {
  const originalWindow = globalThis.window;
  globalThis.window = { confirm: () => true };
  t.after(() => {
    if (originalWindow === undefined) delete globalThis.window;
    else globalThis.window = originalWindow;
  });
  const nodes = new Map(), writes = [], requests = [];
  let views = Array.isArray(initial) ? initial : [initial];
  let handle;
  const el = (tag, className, textContent) => fakeElement(tag, className, textContent);
  const $ = id => {
    assert.ok(markup.includes(`id="${id}"`), `missing ${id}`);
    if (!nodes.has(id)) nodes.set(id, fakeElement(id));
    return nodes.get(id);
  };
  const plugins = initPlugins({
    $, el,
    request: async (path, options) => {
      requests.push({ path, method: options?.method || "GET" });
      const id = path.split("/").pop();
      const target = views.find(item => item.id === id) || views[0];
      if (handle) return handle(options, views, target);
      if (options) {
        writes.push({ id, body: structuredClone(options.body) });
        const secretsSet = { ...(target.secretsSet || {}) };
        for (const key of options.body.clearSecrets || []) secretsSet[key] = false;
        for (const key of Object.keys(options.body.secrets || {})) secretsSet[key] = true;
        const updated = { ...target, revision: `rev-${id}-${writes.length}`, authorized: options.body.authorized,
          enabled: options.body.enabled, values: structuredClone(options.body.values), secretsSet };
        views = views.map(item => item.id === id ? updated : item);
        return structuredClone(updated);
      }
      return { plugins: structuredClone(views), events: { delivered: 17, failed: 12, dropped: 23 }, limits: { plugins: 32, dataBytes: 262144 } };
    },
  });
  const list = () => $("plugins-list");
  const cardFor = id => list().children.find(card => descendants(card).some(node => node.tag === "code" && node.textContent === id));
  const card = () => list().children[0];
  const controls = (root = card()) => descendants(root).filter(node => ["input", "select", "textarea"].includes(node.tag));
  const inputs = (root = card()) => descendants(root).filter(node => node.tag === "input");
  const buttons = (root = card()) => descendants(root).filter(node => node.tag === "button");
  const fieldset = (root = card()) => descendants(root).find(node => node.tag === "fieldset" && node.className === "plugin-controls");
  const text = () => descendants(list()).map(node => node.textContent).join(" ");
  return {
    $, plugins, writes, requests, el, inputs, controls, buttons, fieldset, text, list, card, cardFor,
    async load() { await plugins.showTab(true); },
    setInitial(next) { views = Array.isArray(next) ? next : [next]; },
    failure(fn) { handle = fn; },
  };
}

test("plugin drafts authorize, configure, keep secrets write-only, and save", async t => {
  const ui = setup(t);
  await ui.load();
  assert.equal(ui.plugins.dirty, false);
  assert.equal(ui.$("plugins-state").textContent, "已同步");
  const [authorize, enable, labelInput, eventInput] = ui.controls();
  assert.equal(enable.disabled, true);
  assert.equal(labelInput.value, "default-label");
  assert.equal(eventInput.value, "ok");
  authorize.checked = true;
  authorize.onchange();
  assert.equal(enable.disabled, false);
  assert.equal(ui.plugins.dirty, true);
  enable.checked = true;
  enable.onchange();
  labelInput.value = "LABEL_SITE";
  labelInput.oninput();
  eventInput.value = "crash";
  eventInput.onchange();
  const secretInput = ui.inputs().find(node => node.type === "password");
  assert.equal(secretInput.placeholder, "可选");
  secretInput.value = "SECRET_TOP_123";
  secretInput.oninput();
  const save = ui.buttons().find(node => node.textContent === "保存插件设置");
  assert.equal(save.disabled, false);
  await save.onclick();
  assert.equal(ui.writes.length, 1);
  const body = ui.writes[0].body;
  assert.equal(body.revision, "rev1");
  assert.equal(body.authorized, true);
  assert.equal(body.enabled, true);
  assert.deepEqual(body.values, { label: "LABEL_SITE", eventMode: "crash" });
  assert.deepEqual(body.secrets, { token: "SECRET_TOP_123" });
  assert.deepEqual(body.clearSecrets, []);
  assert.equal(ui.plugins.dirty, false);
  assert.equal(ui.$("plugins-state").textContent, "已同步");
  const freshSecret = ui.inputs().find(node => node.type === "password");
  assert.equal(freshSecret.value, "");
  assert.equal(freshSecret.placeholder, "已保存；留空保持不变");
  assert.ok(ui.inputs().some(node => node.type === "checkbox" && node.parent?.textContent === ""));
});

test("plugin enable requires authorization and save failures preserve drafts", async t => {
  const ui = setup(t);
  await ui.load();
  const [authorize, enable, labelInput] = ui.controls();
  authorize.checked = true;
  authorize.onchange();
  enable.checked = true;
  enable.onchange();
  authorize.checked = false;
  authorize.onchange();
  assert.equal(enable.checked, false);
  assert.equal(enable.disabled, true);
  authorize.checked = true;
  authorize.onchange();
  enable.checked = true;
  enable.onchange();
  labelInput.value = "KEEP_DRAFT";
  labelInput.oninput();
  ui.failure(async () => {
    const error = new Error("插件设置已更改，请重新读取后再保存");
    error.status = 409;
    throw error;
  });
  await ui.buttons().find(node => node.textContent === "保存插件设置").onclick();
  assert.equal(ui.plugins.dirty, true);
  assert.equal(ui.$("plugins-state").textContent, "版本冲突");
  assert.match(ui.text(), /草稿已保留/);
  assert.match(ui.text(), /版本冲突/);
  assert.equal(ui.buttons().find(node => node.textContent === "保存插件设置").disabled, true);
  assert.equal(ui.controls()[2].value, "KEEP_DRAFT");
  ui.failure(null);
  await ui.$("plugins-reload").onclick();
  assert.equal(ui.plugins.dirty, false);
  assert.equal(ui.controls()[2].value, "default-label");
  ui.failure(async () => {
    const error = new Error("磁盘不可写");
    error.status = 500;
    throw error;
  });
  ui.controls()[2].value = "KEEP_ON_ERROR";
  ui.controls()[2].oninput();
  await ui.buttons().find(node => node.textContent === "保存插件设置").onclick();
  assert.equal(ui.plugins.dirty, true);
  assert.match(ui.text(), /磁盘不可写/);
  assert.equal(ui.controls()[2].value, "KEEP_ON_ERROR");
});

test("clearing a configured plugin secret sends clearSecrets", async t => {
  const initial = { ...pluginView(), secretsSet: { token: true }, revision: "rev1" };
  const ui = setup(t, initial);
  await ui.load();
  const secretInput = ui.inputs().find(node => node.type === "password");
  assert.equal(secretInput.placeholder, "已保存；留空保持不变");
  const clearBox = ui.inputs().find(node => node.type === "checkbox" && node.parent?.tag === "label" && node.parent.children.length === 2 && node.parent.children[1].textContent === "清除已保存的密钥");
  assert.ok(clearBox, "missing clear-secret checkbox");
  clearBox.checked = true;
  clearBox.onchange();
  assert.equal(secretInput.disabled, true);
  await ui.buttons().find(node => node.textContent === "保存插件设置").onclick();
  assert.equal(ui.writes.length, 1);
  assert.deepEqual(ui.writes[0].body.clearSecrets, ["token"]);
  assert.deepEqual(ui.writes[0].body.secrets, {});
  const freshSecret = ui.inputs().find(node => node.type === "password");
  assert.equal(freshSecret.placeholder, "可选");
});

test("saving one plugin locks only that card and preserves other drafts", async t => {
  const first = { ...pluginView(), id: "plugin-a" };
  const second = { ...pluginView(), id: "plugin-b", name: "Second plugin", revision: "rev-b1" };
  const ui = setup(t, [first, second]);
  await ui.load();
  const cardA = ui.cardFor("plugin-a");
  const cardB = ui.cardFor("plugin-b");
  const [authorizeA, enableA, labelA] = ui.controls(cardA);
  authorizeA.checked = true;
  authorizeA.onchange();
  enableA.checked = true;
  enableA.onchange();
  labelA.value = "NEW_A";
  labelA.oninput();
  let resolveA, aBody;
  ui.failure(options => {
    aBody = structuredClone(options.body);
    return new Promise(resolve => { resolveA = resolve; });
  });
  const saving = ui.buttons(cardA).find(node => node.textContent === "保存插件设置").onclick();
  assert.equal(ui.fieldset(cardA).disabled, true, "the submitted card must be locked");
  assert.equal(ui.fieldset(cardB).disabled, false, "other cards remain editable");
  assert.equal(ui.buttons(cardB).find(node => node.textContent === "保存插件设置").disabled, true, "parallel saves wait");
  const [, , labelB] = ui.controls(cardB);
  labelB.value = "KEEP_B_DRAFT";
  labelB.oninput();
  assert.equal(ui.plugins.dirty, true);
  assert.equal(ui.buttons(cardB).find(node => node.textContent === "保存插件设置").disabled, true, "saves are serialized");
  resolveA(structuredClone({ ...first, revision: "rev-a1", authorized: true, enabled: true,
    values: { ...first.values, label: "NEW_A" }, secretsSet: { token: true } }));
  await saving;
  ui.failure(null);
  assert.equal(ui.fieldset(cardA).disabled, false);
  assert.equal(ui.plugins.dirty, true, "plugin B still has an unsaved draft");
  const freshLabelB = ui.controls(cardB)[2];
  assert.equal(freshLabelB.value, "KEEP_B_DRAFT");
  assert.match(descendants(ui.cardFor("plugin-b")).map(node => node.textContent).join(" "), /尚未保存/);
  assert.equal(aBody.values.label, "NEW_A");
  const bsave = ui.buttons(cardB).find(node => node.textContent === "保存插件设置");
  assert.equal(bsave.disabled, false);
  await bsave.onclick();
  assert.equal(ui.writes.length, 1);
  assert.equal(ui.writes[0].id, "plugin-b");
  assert.equal(ui.writes[0].body.values.label, "KEEP_B_DRAFT");
  assert.equal(ui.plugins.dirty, false);
  // Saving B does not reset A's committed state.
  assert.equal(ui.controls(cardA)[2].value, "NEW_A");
});

test("invalid plugin manifests show explicit errors and cannot be saved", async t => {
  const broken = { ...pluginView(), error: "plugin.json: 不支持的插件接口版本 2", config: [], capabilities: [], secrets: [] };
  const ui = setup(t, broken);
  await ui.load();
  assert.match(ui.text(), /插件清单无效/);
  assert.equal(ui.buttons().length, 0);
  assert.equal(ui.$("plugins-state").textContent, "已同步");
});

test("plugin settings markup exposes the plugins tab and reload behavior", async t => {
  for (const id of ["tab-plugins", "settings-plugins", "plugins-state", "plugins-empty", "plugins-list", "plugins-error", "plugins-reload"]) {
    assert.ok(markup.includes(`id="${id}"`), `missing ${id}`);
  }
  const ui = setup(t);
  await ui.load();
  assert.ok(ui.requests.some(item => item.path === "/admin/api/plugins"));
  const count = ui.requests.length;
  await ui.plugins.showTab(false);
  await ui.plugins.showTab(true);
  assert.ok(ui.requests.length > count, "returning to the plugins tab should refresh");
});

test("plugin directory reads lock all cards and keep unsaved input on failure", async t => {
  const ui = setup(t, [pluginView(), { ...pluginView(), id: "other" }]);
  await ui.load();
  for (const n of [17,12,23]) assert.ok(ui.$("plugins-events").textContent.includes(String(n)));
  const input = ui.controls()[2];
  input.value = "retain";
  input.oninput();
  let reject;
  ui.failure(() => new Promise((_, fail) => { reject = fail; }));
  const loading = ui.$("plugins-reload").onclick();
  await ui.plugins.showTab(false);
  await ui.plugins.showTab(true);
  assert.ok(ui.list().children.every(card => ui.fieldset(card).disabled));
  reject(new Error("offline"));
  await loading;
  assert.ok(ui.list().children.every(card => !ui.fieldset(card).disabled));
  assert.equal(ui.controls()[2].value, "retain");
  assert.equal(ui.plugins.dirty, true);
  assert.equal(ui.plugins.busy, false);
});

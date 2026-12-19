import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { initMenus } from "../internal/web/static/menus.mjs";

const markup = readFileSync(new URL("../internal/web/static/settings.html", import.meta.url), "utf8");
const entry = (title, children = []) => ({ title, type: "home", target: "", children });
const catalog = () => ({
  limits: { menus: 32, locations: 32, items: 128, depth: 5 },
  revision: "rev1", theme: "default", locations: [{ id: "primary", label: "Header" }, { id: "footer", label: "Footer" }],
  bindings: {}, menus: [], targets: {
    page: [{ value: "intro", label: "Personal profile" }], post: [{ value: "a".repeat(32), label: "First article" }],
    tag: [{ value: "Go", label: "Go" }], category: [{ value: "编程", label: "编程" }],
  },
});

function setup(t, data = catalog(), handle) {
  const original = globalThis.window;
  let confirm = true;
  globalThis.window = { confirm: () => confirm };
  t.after(() => { if (original === undefined) delete globalThis.window; else globalThis.window = original; });
  const nodes = new Map(), writes = [];
  const el = (tag, className, textContent = "") => ({
    tag, className, textContent, value: "", children: [], classList: { toggle() {} },
    setAttribute(name, value) { this[name] = value; },
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
    get firstChild() { return this.children[0]; },
    focus() { this.focused = true; }, select() {},
    set innerHTML(_) { assert.fail("menu content must be rendered as text"); },
  });
  const $ = id => {
    assert.ok(markup.includes(`id="${id}"`), id);
    if (!nodes.has(id)) nodes.set(id, el(id));
    return nodes.get(id);
  };
  const menus = initMenus({ $, el, request: async (path, options) => {
    assert.equal(path, "/admin/api/menus");
    if (options) {
      assert.equal(options.method, "PUT");
      writes.push(structuredClone(options.body));
    }
    if (handle) return handle(options, data);
    if (options) data = { ...data, ...structuredClone(options.body), revision: `rev${writes.length + 1}` };
    return data;
  } });
  function all(node) { return [node, ...node.children.flatMap(all)]; }
  const inputs = tag => all($("menu-items")).filter(n => n.tag === tag);
  const button = (position, action) => inputs("button").filter(n => n.textContent === action)[position];
  const field = (position, part) => all($("menu-items")).filter(n => n.className === "menu-inputs")[position].children[part];
  function edit(input, value) { input.value = value; return (input.oninput || input.onchange)(); }
  return {
    $, menus, writes, button, edit, inputs, confirm: value => { confirm = value; },
    title: i => field(i, 0), type: i => field(i, 1), target: i => field(i, 2).firstChild,
    manual: i => field(i, 2).children[1],
    location: i => $("menu-bindings").children[i].firstChild,
    add: () => $("menu-add-item").onclick(), save: () => $("menus-save").onclick(),
  };
}

test("navigation drafts move nested items intact and persist the active theme's bindings", async t => {
  const ui = setup(t);
  const { $, menus, edit, writes } = ui;
  await menus.showTab(true);
  $("menus-new").onclick();
  const id = $("menus-select").value;
  assert.match(id, /^[a-z][a-z0-9-]{0,31}$/);
  edit($("menu-name"), "Header nav");
  edit(ui.location(0), id);
  for (const title of ["A", "B", "C", "D"]) { ui.add(); edit(ui.title(ui.inputs("input").length - 1), title); }
  ui.button(3, "缩进").onclick(); // D under C
  ui.button(2, "缩进").onclick(); // C and D under B
  assert.equal(ui.button(1, "缩进").disabled, false);
  ui.button(1, "上移").onclick();
  ui.button(2, "提升").onclick(); // D becomes sibling of C
  ui.button(1, "下移").onclick();
  ui.confirm(false);
  ui.button(0, "删除").onclick();
  assert.equal(ui.inputs("input").length, 4);
  ui.button(3, "删除").onclick();
  assert.equal(menus.dirty, true);
  await ui.save();
  assert.deepEqual(writes[0], {
    theme: "default", revision: "rev1", bindings: { primary: id },
    menus: [{ id, name: "Header nav", items: [entry("B", [entry("D"), entry("C")])] }],
  });
  assert.equal(menus.dirty, false);
  ui.confirm(true);
  edit(ui.location(0), "");
  edit(ui.location(1), id);
  await ui.save();
  assert.deepEqual(writes[1].bindings, { footer: id });
  assert.equal(writes[1].revision, "rev2");
  $("menu-remove").onclick();
  await ui.save();
  assert.deepEqual(writes[2].bindings, {});
  assert.deepEqual(writes[2].menus, []);
});

test("stale links are preserved, visible targets can be selected and invalid external links are rejected", async t => {
  const data = catalog();
  data.menus.push({ id: "old", name: "Old", items: [
    { type: "page", title: "<b>Old</b>", target: "deleted", children: null },
    { type: "tag", title: "Coding", target: "go", children: [] },
  ] });
  const ui = setup(t, data);
  await ui.menus.showTab(true);
  assert.equal(ui.inputs("small").length, 1);
  assert.equal(ui.target(0).value, "deleted");
  assert.equal(ui.title(0).value, "<b>Old</b>");
  assert.equal(ui.target(1).value, "Go");
  for (const [i, type] of ["page", "category", "post", "tag"].entries()) {
    ui.add();
    ui.edit(ui.type(i + 2), type);
    ui.edit(ui.target(i + 2), data.targets[type][0].value);
    assert.equal(ui.title(i + 2).value, data.targets[type][0].label);
  }
  ui.add();
  ui.edit(ui.type(6), "archive");
  ui.add();
  ui.edit(ui.type(7), "external");
  for (const invalid of ["", "javascript:bad", "//evil.invalid", "http://example.org/", "https://user:pass@example.org/"]) {
    ui.edit(ui.target(7), invalid);
    await ui.save();
    assert.equal(ui.writes.length, 0);
  }
  ui.edit(ui.target(7), "https://example.org/");
  ui.edit(ui.title(7), "长".repeat(41));
  await ui.save();
  assert.equal(ui.writes.length, 0);
  ui.edit(ui.title(7), "Site");
  await ui.save();
  assert.deepEqual(ui.writes[0].menus[0].items.map(item => item.target), [
    "deleted", "go", "intro", "编程", "a".repeat(32), "Go", "", "https://example.org/",
  ]);
});

test("conflicts and unsuccessful theme changes preserve drafts until explicit reload", async t => {
  const data = catalog();
  data.menus.push({ id: "menu", name: "Remote", items: [] });
  const ui = setup(t, data, options => {
    if (options) throw Object.assign(new Error("stale"), { status: 409 });
    return data;
  });
  const { $, menus } = ui;
  await menus.showTab(true);
  ui.edit($("menu-name"), "Draft");
  await ui.save();
  assert.equal($("menus-save").disabled, true);
  assert.equal($("menu-name").value, "Draft");
  assert.equal(menus.dirty, true);
  ui.confirm(false);
  await $("menus-reload").onclick();
  menus.showTab(false);
  assert.equal(menus.beginThemeChange(), false);
  ui.confirm(true);
  assert.equal(menus.beginThemeChange(), true);
  menus.endThemeChange(false);
  await menus.showTab(true);
  assert.equal($("menu-name").value, "Draft");
  await $("menus-reload").onclick();
  assert.equal($("menu-name").value, "Remote");
  assert.equal(menus.dirty, false);
  ui.edit($("menu-name"), "Changed");
  assert.equal(menus.beginThemeChange(), true);
  data.theme = "next";
  await menus.endThemeChange(true);
  assert.equal($("menus-theme").textContent, "next");
  assert.equal(menus.dirty, false);
});

test("only one menu request can run at a time and limits include descendants", async t => {
  const pending = Promise.withResolvers();
  const data = catalog();
  data.limits = { menus: 2, locations: 2, items: 4, depth: 2 };
  data.menus = Array.from({ length: data.limits.menus }, (_, i) => ({ id: `m${i}`, name: `Menu ${i}`, items: [] }));
  data.menus[0].items.push(entry("A", Array.from({ length: data.limits.items - 1 }, () => entry("B"))));
  const ui = setup(t, data, async options => options ? pending.promise : data);
  await ui.menus.showTab(true);
  assert.equal(ui.$("menus-new").disabled, true);
  assert.equal(ui.$("menu-add-item").disabled, true);
  assert.equal(ui.$("menu-count").textContent, "4 / 4");
  assert.equal(ui.button(2, "缩进").disabled, true);
  ui.edit(ui.$("menus-select"), "m1");
  ui.add();
  const saving = ui.save();
  assert.equal(ui.menus.busy, true);
  assert.equal(ui.menus.beginThemeChange(), false);
  await ui.save();
  assert.equal(ui.writes.length, 1);
  pending.resolve({ ...data, ...ui.writes[0], revision: "rev2" });
  await saving;
  assert.equal(ui.menus.busy, false);
  assert.equal(ui.menus.dirty, false);
});

test("manual targets remain editable while unavailable and are resolved on reload", async t => {
  const data = catalog();
  const ui = setup(t, data);
  await ui.menus.showTab(true);
  ui.$("menus-new").onclick();
  ui.add();
  ui.edit(ui.type(0), "page");
  ui.edit(ui.manual(0), "future");
  await ui.save();
  assert.equal(ui.writes[0].menus[0].items[0].target, "future");
  assert.equal(ui.target(0).value, "future");
  assert.equal(ui.inputs("small").length, 1);
  data.targets.page.push({ value: "future", label: "Now published" });
  await ui.$("menus-reload").onclick();
  assert.equal(ui.target(0).value, "future");
  assert.equal(ui.inputs("small").length, 0);
});

test("indentation includes the entire subtree up to the depth returned by the site", async t => {
  const ui = setup(t);
  await ui.menus.showTab(true);
  ui.$("menus-new").onclick();
  for (let i = 0; i < 6; i++) ui.add();
  for (let i = 5; i >= 2; i--) ui.button(i, "缩进").onclick();
  assert.equal(ui.button(1, "缩进").disabled, true);
  await ui.save();
  let items = ui.writes[0].menus[0].items;
  assert.equal(items.length, 2);
  let depth = 0;
  while (items.length) { depth++; items = items.at(-1).children; }
  assert.equal(depth, 5);
});

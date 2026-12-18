import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { initThemeSettings } from "../internal/web/static/theme-settings.mjs";

const read = (name) => readFileSync(new URL(`../internal/web/static/${name}`, import.meta.url), "utf8");
const code = read("settings.js").split("// Public blog templates are independent of the workbench palette above.")[1].split("// General preferences")[0];
const markup = read("settings.html");
const themes = [
  { id: "default", name: "默认" },
  { id: "journal", name: "Journal", version: "1.2.0", description: "Editorial theme" },
  { id: "broken", name: "Broken", error: "模板有误" },
];

function setup(request) {
  const nodes = new Map();
  const element = () => ({
    textContent: "", value: "", hidden: true, disabled: false, children: [],
    replaceChildren(...children) { this.children = children; this.value = ""; },
    append(...children) { this.children.push(...children); },
    setAttribute(name, value) { this[name] = value; },
    setCustomValidity(message) { this.validationMessage = message; },
    focus() {},
    reportValidity() { return true; },
    removeAttribute(name) { delete this[name]; },
  });
  const get = (id) => {
    assert.ok(markup.includes(`id="${id}"`), `missing ${id}`);
    if (!nodes.has(id)) nodes.set(id, element());
    return nodes.get(id);
  };
  const load = runInNewContext(`${code}\nloadBlogThemes`, {
    $: get, URLSearchParams, request, initThemeSettings,
    alertAt(id, text = "") { Object.assign(get(id), { textContent: text, hidden: !text }); },
    el(tag, className, textContent) { return { ...element(), tag, className, textContent }; },
  });
  return {
    load, get: (suffix) => get(`blog-template-${suffix}`), editor: (suffix) => get(`theme-settings-${suffix}`),
    choose(id) { const select = get("blog-template-select"); select.value = id; select.onchange(); },
  };
}

test("theme selection updates real-content preview URLs but requires explicit activation", async () => {
  const calls = [];
  const post = "/posts/abc";
  const page = "/pages/about-me";
  const ui = setup(async (url, options) => {
    calls.push([url, options?.method, options?.body?.id]);
    const active = options?.body.id || "default";
    return { active, effective: active, themes, previews: { post, page } };
  });
  await ui.load();
  assert.equal(ui.get("enable").disabled, true);
  ui.choose("journal");
  assert.equal(calls.length, 1);
  assert.equal(ui.get("enable").disabled, false);
  assert.match(ui.get("description").textContent, /Editorial theme/);
  for (const [kind, path] of Object.entries({ home: "/", post, page })) {
    assert.match(markup, new RegExp(`id="blog-template-preview-${kind}" target="_blank" rel="noopener noreferrer"`));
    assert.equal(ui.get(`preview-${kind}`).hidden, false);
    const url = new URL(ui.get(`preview-${kind}`).href, "http://localhost");
    assert.equal(url.pathname, "/admin/theme-preview/journal");
    assert.equal(url.searchParams.get("path"), path);
  }
  await ui.get("enable").onclick();
  assert.deepEqual(calls, [["/admin/api/themes", undefined, undefined], ["/admin/api/themes", "POST", "journal"]]);
  assert.equal(ui.get("status").textContent, "当前主题：Journal");
  assert.equal(ui.get("enable").disabled, true);
});

test("broken themes cannot be previewed or activated; fallback can be made explicit", async () => {
  const calls = [];
  const ui = setup(async (_url, options) => {
    calls.push(options?.body?.id);
    return { active: options?.body.id || "broken", effective: "default", themes, previews: {} };
  });
  await ui.load();
  assert.match(ui.get("status").textContent, /Broken.*默认.*回退/);
  assert.equal(ui.get("error").textContent, "模板有误");
  assert.equal(ui.get("preview-home").hidden, true);
  assert.equal(ui.get("enable").disabled, true);
  ui.choose("default");
  assert.equal(ui.get("error").hidden, true);
  assert.equal(ui.get("enable").disabled, false);
  assert.equal(ui.get("preview-home").hidden, false);
  assert.equal(ui.get("preview-post").hidden, true);
  assert.equal(ui.get("preview-page").hidden, true);
  await ui.get("enable").onclick();
  assert.deepEqual(calls, [undefined, "default"]);
});

test("list errors are retryable and failed activation keeps the active theme and selection", async () => {
  let first = true;
  const ui = setup(async (_url, options) => {
    if (options?.method) throw new Error("启用失败");
    if (first) { first = false; throw new Error("读取失败"); }
    return { active: "default", effective: "default", themes };
  });
  await ui.load();
  assert.equal(ui.get("retry").hidden, false);
  assert.equal(ui.get("select").disabled, true);
  await ui.get("retry").onclick();
  ui.choose("journal");
  await ui.get("enable").onclick();
  assert.equal(ui.get("error").textContent, "启用失败");
  assert.equal(ui.get("select").value, "journal");
  assert.equal(ui.get("status").textContent, "当前主题：默认");
  assert.equal(ui.get("enable").disabled, false);
});

function editorFixture(t, handle) {
  const groups = [{ id: "home", title: "Home", fields: [
    { id: "visible", type: "boolean", label: "Visible", default: true },
    { id: "cards", type: "repeater", label: "Cards", maxItems: 2, default: [{ title: "default" }],
      fields: [{ id: "title", type: "text", label: "Title", default: "new" }] },
  ] }];
  const data = { id: "journal", revision: "rev1", groups, values: { visible: true, cards: [{ title: "original" }] } };
  const catalog = { active: "default", effective: "default", themes: themes.map(theme => ({ ...theme, hasSettings: theme.id === data.id })) };
  const ui = setup(async (url, options) => {
    if (url === "/admin/api/themes") return catalog;
    if (!options) {
      assert.equal(url, "/admin/api/themes/journal/settings");
      return data;
    }
    return handle(url, options, data);
  });
  let confirm = true;
  const savedWindow = globalThis.window;
  globalThis.window = { confirm: () => confirm };
  t.after(() => { if (savedWindow === undefined) delete globalThis.window; else globalThis.window = savedWindow; });
  const group = () => ui.editor("fields").children[0];
  const rows = () => group().children[2].children[1].children;
  return {
    ...ui, confirm: value => { confirm = value; },
    async open() { await ui.load(); ui.choose(data.id); await ui.get("settings").onclick(); },
    toggle() { const input = group().children[1].children[1]; input.checked = !input.checked; input.onchange(); },
    add() { group().children[2].children.at(-1).onclick(); },
    row: i => rows()[i].children[1].children[1],
    moveUp: i => rows()[i].children[0].children[1].onclick(),
    remove: i => rows()[i].children[0].children[3].onclick(),
    submit: () => ui.editor("form").onsubmit({ preventDefault() {} }),
  };
}

test("theme editor saves ordered rows and explicit false without activating, reset and discard require confirmation", async t => {
  const writes = [];
  const ui = editorFixture(t, (url, options, data) => {
    writes.push({ url, method: options.method, ...structuredClone(options.body) });
    return { ...data, values: options.body.values, revision: "rev2" };
  });
  await ui.open();
  ui.toggle();
  ui.add();
  ui.row(1).value = "second";
  ui.row(1).oninput();
  ui.moveUp(1);
  assert.equal(ui.get("enable").disabled, true);
  await ui.submit();
  assert.deepEqual(writes, [{ url: "/admin/api/themes/journal/settings", method: "PUT", revision: "rev1",
    values: { visible: false, cards: [{ title: "second" }, { title: "original" }] } }]);
  assert.equal(ui.get("enable").disabled, false);
  ui.confirm(false);
  ui.editor("reset").onclick();
  assert.equal(ui.row(0).value, "second");
  ui.confirm(true);
  ui.editor("reset").onclick();
  assert.equal(ui.row(0).value, "default");
  assert.equal(writes.length, 1);
  ui.confirm(false);
  ui.choose("default");
  assert.equal(ui.get("select").value, "journal");
  ui.remove(0);
  await ui.submit();
  assert.equal(writes[1].revision, "rev2");
  assert.deepEqual(writes[1].values, { visible: true, cards: [] });
});

test("draft preview is sandboxed, late replies are ignored and conflicts keep the draft", async t => {
  const pending = Promise.withResolvers();
  const calls = [];
  const ui = editorFixture(t, (url, options) => {
    calls.push({ url, options });
    if (options.method === "PUT") throw Object.assign(new Error("stale"), { status: 409 });
    return calls.length === 1 ? pending.promise : "<p>draft</p>";
  });
  await ui.open();
  const preview = ui.editor("preview");
  const output = ui.editor("output");
  const first = preview.onclick();
  ui.row(0).value = "private draft";
  ui.row(0).oninput();
  pending.resolve("<p>outdated</p>");
  await first;
  assert.equal(output.children.length, 0);
  await preview.onclick();
  const frame = output.children[0];
  assert.equal(frame.tag, "iframe");
  assert.equal(frame.sandbox, "");
  assert.equal(frame.srcdoc, "<p>draft</p>");
  assert.equal(calls[1].options.method, "POST");
  assert.equal(calls[1].options.body.values.cards[0].title, "private draft");
  assert.equal(calls[1].url, "/admin/theme-preview/journal?path=%2F");
  await ui.submit();
  assert.equal(ui.row(0).value, "private draft");
  assert.equal(ui.editor("save").disabled, true);
  assert.equal(ui.editor("reload").hidden, false);
  ui.confirm(false);
  await ui.editor("reload").onclick();
  assert.equal(ui.row(0).value, "private draft");
  ui.confirm(true);
  await ui.editor("reload").onclick();
  assert.equal(ui.row(0).value, "original");
  ui.editor("cancel").onclick();
  assert.equal(ui.editor("fields").children.length, 0);
});

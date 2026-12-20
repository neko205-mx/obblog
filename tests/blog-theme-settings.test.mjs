import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { contentInput, initThemeSettings } from "../internal/web/static/theme-settings.mjs";

const read = (name) => readFileSync(new URL(`../internal/web/static/${name}`, import.meta.url), "utf8");
const code = read("settings.js").split("// Public blog templates are independent of the workbench palette above.")[1].split("// General preferences")[0];
const markup = read("settings.html");
const themes = [
  { id: "default", name: "默认" },
  { id: "journal", name: "Journal", version: "1.2.0", description: "Editorial theme" },
  { id: "broken", name: "Broken", error: "模板有误" },
];

function setup(request, menus = { beginThemeChange: () => true, endThemeChange() {} }, widgets) {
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
    $: get, URLSearchParams, request, initThemeSettings, menus,
    ...(widgets ? { widgets } : {}),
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

test("saved previews use the selected theme endpoint for all new views and arbitrary page links", async () => {
  const previews = {
    page: "/pages/intro", category: "/archives?category=技术", tag: "/archives?tag=Go", search: "/archives?q=search", author: "/author", notFound: "/404",
    pages: [{ title: "Intro", url: "/pages/intro" }, { title: "<script>links</script>", url: "/pages/all" }],
  };
  const ui = setup(async () => ({ active: "default", effective: "default", themes, previews }));
  await ui.load();
  ui.choose("journal");
  const view = ui.get("view"), path = ui.get("path"), link = ui.get("preview-path");
  const valid = target => {
    const url = new URL(link.href, "https://site.example/");
    assert.equal(url.pathname, "/admin/theme-preview/journal");
    assert.deepEqual([...url.searchParams], [["path", target]]);
  };
  for (const target of [previews.category, previews.tag, previews.search, previews.author, previews.notFound, ...previews.pages.map(p => p.url)]) {
    assert.ok(view.children.some(child => child.value === target));
    view.value = target;
    view.onchange();
    valid(target);
  }
  path.value = "/archives?q=Go%20中文&limit=3&page=2";
  path.oninput();
  valid(path.value);
  for (const value of ["/admin/", "/api/vault", "//example.org/", "https://example.org/", ""]) {
    path.value = value;
    path.oninput();
    assert.equal(link.href, undefined);
  }
});

test("theme change guard blocks unsaved menu loss, failed activation does not clear the menu draft", async () => {
  const events = [];
  let allow = false, succeed = false;
  const ui = setup(async (_url, options) => {
    if (options?.method === "POST") {
      events.push("post");
      if (!succeed) throw new Error("failure");
    }
    return { active: "default", effective: "default", themes };
  }, { beginThemeChange: () => allow, endThemeChange: ok => events.push(ok) });
  await ui.load();
  ui.choose("journal");
  await ui.get("enable").onclick();
  assert.deepEqual(events, []);
  allow = true;
  await ui.get("enable").onclick();
  assert.deepEqual(events, ["post", false]);
  succeed = true;
  await ui.get("enable").onclick();
  assert.deepEqual(events, ["post", false, "post", true]);
});

test("preview request accepts an actual 404 HTML response but not non-HTML errors", async () => {
  const source = read("settings.js");
  const handler = source.slice(source.indexOf("async function request("), source.indexOf("function el("));
  const request = runInNewContext(`${handler}\nrequest`, { fetch: async url => url === "preview"
    ? new Response("<h1>404</h1>", { status: 404, headers: { "Content-Type": "text/html; charset=utf-8" } })
    : Response.json({ error: "not a preview" }, { status: 404 }) });
  assert.equal(await request("preview", { html: true }), "<h1>404</h1>");
  await assert.rejects(request("invalid", { html: true }), { status: 404 });
  await assert.rejects(request("preview"), { status: 404 });
});

function editorFixture(t, handle, warnings = []) {
  const groups = [{ id: "home", title: "Home", fields: [
    { id: "visible", type: "boolean", label: "Visible", default: true },
    { id: "cards", type: "repeater", label: "Cards", maxItems: 2, default: [{ title: "default" }],
      fields: [{ id: "title", type: "text", label: "Title", default: "new" }] },
  ] }];
  const data = { id: "journal", revision: "rev1", groups, warnings, values: { visible: true, cards: [{ title: "original" }] } };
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

test("draft preview uses its own document, late replies are ignored and conflicts keep the draft", async t => {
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
  assert.equal(frame.sandbox, undefined);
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


test("changed declarations show a warning and can be explicitly saved without editing unrelated fields", async t => {
  const writes = [];
  const ui = editorFixture(t, (_, options, data) => {
    writes.push(options.method);
    return { ...data, warnings: [], revision: "updated" };
  }, ["removedSetting"]);
  await ui.open();
  assert.match(ui.editor("state").textContent, /removedSetting/);
  assert.deepEqual(writes, []);
  assert.equal(ui.editor("save").disabled, false);
  await ui.submit();
  assert.deepEqual(writes, ["PUT"]);
  assert.doesNotMatch(ui.editor("state").textContent, /removedSetting/);
  assert.equal(ui.editor("save").disabled, true);
});

test("theme activation locks widgets like menus and unlocks when widget confirmation is cancelled", async () => {
  const events = [];
  let allowWidgets = false;
  const widgets = {
    busy: false, dirty: true,
    beginThemeChange: () => { events.push("widgets-begin"); return allowWidgets; },
    endThemeChange: ok => events.push(`widgets-end:${ok}`),
  };
  const menus = { beginThemeChange: () => { events.push("menus-begin"); return true; }, endThemeChange: ok => events.push(`menus-end:${ok}`) };
  const ui = setup(async (_url, options) => {
    if (options?.method) events.push("post");
    return { active: "default", effective: "default", themes };
  }, menus, widgets);
  await ui.load();
  ui.choose("journal");
  await ui.get("enable").onclick();
  assert.deepEqual(events, ["menus-begin", "widgets-begin", "menus-end:false"]);
  allowWidgets = true;
  await ui.get("enable").onclick();
  assert.deepEqual(events, ["menus-begin", "widgets-begin", "menus-end:false", "menus-begin", "widgets-begin", "post", "menus-end:true", "widgets-end:true"]);
});

test("integer number fields use step 1 while ordinary settings keep decimal steps", () => {
  const el = (tag, className, textContent = "") => ({
    tag, className, textContent, children: [], value: "", checked: false, step: "any", type: "",
    append(...children) { this.children.push(...children); },
    setAttribute(name, value) { this[name] = value; },
    setCustomValidity(message) { this.validationMessage = message; },
  });
  const values = { count: 3, size: 16.5 };
  const integer = contentInput({ id: "count", label: "篇数", type: "number", integer: true, default: 5 }, values, el, () => {}, false);
  assert.equal(integer.children[1].type, "number");
  assert.equal(integer.children[1].step, "1");
  const decimal = contentInput({ id: "size", label: "字号", type: "number", default: 16 }, values, el, () => {}, false);
  assert.equal(decimal.children[1].step, "any");
});

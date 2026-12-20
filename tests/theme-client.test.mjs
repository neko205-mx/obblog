import assert from "node:assert/strict";
import test from "node:test";
import { freeze, pageURL, query } from "../internal/web/static/theme-client.mjs";

const origin = "https://blog.example.test";

test("public client follows only internal reader document links", () => {
  for (const path of ["/", "/archives?tag=Go&page=2", "/author", "/pages/history#top", "/posts/" + "a".repeat(32)]) {
    assert.equal(pageURL(path, origin).href, origin + path);
  }
  for (const path of ["//manage.example.test/", "https://blog.example.test:8080/", "/admin/", "/install", "/api/posts", "/theme-preview/dark", "/media/a/b", "/pages/one/two", "javascript:void(0)"]) {
    assert.equal(pageURL(path, origin), null);
  }
});

test("public query uses encoded parameters, omits credentials, and never follows redirects", async t => {
  const old = globalThis.fetch, location = globalThis.location;
  t.after(() => {
    globalThis.fetch = old;
    if (location === undefined) delete globalThis.location; else globalThis.location = location;
  });
  globalThis.location = { origin };
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    return { ok: true, json: async () => ({ items: [] }) };
  };
  const controller = new AbortController();
  assert.deepEqual(await query("/api/search", { q: "Go & 旅行", page: 2 }, { signal: controller.signal }), { items: [] });
  assert.deepEqual(await query("/api/plugins/local-playlist/playlist", { limit: 2 }, { signal: controller.signal }), { items: [] });
  const [{ url, init }, pluginCall] = calls;
  assert.equal(url.origin, origin);
  assert.equal(url.searchParams.get("q"), "Go & 旅行");
  assert.equal(url.searchParams.get("page"), "2");
  assert.equal(init.credentials, "omit");
  assert.equal(init.redirect, "error");
  assert.equal(init.signal, controller.signal);
  assert.equal(pluginCall.url.pathname, "/api/plugins/local-playlist/playlist");
  assert.equal(pluginCall.url.searchParams.get("limit"), "2");
  for (const path of ["/admin/api/settings", "/api/vault", "/api/posts?path=x", "//reader.test/api/search", "/api/pages/../vault", "/api/menus/a/b", "/api/plugins/a/b/c", "/api/plugins/Bad/x", "/api/plugins/a/x y"]) {
    await assert.rejects(query(path), TypeError);
  }
  assert.equal(calls.length, 2);
  globalThis.fetch = async () => ({ ok: false, status: 503 });
  await assert.rejects(query("/api/archives"), /503/);
});

test("theme options and module lists are recursively immutable", () => {
  const config = freeze({ options: { links: [{ title: "Title" }] }, modules: ["example.mjs"] });
  assert.throws(() => config.modules.push("other.mjs"), TypeError);
  assert.throws(() => { config.options.links[0].title = "changed"; }, TypeError);
});

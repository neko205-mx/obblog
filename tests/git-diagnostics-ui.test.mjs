import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";

const read = name => readFileSync(new URL(`../internal/web/static/${name}`, import.meta.url), "utf8");
const detail = '<img src=x onerror=alert(1)>\nGit failure';

function dom(markup) {
  const nodes = new Map();
  function el(tag, className, textContent = "") {
    return {
      tag, className, textContent, children: [],
      append(...children) { this.children.push(...children); },
      replaceChildren(...children) { this.children = children; },
      set innerHTML(_) { assert.fail("Git logs must be inserted as text"); },
    };
  }
  function get(id) {
    assert.ok(markup.includes(`id="${id}"`), `missing ${id}`);
    if (!nodes.has(id)) nodes.set(id, el("div"));
    return nodes.get(id);
  }
  return { get, el };
}

test("installer exports only the current failure as plain text and clears it on reset", async () => {
  const { get, el } = dom(read("install.html"));
  let exported, clicked, timer, revoked;
  const sandbox = {
    document: {
      getElementById: get,
      createElement: tag => Object.assign(el(tag), { click() { clicked = this; }, remove() {} }),
      body: el("body"),
    },
    Blob,
    URL: {
      createObjectURL(blob) { exported = blob; return "blob:install-log"; },
      revokeObjectURL(url) { revoked = url; },
    },
    setTimeout(fn) { timer = fn; },
    fetch: async () => ({ ok: false, status: 400, json: async () => ({ error: "克隆失败", gitLog: detail }) }),
  };
  const code = read("install.js").split('$("end-test-button").onclick')[0];
  runInNewContext(code, sandbox);
  await assert.rejects(sandbox.request("/install/api/configure"), err => {
    assert.equal(err.message, "克隆失败");
    sandbox.error(err.message, err.gitLog);
    return true;
  });
  assert.equal(get("setup-git-log").hidden, false);
  assert.equal(get("setup-git-log").open, false);
  assert.equal(get("setup-git-log-text").textContent, detail);
  get("setup-git-log-download").onclick();
  assert.equal(clicked.download, "obvault-git-install.txt");
  assert.equal(exported.type, "text/plain;charset=utf-8");
  assert.equal(await exported.text(), detail);
  timer();
  assert.equal(revoked, clicked.href);
  sandbox.error("另一次错误");
  assert.equal(get("setup-git-log").hidden, true);
  assert.equal(get("setup-git-log-text").textContent, "");
});

test("Git tab log refresh follows all operation outcomes and renders newest first", async () => {
  const markup = read("settings.html");
  const { get, el } = dom(markup);
  const calls = [];
  const logs = [
    { time: "2026-01-03T03:04:05Z", operation: "<i>push</i>", detail },
    { time: "2026-01-01T04:05:06Z", operation: "clone", detail: "Earlier failure" },
  ];
  const sandbox = {
    $: get, el, publicationBusy: false, systemBusy: false, typechoImportBusy: false,
    notesLoaded: true, clearPublication() {}, currentTab: "git",
    async request(path) {
      calls.push(path);
      if (path === "/admin/api/git/logs") return { logs };
      if (path.endsWith("/pull")) throw new Error("拉取失败");
      return { state: "offline", message: "远端不可用" };
    },
  };
  const source = read("settings.js");
  runInNewContext(source.split("// Git actions remain explicit")[1].split("\n").slice(1).join("\n").split("// Publishing uses")[0], sandbox);
  assert.match(source, /if \(key === "git"\) void loadGitLogs\(\)/);
  assert.match(markup, /href="\/admin\/api\/git\/logs\/export" download/);
  await get("git-logs-refresh").onclick();
  await get("git-check").onclick();
  assert.equal(get("git-message").textContent, "远端不可用");
  await get("git-pull").onclick();
  assert.equal(get("git-message").textContent, "拉取失败");
  await get("git-push").onclick();
  assert.deepEqual(calls, ["/admin/api/git/logs", "/admin/api/git", "/admin/api/git/logs", "/admin/api/git/pull", "/admin/api/git/logs", "/admin/api/git/push", "/admin/api/git/logs"]);
  const [first, second] = get("git-logs-list").children.map(li => li.children[0]);
  assert.equal(first.children[0].textContent, "<i>push</i>");
  assert.equal(first.children[1].textContent, detail);
  assert.equal(second.children[1].textContent, "Earlier failure");
  assert.equal(get("git-logs-export").hidden, false);
});

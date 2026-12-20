// The page provides the same module configuration in preview and on the site.
const detail = /^\/api\/(?:posts\/[a-f0-9]{32}(?:\/related)?|(?:pages|menus)\/[a-z0-9-]{1,64}|plugins\/[a-z][a-z0-9-]{0,31}\/[a-z][a-z0-9-]{0,31})$/;
const lists = new Set(["/api/posts", "/api/pages", "/api/archives", "/api/tags", "/api/categories", "/api/stats", "/api/search"]);
export async function query(path, params = {}, { signal } = {}) {
  if (typeof path !== "string" || (!lists.has(path) && !detail.test(path))) throw new TypeError("不是公开查询接口");
  const url = new URL(path, globalThis.origin || location.origin);
  url.search = new URLSearchParams(params);
  const response = await fetch(url, { signal, credentials: "omit", redirect: "error", headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(`查询失败 (${response.status})`);
  return response.json();
}

export function freeze(value) {
  if (value && typeof value === "object") {
    for (const item of Object.values(value)) freeze(item);
    Object.freeze(value);
  }
  return value;
}

export function pageURL(href, base) {
  let url;
  try { url = new URL(href, base); } catch { return null; }
  if (url.origin !== new URL(base).origin || url.username || url.password) return null;
  if (!/^\/(?:archives|author|pages\/[a-z0-9-]{1,64}|posts\/[0-9a-f]{32})?$/.test(url.pathname)) return null;
  return url;
}

function readConfig(doc) {
  const node = doc.querySelector('script#ob-theme-client[src="/theme-client.mjs"][type="module"]');
  return freeze(JSON.parse(node.dataset.config));
}

function region(doc) {
  const nodes = doc.querySelectorAll("[data-ob-page]");
  return nodes.length === 1 ? nodes[0] : null;
}

// Import independent entries in parallel but mount in declaration order.
async function load({ modules }) {
  const results = await Promise.allSettled(modules.map(src => import(src)));
  const ready = [];
  results.forEach((result, i) => {
    if (result.status === "fulfilled") ready.push(result.value);
    else console.error("主题模块加载失败", modules[i], result.reason);
  });
  return ready;
}

function updateHead(next) {
  document.title = next.title;
  const selector = 'link[rel="stylesheet"],meta[name="description"],style';
  const old = [...document.head.querySelectorAll(selector)];
  for (const node of next.head.querySelectorAll(selector)) {
    const i = old.findIndex(current => current.isEqualNode(node));
    document.head.append(i < 0 ? document.importNode(node, true) : old.splice(i, 1)[0]);
  }
  for (const node of old) node.remove();
}

async function boot() {
  let config = readConfig(document), root = region(document), lifecycle, request, current = new URL(location.href);
  const emit = type => document.dispatchEvent(new CustomEvent(type, { detail: { config, root: root || document } }));
  // Only server-rendered classes and the layout ID belong to the page.
  // Keep classes added at runtime, the player and visitor preferences intact.
  let layoutClasses = [...document.body.classList];
  function updateBody(next) {
    document.body.classList.remove(...layoutClasses);
    layoutClasses = [...next.body.classList];
    document.body.classList.add(...layoutClasses);
    if (next.body.hasAttribute("id")) document.body.id = next.body.id;
    else document.body.removeAttribute("id");
  }

  function mount(modules, event) {
    lifecycle = new AbortController();
    const { signal } = lifecycle;
    for (const mod of modules) {
      try {
        const dispose = mod.mount?.({ root: root || document, signal, config, query, navigate });
        if (typeof dispose === "function") signal.addEventListener("abort", dispose, { once: true });
      } catch (error) { console.error("主题组件加载失败", error); }
    }
    emit(event);
  }
  function leave() {
    if (!lifecycle || lifecycle.signal.aborted) return;
    emit("page:leave");
    lifecycle.abort();
  }
  function position(url, y) {
    let id = url.hash.slice(1);
    try { id = decodeURIComponent(id); } catch { /* literal fragment */ }
    const anchor = id && document.getElementById(id);
    if (anchor) anchor.scrollIntoView();
    else window.scrollTo({ top: y, behavior: "instant" });
  }
  async function navigate(href, { pop = false } = {}) {
    const url = pageURL(href, location.href);
    if (!url) return false;
    if (config.preview || !root) { location.assign(url.href); return false; }
    request?.abort();
    const ticket = request = new AbortController();
    try {
      const res = await fetch(url, { credentials: "omit", redirect: "error", signal: ticket.signal, headers: { Accept: "text/html" } });
      if (!res.ok || !res.headers.get("Content-Type")?.startsWith("text/html")) throw new Error("页面不可用");
      const doc = new DOMParser().parseFromString(await res.text(), "text/html");
      const next = readConfig(doc), node = region(doc);
      if (!node || next.preview || next.theme !== config.theme || next.revision !== config.revision || JSON.stringify(next.options) !== JSON.stringify(config.options)) throw new Error("主题已更新");
      const modules = await load(next);
      if (ticket.signal.aborted) return false;
      for (const child of node.querySelectorAll("script,base")) child.remove();
      const replacement = document.importNode(node, true);
      if (!pop) {
        history.replaceState({ ...history.state, obY: scrollY }, "");
        history.pushState({ obY: 0 }, "", url);
      }
      leave();
      root.replaceWith(replacement);
      root = replacement;
      config = next;
      current = url;
      updateHead(doc);
      updateBody(doc);
      mount(modules, "page:loaded");
      position(url, pop ? history.state?.obY || 0 : 0);
      return true;
    } catch (error) {
      if (!ticket.signal.aborted) {
        if (pop) location.reload(); else location.assign(url.href);
      }
      return false;
    }
  }
  const modules = await load(config);
  Object.defineProperty(window, "OBTheme", { value: Object.freeze({ get config() { return config; }, query, navigate }) });
  mount(modules, "page:ready");
  window.addEventListener("pagehide", event => { request?.abort(); if (!event.persisted) leave(); });
  if (!root || config.preview) return;
  history.scrollRestoration = "manual";
  document.addEventListener("click", event => {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const link = event.target.closest?.("a[href]");
    if (!link || link.hasAttribute("download") || link.closest("[data-ob-native]") || (link.target && link.target !== "_self") || link.relList.contains("external")) return;
    const url = pageURL(link.href, location.href);
    if (!url) return;
    if (url.pathname === current.pathname && url.search === current.search && (url.hash || link.getAttribute("href").startsWith("#"))) {
      request?.abort();
      return;
    }
    event.preventDefault();
    void navigate(url.href);
  });
  window.addEventListener("popstate", () => {
    request?.abort();
    if (current.pathname === location.pathname && current.search === location.search) {
      current = new URL(location.href);
      position(current, history.state?.obY || 0);
    } else void navigate(location.href, { pop: true });
  });
}

if (typeof document !== "undefined") boot().catch(error => console.error("主题交互不可用，保留普通导航", error));

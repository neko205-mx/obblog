// Listeners are scoped to the current page. The player is intentionally not.
export function mount({ root, signal, config, query }) {
  const $ = selector => root.querySelector(selector);
  const on = (node, type, handler) => node.addEventListener(type, handler, { signal });
  const search = $("#paper-search"), photo = $("#paper-photo");
  const input = search.querySelector("input"), list = search.querySelector("ul");
  const status = search.querySelector('[role="status"]'), fallback = search.querySelector("[data-fallback]");
  let timer, pending;
  function stopSearch() { clearTimeout(timer); pending?.abort(); }
  on(search, "close", stopSearch);
  signal.addEventListener("abort", stopSearch, { once: true });
  on($("[data-search]"), "click", () => { search.showModal(); input.focus(); });
  on(input, "input", () => {
    stopSearch();
    const q = input.value.trim();
    list.replaceChildren();
    status.textContent = q ? "正在搜索…" : "";
    fallback.textContent = q ? "在文章归档中查找" : "浏览归档";
    fallback.href = q ? `/archives?${new URLSearchParams({ q })}` : "/archives";
    if (!q) return;
    timer = setTimeout(async () => {
      const ticket = pending = new AbortController();
      try {
        const result = await query("/api/search", { q, limit: 10 }, { signal: ticket.signal });
        if (ticket.signal.aborted) return;
        for (const item of result.items) {
          const li = document.createElement("li"), link = document.createElement("a");
          link.textContent = item.title;
          link.href = item.url;
          li.append(link); list.append(li);
        }
        status.textContent = result.total ? `找到 ${result.total} 条，显示 ${result.items.length} 条` : "没有匹配的内容";
      } catch { if (!ticket.signal.aborted) status.textContent = "搜索暂不可用，请通过归档查询。"; }
    }, 180);
  });
  for (const dialog of [search, photo]) on(dialog.querySelector("[data-close]"), "click", () => dialog.close());
  const zoom = img => {
    const target = photo.querySelector("img");
    target.src = img.currentSrc || img.src;
    target.alt = img.alt;
    photo.showModal();
  };
  function images(scope) {
    for (const img of scope.querySelectorAll(".article-body img, .feed-cover")) {
      if (img.closest("a, button")) continue;
      img.tabIndex = 0;
      img.setAttribute("role", "button");
      img.setAttribute("aria-label", `放大图片：${img.alt}`);
      on(img, "click", () => zoom(img));
      on(img, "keydown", event => {
        if (event.key === "Enter" || event.key === " ") { event.preventDefault(); zoom(img); }
      });
    }
  }
  images(root);
  const html = document.documentElement;
  function preference(key, values, apply) {
    let index = 0;
    try { index = Math.max(0, values.indexOf(localStorage.getItem(`paper:${key}`))); } catch { /* storage disabled */ }
    const button = $(`[data-${key}]`);
    function render() { apply(values[index], button); }
    on(button, "click", () => {
      index = (index + 1) % values.length;
      try { localStorage.setItem(`paper:${key}`, values[index]); } catch { /* current page only */ }
      render();
    });
    render();
  }
  if (!html.hasAttribute("data-paper-mode")) html.dataset.paperMode = html.dataset.theme || "";
  preference("mode", ["site", "dark", "light"], (mode, button) => {
    const style = mode === "site" ? html.dataset.paperMode : mode;
    if (style) html.dataset.theme = style; else delete html.dataset.theme;
    button.textContent = { site: "站点配色", light: "浅色", dark: "深色" }[mode];
  });
  const normal = config.options.fontSize;
  preference("size", [...new Set([normal, 18, 21, 15].map(String))], (size, button) => {
    html.style.setProperty("--paper-reader-size", `${size}px`);
    button.textContent = `Aa ${size}`;
  });
  if (config.options.audioURL && !document.getElementById("paper-player")) {
    const audio = document.createElement("audio");
    audio.id = "paper-player";
    audio.setAttribute("aria-label", "站点音频");
    audio.controls = true;
    audio.preload = "none";
    audio.src = config.options.audioURL;
    document.body.append(audio);
  }
  $(".paper-tools").hidden = false;

  // Reuse the next page's rendered cards, including cover defaults, metadata
  // and future template changes. Keep native pagination until a fetch succeeds.
  let nav = $(".paper-pagination");
  if (config.view !== "index" || config.preview || !nav?.querySelector('[rel="next"]')) return;
  const more = document.createElement("button");
  more.type = "button"; more.className = "paper-more"; more.textContent = "加载更多";
  nav.before(more);
  on(more, "click", async () => {
    if (more.disabled) return;
    more.disabled = true;
    const next = nav.querySelector('[rel="next"]');
    try {
      const url = new URL(next.href);
      if (url.origin !== location.origin || url.pathname !== "/") throw new Error();
      const res = await fetch(url, { credentials: "omit", signal, redirect: "error" });
      if (!res.ok) throw new Error();
      const page = new DOMParser().parseFromString(await res.text(), "text/html");
      const version = JSON.parse(page.getElementById("ob-theme-client").dataset.config);
      const cards = page.querySelectorAll("main.paper-feed > .paper-entry");
      const pager = page.querySelector(".paper-pagination");
      if (version.revision !== config.revision || version.view !== "index" || !cards.length || !pager) throw new Error();
      if (signal.aborted) return;
      const fragment = document.createDocumentFragment();
      for (const card of cards) fragment.append(document.importNode(card, true));
      for (const script of fragment.querySelectorAll("script")) script.remove();
      images(fragment);
      more.before(fragment);
      const replacement = document.importNode(pager, true);
      nav.replaceWith(replacement); nav = replacement;
      if (!nav.querySelector('[rel="next"]')) more.remove();
      else more.disabled = false;
    } catch {
      if (signal.aborted) return;
      more.remove(); next.setAttribute("data-ob-native", ""); next.focus();
    }
  });
}

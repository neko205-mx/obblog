const endpoint = "/admin/api/menus";
const types = { home: "首页", archive: "归档", post: "文章", page: "独立页", category: "分类", tag: "标签", external: "外部链接" };
const encoder = new TextEncoder();
const countItems = items => items.reduce((n, item) => n + 1 + countItems(item.children), 0);
const height = item => 1 + Math.max(0, ...item.children.map(height));
const validName = text => text.trim() && !/\p{Cc}/u.test(text) && encoder.encode(text).length <= 120;

function validExternal(value) {
  if (!/^https:\/\/[^/]/i.test(value) || /[\s\\\p{Cc}]/u.test(value) || encoder.encode(value).length > 2048) return false;
  try {
    const url = new URL(value);
    return !url.username && !url.password && Boolean(url.hostname);
  } catch { return false; }
}

// Serialize only editable values, including empty children and unresolved
// references. Losing a target must not silently delete a saved menu item.
function copyItems(items) {
  return (items || []).map(({ title, type, target, children }) => ({
    title, type, target: target || "", children: copyItems(children),
  }));
}

export function initMenus({ $, el, request }) {
  const select = $("menus-select"), name = $("menu-name"), editor = $("menus-editor");
  const list = $("menu-items"), bindings = $("menu-bindings"), save = $("menus-save");
  let data, draft, baseline, current, targets;
  let visible = false, loading = false, saving = false, switching = false, conflict = false;
  const dirty = () => Boolean(draft && JSON.stringify(draft) !== baseline);
  const locked = () => loading || saving || switching;
  function resolvedValue(item) {
    if (item.type !== "tag" && item.type !== "category") return item.target;
    // Category and tag identity is case-insensitive on the public archive.
    const key = item.target.toLowerCase();
    for (const value of targets.get(item.type).keys()) if (value.toLowerCase() === key) return value;
    return item.target;
  }

  function error(message = "") {
    $("menus-error").textContent = message;
    $("menus-error").hidden = !message;
  }

  function sync() {
    const changed = dirty();
    editor.hidden = !data;
    editor.disabled = locked();
    save.disabled = locked() || conflict || !changed;
    $("menus-reload").disabled = locked();
    $("menus-state").textContent = loading ? "读取中…" : saving ? "保存中…" : switching ? "切换主题中…"
      : conflict ? "版本冲突" : changed ? "尚未保存" : data ? "已同步" : "未载入";
    $("tab-menus").classList.toggle("has-draft", changed);
  }

  function changed() {
    if (!conflict) error();
    sync();
  }

  function option(value, title) {
    const node = el("option", "", title);
    node.value = value;
    return node;
  }

  function menuOptions() {
    return draft.menus.map(menu => option(menu.id, menu.name.trim() || menu.id));
  }

  function renderLocations() {
    select.replaceChildren(...menuOptions());
    select.value = current?.id || "";
    select.disabled = !current;
    bindings.replaceChildren();
    $("menus-theme").textContent = data.theme;
    if (!data.locations?.length) bindings.append(el("p", "field-note", "当前主题没有声明菜单位置，仍可编辑站点菜单。"));
    for (const location of data.locations || []) {
      const label = el("label", "", location.label);
      const locationSelect = el("select");
      locationSelect.append(option("", "不绑定"), ...menuOptions());
      locationSelect.value = Object.hasOwn(draft.bindings, location.id) ? draft.bindings[location.id] : "";
      locationSelect.onchange = () => {
        if (locationSelect.value) draft.bindings[location.id] = locationSelect.value;
        else delete draft.bindings[location.id];
        changed();
      };
      label.append(locationSelect);
      bindings.append(label);
    }
  }

  function renderItems(focusItem, focusField = "title") {
    list.replaceChildren();
    const total = countItems(current.items);
    $("menu-add-item").disabled = total >= data.limits.items;
    $("menu-count").textContent = `${total} / ${data.limits.items}`;
    $("menu-empty").hidden = total > 0;
    let focus;

    // Only the selected menu is rendered. Operations move the whole subtree,
    // not a flat row that might leave children behind.
    function draw(items, path = [], parent) {
      const tree = el("ol", "menu-tree");
      items.forEach((item, i) => {
        const pos = [...path, i + 1], number = pos.join(".");
        const row = el("li"), card = el("div", "menu-card");
        const actions = el("div", "menu-actions");
        actions.append(el("strong", "", number));
        const fields = el("div", "menu-inputs");
        const title = el("input"), type = el("select"), target = el("div");
        title.value = item.title;
        title.placeholder = "菜单项标题";
        title.setAttribute("aria-label", `第 ${number} 项标题`);
        title.oninput = () => { item.title = title.value; changed(); };
        type.setAttribute("aria-label", `第 ${number} 项类型`);
        for (const [value, label] of Object.entries(types)) type.append(option(value, label));
        type.value = item.type;
        const targetLabel = () => targets.get(item.type)?.get(resolvedValue(item)) || types[item.type];
        function updateTarget(nextType, nextValue) {
          const automatic = !item.title.trim() || item.title === targetLabel();
          item.type = nextType;
          item.target = nextValue;
          if (automatic) {
            const label = targetLabel();
            item.title = title.value = validName(label) ? label : "";
          }
          drawTarget();
          changed();
        }
        type.onchange = () => updateTarget(type.value, "");
        function drawTarget() {
          target.replaceChildren();
          const options = targets.get(item.type);
          if (options) {
            const pick = el("select");
            pick.setAttribute("aria-label", `第 ${number} 项目标`);
            const value = resolvedValue(item);
            const stale = value && !options.has(value);
            const fill = () => {
              pick.onfocus = pick.onpointerdown = null;
              pick.replaceChildren(option("", options.size ? "选择目标或手动填写" : "暂无可选目标"));
              if (stale) pick.append(option(item.target, `暂不可用：${item.target}`));
              for (const [value, label] of options) pick.append(option(value, label));
              pick.value = value;
            };
            // Avoid multiplying a large post list by every row on first paint.
            if (options.size > 100) {
              pick.append(option(value, stale ? `暂不可用：${item.target}` : options.get(value) || "选择目标或手动填写"));
              pick.onfocus = pick.onpointerdown = fill;
            } else fill();
            pick.onchange = () => { updateTarget(item.type, pick.value); target.firstChild.focus(); };
            target.append(pick);
            if (!value) {
              const manual = el("input");
              const label = { page: "短地址", post: "文章 ID", category: "分类名称", tag: "标签名称" }[item.type];
              manual.placeholder = `或手动填写${label}`;
              manual.setAttribute("aria-label", `第 ${number} 项${label}`);
              manual.oninput = () => { item.target = manual.value.trim(); changed(); };
              target.append(manual);
            }
            if (stale) target.append(el("small", "menu-stale", "目标未上线或已失效，公开导航将跳过此项及其子项。"));
          } else if (item.type === "external") {
            const input = el("input");
            input.type = "url";
            input.setAttribute("aria-label", `第 ${number} 项 HTTPS 链接`);
            input.placeholder = "https://example.com/";
            input.value = item.target;
            input.oninput = () => { item.target = input.value; changed(); };
            target.append(input);
          } else target.append(el("span", "field-note", item.type === "home" ? "/" : "/archives"));
        }
        drawTarget();
        fields.append(title, type, target);
        if (focusItem === item) focus = focusField === "target" ? target.firstChild : title;

        function action(label, disabled, run) {
          const button = el("button", "", label);
          button.type = "button";
          button.disabled = disabled;
          button.setAttribute("aria-label", `${label}第 ${number} 项`);
          button.onclick = () => {
            if (button.disabled || locked()) return;
            const result = run();
            if (result === false) return;
            renderItems(result || item);
            changed();
          };
          actions.append(button);
        }
        const move = to => { items.splice(i, 1); items.splice(to, 0, item); };
        action("上移", i === 0, () => move(i - 1));
        action("下移", i === items.length - 1, () => move(i + 1));
        action("缩进", i === 0 || pos.length + height(item) > data.limits.depth, () => {
          items[i - 1].children.push(item);
          items.splice(i, 1);
        });
        action("提升", !parent, () => {
          items.splice(i, 1);
          parent.items.splice(parent.i + 1, 0, item);
        });
        action("删除", false, () => {
          if (item.children.length && !window.confirm("同时删除该菜单项及其全部子项？")) return false;
          items.splice(i, 1);
          return items[i] || items[i - 1] || parent?.item;
        });
        card.append(actions, fields);
        row.append(card);
        if (item.children.length) row.append(draw(item.children, pos, { items, i, item }));
        tree.append(row);
      });
      return tree;
    }
    list.append(draw(current.items));
    if (focusItem) (focus || $("menu-add-item")).focus();
  }

  function render(activeID) {
    current = draft.menus.find(menu => menu.id === activeID) || draft.menus[0];
    $("menus-new").disabled = draft.menus.length >= data.limits.menus;
    $("menu-details").hidden = !current;
    $("menus-empty").hidden = Boolean(current);
    renderLocations();
    name.value = current?.name || "";
    if (current) renderItems();
    else list.replaceChildren();
  }

  function accept(result) {
    data = result;
    const { menus, items, depth } = data.limits;
    $("menu-limits").textContent = `可建立 ${menus} 个菜单，每个菜单最多 ${items} 项、${depth} 层。`;
    draft = {
      menus: (data.menus || []).map(({ id, name, items }) => ({ id, name, items: copyItems(items) })),
      bindings: { ...data.bindings },
    };
    targets = new Map(["post", "page", "category", "tag"].map(type =>
      [type, new Map((data.targets?.[type] || []).map(({ value, label }) => [value, label]))]));
    baseline = JSON.stringify(draft);
    conflict = false;
    render(current?.id);
  }

  function validate() {
    function check(items) {
      for (const item of items) {
        if (!validName(item.title)) return [item, "title", "菜单项标题必填，最多 120 字节。"];
        if (item.type === "external" && !validExternal(item.target)) return [item, "target", "请填写不含账户信息的 HTTPS 地址。"];
        if (targets.has(item.type) && !item.target) return [item, "target", "请选择菜单项的目标。"];
        const problem = check(item.children);
        if (problem) return problem;
      }
    }
    for (const menu of draft.menus) {
      const problem = check(menu.items);
      if (!validName(menu.name) || problem) {
        if (menu !== current) render(menu.id);
        if (!validName(menu.name)) { error("菜单名必填，最多 120 字节。"); name.focus(); }
        else { error(problem[2]); renderItems(problem[0], problem[1]); }
        return false;
      }
    }
    return true;
  }

  async function load() {
    if (locked() || (dirty() && !window.confirm("重新读取将放弃所有未保存的菜单和绑定，是否继续？"))) return;
    loading = true;
    sync();
    error();
    try { accept(await request(endpoint)); }
    catch (err) { error(err.message); }
    finally { loading = false; sync(); }
  }

  save.onclick = async () => {
    if (locked() || conflict || !dirty() || !validate()) return;
    saving = true;
    sync();
    error();
    try { accept(await request(endpoint, { method: "PUT", body: { revision: data.revision, theme: data.theme, ...draft } })); }
    catch (err) {
      conflict = err.status === 409;
      error(conflict ? `${err.message} 草稿已保留，请先复制需要的修改，再重新读取。` : err.message);
    } finally { saving = false; sync(); }
  };
  $("menus-reload").onclick = load;
  select.onchange = () => render(select.value);
  name.oninput = () => { current.name = name.value; renderLocations(); changed(); };
  $("menus-new").onclick = () => {
    if (!draft || locked() || draft.menus.length >= data.limits.menus) return;
    let id;
    do { id = `menu-${crypto.getRandomValues(new Uint32Array(2)).join("-")}`; }
    while (draft.menus.some(menu => menu.id === id));
    draft.menus.push({ id, name: `菜单 ${draft.menus.length + 1}`, items: [] });
    render(id);
    changed();
    name.focus(); name.select();
  };
  $("menu-remove").onclick = () => {
    if (!current || locked() || !window.confirm(`删除菜单「${current.name}」及其中所有项目和位置绑定？`)) return;
    draft.menus.splice(draft.menus.indexOf(current), 1);
    for (const [location, id] of Object.entries(draft.bindings)) if (id === current.id) delete draft.bindings[location];
    render();
    changed();
    (current ? select : $("menus-new")).focus();
  };
  $("menu-add-item").onclick = () => {
    if (!current || locked() || countItems(current.items) >= data.limits.items) return;
    const item = { type: "home", title: types.home, target: "", children: [] };
    current.items.push(item);
    renderItems(item);
    changed();
  };

  return {
    get dirty() { return dirty(); },
    get busy() { return saving || loading; },
    showTab(active) {
      if (active === visible) return;
      visible = active;
      if (active && !dirty() && !conflict) return load();
    },
    beginThemeChange() {
      if (locked() || (dirty() && !window.confirm("启用其他主题将丢弃未保存的菜单和绑定，是否继续？"))) return false;
      switching = true;
      sync();
      return true;
    },
    endThemeChange(success) {
      switching = false;
      if (success) {
        data = draft = current = baseline = undefined;
        conflict = false;
        error();
      }
      sync();
      if (visible && !data) return load();
    },
  };
}

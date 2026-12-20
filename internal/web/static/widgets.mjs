import { contentInput } from "./theme-settings.mjs";

const endpoint = "/admin/api/widgets";

function cloneWidgets(widgets) {
  return Object.fromEntries(Object.entries(widgets || {}).map(([area, list]) => [area, (list || []).map(item => ({
    id: item.id, type: item.type, title: item.title, settings: { ...(item.settings || {}) },
  }))]));
}

function newID() {
  const random = globalThis.crypto?.randomUUID?.() || `${Date.now().toString(16)}${Math.random().toString(16).slice(2)}`;
  return `w-${random.toLowerCase()}`;
}

export function initWidgets({ $, el, request, onChange = () => {} }) {
  const container = $("widgets-areas");
  const save = $("widgets-save");
  const reload = $("widgets-reload");
  let data, draft, baseline, catalog = new Map();
  let visible = false, loading = false, saving = false, switching = false, conflict = false;
  const addButtons = new Map();

  const dirty = () => Boolean(draft && JSON.stringify(draft) !== baseline);
  const locked = () => loading || saving || switching;
  // Other themes keep non-empty compositions. Count them so the editor cannot
  // submit more than the site-wide limit while only showing the current theme.
  const total = () => Object.values(draft || {}).reduce((n, list) => n + list.length, 0) + (data?.usage?.other || 0);

  function error(message = "") {
    $("widgets-error").textContent = message;
    $("widgets-error").hidden = !message;
  }

  function sync() {
    const changed = dirty();
    save.disabled = locked() || conflict || !changed;
    reload.disabled = locked();
    $("widgets-state").textContent = loading ? "读取中…" : saving ? "保存中…" : switching ? "切换主题中…"
      : conflict ? "版本冲突" : changed ? "尚未保存" : data ? "已同步" : "未载入";
    $("tab-widgets").classList.toggle("has-draft", changed);
    $("widgets-empty").hidden = !data || Boolean(data.areas?.length);
    container.hidden = !data;
    // Lock editing in the same window that reads or writes the composition.
    for (const field of container.children) field.disabled = locked();
    const full = data && total() >= data.limits.widgets;
    for (const [area, button] of addButtons) {
      button.disabled = locked() || full || draft[area].length >= data.limits.widgetsPerArea;
    }
    const warnings = data?.warnings || [];
    $("widgets-warnings").textContent = warnings.join("；");
    $("widgets-warnings").hidden = warnings.length === 0;
    if (!data) $("widgets-theme").textContent = $("widget-limits").textContent = "";
    onChange();
  }

  function changed() {
    if (!conflict) error();
    sync();
  }

  function typeOf(id) { return catalog.get(id); }

  function defaults(type) {
    return Object.fromEntries((type.fields || []).map(field => [field.id, Array.isArray(field.default) ? [...field.default] : field.default]));
  }

  function card(area, item, index) {
    const type = typeOf(item.type);
    const row = el("li", "widget-card");
    row.tabIndex = -1;
    const bar = el("div", "widget-card-bar");
    bar.append(el("strong", "", type?.label || item.type));
    const actions = el("div", "widget-actions");
    for (const [title, delta] of [["上移", -1], ["下移", 1], ["删除", 0]]) {
      const button = el("button", "", title);
      button.type = "button";
      button.setAttribute("aria-label", `${title}${type?.label || item.type}`);
      const list = draft[area.id];
      const to = index + delta;
      button.disabled = delta !== 0 && (to < 0 || to >= list.length);
      button.onclick = () => {
        if (button.disabled || locked()) return;
        list.splice(index, 1);
        if (delta) list.splice(to, 0, item);
        draw(area, Math.min(to, list.length - 1));
        changed();
      };
      actions.append(button);
    }
    bar.append(actions);
    row.append(bar);

    const title = el("label", "theme-setting");
    title.append(el("span", "theme-setting-label", "标题（留空则隐藏）"));
    const input = el("input");
    input.value = item.title;
    input.maxLength = 120;
    input.autocomplete = "off";
    input.oninput = () => { item.title = input.value; changed(); };
    title.append(input);
    row.append(title);

    const componentReason = data?.unavailable?.[item.id] || "";
    const catalogReason = type?.unavailable || "";
    const reason = componentReason || catalogReason;
    if (!type) {
      const pluginWidget = item.type.startsWith("plugin:");
      row.append(el("p", "field-note", reason
        ? `组件不可用：${reason}。公开页会隐藏此组件；恢复插件后可继续使用原配置。`
        : (pluginWidget ? "插件不可用或已移除。公开页会隐藏此组件；恢复插件后可继续使用原配置。" : "当前版本不支持这个组件类型，请删除后重新添加。")));
      return row;
    }
    // A per-component schema mismatch keeps its stored settings untouched.
    // Rendering required controls from the new declaration would make saving
    // the preserved card impossible; show the reason and keep title/order only.
    const mismatched = Boolean(componentReason && (!catalogReason || componentReason !== catalogReason));
    if (mismatched) {
      row.append(el("p", "field-note", `${componentReason}。原参数已保留；恢复匹配的插件声明后，公开页会重新显示此组件。`));
      return row;
    }
    if (reason) row.append(el("p", "field-note", `插件当前不可用：${reason}。公开页会隐藏此组件；恢复插件后可继续使用原配置。`));
    const runtime = data?.runtimeErrors?.[item.id];
    if (runtime) row.append(el("p", "field-note", `最近公开调用失败：${runtime}。服务端主题预览会跳过插件卡片，不会写入这项错误。`));
    if (!(type.fields || []).length) row.append(el("p", "field-note", "此组件没有可配置项。"));
    for (const field of type.fields || []) row.append(contentInput(field, item.settings, el, changed, false));
    return row;
  }

  const sectionFor = area => [...container.children].find(node => node.dataset?.widgetArea === area.id);

  function fillList(area, list) {
    list.replaceChildren(...draft[area.id].map((item, index) => card(area, item, index)));
  }

  function draw(area, focus) {
    const section = sectionFor(area);
    if (!section) return;
    const list = section.querySelector(".theme-items");
    fillList(area, list);
    if (focus !== undefined) (list.children[focus] || section.querySelector(".widget-add button"))?.focus();
  }

  function areaSection(area) {
    const box = el("fieldset", "theme-group widget-area");
    box.dataset.widgetArea = area.id;
    box.append(el("legend", "", area.label));
    if (area.description) box.append(el("p", "field-note", area.description));
    const list = el("ol", "theme-items widget-list");
    fillList(area, list);
    box.append(list);
    const add = el("div", "widget-add");
    const select = el("select");
    select.setAttribute("aria-label", `添加到${area.label}的组件类型`);
    for (const type of catalog.values()) {
      const option = el("option", "", type.label);
      option.value = type.id;
      select.append(option);
    }
    const button = el("button", "", "添加小工具");
    button.type = "button";
    addButtons.set(area.id, button);
    button.onclick = () => {
      if (button.disabled || locked()) return;
      const type = typeOf(select.value);
      if (!type) return;
      draft[area.id].push({ id: newID(), type: type.id, title: type.defaultTitle, settings: defaults(type) });
      draw(area, draft[area.id].length - 1);
      changed();
    };
    add.append(select, button);
    box.append(add);
    return box;
  }

  function render() {
    addButtons.clear();
    container.replaceChildren(...(data.areas || []).map(areaSection));
    sync();
  }

  function accept(result) {
    data = result;
    catalog = new Map((result.catalog || []).map(type => [type.id, type]));
    draft = cloneWidgets(result.widgets);
    for (const area of data.areas || []) if (!draft[area.id]) draft[area.id] = [];
    baseline = JSON.stringify(draft);
    conflict = false;
    const active = data.active || data.theme;
    const effective = data.effective || data.theme;
    let theme = `当前主题：${effective}`;
    if (active && effective && active !== effective) {
      theme = `已配置：${active}；实际生效：${effective}（回退${data.fallbackReason ? "：" + data.fallbackReason : ""}）`;
    } else if (data.theme !== effective) {
      theme = `编辑目标：${data.theme}；当前生效：${effective}`;
    }
    $("widgets-theme").textContent = theme;
    $("widget-limits").textContent = data.areas?.length
      ? `每个区域最多 ${data.limits.widgetsPerArea} 个组件，全站最多 ${data.limits.widgets} 个（含其他主题保留的 ${data.usage?.other || 0} 个）。`
      : "";
    render();
  }

  async function load() {
    if (locked() || (dirty() && !window.confirm("重新读取将放弃未保存的小工具修改，是否继续？"))) return;
    loading = true;
    sync();
    error();
    try { accept(await request(endpoint)); }
    catch (err) { error(err.message); } // No replacement: keep the draft and conflict state.
    finally { loading = false; sync(); }
  }

  save.onclick = async () => {
    if (locked() || conflict || !dirty()) return;
    const encoder = new TextEncoder();
    const longTitle = Object.values(draft).flat().find(item => encoder.encode(item.title || "").length > 120);
    if (longTitle) { error("组件标题最多 120 字节。"); return; }
    const invalid = [...container.querySelectorAll("input,select,textarea")].find(node => !node.reportValidity());
    if (invalid) { invalid.focus(); return; }
    saving = true;
    sync();
    error();
    try {
      accept(await request(endpoint, { method: "PUT", body: { revision: data.revision, theme: data.theme, widgets: draft } }));
    } catch (err) {
      conflict = err.status === 409;
      error(conflict ? `${err.message} 草稿已保留，请先复制需要的修改，再重新读取。` : err.message);
    } finally { saving = false; sync(); }
  };
  reload.onclick = load;

  return {
    get dirty() { return dirty(); },
    get busy() { return loading || saving; },
    showTab(active) {
      if (active === visible) return;
      visible = active;
      if (active && !dirty() && !conflict) return load();
    },
    beginThemeChange() {
      if (locked() || (dirty() && !window.confirm("启用其他主题将丢弃未保存的小工具修改，是否继续？"))) return false;
      switching = true;
      sync();
      return true;
    },
    endThemeChange(success) {
      switching = false;
      if (success) {
        data = draft = baseline = undefined;
        conflict = false;
        addButtons.clear();
        container.replaceChildren();
        error();
      }
      sync();
      if (visible && !data) return load();
    },
  };
}

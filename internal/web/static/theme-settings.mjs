import { isSiteImage, openSiteMedia } from "./site-media.mjs";

const encoder = new TextEncoder();
const previewLabels = { home: "首页", post: "文章", page: "独立页", archive: "归档", category: "分类", tag: "标签", search: "搜索", author: "作者", notFound: "404 页面" };

// Project in declaration order so object key ordering doesn't mark a draft dirty.
// Copy every repeater row, including defaults: neither belongs to the draft.
function fieldValues(fields, source) {
  return Object.fromEntries(fields.map(field => {
    const value = source === undefined ? field.default : source[field.id];
    return [field.id, field.type === "repeater" ? value.map(row => fieldValues(field.fields, row)) : value];
  }));
}

function fieldError(type, value, allowThemeAsset) {
  const limit = { text: 1024, textarea: 16384, url: 2048, image: 2048 }[type];
  if (limit && encoder.encode(value).length > limit) return `最多可填写 ${limit} 字节。`;
  if (!value || (type !== "url" && type !== "image")) return "";
  if (/^https:\/\//i.test(value) && URL.canParse(value)) return "";
  if (type === "url") return /^\/(?!\/)/.test(value) && !value.includes("\\") ? "" : "请输入 HTTPS 地址或以单个 / 开头的站内路径。";
  if (isSiteImage(value)) return "";
  if (!allowThemeAsset) return "请选择站点图片或输入 HTTPS 图片地址。";
  return /^[\w-][\w./-]*\.(?:png|jpe?g|gif|webp|avif|ico)$/i.test(value) && !value.split("/").some(part => !part || part.startsWith("."))
    ? "" : "请输入 HTTPS 地址或相对于主题 assets 目录的位图路径。";
}

export function contentInput(field, values, el, changed, allowThemeAsset = false) {
  const { type, label, id, description } = field;
  const row = el(type === "image" ? "div" : "label", "theme-setting");
  const input = el(type === "select" || type === "textarea" ? type : "input");
  if (type === "select") {
    for (const choice of field.choices) {
      const option = el("option", "", choice.label);
      option.value = choice.value;
      input.append(option);
    }
  } else if (type === "textarea") {
    input.rows = 3;
  } else if (type === "boolean") {
    input.type = "checkbox";
    input.setAttribute("role", "switch");
  } else if (type === "number") {
    input.type = "number";
    input.step = field.integer ? "1" : "any";
    input.required = true;
    if (field.min != null) input.min = field.min;
    if (field.max != null) input.max = field.max;
  } else if (type === "color") {
    input.type = "color";
  } else {
    input.type = "text";
    if (type === "url" || type === "image") {
      input.inputMode = "url";
      input.spellcheck = false;
      input.placeholder = type === "url" ? "https:// 或 / 开头的站内路径" : allowThemeAsset ? "https:// 或主题 assets 下的文件名" : "https:// 或选择站点图片";
    }
  }
  if (type === "boolean") input.checked = values[id];
  else input.value = values[id] ?? "";
  const caption = el("span", "theme-setting-label", label);
  if (description) caption.append(el("small", "", description));
  if (type === "image") {
    input.setAttribute("aria-label", label);
    const controls = el("div", "media-input");
    const choose = el("button", "", "选择站点图片");
    choose.type = "button";
    choose.onclick = () => openSiteMedia(input);
    controls.append(input, choose);
    row.append(caption, controls);
  } else row.append(caption, input);
  function update() {
    values[id] = type === "boolean" ? input.checked : type === "number" ? (input.value === "" ? null : Number(input.value)) : input.value;
    input.setCustomValidity(fieldError(type, input.value, allowThemeAsset));
    changed();
  }
  if (type === "boolean" || type === "select") input.onchange = update;
  else input.oninput = update;
  return row;
}

export function initThemeSettings({ $, el, request, onChange }) {
  const panel = $("theme-settings");
  const form = $("theme-settings-form");
  const fields = $("theme-settings-fields");
  const previewPath = $("theme-settings-path");
  const preview = $("theme-settings-output");
  const cancel = $("theme-settings-cancel");
  const reload = $("theme-settings-reload");
  let session;

  function error(message = "") {
    const node = $("theme-settings-error");
    node.textContent = message;
    node.hidden = !message;
  }

  function sync() {
    const s = session;
    panel.hidden = !s;
    if (s) {
      const locked = s.loading || s.saving;
      form.hidden = !s.data;
      fields.disabled = locked;
      cancel.disabled = s.saving;
      reload.hidden = locked || Boolean(s.data && !s.conflict);
      $("theme-settings-save").disabled = locked || (!s.dirty && !s.data?.warnings?.length) || s.conflict;
      $("theme-settings-reset").disabled = locked || s.conflict;
      previewPath.disabled = locked || s.conflict;
      $("theme-settings-preview").disabled = locked || s.conflict || Boolean(s.preview);
      const warning = s.data?.warnings?.length ? ` · ${s.data.warnings.join("；")}。原设置未改动，保存时将按当前字段替换。` : "";
      $("theme-settings-state").textContent = (s.loading ? "读取中…" : s.saving ? "保存中…" : s.conflict ? "版本冲突"
        : s.preview ? "生成预览中…" : s.dirty ? "尚未保存" : s.data ? "已同步" : "读取失败") + warning;
    }
    onChange();
  }

  function clearPreview() {
    session.preview = null;
    preview.replaceChildren();
  }

  function changed() {
    clearPreview();
    if (!session.conflict) error();
    session.dirty = JSON.stringify(session.draft) !== session.baseline;
    sync();
  }

  const inputFor = (field, values) => contentInput(field, values, el, changed, true);

  function repeater(field, items) {
    const box = el("fieldset", "theme-repeater");
    const list = el("ol", "theme-items");
    const add = el("button");
    add.type = "button";
    box.append(el("legend", "", field.label));
    if (field.description) box.append(el("p", "field-note", field.description));
    box.append(list, add);
    function draw(focus) {
      list.replaceChildren();
      items.forEach((item, index) => {
        const row = el("li");
        row.tabIndex = -1;
        const bar = el("div", "theme-item-actions");
        bar.append(el("strong", "", `第 ${index + 1} 项`));
        for (const [title, delta] of [["上移", -1], ["下移", 1], ["删除", 0]]) {
          const button = el("button", "", title);
          button.type = "button";
          button.setAttribute("aria-label", `${title}第 ${index + 1} 项`);
          const to = index + delta;
          button.disabled = to < 0 || to >= items.length;
          button.onclick = () => {
            items.splice(index, 1);
            if (delta) items.splice(to, 0, item);
            draw(Math.min(to, items.length - 1));
            changed();
          };
          bar.append(button);
        }
        row.append(bar, ...field.fields.map(child => inputFor(child, item)));
        list.append(row);
      });
      add.textContent = `添加一项（${items.length}/${field.maxItems}）`;
      add.disabled = items.length >= field.maxItems;
      if (focus !== undefined) (list.children[focus] || add).focus();
    }
    add.onclick = () => {
      if (items.length >= field.maxItems) return;
      items.push(fieldValues(field.fields));
      draw(items.length - 1);
      changed();
    };
    draw();
    return box;
  }

  function render(data, source) {
    if (data.id !== session.id || !data.revision) throw new Error("服务器返回的主题或版本不正确");
    const draft = fieldValues(data.groups.flatMap(group => group.fields), source);
    fields.replaceChildren(...data.groups.map(group => {
      const box = el("fieldset", "theme-group");
      box.append(el("legend", "", group.title));
      for (const field of group.fields) box.append(field.type === "repeater" ? repeater(field, draft[field.id]) : inputFor(field, draft));
      return box;
    }));
    session.draft = draft;
  }

  function failure(s, err) {
    if (err.status === 409) s.conflict = true;
    error(s.conflict ? `${err.message} 请先保留需要的修改，再重新读取服务器版本。` : err.message);
  }

  async function loadOrSave(save) {
    const s = session;
    if (!s || s.loading || s.saving) return;
    if (save && ((!s.dirty && !s.data?.warnings?.length) || s.conflict || !form.reportValidity())) return;
    if (!save && s.dirty && !window.confirm("重新读取将放弃当前草稿，是否继续？")) return;
    clearPreview();
    error();
    s.saving = save;
    s.loading = !save;
    sync();
    try {
      const url = `/admin/api/themes/${encodeURIComponent(s.id)}/settings`;
      const data = await request(url, save ? { method: "PUT", body: { revision: s.data.revision, values: s.draft } } : undefined);
      if (s !== session) return;
      render(data, data.values);
      s.data = data;
      s.baseline = JSON.stringify(s.draft);
      s.conflict = s.dirty = false;
    } catch (err) {
      if (s === session) failure(s, err);
    } finally {
      if (s === session) {
        s.saving = s.loading = false;
        sync();
      }
    }
  }

  form.onsubmit = event => { event.preventDefault(); return loadOrSave(true); };
  reload.onclick = () => loadOrSave(false);
  $("theme-settings-reset").onclick = () => {
    if (!window.confirm("用默认值替换当前草稿？保存设置后才会生效。")) return;
    render(session.data);
    changed();
  };
  previewPath.onchange = () => { clearPreview(); sync(); };
  $("theme-settings-preview").onclick = async () => {
    const s = session;
    if (!s?.data || s.conflict || s.loading || s.saving || s.preview || !form.reportValidity()) return;
    clearPreview();
    error();
    // Editing or switching views invalidates a pending response, even in the same theme.
    const ticket = {};
    s.preview = ticket;
    sync();
    try {
      const url = `/admin/theme-preview/${encodeURIComponent(s.id)}?${new URLSearchParams({ path: previewPath.value })}`;
      const html = await request(url, { method: "POST", body: { revision: s.data.revision, values: s.draft }, html: true });
      if (s !== session || s.preview !== ticket) return;
      const frame = el("iframe");
      frame.referrerPolicy = "no-referrer";
      frame.title = "主题草稿预览";
      frame.srcdoc = html;
      preview.replaceChildren(frame);
    } catch (err) {
      if (s === session && s.preview === ticket) failure(s, err);
    } finally {
      if (s === session && s.preview === ticket) { s.preview = null; sync(); }
    }
  };

  function close() {
    if (!session) return true;
    if (session.saving || (session.dirty && !window.confirm("放弃未保存的主题设置？"))) return false;
    clearPreview();
    fields.replaceChildren();
    error();
    session = null;
    sync();
    return true;
  }
  cancel.onclick = () => { if (close()) $("blog-template-settings").focus(); };
  return {
    get id() { return session?.id; },
    get dirty() { return Boolean(session?.dirty); },
    get busy() { return Boolean(session?.saving); },
    close,
    open(theme, paths) {
      if (!theme?.hasSettings || theme.error || !close()) return;
      session = { id: theme.id };
      $("theme-settings-title").textContent = `主题设置 · ${theme.name || theme.id}`;
      previewPath.replaceChildren();
      for (const [key, label] of Object.entries(previewLabels)) {
        if (!paths[key] || (key === "page" && paths.pages?.length)) continue;
        const option = el("option", "", label);
        option.value = paths[key];
        previewPath.append(option);
      }
      for (const { title, url } of paths.pages || []) {
        const option = el("option", "", `独立页 · ${title}`);
        option.value = url;
        previewPath.append(option);
      }
      previewPath.value = paths.home;
      const ready = loadOrSave(false);
      $("theme-settings-title").focus();
      return ready;
    },
  };
}

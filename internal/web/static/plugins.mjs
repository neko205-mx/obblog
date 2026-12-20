import { contentInput } from "./theme-settings.mjs";

const endpoint = "/admin/api/plugins";
const encoder = new TextEncoder();

function valuesCopy(values) {
  return { ...(values || {}) };
}

function defaultsFor(fields) {
  return Object.fromEntries((fields || []).map(field => [field.id, Array.isArray(field.default) ? [...field.default] : field.default]));
}

export function initPlugins({ $, el, request, onChange = () => {} }) {
  const container = $("plugins-list");
  const reload = $("plugins-reload");
  const empty = $("plugins-empty");
  let data, drafts = new Map(), cards = new Map();
  let visible = false, loading = false, saving;

  function newDraft(plugin) {
    return {
      authorized: Boolean(plugin.authorized), enabled: Boolean(plugin.enabled),
      values: valuesCopy(plugin.values || defaultsFor(plugin.config)),
      baseline: {
        authorized: Boolean(plugin.authorized), enabled: Boolean(plugin.enabled),
        values: valuesCopy(plugin.values || defaultsFor(plugin.config)),
      },
      secrets: {}, clearSecrets: new Set(), conflict: false, error: "",
    };
  }

  function draftDirty(draft) {
    const baseline = draft.baseline;
    if (draft.authorized !== baseline.authorized || draft.enabled !== baseline.enabled) return true;
    if (JSON.stringify(draft.values) !== JSON.stringify(baseline.values)) return true;
    if (draft.clearSecrets.size > 0) return true;
    return Object.values(draft.secrets).some(value => value !== "");
  }

  const dirty = () => [...drafts.values()].some(draftDirty);
  const locked = () => loading || Boolean(saving);

  function error(message = "") {
    $("plugins-error").textContent = message;
    $("plugins-error").hidden = !message;
  }

  function sync() {
    const changed = dirty();
    reload.disabled = locked();
    $("plugins-state").textContent = loading ? "读取中…" : saving ? "保存中…"
      : [...drafts.values()].some(draft => draft.conflict) ? "版本冲突" : changed ? "尚未保存" : data ? "已同步" : "未载入";
    $("tab-plugins").classList.toggle("has-draft", changed);
    empty.hidden = !data || Boolean(data.plugins?.length);
    container.hidden = !data;
    for (const [id, card] of cards) {
      const draft = drafts.get(id);
      if (!draft) continue;
      // A save locks only the submitted card. Other cards keep their drafts
      // and can still be edited. Loading or refreshing locks the whole table.
      card.controls.disabled = loading || saving === id;
      card.status.textContent = draft.conflict ? "版本冲突" : saving === id ? "保存中…" : draftDirty(draft) ? "尚未保存" : "已同步";
      card.error.textContent = draft.error || "";
      card.error.hidden = !draft.error;
      card.save.disabled = locked() || draft.conflict || !draftDirty(draft);
    }
    onChange();
  }

  function changed(draft) {
    if (!draft.conflict) draft.error = "";
    sync();
  }

  function fillCard(card, plugin, draft) {
    card.replaceChildren();
    const bar = el("div", "plugin-card-bar");
    const heading = el("h3", "", plugin.name || plugin.id);
    const code = el("code", "", plugin.id);
    const version = el("span", "field-note", plugin.version ? `v${plugin.version}` : "");
    const status = el("span", "mode-badge", "已同步");
    bar.append(heading, code, version, status);
    card.append(bar);
    const error = el("p", "settings-error");
    error.hidden = true;
    if (plugin.description) card.append(el("p", "field-note", plugin.description));
    if (plugin.error) {
      card.append(el("p", "settings-error", `插件清单无效：${plugin.error}`));
      status.textContent = "不可用";
      return;
    }

    const capabilities = plugin.capabilities || [];
    if (capabilities.length) {
      card.append(el("p", "field-note", `能力：${capabilities.map(item => `${item.label}（${item.kind} v${item.version}）`).join("、")}`));
    }

    const controls = el("fieldset", "plugin-controls");
    const toggles = el("fieldset", "plugin-toggles");
    toggles.append(el("legend", "", "授权与启用"));
    const authorizeLabel = el("label", "plugin-toggle");
    const authorize = el("input");
    authorize.type = "checkbox";
    authorize.checked = draft.authorized;
    const enableLabel = el("label", "plugin-toggle");
    const enable = el("input");
    enable.type = "checkbox";
    enable.checked = draft.enabled;
    enable.disabled = !draft.authorized;
    authorize.onchange = () => {
      draft.authorized = authorize.checked;
      if (!draft.authorized) {
        draft.enabled = false;
        enable.checked = false;
      }
      enable.disabled = !draft.authorized;
      changed(draft);
    };
    enable.onchange = () => { draft.enabled = enable.checked; changed(draft); };
    authorizeLabel.append(authorize, el("span", "", "我信任这个插件并授权它访问站点配置与数据"));
    enableLabel.append(enable, el("span", "", "启用插件（停用会停止进程，但保留配置、密钥和数据）"));
    toggles.append(authorizeLabel, enableLabel);
    controls.append(toggles);

    for (const field of plugin.config || []) {
      controls.append(contentInput(field, draft.values, el, () => changed(draft), false));
    }

    const secrets = plugin.secrets || [];
    if (secrets.length) {
      const box = el("fieldset", "plugin-secrets");
      box.append(el("legend", "", "密钥"));
      for (const secret of secrets) {
        const row = el("div", "theme-setting");
        const caption = el("span", "theme-setting-label", secret.label);
        if (secret.description) caption.append(el("small", "", secret.description));
        const input = el("input");
        input.type = "password";
        input.autocomplete = "new-password";
        input.maxLength = 4096;
        const configured = Boolean(plugin.secretsSet?.[secret.id]);
        input.placeholder = configured ? "已保存；留空保持不变" : "可选";
        input.value = draft.secrets[secret.id] || "";
        input.oninput = () => {
          draft.secrets[secret.id] = input.value;
          if (clearBox) {
            clearBox.checked = false;
            draft.clearSecrets.delete(secret.id);
          }
          changed(draft);
        };
        row.append(caption, input);
        let clearBox;
        if (configured) {
          const clearLabel = el("label", "plugin-clear-secret");
          clearBox = el("input");
          clearBox.type = "checkbox";
          clearBox.checked = draft.clearSecrets.has(secret.id);
          input.disabled = clearBox.checked;
          clearBox.onchange = () => {
            if (clearBox.checked) {
              draft.clearSecrets.add(secret.id);
              draft.secrets[secret.id] = "";
              input.value = "";
            } else draft.clearSecrets.delete(secret.id);
            input.disabled = clearBox.checked;
            changed(draft);
          };
          clearLabel.append(clearBox, el("span", "", "清除已保存的密钥"));
          row.append(clearLabel);
        }
        box.append(row);
      }
      controls.append(box);
    }

    if (plugin.lastError) card.append(el("p", "field-note", `最近错误：${plugin.lastError}`));

    const actions = el("div", "settings-actions");
    const save = el("button", "save-button", "保存插件设置");
    save.type = "button";
    save.disabled = locked() || draft.conflict || !draftDirty(draft);
    save.onclick = () => savePlugin(plugin.id, draft);
    actions.append(save);
    controls.append(actions);
    card.append(controls);
    card.append(error);
    return { card, status, error, save, controls };
  }

  function buildCard(plugin, card = el("article", "plugin-card")) {
    if (plugin.error) {
      fillCard(card, plugin, null);
    } else {
      const draft = newDraft(plugin);
      drafts.set(plugin.id, draft);
      cards.set(plugin.id, fillCard(card, plugin, draft));
    }
    return card;
  }

  async function refresh() {
    loading = true;
    sync();
    error();
    try {
      data = await request(endpoint);
      drafts.clear();
      cards.clear();
      container.replaceChildren(...data.plugins.map(plugin => buildCard(plugin)));
      const stats = $("plugins-events");
      stats.hidden = !data.events;
      if (data.events) {
        const { delivered, failed, dropped } = data.events;
        stats.textContent = `本次运行：插件处理成功 ${delivered} 次，失败 ${failed} 次；队列已满丢弃 ${dropped} 个事件。仅尽力投递，不代表文章总数。`;
      }
    } catch (err) {
      // A failed read has no replacement for the existing draft.
      error(err.message);
    } finally {
      loading = false;
      sync();
    }
  }

  function load() {
    if (locked()) return Promise.resolve();
    if (dirty() && !window.confirm("重新读取将放弃未保存的插件修改，是否继续？")) return Promise.resolve();
    return refresh();
  }

  async function savePlugin(id, draft) {
    const plugin = data?.plugins?.find(item => item.id === id);
    if (!plugin || locked() || draft.conflict || !draftDirty(draft)) return;
    for (const value of Object.values(draft.secrets)) {
      if (value && encoder.encode(value).length > 4096) {
        draft.error = "插件密钥最多 4096 字节。";
        sync();
        return;
      }
    }
    const secrets = Object.fromEntries(Object.entries(draft.secrets).filter(([, value]) => value !== ""));
    saving = id;
    draft.error = "";
    sync();
    error();
    try {
      const updated = await request(`${endpoint}/${encodeURIComponent(id)}`, {
        method: "PUT",
        body: {
          revision: plugin.revision, authorized: draft.authorized, enabled: draft.enabled,
          values: draft.values, secrets, clearSecrets: [...draft.clearSecrets],
        },
      });
      // Only this card was committed. Leave other cards and secret inputs intact.
      if (updated.id !== id || !updated.revision) throw new Error("插件保存回执无效，请重新读取");
      data.plugins[data.plugins.indexOf(plugin)] = updated;
      buildCard(updated, cards.get(id).card);
    } catch (err) {
      draft.conflict = err.status === 409;
      draft.error = draft.conflict ? `${err.message} 草稿已保留，请先复制需要的修改，再重新读取。` : err.message;
    } finally {
      saving = undefined;
      sync();
    }
  }

  reload.onclick = load;

  return {
    get dirty() { return dirty(); },
    get busy() { return locked(); },
    load,
    showTab(active) {
      if (active === visible) return;
      visible = active;
      if (active && !loading && !saving && !dirty()) return load();
    },
  };
}

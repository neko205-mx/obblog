import { initMenus } from "./menus.mjs";
import { openSiteMedia } from "./site-media.mjs";
import { initPages } from "./pages.js";
import { initThemeSettings } from "./theme-settings.mjs";
import { isArmored, loginRedirect, passwordProblem, requireChallenge, signingControls } from "./recovery-controls.mjs";

const $ = (id) => document.getElementById(id);
const endpoint = "/admin/api/settings";
let context, systemBusy = false, systemDirty = false, leaving = false, directory;

async function request(url, { body, method = "GET", html = false } = {}) {
  const response = await fetch(url, { cache: "no-store", method,
    ...(body !== undefined && { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
  });
  const isHTML = html && /^text\/html\b/i.test(response.headers.get("Content-Type"));
  if (html && (response.ok || (response.status === 404 && isHTML))) {
    if (response.redirected) throw new Error("会话已过期，请重新登录");
    if (!isHTML) throw new Error("服务器未返回页面预览");
    return response.text();
  }
  const data = await response.json().catch(() => null);
  if (!response.ok || data === null) {
    const error = new Error(response.status === 401 ? "会话已过期，请重新登录" : data?.error || `请求失败（${response.status}）`);
    error.status = response.status;
    throw error;
  }
  return data;
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function alertAt(id, message = "") {
  $(id).textContent = message;
  $(id).hidden = !message;
}

// System form and directory picker.
function error(message = "") {
  $("settings-error").textContent = message;
  $("settings-error").hidden = !message;
}

function mode() { return document.querySelector('input[name="mode"]:checked').value; }
function updateSource() {
  const source = mode();
  $("existing-fields").hidden = source !== "existing";
  $("clone-fields").hidden = source !== "clone";
  $("vault-path").required = source === "existing";
  $("vault-path").disabled = source !== "existing";
  $("repository-url").required = source === "clone";
  $("repository-url").disabled = source !== "clone";
  $("repository-branch").disabled = source !== "clone";
  $("credentials").hidden = source === "empty";
}
document.querySelectorAll('input[name="mode"]').forEach((input) => input.onchange = updateSource);
$("git-token").oninput = () => { if ($("git-token").value) $("clear-token").checked = false; };

$("settings-form").onsubmit = async (event) => {
  event.preventDefault();
  if (!context || workInProgress()) return;
  error();
  const input = { mode: mode(), vault: $("vault-path").value.trim(), repository: $("repository-url").value.trim(), branch: $("repository-branch").value.trim(), username: $("git-username").value.trim(), token: $("git-token").value.trim(), clearToken: $("clear-token").checked };
  if (input.mode === "clone" && !input.token && context.tokenConfigured && !input.clearToken) { error("更换仓库请重新填写 Token，公开仓库请勾选清除已保存 Token"); $("git-token").focus(); return; }
  if ((passwordDirty() || recoveryDirty() || blogDirty || pages.dirty || themeSettings.dirty || menus.dirty) && !window.confirm("保存系统设置会退出登录，是否放弃其他未保存的修改？")) return;
  systemBusy = true;
  const controls = [...$("settings-form").querySelectorAll("input,button")].map((control) => [control, control.disabled]);
  controls.forEach(([control]) => { control.disabled = true; });
  $("save-settings").disabled = true;
  $("save-settings").textContent = input.mode === "clone" ? "克隆中…" : "保存中…";
  try {
    const result = await request(endpoint, { method: "POST", body: input });
    $("git-token").value = "";
    clearPasswordDraft();
    clearRecoveryDraft();
    systemDirty = false;
    systemBusy = false;
    leaving = true;
    location.assign(result.redirect);
  } catch (e) { error(e.message); }
  finally {
    systemBusy = false;
    controls.forEach(([control, disabled]) => { control.disabled = disabled; });
    $("save-settings").disabled = false;
    $("save-settings").textContent = "保存系统设置";
  }
};

let directoryRequest = 0;
async function browse(path = "") {
  const id = ++directoryRequest;
  directory = null;
  $("directory-select").disabled = $("directory-parent").disabled = true;
  $("directory-error").textContent = "正在读取…";
  try {
    const data = await request(`${endpoint}/directories?${new URLSearchParams({ path })}`);
    if (id !== directoryRequest) return;
    directory = data;
    $("directory-select").disabled = $("directory-parent").disabled = false;
    $("directory-location").value = data.path;
    $("directory-list").replaceChildren();
    for (const name of data.directories) {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = name;
      button.onclick = () => browse(`${data.path.replace(/\/$/, "")}/${name}`);
      $("directory-list").append(button);
    }
    if (!data.directories.length) $("directory-list").textContent = "无子目录";
    $("directory-error").textContent = "";
  } catch (e) { if (id === directoryRequest) $("directory-error").textContent = e.message; }
}
function toggleDirectory(visible) {
  $("directory-browser").hidden = !visible;
  $("browse-directory").setAttribute("aria-expanded", String(visible));
}
$("browse-directory").onclick = () => {
  const open = $("directory-browser").hidden;
  toggleDirectory(open);
  if (open) {
    browse($("vault-path").value.trim());
    $("directory-location").focus();
  }
};
$("directory-close").onclick = () => { toggleDirectory(false); $("browse-directory").focus(); };
$("directory-open").onclick = () => browse($("directory-location").value.trim());
$("directory-location").onkeydown = (event) => {
  if (event.key === "Enter" && !event.isComposing) { event.preventDefault(); $("directory-open").click(); }
};
$("directory-parent").onclick = () => { if (directory) browse(directory.parent); };
$("directory-select").onclick = () => {
  if (!directory) return;
  $("vault-path").value = directory.path;
  systemDirty = true;
  toggleDirectory(false);
  $("vault-path").focus();
};

$("settings-form").oninput = (event) => { if (!event.target.closest("#directory-browser")) systemDirty = true; };

// Account changes are independent of Vault/Git configuration.
const accountAPI = "/admin/api/account";
let passwordChanged = false, recoveryChanged = false, enrollment = null;
const renderSigning = signingControls({
  challenge: $("recovery-enroll-challenge"), command: $("recovery-enroll-command"),
  copyChallenge: $("recovery-enroll-copy-challenge"), copyCommand: $("recovery-enroll-copy-command"),
  copyStatus: $("recovery-enroll-copy-status"), expiry: $("recovery-enroll-expiry"),
});

function accountCall(path, body, method = "POST") {
  return request(accountAPI + path, { method, body });
}
function setAccountBusy(busy) {
  systemBusy = busy;
  for (const id of ["password-fields", "recovery-enroll-fields", "recovery-confirm-fields"]) $(id).disabled = busy;
}
function passwordDirty() {
  return passwordChanged && [$("current-password"), $("new-password"), $("confirm-password")].some((input) => input.value);
}
function recoveryDirty() {
  return Boolean(enrollment || (recoveryChanged && ($("recovery-current-password").value || $("recovery-public-key").value)));
}
function clearPasswordDraft() {
  $("password-form").reset();
  passwordChanged = false;
}
function clearRecoveryDraft() {
  enrollment = null;
  recoveryChanged = false;
  $("recovery-enroll-form").reset();
  $("recovery-confirm-form").reset();
  renderSigning(null);
  renderRecoverySettings();
}
function renderRecoverySettings() {
  const fingerprint = context.recoveryFingerprint || "";
  $("recovery-settings-state").textContent = fingerprint ? "已启用" : "未启用";
  $("recovery-settings-fingerprint").textContent = fingerprint;
  $("recovery-settings-origin").textContent = context.recoveryOrigin || "";
  $("recovery-settings-current").hidden = !fingerprint;
  $("recovery-enroll-form").hidden = Boolean(enrollment);
  $("recovery-confirm-form").hidden = !enrollment;
  $("recovery-remove-button").hidden = !fingerprint;
  $("recovery-enroll-button").textContent = fingerprint ? "生成换钥挑战" : "生成绑定挑战";
  $("recovery-pending-fingerprint").textContent = enrollment?.fingerprint ?? "";
  $("recovery-pending-origin").textContent = enrollment?.origin ?? "";
}
function recoveryNotice(message = "", failure = "") {
  $("recovery-settings-status").textContent = message;
  alertAt("recovery-settings-error", failure);
}

$("password-form").oninput = () => { passwordChanged = true; alertAt("password-error"); };
$("password-form").onsubmit = async (event) => {
  event.preventDefault();
  if (!context || workInProgress()) return;
  const currentPassword = $("current-password").value;
  const newPassword = $("new-password").value;
  const confirmation = $("confirm-password").value;
  const problem = !currentPassword ? "请输入当前密码" : passwordProblem(newPassword, confirmation);
  alertAt("password-error", problem);
  if (problem) return;
  if ((systemDirty || recoveryDirty() || blogDirty || pages.dirty || themeSettings.dirty || menus.dirty) && !window.confirm("修改密码会退出登录，是否放弃其他未保存的修改？")) return;
  setAccountBusy(true);
  try {
    const result = await accountCall("/password", { currentPassword, newPassword, confirmation });
    if (!result.ok) throw new Error("服务器未确认密码已修改");
    clearPasswordDraft();
    clearRecoveryDraft();
    leaving = true;
    location.assign(loginRedirect(result.redirect));
  } catch (e) { alertAt("password-error", e.message); }
  finally { setAccountBusy(false); }
};

$("recovery-enroll-form").oninput = () => { recoveryChanged = true; recoveryNotice(); };
$("recovery-enroll-form").onsubmit = async (event) => {
  event.preventDefault();
  if (!context || workInProgress()) return;
  recoveryNotice();
  const currentPassword = $("recovery-current-password").value;
  const publicKey = $("recovery-public-key").value.trim();
  if (!currentPassword) { recoveryNotice("", "请输入当前密码"); $("recovery-current-password").focus(); return; }
  if (!isArmored(publicKey, "PUBLIC KEY BLOCK")) { recoveryNotice("", "请粘贴完整的 ASCII 装甲 PGP 公钥，不要粘贴私钥"); $("recovery-public-key").focus(); return; }
  setAccountBusy(true);
  try {
    enrollment = requireChallenge(await accountCall("/recovery/challenge", { currentPassword, publicKey }));
    $("recovery-enroll-form").reset();
    renderSigning(enrollment);
    renderRecoverySettings();
    recoveryNotice("挑战已生成，请签名后粘贴完整输出。");
  } catch (e) { recoveryNotice("", e.message); }
  finally { setAccountBusy(false); }
};
$("recovery-confirm-form").onsubmit = async (event) => {
  event.preventDefault();
  if (!context || !enrollment || workInProgress()) return;
  const signedMessage = $("recovery-enroll-signature").value;
  if (!isArmored(signedMessage, "SIGNED MESSAGE")) { recoveryNotice("", "请粘贴 GnuPG 输出的完整明文签名文本"); $("recovery-enroll-signature").focus(); return; }
  recoveryNotice();
  setAccountBusy(true);
  try {
    const result = await accountCall("/recovery/complete", { challengeId: enrollment.challengeId, signedMessage });
    if (!result.ok || !result.fingerprint || !result.origin) throw new Error("服务器未确认恢复公钥已绑定");
    context.recoveryFingerprint = result.fingerprint;
    context.recoveryOrigin = result.origin;
    clearRecoveryDraft();
    recoveryNotice("PGP 恢复公钥已绑定。");
  } catch (e) { recoveryNotice("", e.message); }
  finally { setAccountBusy(false); }
};
$("recovery-enroll-cancel").onclick = () => {
  clearRecoveryDraft();
  recoveryNotice("已取消。可重新生成绑定挑战。");
  $("recovery-current-password").focus();
};
$("recovery-remove-button").onclick = async () => {
  if (!context?.recoveryFingerprint || workInProgress()) return;
  recoveryNotice();
  const currentPassword = $("recovery-current-password").value;
  if (!currentPassword) { recoveryNotice("", "请输入当前密码"); $("recovery-current-password").focus(); return; }
  if (!window.confirm("移除后将无法使用这把密钥恢复密码，是否继续？")) return;
  setAccountBusy(true);
  try {
    const result = await accountCall("/recovery", { currentPassword }, "DELETE");
    if (!result.ok) throw new Error("服务器未确认恢复公钥已移除");
    context.recoveryFingerprint = context.recoveryOrigin = "";
    clearRecoveryDraft();
    recoveryNotice("已移除 PGP 恢复公钥。");
  } catch (e) { recoveryNotice("", e.message); }
  finally { setAccountBusy(false); }
};

// Shared appearance and blog configuration.
let blogConfig = null;
let siteBusy = false, blogDirty = false, siteLoading = null;

function blogError(message = "") {
  const node = $("blog-error");
  node.textContent = message;
  node.hidden = !message;
}

// Swatches show the color itself plus its name, because a hex value alone does
// not tell an author what the page will look like.
const ACCENT_NAMES = {
  "#406c50": "松绿", "#2f6f8f": "雾蓝", "#8a5a3b": "赭石",
  "#7a4b6d": "紫藤", "#3f5d7d": "石青", "#a0403f": "朱砂",
  "#5c6b2f": "苔绿", "#3a3a3a": "墨灰",
};

function renderAccentSwatches(values, selected) {
  const container = $("blog-accent");
  container.replaceChildren();
  for (const value of values) {
    const label = document.createElement("label");
    label.className = "accent-swatch";
    label.style.setProperty("--swatch", value);
    label.title = `${ACCENT_NAMES[value] || value} ${value}`;
    const radio = document.createElement("input");
    radio.type = "radio";
    radio.name = "blog-accent";
    radio.value = value;
    radio.checked = value === selected;
    radio.onchange = () => { blogPreview(); saveAppearance(); };
    label.append(radio, el("span", "accent-dot"), el("span", "accent-name", ACCENT_NAMES[value] || value));
    container.append(label);
  }
}

function selectedAccent() {
  return document.querySelector('input[name="blog-accent"]:checked')?.value || "";
}

function selectedTheme() {
  return document.querySelector('input[name="blog-theme"]:checked')?.value || "auto";
}

function blogPreview() {
  const accent = selectedAccent();
  const title = blogConfig?.title || "未命名博客";
  const author = blogConfig?.author;
  const preview = $("blog-preview");
  preview.style.setProperty("--preview-accent", accent);
  $("blog-preview-text").textContent = author ? `${title} · ${author}` : title;
}

function renderBlog(config) {
  blogDirty = false;
  $("blog-title").value = config.title;
  $("blog-description").value = config.description;
  $("blog-author").value = config.author;
  $("blog-footer").value = config.footer;
  $("blog-state").textContent = config.vault;
}

// Send only persisted fields, never GET-only metadata.
function appearancePayload({ title, description, author, footer }) {
  return { title, description, author, footer, accent: selectedAccent(), theme: selectedTheme() };
}

function blogPayload() {
  return {
    title: $("blog-title").value.trim(),
    description: $("blog-description").value.trim(),
    author: $("blog-author").value.trim(),
    footer: $("blog-footer").value.trim(),
    accent: blogConfig.accent,
    theme: blogConfig.theme,
  };
}

$("blog-form").oninput = () => { blogDirty = true; };
for (const input of document.querySelectorAll('input[name="blog-theme"]')) input.onchange = () => { blogPreview(); saveAppearance(); };
$("blog-form").onsubmit = async (event) => {
  event.preventDefault();
  if (siteBusy || !blogConfig) return;
  const payload = blogPayload();
  if (!payload.title) { blogError("站点标题不能为空"); return; }
  setSiteBusy(true);
  blogError();
  $("blog-state").textContent = "保存中…";
  try {
    const saved = await request("/admin/api/blog", { method: "POST", body: payload });
    blogConfig = saved;
    renderBlog(saved);
    blogPreview();
    $("blog-state").textContent = "已保存";
  } catch (error) { blogError(error.message); $("blog-state").textContent = ""; }
  finally { setSiteBusy(false); }
};

function renderAppearance() {
  renderAccentSwatches(blogConfig.accents, blogConfig.accent);
  for (const input of document.querySelectorAll('input[name="blog-theme"]')) input.checked = input.value === blogConfig.theme;
  blogPreview();
}

function setSiteBusy(busy) {
  siteBusy = busy;
  $("accent-field").disabled = $("theme-field").disabled = busy;
  for (const control of $("blog-form").querySelectorAll("input, textarea, button")) control.disabled = busy;
}

function loadSiteSettings() {
  if (blogConfig || siteLoading) return siteLoading;
  $("blog-state").textContent = $("appearance-state").textContent = "读取中…";
  alertAt("appearance-error");
  blogError();
  // Coalesce rapid tab switches; never refill an already edited form.
  siteLoading = request("/admin/api/blog").then((config) => {
    blogConfig = config;
    renderBlog(config);
    renderAppearance();
    if ($("editor-view").hidden) $("blog-form").hidden = false;
    setSiteBusy(false);
    $("appearance-state").textContent = "公开博客";
  }).catch((error) => {
    alertAt("appearance-error", error.message);
    blogError(error.message);
    $("blog-state").textContent = $("appearance-state").textContent = "读取失败";
  }).finally(() => { siteLoading = null; });
  return siteLoading;
}

async function saveAppearance() {
  if (siteBusy || !blogConfig) return;
  const body = appearancePayload(blogConfig);
  setSiteBusy(true);
  alertAt("appearance-error");
  $("appearance-state").textContent = "保存中…";
  try {
    blogConfig = await request("/admin/api/blog", { method: "POST", body });
    $("appearance-state").textContent = "已保存 · 公开博客";
  } catch (error) {
    // Roll back only the appearance controls, not a draft on the blog tab.
    renderAppearance();
    alertAt("appearance-error", error.message);
    $("appearance-state").textContent = "保存失败";
  } finally { setSiteBusy(false); }
}

$("site-media-open").onclick = () => openSiteMedia();

// Public blog templates are independent of the workbench palette above.
const themeEndpoint = "/admin/api/themes";
let themeCatalog, themeLoading = false, themeSaving = false;
const themeSettings = initThemeSettings({ $, el, request, onChange: renderBlogThemeSelection });
const selectedBlogTheme = () => themeCatalog?.themes.find(({ id }) => id === $("blog-template-select").value);
const themePaths = () => ({ home: "/", archive: "/archives", ...themeCatalog?.previews });
const previewURL = (theme, path) => `/admin/theme-preview/${encodeURIComponent(theme.id)}?${new URLSearchParams({ path })}`;

function updatePreviewPath() {
  const theme = selectedBlogTheme();
  const path = $("blog-template-path").value.trim();
  const link = $("blog-template-preview-path");
  const valid = /^\/(?!\/)/.test(path) && !/[\\#\u0000-\u001f]/.test(path) && !/^\/(?:admin|install|api)(?:[/?]|$)/.test(path);
  link.hidden = !valid || !theme || Boolean(theme.error) || $("blog-template-more").hidden;
  if (link.hidden) link.removeAttribute("href");
  else link.href = previewURL(theme, path);
  const live = $("blog-template-live");
  live.hidden = !themeCatalog?.publicOrigin || !theme?.scriptsEnabled || Boolean(theme.error) || themeSaving || themeLoading || Boolean(path && !valid);
  if (live.hidden) live.removeAttribute("href");
  else live.href = `${themeCatalog.publicOrigin}/theme-preview/${encodeURIComponent(theme.id)}?${new URLSearchParams({ path: path || "/" })}`;
  alertAt("blog-template-path-error", path && !valid ? "请输入以 / 开头的公开站内路径，可附筛选条件和页码。" : "");
}

function populatePreviewPaths() {
  const paths = themePaths(), view = $("blog-template-view");
  view.replaceChildren();
  function add(label, path) {
    const option = el("option", "", label);
    option.value = path;
    view.append(option);
  }
  add("自定义路径", "");
  for (const [kind, label] of Object.entries({ category: "分类", tag: "标签", search: "搜索", author: "作者", notFound: "404" })) {
    if (paths[kind]) add(label, paths[kind]);
  }
  for (const page of paths.pages || []) add(`独立页 · ${page.title}`, page.url);
  view.value = "";
  $("blog-template-path").value = "";
}

$("blog-template-view").onchange = () => {
  const path = $("blog-template-path");
  path.value = $("blog-template-view").value;
  if (!path.value) path.focus();
  updatePreviewPath();
};
$("blog-template-path").oninput = () => {
  $("blog-template-view").value = "";
  updatePreviewPath();
};

function renderBlogThemeSelection() {
  const select = $("blog-template-select");
  const theme = selectedBlogTheme();
  const usable = Boolean(theme && !theme.error);
  const pending = themeLoading || themeSaving || themeSettings.busy;
  const editing = Boolean(themeSettings.id);
  select.disabled = !themeCatalog?.themes.length || pending;
  $("blog-template-settings").hidden = !usable || !theme.hasSettings;
  $("blog-template-settings").disabled = pending || editing;
  $("blog-template-settings").setAttribute("aria-expanded", String(editing));
  $("blog-template-enable").disabled = !usable || pending || themeSettings.dirty || theme.id === themeCatalog.active;
  $("blog-template-enable").textContent = themeSaving ? "启用中…" : "启用主题";
  alertAt("blog-template-description", [theme?.version, theme?.description].filter(Boolean).join(" · "));
  $("blog-template-more").hidden = !usable || pending || editing;
  const hasModules = usable && Boolean(theme.modules?.length);
  $("blog-template-scripts").hidden = !hasModules || editing;
  if (hasModules) {
    const isolated = Boolean(themeCatalog.publicOrigin);
    $("blog-template-script-state").textContent = !isolated ? "仅静态阅读。请配置不同主机的 -public-origin 与 -admin-origin，当前部署不能执行主题脚本。"
      : theme.scriptsEnabled ? `已允许在 ${themeCatalog.publicOrigin} 运行此版本。` : "脚本未授权。请先核对模块来源，更新模块或清单后需要重新确认。";
    $("blog-template-modules").textContent = theme.modules.join(" · ");
    $("blog-template-consent").textContent = theme.scriptsEnabled ? "撤销授权" : "授权脚本";
    $("blog-template-consent").disabled = pending || (!isolated && !theme.scriptsEnabled);
  }
  updatePreviewPath();
  const paths = themePaths();
  for (const kind of ["home", "post", "page", "archive"]) {
    const path = paths[kind];
    const link = $(`blog-template-preview-${kind}`);
    link.hidden = !usable || !path || pending || editing;
    if (link.hidden) link.removeAttribute("href");
    else link.href = previewURL(theme, path);
  }
}

function setBlogThemes(result) {
  themeCatalog = result;
  populatePreviewPaths();
  const select = $("blog-template-select");
  const { active, effective, themes } = themeCatalog;
  const label = (id) => themes.find((theme) => theme.id === id)?.name || id;
  select.replaceChildren();
  for (const theme of themes) {
    const state = theme.error ? "（不可用）" : theme.id === effective ? "（生效中）" : "";
    const option = el("option", "", `${theme.name || theme.id}${state}`);
    option.value = theme.id;
    select.append(option);
  }
  select.value = themes.some(({ id }) => id === active) ? active : effective;
  $("blog-template-status").textContent = active === effective
    ? `当前主题：${label(effective)}`
    : `已配置：${label(active)}；实际生效：${label(effective)}（回退）`;
  alertAt("blog-template-error", themes.find(({ id }) => id === select.value)?.error || "");
  $("blog-template-retry").hidden = true;
  renderBlogThemeSelection();
}

async function loadBlogThemes() {
  if (themeLoading || themeSaving) return;
  themeLoading = true;
  $("blog-template-status").textContent = "读取中…";
  $("blog-template-retry").hidden = true;
  alertAt("blog-template-error");
  renderBlogThemeSelection();
  try { setBlogThemes(await request(themeEndpoint)); }
  catch (error) {
    themeCatalog = null;
    $("blog-template-select").replaceChildren();
    $("blog-template-status").textContent = "无法读取主题";
    alertAt("blog-template-error", error.message);
    $("blog-template-retry").hidden = false;
  } finally {
    themeLoading = false;
    renderBlogThemeSelection();
  }
}

$("blog-template-select").onchange = () => {
  const select = $("blog-template-select");
  if (themeSettings.id && themeSettings.id !== select.value && !themeSettings.close()) {
    select.value = themeSettings.id;
    return;
  }
  alertAt("blog-template-error", selectedBlogTheme()?.error || "");
  renderBlogThemeSelection();
};
$("blog-template-settings").onclick = () => {
  if (!themeLoading && !themeSaving && !themeSettings.id) return themeSettings.open(selectedBlogTheme(), themePaths());
};
$("blog-template-consent").onclick = async () => {
  const theme = selectedBlogTheme();
  if (!theme?.modules?.length || theme.error || themeSaving || themeLoading || themeSettings.id) return;
  const enabled = !theme.scriptsEnabled;
  if (enabled && (!themeCatalog.publicOrigin || !window.confirm(`允许「${theme.name}」在 ${themeCatalog.publicOrigin} 运行以下模块？\n${theme.modules.join("\n")}\n脚本可以读取公开页面、访问访客的站点存储并改变页面行为。只授权你信任的代码。`))) return;
  themeSaving = true;
  alertAt("blog-template-error");
  renderBlogThemeSelection();
  try {
    const result = await request(`${themeEndpoint}/${theme.id}/scripts`, { method: "PUT", body: { enabled, revision: theme.scriptRevision } });
    setBlogThemes(result);
    $("blog-template-select").value = theme.id;
  } catch (error) {
    alertAt("blog-template-error", error.message);
    $("blog-template-retry").hidden = false;
  } finally { themeSaving = false; renderBlogThemeSelection(); }
};
$("blog-template-retry").onclick = loadBlogThemes;
$("blog-template-enable").onclick = async () => {
  const theme = selectedBlogTheme();
  if (!theme || theme.error || themeLoading || themeSaving || themeSettings.busy || themeSettings.dirty || theme.id === themeCatalog.active) return;
  if (menus.busy) { alertAt("blog-template-error", "菜单正在读写，请稍候再启用主题。"); return; }
  if (!menus.beginThemeChange()) return;
  let activated = false;
  const id = theme.id;
  themeSettings.close();
  themeSaving = true;
  alertAt("blog-template-error");
  renderBlogThemeSelection();
  try { setBlogThemes(await request(themeEndpoint, { method: "POST", body: { id } })); activated = true; }
  catch (error) { alertAt("blog-template-error", error.message); }
  finally { themeSaving = false; menus.endThemeChange(activated); renderBlogThemeSelection(); }
};

// General preferences come from the shared server-side registry.
let preferences, preferencesBusy = false;
function renderPreferences(list, focusKey) {
  const container = $("preference-list");
  container.replaceChildren();
  if (!list.length) container.append(el("p", "field-note", "暂无可调整选项"));
  const groups = new Map();
  let restoreFocus;
  for (const pref of list) {
    if (!groups.has(pref.section)) {
      const group = el("div", "pref-group");
      group.append(el("h3", "pref-group-title", pref.section));
      groups.set(pref.section, group);
      container.append(group);
    }
    const row = el("label", "pref-row");
    const text = el("span", "pref-text");
    text.append(el("strong", "", pref.label));
    const toggle = el("input", "pref-toggle");
    toggle.type = "checkbox";
    toggle.setAttribute("role", "switch");
    toggle.checked = Boolean(pref.value);
    toggle.onchange = () => savePreference(pref.key, toggle.checked);
    if (pref.key === focusKey) restoreFocus = toggle;
    row.append(text, toggle);
    groups.get(pref.section).append(row);
  }
  if (currentTab === "general") restoreFocus?.focus();
}

async function loadPreferences() {
  if (preferences || preferencesBusy) return;
  preferencesBusy = true;
  alertAt("prefs-error");
  $("prefs-state").textContent = "读取中…";
  try {
    preferences = await request("/admin/api/preferences");
    renderPreferences(preferences);
    $("prefs-state").textContent = "";
  } catch (error) {
    alertAt("prefs-error", error.message);
    $("prefs-state").textContent = "读取失败";
  } finally { preferencesBusy = false; }
}

async function savePreference(key, value) {
  if (preferencesBusy) return;
  preferencesBusy = true;
  for (const toggle of $("preference-list").querySelectorAll("input")) toggle.disabled = true;
  alertAt("prefs-error");
  $("prefs-state").textContent = "保存中…";
  try {
    preferences = await request("/admin/api/preferences", { method: "POST", body: { values: { [key]: value } } });
    $("prefs-state").textContent = "已保存";
  } catch (error) {
    alertAt("prefs-error", error.message);
    $("prefs-state").textContent = "保存失败";
  } finally {
    preferencesBusy = false;
    renderPreferences(preferences, key);
  }
}

// Git actions remain explicit and report their result in this tab.
let gitBusy = false, gitStatus;
const gitLabels = { disabled: "本地目录", current: "已同步", dirty: "本地修改待处理", offline: "远端不可用", ahead: "本地提交待推送", changed: "远端已变化", blocked: "仓库状态异常" };
function renderGit() {
  if (gitStatus) {
    $("git-state").textContent = gitLabels[gitStatus.state] || gitStatus.state;
    $("git-branch").textContent = gitStatus.branch || "—";
    $("git-head").textContent = gitStatus.head?.slice(0, 12) || "—";
    $("git-remote").textContent = gitStatus.remoteHead?.slice(0, 12) || "—";
  }
  $("git-check").disabled = gitBusy;
  $("git-pull").disabled = gitBusy || gitStatus?.state !== "changed";
  $("git-push").disabled = gitBusy || !gitStatus?.canPush;
}

let gitLogsRequest = 0;
async function loadGitLogs() {
  const revision = ++gitLogsRequest;
  const status = $("git-logs-status");
  const refresh = $("git-logs-refresh");
  refresh.disabled = true;
  status.textContent = "读取日志…";
  try {
    const { logs } = await request("/admin/api/git/logs");
    if (revision !== gitLogsRequest) return;
    const rows = [];
    for (const log of Array.isArray(logs) ? logs : []) {
      if (typeof log?.detail !== "string") continue;
      const row = el("li");
      const details = el("details");
      const summary = el("summary", "", typeof log.operation === "string" && log.operation ? log.operation : "Git");
      const timestamp = new Date(log.time ?? "");
      if (Number.isFinite(timestamp.getTime())) {
        const time = el("time", "", " · " + timestamp.toLocaleString("zh-CN"));
        time.dateTime = timestamp.toISOString();
        summary.append(time);
      }
      const text = el("pre", "", log.detail);
      text.tabIndex = 0;
      details.append(summary, text);
      row.append(details);
      rows.push(row);
    }
    $("git-logs-list").replaceChildren(...rows);
    $("git-logs-export").hidden = !rows.length;
    status.textContent = rows.length ? "" : "暂无日志";
  } catch (error) {
    if (revision === gitLogsRequest) status.textContent = `日志读取失败：${error.message}`;
  } finally {
    if (revision === gitLogsRequest) refresh.disabled = false;
  }
}
$("git-logs-refresh").onclick = loadGitLogs;

async function gitOperation(action = "check") {
  if (gitBusy || publicationBusy || systemBusy || typechoImportBusy) return;
  gitBusy = true;
  renderGit();
  $("git-message").textContent = action === "check" ? "正在核对远端…" : "同步中…";
  try {
    const checking = action === "check";
    gitStatus = await request(`/admin/api/git${checking ? "" : `/${action}`}`, { method: checking ? "GET" : "POST" });
    $("git-message").textContent = gitStatus.warning || gitStatus.message;
  } catch (error) {
    $("git-message").textContent = error.message;
    gitStatus = null;
    $("git-state").textContent = "请重新检查";
  } finally {
    gitBusy = false;
    renderGit();
    void loadGitLogs();
    if (action !== "check") {
      // A pull may change both available paths and the revision of the active note.
      notesLoaded = false;
      clearPublication();
      if (currentTab === "publication") loadPublicationTab();
    }
  }
}
$("git-check").onclick = () => gitOperation();
$("git-pull").onclick = () => gitOperation("pull");
$("git-push").onclick = () => gitOperation("push");

// Publishing uses a fresh revision and Git HEAD for the selected note.
let notesLoaded = false, notesLoading = false, publicationBusy = false;
let publicationRequest = 0, publicationNote, publicationRecord;
let publicationArticles = null, publicationLoading = false, publicationDatePath = null;
const publicationSelection = new Set();
const noteQuery = (path) => `?${new URLSearchParams({ path })}`;

function visiblePublications() {
  const query = $("publication-search").value.trim().toLocaleLowerCase();
  const state = $("publication-state").value;
  const category = $("publication-category").value;
  const tag = $("publication-tag").value;
  return (publicationArticles || []).filter(article =>
    (!query || `${article.title} ${article.path}`.toLocaleLowerCase().includes(query)) &&
    (state !== "online" || article.enabled) && (state !== "offline" || !article.enabled) &&
    (!category || article.categories?.includes(category)) && (!tag || article.tags?.includes(tag)));
}

function publicationButton(label, action, disabled = false) {
  const button = el("button", "", label);
  button.type = "button";
  button.disabled = disabled;
  button.onclick = action;
  return button;
}

function renderPublicationSelection(rows) {
  const selected = rows.filter(row => publicationSelection.has(row.path));
  const disabled = publicationBusy || publicationLoading;
  const checkbox = $("publication-select-all");
  checkbox.disabled = disabled || !rows.length;
  checkbox.checked = Boolean(rows.length && selected.length === rows.length);
  checkbox.indeterminate = selected.length > 0 && selected.length < rows.length;
  $("publication-batch-online").disabled = disabled || !selected.some(row => !row.enabled);
  $("publication-batch-offline").disabled = disabled || !selected.some(row => row.enabled);
  $("publication-count").textContent = publicationArticles === null ? "" :
    `${rows.length} 篇${selected.length ? ` · 已选 ${selected.length} 篇` : ""}`;
}

function renderPublicationTable() {
  const rows = visiblePublications();
  const tbody = $("publication-rows");
  const disabled = publicationBusy || publicationLoading;
  tbody.replaceChildren();
  for (const article of rows) {
    const title = article.title || article.path;
    const row = el("tr");
    const check = el("input");
    check.type = "checkbox";
    check.checked = publicationSelection.has(article.path);
    check.disabled = disabled;
    check.setAttribute("aria-label", `选择 ${title}`);
    check.onchange = () => {
      if (check.checked) publicationSelection.add(article.path);
      else publicationSelection.delete(article.path);
      renderPublicationSelection(rows);
    };
    const selector = el("td", "publication-row-selector");
    selector.append(check);
    const titleCell = el("td", "publication-row-title");
    const edit = el("a", "", title);
    edit.href = `/admin/?${new URLSearchParams({ note: article.path, edit: "1" })}`;
    titleCell.append(edit, el("small", "", article.path));
    const terms = el("td", "publication-row-terms");
    const categories = article.categories || [];
    const tags = article.tags || [];
    if (categories.length) terms.append(el("span", "", categories.join("、")));
    if (tags.length) terms.append(el("span", "", tags.map(tag => `#${tag}`).join(" ")));
    if (!categories.length && !tags.length) terms.textContent = "—";
    const status = el("td");
    status.append(el("span", article.enabled ? "publication-online" : "publication-offline", article.enabled ? "已上线" : "已下线"));
    const time = el("td", "publication-row-date");
    const stamp = new Date(article.publishedAt);
    if (article.publishedAt && Number.isFinite(stamp.getTime())) {
      const date = el("time", "", stamp.toLocaleDateString("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit" }));
      date.dateTime = article.publishedAt;
      date.title = stamp.toLocaleString("zh-CN");
      time.append(date);
    } else time.textContent = "—";
    const actions = el("td", "publication-row-actions");
    actions.append(
      publicationButton(article.enabled ? "下线" : "上线", () => changePublicationState([article.path], !article.enabled), disabled),
      publicationButton("改时间", () => editPublicationDate(article), disabled),
    );
    if (article.enabled && /^\/posts\/[a-z0-9_-]+$/i.test(article.url || "")) {
      const link = el("a", "", "查看");
      link.href = article.url;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      actions.append(link);
    }
    row.append(selector, titleCell, terms, status, time, actions);
    tbody.append(row);
  }
  const empty = $("publication-empty");
  empty.hidden = publicationArticles === null || publicationLoading || rows.length > 0;
  empty.textContent = publicationArticles?.length ? "没有匹配的文章" : "暂无发布记录";
  $("publication-refresh").disabled = disabled;
  $("publication-table-date-save").disabled = disabled;
  $("publication-table-date").disabled = disabled;
  $("publication-table-date-cancel").disabled = disabled;
  renderPublicationSelection(rows);
}

function fillPublicationFilter(id, field, label) {
  const select = $(id);
  const previous = select.value;
  const values = [...new Set(publicationArticles.flatMap(article => article[field] || []))].sort((a, b) => a.localeCompare(b, "zh-CN"));
  select.replaceChildren(new Option(label, ""), ...values.map(value => new Option(value, value)));
  select.value = values.includes(previous) ? previous : "";
}

async function fetchPublications() {
  const { articles } = await request("/admin/api/publications");
  if (!Array.isArray(articles)) throw new Error("文章列表格式无效");
  publicationArticles = articles;
  fillPublicationFilter("publication-category", "categories", "全部分类");
  fillPublicationFilter("publication-tag", "tags", "全部标签");
  const available = new Set(visiblePublications().map(row => row.path));
  for (const path of publicationSelection) if (!available.has(path)) publicationSelection.delete(path);
}

async function loadPublicationTable() {
  if (publicationLoading || publicationBusy || typechoImportBusy) return;
  publicationLoading = true;
  $("publication-retry").hidden = true;
  $("publication-table-status").textContent = "读取中…";
  alertAt("publication-table-error");
  renderPublicationTable();
  try { await fetchPublications(); }
  catch (error) {
    alertAt("publication-table-error", `读取失败：${error.message}`);
    $("publication-retry").hidden = false;
  } finally {
    publicationLoading = false;
    $("publication-table-status").textContent = "";
    renderPublicationTable();
  }
}

async function mutatePublications(action) {
  if (publicationLoading || publicationBusy || gitBusy || systemBusy || typechoImportBusy) return;
  publicationBusy = true;
  $("publication-table-status").textContent = "处理中…";
  $("publication-retry").hidden = true;
  alertAt("publication-table-error");
  renderPublicationTable();
  renderPublication();
  let completed = false;
  try {
    $("publication-table-status").textContent = await action();
    completed = true;
    await fetchPublications();
  } catch (error) {
    if (completed) {
      alertAt("publication-table-error", `列表读取失败：${error.message}`);
      $("publication-retry").hidden = false;
    } else {
      $("publication-table-status").textContent = "";
      alertAt("publication-table-error", error.message);
    }
  } finally {
    publicationBusy = false;
    renderPublicationTable();
    renderPublication();
  }
}

function changePublicationState(paths, enabled) {
  const eligible = new Set((publicationArticles || []).filter(article => article.enabled !== enabled).map(article => article.path));
  const changes = paths.filter(path => eligible.has(path));
  if (!changes.length) return;
  return mutatePublications(async () => {
    const { changed } = await request("/admin/api/publications/batch", { method: "POST", body: { paths: changes, enabled } });
    if (!Number.isSafeInteger(changed) || changed < 0 || changed > changes.length) throw new Error("批量操作结果无效");
    for (const path of changes) publicationSelection.delete(path);
    // Reflect successful writes even if the subsequent list fetch fails.
    const affected = new Set(changes);
    publicationArticles = publicationArticles.map(article => affected.has(article.path) ? { ...article, enabled } : article);
    if (publicationRecord && affected.has(publicationNote?.path)) publicationRecord = { ...publicationRecord, enabled };
    return `已${enabled ? "上线" : "下线"} ${changed} 篇`;
  });
}

function editPublicationDate(article) {
  publicationDatePath = article.path;
  $("publication-table-date-title").textContent = `${article.title || article.path} · 发布时间（本地时间）`;
  const date = new Date(article.publishedAt);
  const input = $("publication-table-date");
  input.value = article.publishedAt && Number.isFinite(date.getTime()) ? new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19) : "";
  $("publication-table-date-form").hidden = false;
  input.focus();
}

function closePublicationDate() {
  publicationDatePath = null;
  $("publication-table-date-form").hidden = true;
}

function publicationFiltersChanged() {
  publicationSelection.clear();
  closePublicationDate();
  renderPublicationTable();
}

$("publication-search").oninput = publicationFiltersChanged;
for (const id of ["publication-state", "publication-category", "publication-tag"]) $(id).onchange = publicationFiltersChanged;
$("publication-select-all").onchange = (event) => {
  const rows = visiblePublications();
  publicationSelection.clear();
  if (event.target.checked) for (const row of rows) publicationSelection.add(row.path);
  renderPublicationTable();
};
for (const [id, enabled] of [["publication-batch-online", true], ["publication-batch-offline", false]]) {
  $(id).onclick = () => changePublicationState(visiblePublications().filter(row => publicationSelection.has(row.path)).map(row => row.path), enabled);
}
$("publication-table-date-cancel").onclick = closePublicationDate;
$("publication-table-date-form").onsubmit = (event) => {
  event.preventDefault();
  const path = publicationDatePath;
  if (!path) return;
  const date = new Date($("publication-table-date").value);
  if (!Number.isFinite(date.getTime()) || date.getTime() > Date.now() + 60000) {
    alertAt("publication-table-error", "请输入有效的发布时间，不能晚于当前时间");
    return;
  }
  return mutatePublications(async () => {
    const publishedAt = date.toISOString();
    await request("/admin/api/publication", { method: "PATCH", body: { path, publishedAt } });
    publicationArticles = publicationArticles.map(article => article.path === path ? { ...article, publishedAt } : article);
    if (publicationRecord && publicationNote?.path === path) publicationRecord = { ...publicationRecord, publishedAt };
    closePublicationDate();
    return "发布时间已保存";
  });
};
$("publication-retry").onclick = loadPublicationTable;

function loadPublicationTab() {
  void loadPublicationTable();
  const details = $("publication-new");
  if (new URLSearchParams(location.search).has("note")) details.open = true;
  if (details.open) void loadPublicationNotes();
}

$("publication-new").ontoggle = () => { if ($("publication-new").open) void loadPublicationNotes(); };

function renderPublication() {
  $("publication-controls").hidden = !publicationNote;
  $("publication-note").disabled = publicationBusy || notesLoading || !notesLoaded;
  $("publication-enabled").disabled = publicationBusy || !publicationNote;
  $("publication-enabled").checked = Boolean(publicationRecord?.enabled);
  const metadata = $("publication-metadata");
  metadata.hidden = !publicationRecord?.enabled;
  const labels = [];
  if (publicationRecord?.title) labels.push(`标题：${publicationRecord.title}`);
  if (publicationRecord?.tags?.length) labels.push(`标签：${publicationRecord.tags.join("、")}`);
  if (publicationRecord?.categories?.length) labels.push(`分类：${publicationRecord.categories.join("、")}`);
  metadata.textContent = labels.join(" · ");
  $("publication-date").disabled = $("publication-date-save").disabled = publicationBusy || !publicationRecord?.id;
  const date = publicationRecord?.publishedAt ? new Date(publicationRecord.publishedAt) : null;
  $("publication-date").value = date ? new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19) : "";
  const link = $("publication-link");
  link.hidden = !(publicationRecord?.enabled && publicationRecord.url);
  if (link.hidden) link.removeAttribute("href");
  else link.href = publicationRecord.url;
}

function clearPublication() {
  publicationRequest++;
  publicationNote = publicationRecord = null;
  renderPublication();
}

async function selectPublication(path) {
  clearPublication();
  const id = publicationRequest;
  $("publication-status").textContent = path ? "读取发布状态…" : "";
  if (!path) return;
  try {
    const [note, record] = await Promise.all([
      request(`/admin/api/note${noteQuery(path)}`), request(`/admin/api/publication${noteQuery(path)}`),
    ]);
    if (id !== publicationRequest) return;
    publicationNote = note;
    publicationRecord = record;
    $("publication-status").textContent = "";
    renderPublication();
  } catch (error) { if (id === publicationRequest) $("publication-status").textContent = error.message; }
}

async function loadPublicationNotes() {
  if (notesLoading || gitBusy || publicationBusy) return;
  const selected = new URLSearchParams(location.search).get("note") || "";
  if (notesLoaded) {
    const select = $("publication-note");
    if (select.value !== selected) {
      select.value = selected;
      if (select.selectedIndex < 0) select.value = "";
      selectPublication(select.value);
    }
    return;
  }
  notesLoading = true;
  renderPublication();
  $("publication-status").textContent = "读取笔记列表…";
  try {
    const { notes } = await request("/admin/api/vault");
    const select = $("publication-note");
    select.replaceChildren(new Option("请选择笔记", ""));
    for (const { path } of notes) select.add(new Option(path, path));
    select.value = new URLSearchParams(location.search).get("note") || "";
    if (select.selectedIndex < 0) select.value = "";
    notesLoaded = true;
    if (notes.length) void selectPublication(select.value);
    else $("publication-status").textContent = "知识库中还没有笔记";
  } catch (error) { $("publication-status").textContent = error.message; }
  finally { notesLoading = false; renderPublication(); }
}

$("publication-note").onchange = () => {
  const path = $("publication-note").value;
  const url = new URL(location.href);
  if (path) url.searchParams.set("note", path); else url.searchParams.delete("note");
  history.replaceState(null, "", url);
  renderTabLinks();
  selectPublication(path);
};

async function updatePublication(enabled, date) {
  if (publicationLoading || publicationBusy || gitBusy || systemBusy || typechoImportBusy || !publicationNote) { renderPublication(); return; }
  const { path, revision, gitHead } = publicationNote;
  publicationBusy = true;
  renderPublicationTable();
  renderPublication();
  $("publication-status").textContent = "保存中…";
  try {
    publicationRecord = date
      ? await request("/admin/api/publication", { method: "PATCH", body: { path, publishedAt: date } })
      : await request("/admin/api/publication", { method: "PUT", body: { path, enabled, revision, gitHead } });
    $("publication-status").textContent = date ? "发布时间已保存" : enabled ? "已发布" : "已取消发布";
    try { await fetchPublications(); }
    catch (error) { alertAt("publication-table-error", `列表读取失败：${error.message}`); $("publication-retry").hidden = false; }
  } catch (error) { $("publication-status").textContent = error.message; }
  finally { publicationBusy = false; renderPublication(); renderPublicationTable(); }
}
$("publication-enabled").onchange = (event) => updatePublication(event.target.checked);
$("publication-date-form").onsubmit = (event) => {
  event.preventDefault();
  if (!publicationRecord?.id) return;
  const date = new Date($("publication-date").value);
  if (!Number.isFinite(date.getTime()) || date.getTime() > Date.now() + 60000) {
    $("publication-status").textContent = "发布时间不能晚于当前时间";
    return;
  }
  updatePublication(publicationRecord.enabled, date.toISOString());
};
$("publication-refresh").onclick = () => mutatePublications(async () => {
  await request("/admin/api/publications/refresh", { method: "POST" });
  if ($("publication-note").value) await selectPublication($("publication-note").value);
  return "公开副本已更新";
});

// Typecho import is a two-step, explicitly submitted multipart upload.
const typechoImportURL = "/admin/api/import/typecho/";
const maxTypechoImportBytes = 32 * 1024 * 1024;
const typechoStatuses = { ready: "待导入", existing: "已存在", conflict: "路径冲突", imported: "已导入" };
const typechoSkipLabels = {
  nonPost: "非文章（含独立页面）", nonPublic: "未公开或受密码保护", invalidDate: "日期无效或在未来",
  nonMarkdown: "非 Markdown", invalidData: "数据不完整", tooLarge: "正文超出大小限制",
};
const typechoDate = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short", timeZone: "Asia/Shanghai" });
const typechoFile = $("typecho-import-file");
const typechoSite = $("typecho-import-site");
const selectedTypechoSite = () => (typechoSite.value || "").trim();
let typechoImportBusy = false, typechoReviewed = null;

function typechoFileError(file) {
  if (!file) return "请选择 Typecho 的 .sql 备份。";
  if (!/\.sql$/i.test(file.name)) return "仅支持 .sql 备份文件。";
  if (file.size === 0) return "所选备份为空。";
  if (file.size > maxTypechoImportBytes) return "备份不能超过 32 MiB。";
  return "";
}

function updateTypechoControls() {
  const file = typechoFile.files[0];
  typechoFile.disabled = typechoSite.disabled = typechoImportBusy;
  $("typecho-import-preview").disabled = typechoImportBusy || Boolean(typechoFileError(file));
  $("typecho-import-apply").disabled = typechoImportBusy || !typechoReviewed || typechoReviewed.file !== file || typechoReviewed.site !== selectedTypechoSite();
  $("typecho-import-form").setAttribute("aria-busy", String(typechoImportBusy));
}

function hideTypechoResult() {
  $("typecho-import-result").hidden = true;
  $("typecho-import-posts").replaceChildren();
  $("typecho-import-summary").textContent = "";
}

async function requestTypecho(action, file, site, checksum) {
  const body = new FormData();
  body.append("file", file);
  if (site) body.append("site", site);
  if (action === "apply") body.append("checksum", checksum);
  const response = await fetch(typechoImportURL + action, { method: "POST", cache: "no-store", body });
  const data = await response.json().catch(() => null);
  if (!response.ok) {
    throw new Error(response.status === 401 ? "会话已过期，请重新登录" : data?.error || data?.message || `导入请求失败（${response.status}）`);
  }
  if (!Array.isArray(data?.posts) || !["ready", "existing", "conflicts", "skipped", "imported"].every(key => Number.isSafeInteger(data.summary?.[key]) && data.summary[key] >= 0)) {
    throw new Error("服务器没有返回有效的导入结果，请重新预览。");
  }
  return data;
}

function safeTypechoPostURL(value) {
  if (typeof value !== "string" || !value) return null;
  try {
    const url = new URL(value, location.origin);
    if (url.origin === location.origin && !url.username && !url.password && /^\/posts\/[a-z0-9_-]+$/i.test(url.pathname)) return url.pathname;
  } catch { /* Ignore malformed or non-public article links. */ }
  return null;
}

function renderTypechoResult(data, applied) {
  const { ready, existing, conflicts, skipped, imported } = data.summary;
  const visibleStatuses = applied ? ["imported", "existing"] : ["ready", "existing", "conflict"];
  const posts = data.posts.filter(post => post && visibleStatuses.includes(post.status));
  $("typecho-import-result-title").textContent = applied ? "导入结果" : "导入检查结果";
  $("typecho-import-summary").textContent = [
    applied ? `已导入 ${imported} 篇` : `待导入 ${ready} 篇`,
    `已存在 ${existing} 篇`, `冲突 ${conflicts} 篇`, `跳过 ${skipped} 条`,
  ].join(" · ");
  const skippedSummary = [];
  for (const [key, label] of Object.entries(typechoSkipLabels)) {
    const count = data.skippedReasons?.[key];
    if (Number.isSafeInteger(count) && count > 0) skippedSummary.push(`${label} ${count} 条`);
  }
  const skippedNode = $("typecho-import-skipped");
  skippedNode.textContent = skippedSummary.length ? `跳过原因：${skippedSummary.join("、")}` : "";
  skippedNode.hidden = !skippedSummary.length;
  const list = $("typecho-import-posts");
  list.replaceChildren();
  for (const post of posts) {
    const row = el("li", "typecho-import-post");
    const heading = el("div", "typecho-import-post-heading");
    heading.append(el("strong", "", post.title || "无标题"), el("span", "mode-badge", typechoStatuses[post.status]));
    row.append(heading);
    const metadata = el("div", "typecho-import-post-meta");
    if (typeof post.publishedAt === "string" && Number.isFinite(Date.parse(post.publishedAt))) {
      const date = el("time", "", typechoDate.format(new Date(post.publishedAt)));
      date.dateTime = post.publishedAt;
      metadata.append(date);
    }
    if (typeof post.path === "string" && post.path) metadata.append(el("code", "", post.path));
    else if (typeof post.slug === "string" && post.slug) metadata.append(el("code", "", post.slug));
    for (const [key, label] of [["tags", "标签"], ["categories", "分类"]]) {
      if (!Array.isArray(post[key])) continue;
      const values = post[key].filter(value => typeof value === "string" && value);
      if (values.length) metadata.append(el("span", "", `${label}：${values.join("、")}`));
    }
    const url = ["existing", "imported"].includes(post.status) ? safeTypechoPostURL(post.url) : null;
    if (url) {
      const link = el("a", "", "查看文章 ↗");
      link.href = url;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      metadata.append(link);
    }
    row.append(metadata);
    list.append(row);
  }
  list.hidden = posts.length === 0;
  $("typecho-import-result").hidden = false;
}

typechoSite.oninput = typechoFile.onchange = () => {
  typechoReviewed = null;
  hideTypechoResult();
  $("typecho-import-status").textContent = "";
  alertAt("typecho-import-error", typechoFile.files[0] ? typechoFileError(typechoFile.files[0]) : "");
  updateTypechoControls();
};

$("typecho-import-form").onsubmit = async (event) => {
  event.preventDefault();
  if (typechoImportBusy) return;
  const file = typechoFile.files[0];
  const site = selectedTypechoSite();
  const invalid = typechoFileError(file) || (site && !/^[a-z0-9][a-z0-9_-]{0,47}$/.test(site)
    ? "来源标识应为 1 至 48 位小写字母、数字、下划线或连字符，以字母或数字开头。" : "");
  if (invalid) { alertAt("typecho-import-error", invalid); return; }
  typechoReviewed = null;
  hideTypechoResult();
  alertAt("typecho-import-error");
  $("typecho-import-status").textContent = "正在上传并检查备份…";
  typechoImportBusy = true;
  updateTypechoControls();
  try {
    const data = await requestTypecho("preview", file, site);
    if (typechoFile.files[0] !== file || selectedTypechoSite() !== site) return;
    renderTypechoResult(data, false);
    const blocked = data.blocked || (data.summary.conflicts ? "解决路径冲突后重新预览。" : "");
    const canImport = data.summary.ready > 0 && data.summary.conflicts === 0 && !blocked;
    if (canImport && typeof data.checksum === "string" && data.checksum.trim()) typechoReviewed = { file, site, checksum: data.checksum };
    alertAt("typecho-import-error", blocked || (canImport && !typechoReviewed ? "服务器未返回校验值，请重新预览。" : ""));
    $("typecho-import-status").textContent = "";
  } catch (error) {
    alertAt("typecho-import-error", error.message);
    $("typecho-import-status").textContent = "";
  } finally {
    typechoImportBusy = false;
    updateTypechoControls();
  }
};

$("typecho-import-apply").onclick = async () => {
  if (typechoImportBusy || !typechoReviewed || typechoReviewed.file !== typechoFile.files[0] || typechoReviewed.site !== selectedTypechoSite()) return;
  if (workInProgress()) { alertAt("typecho-import-error", "后台正在保存或同步，请稍候再确认导入。"); return; }
  const { file, site, checksum } = typechoReviewed;
  // Any apply attempt consumes the review. A lost response may still have
  // completed the import; the administrator must preview again before retrying.
  typechoReviewed = null;
  alertAt("typecho-import-error");
  $("typecho-import-status").textContent = "正在导入并发布…";
  typechoImportBusy = true;
  updateTypechoControls();
  let refresh = false;
  try {
    const data = await requestTypecho("apply", file, site, checksum);
    renderTypechoResult(data, true);
    if (data.blocked) alertAt("typecho-import-error", data.blocked);
    $("typecho-import-status").textContent = data.message || (data.blocked ? "导入已阻止。" : "导入完成。");
    refresh = !data.blocked;
    if (refresh) typechoFile.value = "";
  } catch (error) {
    hideTypechoResult();
    alertAt("typecho-import-error", `${error.message} 请重新预览以确认当前状态。`);
    $("typecho-import-status").textContent = "";
  } finally {
    typechoImportBusy = false;
    updateTypechoControls();
  }
  if (refresh) {
    notesLoaded = false;
    if (currentTab === "publication") loadPublicationTab();
  }
};
updateTypechoControls();

// Version and updates now live under System, not a separate Tools tab.
let versionBusy = false, versionLoaded = false;
function renderVersion(current) {
  $("version-current").textContent = current.version === "dev"
    ? "开发版本" : current.version;
  if (current.commit && current.commit !== "unknown") $("version-current").textContent += ` (${current.commit.slice(0, 7)})`;
}
async function loadVersion() {
  if (versionLoaded) return;
  versionLoaded = true;
  try { renderVersion(await request("/admin/api/version")); }
  catch { versionLoaded = false; }
}
$("version-check").onclick = async () => {
  if (versionBusy) return;
  versionBusy = $("version-check").disabled = true;
  $("version-install").hidden = $("version-link").hidden = $("version-notes-wrap").hidden = true;
  $("version-state").textContent = "检查中…";
  $("version-message").textContent = "";
  $("version-latest").textContent = "—";
  try {
    const status = await request("/admin/api/update");
    renderVersion(status.current);
    $("version-latest").textContent = status.latest || "—";
    if (status.url) {
      const url = new URL(status.url, location.href);
      if (url.protocol === "https:" && url.hostname === "github.com") {
        $("version-link").href = url;
        $("version-link").hidden = false;
      }
    }
    $("version-notes").textContent = status.notes || "";
    $("version-notes-wrap").hidden = !status.notes;
    $("version-state").textContent = status.available ? "有新版本" : status.error ? "检查失败" : "已是最新";
    $("version-install").hidden = !status.available || !context.canInstallUpdate;
    $("version-message").textContent = status.error || (status.available ? context.canInstallUpdate ? "安装后会短暂重启服务。" : "当前运行模式不支持页面内安装。" : "");
  } catch (error) {
    $("version-state").textContent = "检查失败";
    $("version-message").textContent = error.message;
  } finally { versionBusy = $("version-check").disabled = false; }
};
$("version-install").onclick = async () => {
  if (versionBusy || !canLeave() || !window.confirm("安装更新会重启服务，是否继续？")) return;
  versionBusy = $("version-install").disabled = $("version-check").disabled = true;
  $("version-state").textContent = "更新中…";
  $("version-message").textContent = "正在下载并校验…";
  try {
    const result = await request("/admin/api/update/install", { method: "POST" });
    await request("/admin/api/update/restart", { method: "POST" });
    $("version-message").textContent = `${result.version} 已校验，正在重启…`;
    // Sessions are held in memory; a restarted process will ask for login.
    const deadline = Date.now() + 30000;
    while (Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 1400));
      try {
        const res = await fetch("/admin/api/version", { cache: "no-store", signal: AbortSignal.timeout(2000) });
        if (res.status === 401 || (res.ok && (await res.json()).version === result.version)) {
          leaving = true;
          location.reload();
          return;
        }
      } catch { /* Listener may be unavailable during restart. */ }
    }
    throw new Error("在 30 秒内未确认新版本已启动，请检查服务日志");
  } catch (error) {
    $("version-state").textContent = "更新未完成";
    $("version-message").textContent = error.message;
  } finally { versionBusy = $("version-install").disabled = $("version-check").disabled = false; }
};

// Primary tabs change the address and history, not the page or its drafts.
const menus = initMenus({ $, el, request });
const pages = initPages({ request, toast: (message) => alertAt("settings-notice", message), profileReady: () => Boolean(blogConfig) });
const tabs = [...document.querySelectorAll('.settings-tabs [role="tab"]')];
let currentTab;
function tabKey(tab) { return tab.id.slice(4); }
function selectedTab() {
  const params = new URLSearchParams(location.search);
  if (context?.problem) return "system";
  const key = params.get("tab");
  return tabs.some((tab) => tabKey(tab) === key) ? key : "appearance";
}
function tabURL(key) {
  const url = new URL(location.href);
  url.searchParams.set("tab", key);
  url.hash = "";
  return url;
}
function renderTabLinks() { for (const tab of tabs) tab.href = tabURL(tabKey(tab)); }
function showTab(key) {
  currentTab = key;
  for (const tab of tabs) {
    const active = tabKey(tab) === key;
    tab.setAttribute("aria-selected", String(active));
    tab.tabIndex = active ? 0 : -1;
    $(tab.getAttribute("aria-controls")).hidden = !active;
  }
  renderTabLinks();
  if (key === "appearance" || key === "blog") loadSiteSettings();
  // Refresh preview targets after publishing a page or changing the author.
  // Keep a selected candidate and any open settings draft intact.
  if (key === "appearance" && !themeCatalog) loadBlogThemes();
  else if (key === "appearance" && !themeSettings.id && !themeSaving && !themeLoading) {
    const catalog = themeCatalog;
    request(themeEndpoint).then(result => {
      if (catalog !== themeCatalog || themeSettings.id || themeSaving) return;
      catalog.previews = result.previews;
      populatePreviewPaths();
      renderBlogThemeSelection();
    }).catch(error => alertAt("blog-template-error", error.message));
  }
  pages.showTab(key === "blog");
  menus.showTab(key === "menus");
  if (key === "general") loadPreferences();
  if (key === "git") void loadGitLogs();
  if (key === "publication") loadPublicationTab();
  if (key === "system" && !context?.problem) loadVersion();
}
function navigateTab(tab) {
  const key = tabKey(tab);
  if (key !== currentTab || location.hash) history.pushState(null, "", tabURL(key));
  showTab(key);
}
for (const tab of tabs) tab.onclick = (event) => {
  if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  if (context) navigateTab(tab);
};
document.querySelector(".settings-tabs").onkeydown = (event) => {
  const active = tabs.filter((tab) => !tab.hidden);
  const index = active.indexOf(event.target);
  if (index < 0 || !["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key) || !context) return;
  event.preventDefault();
  const next = event.key === "Home" ? 0 : event.key === "End" ? active.length - 1
    : (index + (event.key === "ArrowRight" ? 1 : -1) + active.length) % active.length;
  active[next].focus();
  navigateTab(active[next]);
};
window.addEventListener("popstate", () => { if (context) showTab(selectedTab()); });

function workInProgress() { return systemBusy || siteBusy || themeSaving || themeSettings.busy || menus.busy || preferencesBusy || gitBusy || publicationBusy || typechoImportBusy || versionBusy || pages.busy; }
function hasDrafts() { return systemDirty || passwordDirty() || recoveryDirty() || blogDirty || pages.dirty || themeSettings.dirty || menus.dirty; }
function canLeave() {
  if (workInProgress()) { alertAt("settings-notice", "正在保存或同步，请稍候"); return false; }
  return !hasDrafts() || window.confirm("还有未保存的设置，是否放弃修改？");
}
window.addEventListener("pageshow", (event) => { if (event.persisted) leaving = false; });
window.addEventListener("beforeunload", (event) => {
  if (!leaving && (hasDrafts() || workInProgress())) { event.preventDefault(); event.returnValue = ""; }
});
$("settings-return").onclick = (event) => {
  if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  if (!canLeave()) event.preventDefault();
  else leaving = true;
};
$("settings-logout").onclick = async () => {
  if (!canLeave()) return;
  try { await request("/admin/api/logout", { method: "POST" }); leaving = true; location.assign("/admin/login"); }
  catch (error) { alertAt("settings-notice", error.message); }
};
$("end-test-button").onclick = async () => {
  if (!canLeave() || !window.confirm("结束测试会删除此次测试的数据，是否继续？")) return;
  $("end-test-button").disabled = true;
  try { await request("/admin/api/test/stop", { method: "POST" }); leaving = true; location.replace("about:blank"); }
  catch (error) { alertAt("settings-notice", error.message); $("end-test-button").disabled = false; }
};

async function initialize() {
  const returnPath = new URLSearchParams(location.search).get("return");
  try {
    const url = new URL(returnPath || "/admin/", location.origin);
    if (url.origin === location.origin && url.pathname === "/admin/") $("settings-return").href = url;
  } catch { /* Invalid return URL; use the workspace link. */ }
  try {
    context = await request(endpoint);
    $("end-test-button").hidden = !context.testMode;
    $("vault-path").value = context.vault;
    $("git-username").value = context.username;
    $("save-mode").textContent = context.git ? "Git 同步" : "本地目录";
    $("token-state").textContent = context.tokenConfigured ? "已设置" : "未设置";
    $("git-token").placeholder = context.tokenConfigured ? "留空保留，填写替换" : "公开仓库可留空";
    $("clear-token-label").hidden = !context.tokenConfigured;
    updateSource();
    $("settings-form").hidden = $("save-settings").disabled = false;
    $("account-security").hidden = false;
    renderRecoverySettings();
    if (context.problem) {
      for (const tab of tabs) tab.hidden = tabKey(tab) !== "system";
      $("system-version").hidden = true;
      $("settings-return").hidden = true;
      alertAt("settings-notice", context.problem);
    }
    showTab(selectedTab());
  } catch (error) { alertAt("settings-notice", error.message); }
  finally { $("settings-loading").hidden = true; }
}
initialize();

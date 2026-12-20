const endpoint = "/admin/api/site-media";
const byID = id => document.getElementById(id);
export const isSiteImage = value => /^\/site-media\/[a-f0-9]{64}\.(png|jpg|gif|avif|webp)$/.test(value);

// Opening the picker is explicit. No vault file is listed or uploaded here.
export function openSiteMedia(target) {
  const dialog = byID("site-media");
  if (dialog.open) return;
  const grid = byID("media-grid"), status = byID("media-status"), file = byID("media-file");
  const upload = byID("media-upload"), selected = byID("media-selected");
  const control = new AbortController();
  const finish = () => { control.abort(); grid.replaceChildren(); file.value = ""; };
  dialog.onclose = finish;
  selected.hidden = true;
  dialog.showModal();

  let current = [];
  function show(items) {
    current = items;
    grid.replaceChildren();
    status.textContent = items.length ? (target ? "选择图片填入字段，保存后使用。" : "选择图片查看并复制公开地址。") : "暂无站点图片。";
    for (const { url, size } of items) {
      if (!isSiteImage(url)) continue;
      const button = document.createElement("button");
      button.type = "button";
      const image = document.createElement("img");
      image.loading = "lazy"; image.src = url; image.alt = "";
      button.append(image, `${url.slice(12, 20)} · ${Math.ceil(size / 1024)} KiB`);
      button.onclick = () => {
        if (target) {
          if (target.isConnected && !target.matches(":disabled")) {
            target.value = url;
            target.dispatchEvent(new Event("input", { bubbles: true }));
          }
          dialog.close();
        } else {
          selected.hidden = false;
          selected.value = url;
          selected.focus(); selected.select();
        }
      };
      grid.append(button);
    }
  }

  async function load(body) {
    upload.disabled = file.disabled = true;
    status.textContent = body ? "上传中…" : "正在读取…";
    try {
      const res = await fetch(endpoint, { method: body ? "POST" : "GET", body, signal: control.signal, cache: "no-store" });
      const result = await res.json();
      if (control.signal.aborted) return;
      if (!res.ok) throw new Error(result.error || "无法访问站点图片");
      if (!body) show(result.items);
      else {
        file.value = "";
        if (!isSiteImage(result.url)) throw new Error("服务器未返回有效的图片地址");
        show([result, ...current.filter(item => item.url !== result.url)]);
        selected.hidden = false;
        selected.value = result.url;
        status.textContent = "已公开。可复制地址或选择下方图片。";
      }
    } catch (err) {
      if (!control.signal.aborted) status.textContent = err.message;
    } finally {
      if (!control.signal.aborted) upload.disabled = file.disabled = false;
    }
  }
  upload.onclick = () => {
    const image = file.files[0];
    if (!image) { status.textContent = "请先选择图片。"; return; }
    if (image.size > 20 * 1024 * 1024) { status.textContent = "单张图片不能超过 20 MiB。"; return; }
    if (!window.confirm("上传后图片立即公开，取消编辑或下线文章不会撤回此图片。确定上传？")) return;
    const form = new FormData(); form.append("file", image);
    return load(form);
  };
  return load();
}

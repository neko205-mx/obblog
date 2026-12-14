const SLUG_PATTERN = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;

export function slugify(value) {
  return String(value || "")
    .toLocaleLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 64)
    .replace(/-+$/, "");
}

export function validatePage({ title, slug }) {
  if (!title.trim()) return { field: "title", error: "请输入页面标题" };
  slug = slug.trim();
  if (slug.length > 64 || !SLUG_PATTERN.test(slug)) return { field: "slug", error: "短地址仅支持小写字母、数字和连字符，例如 about" };
  return null;
}

// Unique slug suggestion for a new page, so adding several pages in a row does
// not immediately produce a duplicate that fails validation.
export function uniqueSlug(base, taken) {
  const used = new Set(taken || []);
  let candidate = slugify(base) || "page";
  if (!used.has(candidate)) return candidate;
  for (let suffix = 2; ; suffix++) {
    const next = `${candidate}-${suffix}`;
    if (!used.has(next)) return next;
  }
}
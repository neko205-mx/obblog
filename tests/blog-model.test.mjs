import test from "node:test";
import assert from "node:assert/strict";
import { slugify, uniqueSlug, validatePage } from "../internal/web/static/blog-model.mjs";

test("slugify produces a safe standalone path segment", () => {
  assert.equal(slugify("About Me"), "about-me");
  assert.equal(slugify("  Hello, World!  "), "hello-world");
  assert.equal(slugify("中文标题"), "");
  assert.equal(slugify(""), "");
  assert.equal(slugify("---"), "");
  assert.ok(slugify("a".repeat(200)).length <= 64);
});

test("standalone page requires a title and URL-safe slug", () => {
  assert.equal(validatePage({ slug: "about-me", title: "关于我" }), null);
  assert.equal(validatePage({ slug: "about", title: " " }).field, "title");
  for (const slug of ["About Me", "../about", "关于我", "", "a".repeat(65)]) {
    assert.equal(validatePage({ slug, title: "关于我" }).field, "slug");
  }
});

test("uniqueSlug avoids collisions when adding pages in a row", () => {
  assert.equal(uniqueSlug("about", []), "about");
  assert.equal(uniqueSlug("about", ["about"]), "about-2");
  assert.equal(uniqueSlug("about", ["about", "about-2"]), "about-3");
  assert.equal(uniqueSlug("中文", []), "page");
  assert.equal(uniqueSlug("", ["page"]), "page-2");
});
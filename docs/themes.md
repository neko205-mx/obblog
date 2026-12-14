# 博客主题

将可信主题目录放入 `<数据目录>/themes/`，确保服务用户可读，在「外观」中预览并启用。主题只改变公开页面。主题失效时使用内置主题，不改正文。

```bash
mkdir -p data/themes
cp -R examples/themes/plain-journal data/themes/
```

容器部署时将整个主题目录复制到容器的 `/data/themes/`。可参考 [Plain Journal](../examples/themes/plain-journal/theme.json) 的独立页面模板和 [Paper Notes](../examples/themes/paper-notes/theme.json) 的归档页。

## 目录与接口

目录名是主题 ID：1–64 个小写字母、数字或连字符，首位不能为连字符，`default` 保留。根目录的 `theme.json` 示例：

```json
{
  "name": "My Journal",
  "version": "1.0.0",
  "apiVersion": 1,
  "pageTemplates": [
    {"id":"profile", "label":"个人简介", "title":"关于我", "slug":"about", "style":"profile.css"}
  ]
}
```

使用 Go `html/template`，共用片段放 `partials/`。三个必需入口及可选归档：

| 入口 | 主要数据 |
| --- | --- |
| `index.html` | `.Posts`：每项含 `Title`、`URL`、`Excerpt`、`PublishedAt`、`UpdatedAt`、`ShowUpdated` |
| `post.html` | `.Post`、`.Content`、`.Headings`；标签和分类条目含 `Name`、`URL` |
| `page.html` | `.Page`、`.Content`、`.Headings` |
| `archive.html`（可选） | `.Archive.Stats`、`.Tags`、`.Categories`、`.Years`、`.Matches`；未提供时使用内置归档 |

公共变量有 `.Site`（标题、描述、作者、页脚、导航和 `ArchiveURL`）与 `.ThemeAttr`。用 `{{.Content}}` 输出已渲染正文，`date` 和 `isoDate` 格式化日期。使用 `/theme.css` 获取站点配色，用 `{{asset "style.css"}}` 引用 `assets/` 下的 CSS、位图和字体。不要嵌入脚本或表单，外部主题禁用脚本和表单提交。

## 独立页面模板

`pageTemplates` 可省略，最多 16 个。每项需有唯一 `id`、`label` 及 `page-templates/<id>.html` 正文片段；`page.html` 仍负责完整页面。可选同名 `.md` 作为新建时的初稿（最多 32 KiB），`style` 指向 `assets/` 下的 CSS。`format` 默认 `markdown`，设为 `friend-links` 时可使用 `.FriendLinks` 和[友链卡片](publishing.md)。示例见[简介片段](../examples/themes/plain-journal/page-templates/profile.html)。

# 博客主题

管理员手动将主题目录放入 `<数据目录>/themes/`，确保服务用户可读，在「外观」中预览并启用。主题清单失效时使用内置主题，单个布局故障只回退受影响的页面。

```bash
mkdir -p data/themes
cp -R examples/themes/plain-journal data/themes/
```

容器部署时将整个主题目录复制到容器的 `/data/themes/`。可参考 [Plain Journal](../examples/themes/plain-journal/theme.json) 的独立页面模板和 [Paper Notes](../examples/themes/paper-notes/theme.json) 的归档页。

本文只说明当前可用的接口。阶段与 Sakura 验收清单见[主题开发框架计划](theme-framework-plan.md)，整合前的复核记录见[整合审计](theme-framework-review.md)。

## 主题设置

在「外观 → 博客主题」选择主题，点「主题设置」。内置 OB Journal 可以调整首页公告、摘要和目录。[Plain Journal](../examples/themes/plain-journal/settings.json) 用重复组管理首页推荐卡片，[Paper Notes](../examples/themes/paper-notes/settings.json) 用同一控件管理页脚社交链接。没有声明设置项的主题不显示该入口。

1. 编辑字段，用「添加一项」「上移」「下移」「删除」管理重复组。
2. 选择首页、归档、已有的文章或独立页，点「预览草稿」。预览只使用本次提交的草稿和已发布内容，修改字段后需要重新预览。
3. 点「保存设置」写入当前站点所选主题的配置。已启用主题的变更会在下次访问时生效，其他主题还需单独点「启用主题」。恢复默认须确认并保存，取消关闭可放弃草稿。

设置按站点和主题 ID 保存在发布目录的 `theme-<主题ID>.json`，切换主题不会清空。遇到版本冲突时先保留本地修改，再点「重新读取」。主题升级后，新增项使用默认值，删除项不再展示，类型或范围不匹配的旧值暂用默认值。后台会提示被忽略或替换的字段，包括重复组的子字段。查看和预览不改原文件；明确保存后，才按当前声明整体替换设置。若设置文件损坏或版本不支持，须修复文件，不会自动覆盖。所有字段都可能展示在公开页面，**不要填写密钥或私人资料**。

## 目录与接口

目录名是主题 ID：1–64 个小写字母、数字或连字符，首位不能为连字符，`default` 保留。根目录的 `theme.json` 示例：

```json
{
  "name": "My Journal",
  "version": "1.0.0",
  "apiVersion": 2,
  "settings": "settings.json",
  "widgetAreas": [
    {"id":"sidebar", "label":"侧栏"},
    {"id":"post.after", "label":"文章底部"}
  ],
  "pageTemplates": [
    {"id":"profile", "label":"个人简介", "title":"关于我", "slug":"about", "style":"profile.css"}
  ]
}
```

使用 Go `html/template`，共用片段放 `partials/`。三个必需入口和可选归档如下，专用视图见[模板回退规则](#视图和模板回退)。

| 入口 | 主要数据 |
| --- | --- |
| `index.html` | 当前页的 `.Posts` 和 `.Pagination` |
| `post.html` | `.Post`、`.Content`、`.Headings`、`.PreviousPost`、`.NextPost` |
| `page.html` | `.Page`、`.Content`、`.Headings` |
| `archive.html`（可选） | `.Posts`、`.Pagination`、`.Archive`（`Stats`、`Tags`、`Categories`、`Years`、`Matches`、`Filtered`）；未提供时使用内置归档 |

公共变量有 `.Site`（标题、描述、作者、页脚和 `ArchiveURL`）与 `.ThemeAttr`。用 `{{.Content}}` 输出已渲染正文，`date` 和 `isoDate` 格式化日期。使用 `/theme.css` 获取站点配色，用 `{{asset "style.css"}}` 引用 `assets/` 下的 CSS、位图和字体。使用下方的资源声明加载交互模块。

## 交互主题

管理员手动安装的主题与后台代码具有同等优先级和可信度。一个服务、一个域名即可运行，选择主题时可以直接预览交互，启用后自动加载声明的模块。更新模块后刷新页面即可。安装或更新主题相当于部署站点代码；只有后台登录用户才能使用管理功能，公开查询仍只返回已发布内容。

以 Paper Notes 为例，在仓库根目录执行：

```bash
mkdir -p data/themes
cp -R examples/themes/paper-notes data/themes/
go run .
```

在「外观 → 博客主题」选择 Paper Notes，点「预览首页」或「启用主题」。主题设置草稿也在独立的预览框中加载，不会替换当前生效主题。

### 资源声明

在 `theme.json` 根对象添加 `resources` 和可选的 `publicOptions`。示例假定相应文件和顶层 `fontSize` 设置已存在：

```json
{
  "name": "Interactive Journal",
  "version": "1.0.0",
  "apiVersion": 2,
  "settings": "settings.json",
  "publicOptions": ["fontSize"],
  "resources": [
    {"type":"style", "path":"reading.css", "views":["post","page"]},
    {"type":"media", "path":"audio/intro.ogg"},
    {"type":"module", "path":"reader.mjs"}
  ]
}
```

`path` 是 `assets/` 下的唯一普通文件，不能使用外部地址、符号链接或隐藏路径。省略 `views` 表示所有视图；提供时必须是非空、无重复的[视图名](#视图和模板回退)数组。`views` 控制加载和投影，不是文件访问权限。

- `style`：本地 `.css`，由服务端加入页面，脚本关闭时仍有效。
- `media`：`.mp3`、`.ogg`、`.wav`、`.m4a`、`.mp4`、`.webm`。用 `{{index .Media "audio/intro.ogg"}}` 或 `config.media["audio/intro.ogg"]` 获取公开地址，支持 Range 播放。仅声明的文件可经 `/theme-media/<主题ID>/<路径>` 读取。
- `module`：本地 ES 模块入口（`.mjs`）。与 CSS 复用 `/theme-assets/<主题ID>/<路径>`，可以相对导入同目录的 `.mjs` 文件。只需声明要自动挂载的入口，无需列出每个依赖。主题与后台都使用本站脚本策略。
- `publicOptions`：仅将列出的已校验顶层设置投影到 `config.options`；默认空对象。主题设置本身仍可用于 Go 模板。没有为当前视图声明模块时不加载浏览器客户端。

### 生命周期和局部导航

页面先输出普通 HTML、正文、链接和分页。每个完整文档用**一个** `data-ob-page` 容器包住换页时应替换的内容。播放器等常驻节点放在这个容器之外。无容器时模块仍可挂载，但框架不接管链接。

```js
export function mount({ root, signal, config, query, navigate }) {
  const button = root.querySelector("[data-recent]");
  if (!button) return;
  button.addEventListener("click", async () => {
    const { posts } = await query("/api/posts", { limit: 5 }, { signal });
    if (!signal.aborted) button.textContent = `最近 ${posts.length} 篇`;
  }, { signal });
  // 如有定时器或观察器，可同步返回一个清理函数。
}
```

- `window.OBTheme` 提供 `config`、`query`、`navigate`。配置递归冻结，含 `theme`、`revision`（清单中的主题版本）、`view`、`preview`、`options`、`media` 和 `modules`，每次换页更新。`query(path, params, {signal})` 只读[公开 API](publishing.md#公开查询与搜索)、公开菜单和[插件端点](plugins.md#公开接口)，参数单独编码，不带凭据，不跟随重定向。
- 多个模块入口并行导入，成功项按声明顺序挂载。单个入口导入或挂载失败不影响其余入口；相互依赖的功能应由同一个入口组织。
- 监听 `document` 的 `page:ready`（首次挂载）、`page:leave`（旧页离开）、`page:loaded`（新页挂载），`event.detail` 包含 `root` 和 `config`。每页传入独立 `AbortSignal`，离开时取消请求、解除监听并执行模块返回的清理函数。
- 局部换页时，浏览器复用顺序不变的公共样式，并行加载模块和目标页新增或重排的样式。等待期间旧页保持原样；样式就绪后才触发 `page:leave`，同步切换正文与样式，再挂载模块并定位滚动条。后续导航会取消未完成的换页；样式加载失败或超过 15 秒时回退到整页导航。
- `navigate(url)` 与普通站内链接使用相同的局部换页流程，替换容器并更新标题、样式、历史记录、`body` 的 `id` 和模板声明的类名。保留运行时新增的类、`html` 上的访客偏好和容器外的播放器。外链、下载、新窗口、修饰键点击、页内锚点以及标记 `data-ob-native` 的链接保留原生行为。缺失容器、主题版本或公开设置变化、请求失败时使用正常页面导航。交互预览不接管链接。
- [Paper Notes 示例模块](../examples/themes/paper-notes/assets/interaction.mjs)从下一页复用服务端文章卡片，搜索失败时保留归档入口。字号和配色只存于访客浏览器。在「主题设置 → 页脚 → 音频直链」填写可播放的 HTTPS 或站内音频地址，播放器由访客主动启动。整页刷新会重建播放器，局部换页不会。

## 视图和模板回退

模板根数据 `.View` 是请求的视图名，使用通用布局回退时仍保持原值。入口文件放在主题根目录，不放在 `partials/`。

| 公开地址 | `.View` | 模板选择顺序 |
| --- | --- | --- |
| `/`、`/posts/<ID>` | `index`、`post` | 分别使用 `index.html`、`post.html` |
| `/pages/<短地址>` | `page` | 优先使用该页选择的完整布局，否则由 `page.html` 包裹正文或片段 |
| `/archives` | `archive` | `archive.html` → 内置归档 |
| `/archives?category=技术` | `category` | `category.html` → `archive.html` → 内置归档 |
| `/archives?tag=Go` | `tag` | `tag.html` → `archive.html` → 内置归档 |
| `/archives?q=Go` | `search` | `search.html` → `archive.html` → 内置归档 |
| `/author` | `author` | `author.html` → `archive.html` → 内置归档；未填写公开作者时返回 404 |
| `/404`、不存在的公开页面、已下线的文章 | `404` | `404.html` → 内置 404，响应状态始终为 HTTP 404 |

归档条件按非空 `q`、`category`、`tag` 的顺序选择专用模板，筛选条件仍取交集。搜索视图使用[文章列表筛选](publishing.md#列表参数)，不是全文搜索接口。作者页使用 `.Site.Author` 与当前单作者站点的公开文章，不读取管理账户。上述列表视图都可读取 `.Archive`、`.Posts` 和 `.Pagination`。未知 API、管理路径及资源错误不作为主题页面处理。

「外观 → 更多预览」可选择已有独立页、筛选结果、作者和 404，或输入如 `/archives?tag=Go&page=2` 的站内路径。预览不启用主题，不转发到其他服务。缺少可选入口按表回退；预览遇到模板错误时显示原因。公开访问时，专用归档布局出错先试主题归档，功能页布局出错先试普通页面，仍不可用才回退内置布局。404 出错仍返回 HTTP 404。

公开 JSON 查询只读取主题清单中的声明；HTML 入口的语法或渲染错误不会改变 API 字段。普通阅读只加载当前入口、相应功能页和共享片段，按内容变化更新内存中的解析结果。各入口之间不共享定义，复用的 `define` 请放入 `partials/*.html`；其他文件不计入片段，也不再限制片段数量。共享片段中的语法错误可能影响多个布局。

## 导航菜单

主题在 `theme.json` 中声明最多 32 个位置，例如：

```json
{
  "name": "Journal",
  "version": "1.0.0",
  "apiVersion": 2,
  "menus": [
    {"id": "primary", "label": "顶部导航"},
    {"id": "footer", "label": "页脚导航"}
  ]
}
```

位置 ID 在主题内唯一，格式为 `^[a-z][a-z0-9-]{0,31}$`。`.Menus` 按位置 ID 提供有序的 `Title`、`URL`、`Children` 树。含连字符的位置用 `{{index .Menus "side-nav"}}`。未绑定的 `primary` 自动列出独立页，其他未绑定位置为空。`.PrimaryBound` 用于区分未绑定和显式绑定空菜单，避免站长清空导航后重新插入默认链接。

```go-html-template
{{define "links"}}<ul>
  {{range .}}<li><a href="{{.URL}}">{{.Title}}</a>
    {{with .Children}}{{template "links" .}}{{end}}
  </li>{{end}}
</ul>{{end}}
<nav>{{template "links" .Menus.primary}}</nav>
```

后台操作和公开查询见[导航菜单管理](publishing.md#导航菜单管理)。站点菜单与位置绑定分开保存。主导航统一使用 `.Menus.primary`，主题需声明 `primary` 位置，无需自行拼接独立页。

## 小工具与渲染插槽

主题声明区域，站点保存组件。区域 ID 决定哪个主题能复用同一份组合：Plain Journal 的侧栏和 Paper Notes 的文章底部都声明 `sidebar`、`post.after`，切换主题不会清空组件，只是按各自模板换一种布局。自定义区域使用小写字母、数字、点或连字符，例如 `home.after`；不同主题只有声明相同 ID 时才共享这份组合。

```json
{
  "name": "Journal",
  "version": "1.0.0",
  "apiVersion": 2,
  "widgetAreas": [
    {"id":"sidebar", "label":"侧栏", "description":"显示在文章列表右侧"},
    {"id":"post.after", "label":"文章底部"},
    {"id":"body.end", "label":"页面末尾"}
  ]
}
```

内置区域 ID 包括 `head`、`post.before`、`post.after`、`sidebar`、`footer`、`body.end`，也可以声明其他 ID。区域不会自动插入页面，是否输出由模板决定。模板首次读取某个区域时才构造组件。未执行的条件分支不触发查询或插件。主题在模板中调用 `.Slot`：

| 区域 | 主题常用调用位置 | 说明 |
| --- | --- | --- |
| `head` | `<head>` 内 | 适合无可见布局的组件；不要放块级正文 |
| `post.before` | 文章标题或正文之前 | 文章上下文仍由主题自己传入 |
| `post.after` | 正文之后、相邻文章之前 | 文章底部组件 |
| `sidebar` | 列表或正文旁 | 多列布局中的侧栏 |
| `footer` | 页脚 | 站点级链接与简介 |
| `body.end` | `</body>` 前 | 页面末尾区域 |

区域值只包含组件数据；`.Site`、`.View`、`.Options` 和当前文章等模板根数据仍在调用处可用。同一区域内按后台保存顺序输出，不同区域的先后由模板调用顺序决定。

```go-html-template
{{define "widget-list"}}{{range .}}
  <section class="widget widget-{{.Type}}">
    {{with .Title}}<h2>{{.}}</h2>{{end}}
    {{if eq .Type "author"}}{{with .Author}}
      {{with .AvatarURL}}<img src="{{.}}" alt="">{{end}}
      <strong>{{.Name}}</strong>
      {{with .Bio}}<div class="widget-bio">{{.}}</div>{{end}}
    {{end}}{{end}}
    {{if eq .Type "recent-posts"}}<ul>{{range .Posts}}<li><a href="{{.URL}}">{{.Title}}</a></li>{{end}}</ul>{{end}}
    {{if eq .Type "tag-cloud"}}<ul>{{range .Tags}}<li><a href="{{.URL}}">{{.Name}}</a> <small>{{.Count}}</small></li>{{end}}</ul>{{end}}
    {{if eq .Type "categories"}}<ul>{{range .Categories}}<li><a href="{{.URL}}">{{.Name}}</a></li>{{end}}</ul>{{end}}
  </section>
{{end}}{{end}}

<aside>{{template "widget-list" (.Slot "sidebar")}}</aside>
{{template "widget-list" (.Slot "post.after")}}
```

模板统一用 `.Slot "区域 ID"`，支持动态区域名、点号和连字符。未声明或为空的区域不输出组件。片段、外层模板和回退布局共享本次请求的站点组合和区域结果，重复读取不再次执行查询或调用插件，空结果和失败也会复用。

组件数据都是结构化值，模板自行决定标记和样式：

| 类型 | 字段 |
| --- | --- |
| 作者简介 | `Author.Name`、`Author.Bio`、`Author.AvatarURL`、`Author.URL` |
| 最近文章 | `Posts`（文章条目字段同列表）、`ShowDate` |
| 标签云 | `Tags`（`Name`、`URL`、`Count`）、`ShowCount` |
| 分类列表 | `Categories`（`Name`、`URL`、`Count`）、`ShowCount` |
| 插件卡片 | `Cards`（`Title`、`URL`、`Image`、`Meta`，来自 `cards.list` 能力）；见[插件依赖与插件组件](#插件依赖与插件组件) |

标题、名称、链接和文章条目由 `html/template` 转义。`Author.Bio` 由受支持的 Markdown 渲染为安全 HTML，模板可用 `{{.Bio}}` 输出；原始 HTML 节点不会进入结果。不要把组件字段拼成 HTML 字符串，也不要对用户输入使用 `template.HTML`。

- 最近文章和模板共用公开快照及查询缓存。小工具另有每页 8 次未命中查询、100 行结果和 50,000 篇扫描的额度，不占用正文的 32 次、500 行、200,000 篇额度。两者合计最多 40 次、600 行、250,000 篇，以上只计算模板和组件的列表查询，不含页面自身的主列表及归档统计。超额时隐藏相应小工具。
- 标签云和分类列表只统计已上线文章，按文章数排序。
- 图片只接受站点图片或 HTTPS 地址，不接受主题包内路径，因为组件属于站点、会被其他主题复用。
- 单个组件读取或查询失败时只隐藏该组件，正文和其他区域继续渲染。小工具配置文件损坏时后台明确报错，公开页仍保留正文；修复前不会重置或覆盖文件。
- 在后台「小工具」页添加、排序、删除组件，填写标题和参数，最后整体保存。每个主题最多声明 16 个区域，每区最多 8 个组件，后台保存时全站合计最多 32 个组件，其他主题保留的组件也计入。最近文章填 1–20 的整数，标签和分类数量填 1–50 的整数。组合按站点保存在发布目录的 `widgets.json`。

**编辑与回退**

- 读取、保存、切换主题期间暂时锁定组件编辑。保存前校验完整可见组合；校验、冲突或写盘失败不会提交本次修改。保存冲突（409）或重新读取失败时保留草稿，先复制所需修改再重新读取。网络中断时应先核对服务器上的结果。
- 整站主题无法加载时，公开页使用内置主题。「小工具」显示已配置主题、实际生效主题和失败原因，默认编辑实际生效主题的区域。修复文件后重新读取即可。
- 只有某一页面回退时，保留当前主题的导航和区域范围，内置布局只读取两者共用的区域。例如未声明 `footer` 的主题不会在归档或 404 中显示其他主题的页脚组件。

### 小工具后台接口

`GET /admin/api/widgets` 要求登录。返回 `active`（已配置）、`effective`（实际生效）、`fallbackReason`（有回退错误时）、`theme`（编辑目标）、`revision`、`areas`、`widgets`、`catalog` 和 `limits`。`usage.visible`、`usage.other`、`usage.total` 分别为当前可见区域、其他区域和全站的组件数。目录级提示见 `warnings`；按组件 ID 查看 `unavailable`（不可用原因）和 `runtimeErrors`（本进程最近的公开调用错误）。服务端预览跳过插件，不产生新的调用诊断。

用 `PUT /admin/api/widgets` 提交 JSON（最多 1 MiB），例如：

```json
{"theme":"default","revision":"读取时的修订号","widgets":{"footer":[{"id":"bio","type":"author","title":"关于我","settings":{"name":"站长"}}],"post.after":[]}}
```

- 未提交的区域保留，显式 `[]` 清空该区域；只在保存时移除空组合，不删除其他主题的非空组合。单区最多 8 个；后台按全站 32 个限制编辑，存储结构上限为 32 个区域、64 个组件。成功返回新修订和组合。
- 默认编辑实际生效主题，正文里的 `theme` 只作一致性检查。预配置另一主题时，**读取和提交都要显式加 `?theme=主题ID`**。同名区域属于站点，保存后其他使用该区域的主题也会立即看到修改。
- 站点组合、已配置主题、生效主题或目标区域声明变化时返回 409。非法输入返回 400，存储损坏或写盘失败返回 500。已有的失效插件组件可原样保留、改标题、在区内排序或移除；不能借此新增未安装的类型或写入不符声明的新参数。

## 插件依赖与插件组件

主题可以在 `theme.json` 根对象声明 `pluginDependencies`，只声明依赖，不能安装插件或执行主题目录内的二进制文件。独立插件、授权和协议见[独立插件](plugins.md)。

```json
{
  "name": "Journal",
  "version": "1.0.0",
  "apiVersion": 2,
  "pluginDependencies": [
    {"id": "local-playlist", "capability": "playlist.read", "version": 1, "required": false}
  ]
}
```

每项包含插件 `id`、能力 `capability`、最低能力版本 `version` 和必填布尔值 `required`，最多 16 项。启用主题时，缺少必需插件（未安装、清单无效、未授权、已停用或能力版本不足）会拒绝启用并说明原因；`required: false` 的依赖缺失不影响启用。扫描、模板校验、服务端预览和启用前的依赖检查本身不调用插件。主题切换提交后，已启用且订阅相应事件的插件可被异步调用。

已安装插件的 `cards.list` 能力会作为小工具类型 `plugin:<插件ID>:<能力ID>` 出现在后台「小工具」目录中。主题模板读取小工具时使用 `.Cards` 列表，每项有 `Title`、`URL`、`Image`、`Meta`，均按纯文本转义：

```go-html-template
{{range .Cards}}<li>{{with .Image}}<img src="{{.}}" alt="" loading="lazy">{{end}}{{if .URL}}<a href="{{.}}">{{.Title}}</a>{{else}}<strong>{{.Title}}</strong>{{end}}{{with .Meta}}<small>{{.}}</small>{{end}}</li>{{end}}
```

插件未授权、已停用、崩溃、超时或返回无效数据时，小工具自动隐藏并保留正文和其他组件；服务端预览会跳过插件卡片。若公开页缺少卡片，请到「插件」核对授权、启用状态和最近错误；不要仅因预览缺少卡片而删除配置。两个示例主题都声明了 `local-playlist` 的可选依赖并使用 `.Cards`，见 [Plain Journal](../examples/themes/plain-journal/partials/chrome.html) 和 [Paper Notes](../examples/themes/paper-notes/partials/chrome.html)。

## 主题事件

服务端在成功提交后发送业务事件，模板渲染、主题扫描、样例校验、后台预览和普通读取都不发送事件。主题脚本不能直接订阅；独立插件在清单中声明事件订阅后由插件宿主异步接收，见[事件订阅与受控数据](plugins.md#事件订阅与受控数据)。

| 事件 | 资源 ID | 修订号 |
| --- | --- | --- |
| `theme.activated` | 主题 ID | 主题设置修订 |
| `theme.deactivated` | 主题 ID | 主题设置修订 |
| `theme.settings.updated` | 主题 ID | 新设置修订 |
| `post.published` | 公开文章 ID | 公开副本修订 |
| `post.updated` | 公开文章 ID | 公开副本修订 |
| `post.unpublished` | 公开文章 ID | 下线副本修订 |
| `page.published` | 独立页短地址 | 页面修订 |
| `page.updated` | 独立页短地址 | 页面修订 |
| `page.removed` | 独立页短地址 | 删除前修订 |

事件字段为 `id`、`type`、`resourceId`、`revision` 和 `occurredAt`。主题切换成功提交后，先发送旧主题的 `theme.deactivated`，再发送新主题的 `theme.activated`。校验或存储失败、重复启用同一主题均不发送切换事件。独立页修改短地址时只发送一次 `page.updated`，`resourceId` 为新短地址，`previousId` 为原短地址。

文章事件按发布副本的修订变化判断。Typecho 导入成功提交后每篇新文发送一次 `post.published`。更换同文案链接指向的公开文章或片段会产生 `post.updated`；只改私有属性、注释、路径但不改公开结果，或目标文章自行上下线，不向引用它的文章发送更新通知。不要把插件收到的事件次数当作站点文章总数；需要核对现状时使用[公开查询](publishing.md#公开查询与搜索)。

## 文章查询与分页

文章条目提供 `ID`、`Title`、`URL`、`Excerpt`、`DateShort`、`PublishedAt`、`UpdatedAt`、`ShowUpdated`、`Words`、`Tags`、`Categories`。分类和标签条目有 `Name`、`URL`。不要把 `ID` 当作笔记路径。相邻文章按全站发布时间排列，不受访问列表时的筛选影响，保留手写摘要，不自动生成摘要。

首页和归档用 `.Posts` 遍历当前页，用 `.Pagination.Total` 显示符合条件的总篇数。`.Archive.Years` 只对当页结果分组，`.Archive.Stats` 则是全站统计。用普通链接翻页，无需 JavaScript：

```go-html-template
{{with .Pagination}}
  {{if or .PrevURL .NextURL}}
    <nav aria-label="文章分页">
      {{with .PrevURL}}<a rel="prev" href="{{.}}">上一页</a>{{end}}
      <span>{{.Page}} / {{.TotalPages}}（每页 {{.Limit}} 篇）</span>
      {{with .NextURL}}<a rel="next" href="{{.}}">下一页</a>{{end}}
    </nav>
  {{end}}
{{end}}
```

在外部主题的入口、公共片段和独立页面片段中可以主动查询已上线文章。例如在栏目中显示最近更新的三篇技术文章：

```go-html-template
{{$list := queryPosts (dict "category" "技术" "orderBy" "updated" "limit" 3)}}
{{range $list.Items}}
  <a href="{{.URL}}">{{.Title}}</a>
{{else}}
  <p>暂无文章</p>
{{end}}
```

`queryPosts` 使用与[公开列表](publishing.md#列表参数)相同的参数，`dict` 接受成对的键和值。结果除 `.Items` 外还有 `.Page`、`.Limit`、`.Total`、`.TotalPages`、`.PrevURL` 和 `.NextURL`，查询产生的翻页链接指向带筛选的首页。渲染归档本身的导航请使用根数据的 `.Pagination`。

| 调用 | 返回值 |
| --- | --- |
| `recentPosts 5` | 最新发布的五篇文章，直接用 `range` 遍历 |
| `randomPosts 3` | 不重复的随机文章；同一请求中相同查询保持结果一致 |
| `relatedPosts .Post.ID 3` | 与当前文章有共同标签或分类的其他文章，按发布时间倒序，见 [Paper Notes 示例](../examples/themes/paper-notes/post.html) |

数量可以是 1–100 的整数字面量或值为整数的数字设置（如 `recentPosts .Options.count`）。每次渲染最多执行 32 次未命中的模板查询，累计返回最多 500 条、扫描最多 200,000 篇。相同查询直接复用本次请求的结果，包括空列表，不再重复计入三项上限。片段和外层模板共用预算，超限会在预览中报错，公开页按主题失败规则回退。

文章页可用 `{{with .PreviousPost}}<a href="{{.URL}}">{{.Title}}</a>{{end}}` 输出更早一篇，`.NextPost` 对应更晚一篇。没有相邻文章时 `with` 块不输出内容。

## 内容字段

在 `theme.json` 根对象中声明可选的 `postFields` 和 `pageFields`。每个数组最多 128 项，沿用下方设置字段的 `id`、`label`、`type`、`default` 与校验规则，但不支持 `repeater`。`image` 内容字段只接受空值、无凭据 HTTPS 图片或站点图片；主题包自带图片用 `asset` 或主题设置。`postFields` 不能占用 `cover`、`summary`、`sticky`、`format`。

```json
{
  "name": "Travel",
  "version": "1.0.0",
  "apiVersion": 2,
  "postFields": [{"id":"series", "label":"系列名称", "type":"text", "default":""}],
  "pageFields": [
    {"id":"subtitle", "label":"副标题", "type":"text", "default":""},
    {"id":"banner", "label":"页面横幅", "type":"image", "default":""}
  ]
}
```

文章值来自 [publicFields](publishing.md#公开字段与封面)，只返回声明且类型相符的值；缺失或不符合主题约束时使用默认值。声明不会授权读取其他 YAML 属性或知识库文件。独立页字段在后台生成控件，按页面与主题 ID 保存，其他主题即便声明同名字段也不会读到它们。示例见 [Plain Journal 的页面片段](../examples/themes/plain-journal/page-templates/profile.html)。

```go-html-template
{{with .Post}}
  {{if .Sticky}}<small>置顶</small>{{end}}
  {{with .Fields.series}}<span>{{.}}</span>{{end}}
  {{with .CoverURL}}<img src="{{.}}" alt="">{{end}}
{{end}}
{{with .Page}}{{with .Fields.subtitle}}<p>{{.}}</p>{{end}}{{end}}
```

文章列表、相邻文章和查询结果同样提供 `CoverURL`、`Format`、`Sticky`、`Fields` 和手写摘要 `Excerpt`。没有封面时 `CoverURL` 为空，[Paper Notes](../examples/themes/paper-notes/index.html) 演示了用 `or .CoverURL $.Options.defaultCover` 选择默认图。默认图仅影响显示，不改变 `hasCover` 查询结果。

## 声明主题设置

`apiVersion` 必须是 `2`。`settings` 可省略，填写时指向主题目录下的相对 `.json` 文件。主题清单、设置声明和 HTML 模板按单文件限制为 1 MiB。文件和路径不能含符号链接。声明须为 UTF-8 JSON，不接受重复键、未知字段或 `null`。

例如把以下内容保存为 `settings.json`，即可在后台生成一个带开关和可排序卡片的分组。

```json
{
  "groups": [
    {
      "id": "home",
      "title": "首页",
      "fields": [
        {"id": "showCards", "label": "显示推荐", "type": "boolean", "default": true},
        {
          "id": "cards", "label": "推荐卡片", "type": "repeater", "maxItems": 6,
          "default": [{"title": "文章归档", "link": "/archives"}],
          "fields": [
            {"id": "title", "label": "标题", "type": "text", "default": ""},
            {"id": "link", "label": "链接", "type": "url", "default": "/"},
            {"id": "image", "label": "图片", "type": "image", "default": ""}
          ]
        }
      ]
    }
  ]
}
```

在入口模板、公共片段和独立页面片段中按字段 ID 读取 `.Options`。分组只影响后台排版。`range` 和 `with` 内可用 `$.Options` 访问传给该模板的根数据。

```go-html-template
{{if .Options.showCards}}
  {{range .Options.cards}}
    <a href="{{.link}}">{{with .image}}<img src="{{.}}" alt="">{{end}}{{.title}}</a>
  {{end}}
{{end}}
```

每组至少一个字段，分组及设置字段数量不另设限。组和字段 ID 需匹配 `^[a-z][A-Za-z0-9_]{0,63}$`，不能使用 `constructor`、`prototype` 等对象保留名。组 ID 不重复，顶层字段 ID 跨组唯一，重复组子字段 ID 在该组内唯一。每个字段必填 `id`、`label`、`type`、`default`，可附 `description`（最多 1000 字节）。组标题和字段、选项标签不能为空，最多 120 字节。

| `type` | 值与限制 |
| --- | --- |
| `text` / `textarea` | 字符串，分别最多 1024 字节、16 KiB |
| `boolean` | `true` 或 `false` |
| `number` | 有限数字，可用 `min`、`max` 限制范围，包含端点。数量字段可声明 `integer: true` 只接受整数，默认允许小数 |
| `select` | 字符串，必须匹配 `choices` 中一个选项。每项含唯一字符串 `value`（最多 256 字节）和 `label`，至少一项 |
| `color` | 六位十六进制颜色，如 `#406c50` |
| `url` | 空字符串、无凭据的 HTTPS 地址或以单个 `/` 开头的站内路径，最多 2048 字节 |
| `image` | 空字符串、[站点图片](publishing.md#站点图片)、无凭据的 HTTPS 地址或 `assets/` 内已有位图的相对路径。填 `photos/cover.webp` 时，模板收到 `/theme-assets/<主题ID>/photos/cover.webp`。不能直接引用知识库路径 |
| `repeater` | 对象数组，`maxItems` 由主题指定为正整数，`fields` 至少声明一个子字段。不能嵌套重复组 |

## 后台接口

以下接口需要登录。`GET /admin/api/themes` 的 `themes[].hasSettings` 标识是否有设置项，`warning` 提示布局检查发现的问题。

- `GET /admin/api/site-media` 返回当前站点的 `items`，每项有 `url` 和 `size`（字节）。`POST` 同地址提交单张 `multipart/form-data` 图片，字段为 `file`。成功返回 201 和 `{url, size}`。`GET /site-media/{blob}` 为公开图片地址，不需要登录。
- `GET /admin/api/pages` 包含通用 `pageFields`、`fieldTheme` 主题 ID，以及 `templates` 中各模板的 `layout`、`fields` 和初稿。独立页详情含 `fields` 和 `fieldTheme`。创建、编辑或预览时按当前声明同时提交这两项，更新仍需要 `revision`。不传两项则保留已保存值。类型错误返回 400，主题 ID 过期返回 409。
- `GET /admin/api/themes/{id}/settings` 返回 `id`、`groups`、`values`、`revision` 和旧值与声明不一致时的 `warnings`。无设置项返回 404。
- `PUT /admin/api/themes/{id}/settings` 用 `application/json` 提交 `{ "revision": "读取时返回的修订号", "values": { "showCards": false, "cards": [] } }`，成功后返回新的完整设置和修订号。`values` 是整份替换，省略的字段使用声明默认值，显式空字符串、空数组和 `false` 按字段类型保留。请求体最多 512 KiB，补全后的值最多 256 KiB。
- `POST /admin/theme-preview/{id}?path=/` 使用同一请求体，只返回预览 HTML。`GET` 同地址预览已保存的设置。`path` 可选 `/`、`/archives`、`/author`、`/posts/<ID>`、`/pages/<短地址>` 或 `/404`。首页、作者页和归档可带筛选及分页参数，例如 `path=%2Farchives%3Ftag%3DGo%26page%3D2`。草稿只在本次 POST 中有效，普通翻页链接不携带草稿。预览在独立页面或编辑器内的预览框中显示。
- 保存和草稿预览都严格校验输入，未知字段仍会被拒绝。启用和保存前检查全部布局，草稿只预览所选视图。修订号过期返回 409，需重新读取后再编辑。

## 独立页面模板

`pageTemplates` 可省略，不单独限制模板个数。每项需要唯一 `id`、`label` 和 `page-templates/<id>.html`，可附同名 `.md` 初稿（最多 32 KiB）。`format` 默认 `markdown`，设为 `friend-links` 时可使用 `.FriendLinks` 和[友链卡片](publishing.md#独立页面)。

| 声明 | 行为 |
| --- | --- |
| `layout: "fragment"`（默认） | HTML 只渲染正文，结果交给 `page.html` 的 `.Content`。见 [Plain Journal 简介](../examples/themes/plain-journal/page-templates/profile.html) |
| `layout: "full"` | HTML 输出完整文档，不再套用 `page.html`。使用 `.Content` 输出安全渲染后的 Markdown，用 `{{.PageStyles}}` 在 `<head>` 引用本页样式 |
| `style` | 仅使用 `assets/` 内存在的 CSS，片段模式自动引入；不影响其他页面 |
| `fields` | 只对选用该模板的页面增加[内容字段](#内容字段)，通过 `.Page.Fields` 读取；和通用 `pageFields` 合计最多 128 项，ID 不得重复 |
| `postsPerPage` | 1–100，省略或 0 表示不加载文章列表。启用后 `.Posts` 为按发布时间倒序排列的当前页文章，忽略置顶，`.Pagination` 链接使用该独立页自身的短地址。只接受 `?page=N`，计入模板查询预算 |

[Paper Notes 清单](../examples/themes/paper-notes/theme.json)和[时光轴模板](../examples/themes/paper-notes/page-templates/timeline.html)展示了完整布局、初稿、字数开关和局部 CSS 的组合。用 `{{month .PublishedAt}}` 按北京时间得到 `YYYY-MM`，在遍历 `.Posts` 时检测月份变化。模板可以使用其他文章查询函数，不需要注册新的路由。

`POST /admin/api/pages/preview` 在使用主题模板时返回 `previewHTML`，其中片段也会套用正式的页面布局，不需要再单独添加标题。独立页编辑器把它放在独立的预览框内，避免页面样式影响编辑器。模板失效时正文仍可编辑；恢复模板后可继续使用原来的字段值。

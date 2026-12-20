# 独立插件与业务扩展

插件是站长手动安装到数据目录的独立业务扩展。主题只能声明插件依赖，不能在扫描、预览或启用时安装插件，也不会执行主题包内的二进制文件。本文说明当前可用的插件格式、安装与操作、协议、限额和降级行为。

管理员手动安装的插件与后台应用代码具有同等优先级和可信度。单实例、单域名即可使用，不为插件增加独立部署或逐版本审批。访客输入和插件返回的数据仍按不可信数据处理：公开查询只返回已发布内容，插件输出经过校验后才进入模板或 JSON。只有后台登录用户才能授权、配置或停用插件。

## 目录与清单

插件放在 `<数据目录>/plugins/<插件ID>/`，目录名就是插件 ID：以小写字母开头，只含小写字母、数字和连字符，最多 32 个字符（`^[a-z][a-z0-9-]{0,31}$`）。插件目录不超过 32 个。目录根部需要 `plugin.json` 和一个可执行文件：

```text
data/plugins/local-playlist/
├── plugin.json
└── local-playlist
```

`plugin.json` 是 UTF-8 JSON（最多 256 KiB），不接受重复键、未知字段或 `null`。清单示例：

```json
{
  "name": "本地歌单",
  "version": "1.0.0",
  "apiVersion": 1,
  "description": "只读歌单卡片与发布统计",
  "exec": "local-playlist",
  "timeoutMs": 2000,
  "config": [
    {"id": "source", "label": "数据地址", "type": "text", "default": ""}
  ],
  "secrets": [
    {"id": "token", "label": "访问令牌", "description": "可选"}
  ],
  "capabilities": [
    {
      "id": "playlist.read", "kind": "cards.list", "version": 1, "label": "歌单卡片",
      "input": [
        {"id": "limit", "label": "显示数量", "type": "number", "integer": true, "min": 1, "max": 20, "default": 5}
      ]
    },
    {"id": "stats.read", "kind": "json.read", "version": 1, "label": "发布统计"},
    {"id": "stats.record", "kind": "event.handler", "version": 1, "label": "记录事件"}
  ],
  "events": [
    {"type": "post.published", "capability": "stats.record"}
  ],
  "api": [
    {"id": "playlist", "capability": "playlist.read"},
    {"id": "stats", "capability": "stats.read"}
  ]
}
```

| 字段 | 说明 |
| --- | --- |
| `apiVersion` | 插件接口版本，当前只接受 `1` |
| `name`、`version`、`description` | 名称和版本必填；描述最多 1000 字节 |
| `exec` | 插件目录内可执行普通文件的相对路径，不能是符号链接、隐藏路径或目录外路径，且必须可执行 |
| `timeoutMs` | 单次调用超时，100–5000 毫秒，省略为 2000 |
| `config` | 站点级配置字段，沿用[主题设置字段](themes.md#声明主题设置)的类型、默认值和校验规则，不支持重复组 |
| `secrets` | 最多 16 个密钥声明，每个含唯一 `id`、`label`，可选 `description`；值只保存在服务端并传给插件进程 |
| `capabilities` | 1–32 个能力；`id` 唯一，可含一个点号（如 `playlist.read`）；支持的类型和版本见下表 |
| `events` | 最多 16 个提交事件订阅，事件类型见[主题事件](themes.md#主题事件)；必须绑定 `event.handler` 能力，同一事件类型只声明一次 |
| `api` | 最多 16 个公开接口端点；`id` 与插件 ID 使用相同的命名规则，只能绑定 `cards.list` 或 `json.read` 能力，且每个能力最多暴露一个端点 |

能力类型由宿主内置定义输入、输出和校验规则：

| `kind` | `version` | 输入 | 输出与用途 |
| --- | --- | --- | --- |
| `cards.list` | `1` | 能力声明的 `input` 字段，作为小工具设置或公开接口查询参数 | 返回 `{"items":[{"title":"示例","url":"/archives","image":"","meta":"说明"}]}`，作为只读卡片显示；最多 50 条，`title` 必填且最多 200 字节，`meta` 最多 500 字节，`url` 为无凭据 HTTPS 地址或以 `/` 开头的站内路径，`image` 为无凭据 HTTPS 地址或站点图片；未知字段、`null`、重复键和超长内容都会拒绝 |
| `json.read` | `1` | 同上 | 返回合法 JSON 对象，最多 64 KiB；不接受 `null`、重复键或非对象顶层值 |
| `event.handler` | `1` | 声明时不能有输入字段；调用时只传入 `{"event":{...}}` | 返回 JSON 对象；结果大小不超过 64 KiB，内容不展示给访客 |

清单在扫描时只读取文件和检查可执行权限，不会启动插件。清单无效或可执行文件缺失、无执行权限时，该插件仍会出现在后台并显示具体错误，但不能启用，也不会出现在小工具类型或公开接口中。宿主依据清单内容、可执行文件路径、大小和修改时间决定是否在下次调用时更换进程。若替换文件时保留了大小和时间戳，建议先停用并保存，替换完成后再启用。

## 安装与配置

示例插件位于 [examples/plugins/local-playlist](../examples/plugins/local-playlist/plugin.json)。它从站长配置的 HTTP(S) 地址读取只读歌单或追番 JSON，并用事件订阅记录文章发布统计。

```bash
mkdir -p data/plugins/local-playlist
cp examples/plugins/local-playlist/plugin.json data/plugins/local-playlist/
go build -o data/plugins/local-playlist/local-playlist ./examples/plugins/local-playlist

# 另开终端，用本地 HTTP 服务提供示例数据
python3 -m http.server 8765 --directory examples/plugins/local-playlist
```

登录后台，进入「设置与工具 → 插件」，点「重新读取」：

1. 勾选「我信任这个插件并授权它访问站点配置与数据」。
2. 按需填写「数据地址」，示例为 `http://127.0.0.1:8765/playlist.example.json`；填写「访问令牌」后，示例插件以 `Authorization: Bearer <令牌>` 请求数据地址。
3. 勾选「启用插件」并点「保存插件设置」。也可以只授权不启用，或随时停用；停用会停止正在运行的进程，但保留配置、密钥、数据和授权状态。
4. 在后台「小工具」选择当前主题提供的区域，添加「歌单卡片」，填写显示数量并保存。打开实际使用该区域的公开页面查看卡片。也可请求 `GET /api/plugins/local-playlist/playlist?limit=2`，先确认数据源能返回内容。

若数据接口正常但页面没有卡片，依次检查：插件是否已授权并启用、当前主题是否输出相应区域和 `.Cards`、是否正在查看后台预览。「插件」页重新读取后可查看最近错误。保存时锁定当前插件的配置、开关与密钥，仍可编辑其他卡片；重新读取目录时锁定全部卡片。

插件设置按当前站点和插件 ID 隔离保存在发布目录。配置保存按修订号检查冲突；过期保存返回冲突并保留编辑草稿。密钥写入后不会在后台响应、草稿或公开页面中回显，只能重新填写或勾选「清除已保存的密钥」。插件配置、密钥、事件数据和名称都保存在数据目录中，备份整个数据目录即可带上插件状态；换主题、停用插件或删除插件目录都不会删除这些数据。

保存失败（例如磁盘只读或空间不足）会明确报错并保留上一次成功配置。`plugins.json` 或插件数据文件损坏、版本不支持时，后台显示明确错误且不会覆盖文件；公开页面仍可访问，引用该插件的组件会隐藏。

## 主题依赖与小工具

主题在 `theme.json` 根对象声明依赖，不需要、也不能随主题附带插件二进制：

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

`id` 是插件 ID，`capability` 是能力 ID，`version` 是要求的最低能力版本（当前为 1），`required` 必须明确写成 `true` 或 `false`，每个插件与能力组合同一声明中只出现一次，最多 16 项。启用主题时，宿主只读取已安装清单和站点授权状态来检查必需依赖；缺少必需插件、清单无效、未授权、已停用或能力版本不足时拒绝启用并说明具体原因。可选依赖缺失不影响启用。扫描、模板校验、服务端预览和启用前的依赖检查本身不调用插件。切换主题成功后，如果已启用的插件订阅了主题切换事件，异步处理器可按需启动该插件。

`cards.list` 能力会作为小工具类型出现在「小工具」页，类型 ID 为 `plugin:<插件ID>:<能力ID>`，可直接添加、排序、填写该能力的输入字段并随站点保存。不具备该能力或未安装的插件不会出现在目录中。已配置的组件仍保留，恢复插件后可以继续使用；确认不再需要时才删除并保存。插件停用、未授权、崩溃、超时或返回无效数据时，只有该组件隐藏，正文和其他组件继续渲染；插件恢复后重新启用或再次访问即可重新显示。服务端主题预览跳过插件卡片，不代表插件失效。预览中的主题脚本仍可请求公开 API；这些请求独立于服务端模板预览。

无参数卡片可省略 `input` 或写 `"input": []`，不能写 `null`。小工具目录统一返回 `fields: []`。表示数量的数字字段请设置 `integer: true`，小工具和公开接口均拒绝小数。插件停用时，目录中仍可能列出其能力，显示在列表里不代表可以运行。

卡片能力在小工具中提供 `.Cards` 列表，每项有 `Title`、`URL`、`Image`、`Meta`，全部按纯文本由 `html/template` 转义：

```go-html-template
{{if .Cards}}<ul>
  {{range .Cards}}<li>
    {{with .Image}}<img src="{{.}}" alt="" loading="lazy">{{end}}
    {{if .URL}}<a href="{{.}}">{{.Title}}</a>{{else}}<strong>{{.Title}}</strong>{{end}}
    {{with .Meta}}<small>{{.}}</small>{{end}}
  </li>{{end}}
</ul>{{end}}
```

[Plain Journal](../examples/themes/plain-journal/partials/chrome.html)和[Paper Notes](../examples/themes/paper-notes/partials/chrome.html)都声明了 `local-playlist` 的可选依赖，并用同一份小工具组合在不同布局中显示卡片。只有模板实际读取的插槽才会调用插件。重复读取同一区域复用结果；主布局、片段和回退共用每次渲染最多 8 次尝试、5 秒总时间预算。请求取消或额度用尽时不再发起后续卡片调用。

## 公开接口

插件可以把只读能力暴露在宿主命名空间下：`GET /api/plugins/<插件ID>/<端点ID>`。路由由宿主固定提供，插件只能声明端点 ID 和能力，不能注册任意路径，也不能覆盖 `api/`、`admin/`、静态资源或其他核心路由。

- 端点必须绑定 `cards.list` 或 `json.read` 能力；查询参数只接受该能力 `input` 中声明的字段，未知参数、重复参数、无法解析的数字或布尔值、超出范围的值返回 400。省略参数使用声明默认值。
- `cards.list` 返回 `{"items":[...]}`，字段与卡片输出相同；`json.read` 原样返回已校验的 JSON 对象。
- 插件未安装、清单无效或端点不存在返回 404。插件未授权、未启用、进程失败、超时或返回无效数据返回 503，响应为 JSON 错误，不暴露内部细节。停用插件时其接口不可用。
- 交互主题脚本可以用 `OBTheme.query` 读取 `/api/plugins/<插件ID>/<端点ID>`；参数经过统一编码，请求不带凭据、不跟随重定向。

示例插件声明了 `playlist`（`playlist.read`）和 `stats`（`stats.read`）两个端点：

```text
GET /api/plugins/local-playlist/playlist?limit=2
GET /api/plugins/local-playlist/stats
```

## 事件订阅与受控数据

服务端在成功提交后发送的[业务事件](themes.md#主题事件)由插件宿主异步投递。插件在清单的 `events` 中声明事件类型和事件处理能力；队列最多缓存 64 个事件，队列满时记录日志并丢弃，不会阻塞发布或保存请求。处理线程按投递时的清单和站点启用状态选择订阅者。处理器超时、崩溃或返回无效数据不影响原请求。

**事件是尽力通知，不是持久化日志。** 分发器只在进程内记住最近 8192 个已接受的事件 ID，入队前即登记。队列满、处理失败或服务重启，不会自动重试或补发。相同资源的不同提交可以有不同的事件 ID。示例插件的 `stats` 是已处理的发布、更新和下线事件次数，不能用来还原完整历史或当前文章总数；[文章事件覆盖范围](themes.md#主题事件)也会影响计数。

在后台「插件」点「重新读取」，或登录后通过 `GET /admin/api/plugins` 的 `events` 查看当前应用实例的累计计数：`dropped` 统计队列已满时丢弃的事件，`delivered` 和 `failed` 统计处理成功和失败的插件调用。同一事件可以有多个订阅者，也可以没有。这些计数不持久化。需要准确的文章数时使用 `GET /api/stats` 对账。

独立页改短地址时，`page.updated` 额外携带 `previousId`。例如 `{"event":{"type":"page.updated","resourceId":"about-us","previousId":"about","id":"...","revision":"...","occurredAt":"..."}}`。处理器可据此清理旧地址；无需推断发生了删除和新建。

文章事件的调用输入示例：

```json
{"event":{"id":"...","type":"post.published","resourceId":"...","revision":"...","occurredAt":"..."}}
```

插件进程通过与宿主之间的受控存储请求读写站点数据，数据按当前站点和插件 ID 隔离，不依赖工作目录中的相对文件：

| 插件发起的请求 | 参数 | 返回 |
| --- | --- | --- |
| `storage.get` | `{"key":"counts"}` | `{"found":true,"value":...}` 或 `{"found":false}` |
| `storage.set` | `{"key":"counts","value":...}` | `{}` |
| `storage.delete` | `{"key":"counts"}` | `{}` |

键以字母或数字开头，可含字母、数字、点、下划线和连字符，最多 64 字节。值可以是任意 JSON（不允许 `null`），单值最多 64 KiB，每个插件每站合计最多 256 KiB。读取或写入失败、数据损坏或超出限额时，宿主向插件返回明确错误；插件可把错误作为本次调用错误返回，公开页面或接口随即降级，后台「插件」页显示最近错误。评论、点赞、阅读计数等业务服务不属于主题包，可以按同一协议作为站点服务实现，并使用这里的受控存储、事件订阅和公开接口；具体评论与计数业务在后续项目中单独实现。M7 的示例插件用事件订阅和存储记录文章发布、更新、下线次数，验证换主题后数据与配置保留。

## 进程协议

宿主为每个启用的插件按需启动一个独立进程，以工作目录隔离站点插件目录，不继承宿主的凭据或配置环境变量，只提供最小 `PATH`、`HOME`、`TMPDIR`、`LANG` 和 `LC_ALL`。进程通过标准输入输出交换**每行一个 JSON 对象**的消息，当前协议版本为 `1`。

宿主发起的请求：

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":1}}
{"jsonrpc":"2.0","id":2,"method":"invoke","params":{"capability":"playlist.read","version":1,"input":{},"config":{},"secrets":{}}}
```

- `initialize` 在每次启动进程后调用一次，结果必须为 `{"protocol":1}`。
- `invoke` 按清单声明的能力调用，`input` 已按能力输入字段校验和补全默认值，`config` 为该站点的有效配置，`secrets` 只包含清单声明且已保存的密钥。成功响应为 `{"jsonrpc":"2.0","id":2,"result":{...}}`；失败响应为 `{"jsonrpc":"2.0","id":2,"error":{"code":"...","message":"..."}}`。`error` 表示本次调用失败但进程可继续使用。
- 插件处理调用时可以发起宿主请求：`{"jsonrpc":"2.0","id":"p1","method":"storage.get","params":{"key":"counts"}}`。宿主按相同 `id` 回复 `result` 或 `error`；目前只接受上表的三个存储方法，其他方法返回错误。
- 响应必须与请求编号对应，每行不超过 512 KiB；格式错误、编号错误或响应过大都会被视为协议错误并重启进程。宿主发给插件的请求行不超过 256 KiB。

示例实现见 [examples/plugins/local-playlist/main.go](../examples/plugins/local-playlist/main.go)，可直接作为新插件的协议参考。

## 运行时选型与限制

M7 在受限 Wasm 和独立进程之间只选择并维护**独立进程 + 标准输入输出 RPC**一种运行时：

| 方案 | 文件与网络 | 资源限制 | 故障隔离 | 依赖与结论 |
| --- | --- | --- | --- | --- |
| 受限 Wasm | 默认无法联网和访问文件，需要额外宿主 API 与运行库 | 可精细限制内存和指令数 | 与宿主同进程，需额外依赖实现 | 适合纯短时计算，但歌单/统计等需要联网、存储和事件，需要新增运行库和回传接口，当前不采用 |
| 独立进程 RPC（采用） | 进程以服务用户运行，可由插件自行联网；工作目录和宿主存储按站点与插件隔离 | 超时、CPU、内存、文件大小、句柄数、消息大小、并发和输出条数均有上限 | 进程崩溃、超时或协议错误只影响该插件，可重启恢复 | 仅用 Go 标准库实现，覆盖当前数据提供器、事件和公开接口需求 |

**限制说明**：独立进程不是操作系统级安全沙盒，插件以服务用户运行，仍可读取该用户可读的其他文件，也可以自行发起网络请求；因此只安装可信来源的插件。宿主不向插件传递原始知识库、管理凭据或主题配置，公开输出仍需通过本文的输出校验。

| 限额 | 当前值 |
| --- | --- |
| 插件数量 | 32 |
| 单次调用超时 | 清单 `timeoutMs`，100–5000 毫秒，默认 2000 |
| 单插件并发 | 每个插件进程同时只处理 1 个调用；并发请求在各自超时内排队 |
| 每页插件小工具调用 | 最多 8 次，共 5 秒，含回退及排队 |
| 事件队列 | 64 个，满时丢弃并记录日志 |
| 请求 / 响应行 | 256 KiB / 512 KiB |
| 地址空间（`RLIMIT_AS`，Linux） | 2 GiB |
| 累计 CPU 时间（`RLIMIT_CPU`，Linux） | 每进程 30 秒 |
| 插件直接写入文件（`RLIMIT_FSIZE`，Linux） | 16 MiB |
| 打开文件数（`RLIMIT_NOFILE`，Linux） | 128 |
| 能力输出 | 卡片最多 50 条、128 KiB；JSON 与事件结果最多 64 KiB |
| 插件配置 / 密钥 | 64 KiB / 最多 16 个、每个 4096 字节 |
| 插件数据 | 每站每插件 256 KiB，单值 64 KiB |

地址空间上限需覆盖 Go 运行时启动时预留的虚拟地址区间，因此设为 2 GiB；这不是常驻物理内存的测量值。输出、消息和存储限额分别约束对应数据的大小。超时会终止整个插件进程组并在下次调用时重启；崩溃、协议错误、超限响应和无效输出同样使本次调用失败，可选组件隐藏、公开接口返回 503，文章和后台仍可访问。Linux 上使用系统资源限制限制子进程；其他平台仍执行超时、并发、消息大小和输出校验。

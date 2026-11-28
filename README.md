# OB Vault

用 Go 写的 Obsidian 风格知识库 + 博客系统。

直接读取你的 Markdown 目录，不导入数据库，不需要 Node.js 或前端构建工具。所有页面资源都编译进一个二进制。

## 功能

- 后台：文件树、标签页阅读、大纲、Markdown 编辑、实时预览、关系图谱、搜索
- 博客：发布文章、归档页、标签分类、独立页面、可换主题
- Git 同步、Web 安装向导、密码登录、在线更新
- 数学公式（服务端转 MathML）、双链 `[[笔记]]`、附件预览

## 运行

需要 Go 1.25 或更新版本；用 Git 同步还需要系统已安装 Git。

```bash
go run .
```

打开 <http://127.0.0.1:8080/install>，设置管理员密码，然后选择知识库来源：

- 克隆 GitHub 仓库
- 连接服务器上已有的目录
- 新建空知识库

安装完成后从 <http://127.0.0.1:8080/admin/> 登录。`/` 是公开博客。

编译成单文件：

```bash
go build -o bin/obblog .
./bin/obblog
```

默认监听 `127.0.0.1:8080`，数据目录 `./data`，可用 `-addr`、`-data` 修改。

### Docker / VPS

项目自带 `compose.yaml`，用部署面板导入即可。镜像内含 Go 程序、Git 和 CA 证书，数据卷保存配置与笔记。详见 [安装说明](docs/installation.md)。

## 使用

登录后台后，左下角齿轮进入「设置与工具」，六个标签：

| 标签 | 作用 |
| --- | --- |
| 外观 | 博客主题色、深浅模式、切换主题 |
| 常规 | 编辑器、图谱等开关 |
| 博客 | 站点信息、独立页面（关于我、友链） |
| Git 管理 | 检查远端、拉取、推送 |
| 内容管理 | 文章列表、批量上下线、改发布时间、Typecho 导入 |
| 系统设置 | 知识库目录、GitHub Token、密码、版本更新 |

写笔记用文件树里的 `+` 新建，或打开笔记后点铅笔按钮。`Ctrl+S` 保存，`Ctrl+K` 搜索。

发布：内容管理里选笔记开启「发布到博客」，文章拿到固定地址 `/posts/<ID>`。下线不删笔记，重新上线地址不变。

## 文档

- [安装](docs/installation.md) · [测试模式](docs/test-mode.md)
- [发布与归档](docs/publishing.md) · [独立页面](docs/publishing.md) · [主题](docs/themes.md)
- [编辑](docs/editing.md) · [关系图谱](docs/graph-compatibility.md) · [数学公式](docs/math.md)
- [Git 与后台](docs/admin-git.md) · [更新机制](docs/updates.md)
- [从 Typecho 导入](docs/typecho-web-import.md)

## 目录结构

```text
main.go              启动与 HTTP 生命周期
internal/vault/      目录扫描、读写、链接解析
internal/markdown/   Markdown 渲染、双链、Front Matter
internal/math/       LaTeX → MathML
internal/graph/      关系索引
internal/gitsync/    Git 校验、拉取、提交推送
internal/publication/ 发布记录、文章副本、博客配置
internal/updater/    Release 更新
internal/web/        后台、API、内嵌前端
docs/                详细文档
tests/               客户端 JS 测试
```

## 测试

```bash
go test ./...
go vet ./...
node --test tests/*.test.mjs   # 可选，需要 Node.js
```

## 许可

力布局库内嵌在 `force.js`，许可证见文件头与 `scripts/d3-license.txt`。
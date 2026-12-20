# OB Vault

用 Go 编写的个人 Markdown 知识库与博客。直接读写笔记目录，公开博客使用独立的发布副本。前端随程序一起编译，运行时不需要数据库或 Node.js。

> **开发阶段**：允许破坏性更新，不提供版本兼容或自动迁移。更新前备份知识库和数据目录。开发规则见 [AGENTS.md](AGENTS.md)。

## 启动

需要 Go 1.25+；同步仓库还需安装 Git。

```bash
go run .
```

打开 [安装向导](http://127.0.0.1:8080/install)，设置管理员密码，选择已有目录、克隆 GitHub 仓库或新建空库。安装后进入[后台](http://127.0.0.1:8080/admin/)，根路径 `/` 是公开博客。

```bash
go run . -test -test-source ./demo-vault  # 在临时副本中体验
go build -o bin/obblog .                  # 编译单文件
docker compose up -d --build              # 或使用 Docker 部署
```

## 使用

- 在文件树点 `+` 新建笔记，点铅笔编辑。`Ctrl/⌘+S` 保存，`Ctrl/⌘+K` 搜索路径。草稿只在当前页面中，图片上传后立即落盘。
- 用 `[[笔记|别名]]` 跳转、`![[图片.png]]` 嵌入图片。同名笔记请写完整路径。关系图谱支持全库和 1–3 层局部视图，可按 `path:`、`tag:` 或 `#标签` 筛选。
- `$E=mc^2$` 和 `$$...$$` 分别表示行内与块级公式，服务端渲染为 MathML。上下标同时出现时建议写成 `x^{2}_{i}`。
- 在「内容管理」发布或下线文章；在「博客」编辑站点信息和独立页面；在「外观」切换主题。[交互主题](docs/themes.md#交互主题)与后台共用一个域名，启用后自动加载声明的模块。站长可在「设置与工具 → 插件」授权和停用[独立插件](docs/plugins.md)。
- 在「系统设置 → 账户安全」可独立修改管理员密码，也可[预先绑定 PGP 恢复公钥](docs/installation.md#管理员密码与-pgp-恢复)，以后从登录页「忘记密码」使用。

## 参考

- [部署、Git、备份与更新](docs/installation.md)
- [文章、独立页面与 Typecho 导入](docs/publishing.md)
- [主题安装和模板接口](docs/themes.md)
- [独立插件与业务扩展](docs/plugins.md)

图谱使用内嵌的 d3-force，见[第三方许可](scripts/d3-license.txt)。

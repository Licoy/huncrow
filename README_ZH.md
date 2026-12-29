<p align="left"><a href="README.md">English</a> · <strong>简体中文</strong></p>

<p align="center">
  <img src="resources/icon.png" alt="Huncrow 图标" width="128" height="128">
</p>

<h1 align="center">Huncrow</h1>

<p align="center">
  <a href="https://huncrow.com/zh-hans/">Huncrow 官网</a> ·
  <a href="https://huncrow.com/zh-hans/download/">下载安装包</a> ·
  <a href="https://github.com/Licoy/huncrow/releases">发行版本</a>
</p>

> Huncrow 源自 *hunger crow*，意为一只饥饿的乌鸦，总想快点打开你的文件。

<p align="center">
  <img src="website/og/zh-Hans.png" alt="Huncrow —— 快如掠影，轻若无物，却一点儿也不弱。适用于 macOS、Windows 与 Linux 的纯原生代码编辑器。" width="100%">
</p>

Huncrow 是一款基于 Go 与 [mygo](https://github.com/egoist/mygo) 打造的轻量极速原生代码编辑器，支持 macOS、Windows 和 Linux。采用纯 Go 原生渲染、无 WebView，将代码编辑、LSP 语言智能、Git 工作流、Markdown 预览与集成终端集于一体。

## 截图

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/editor-zh.webp" alt="编辑器与文件树" width="100%"><br>
      编辑器与文件树
    </td>
    <td width="50%" align="center">
      <img src="docs/source-control-zh.webp" alt="源代码管理与提交图" width="100%"><br>
      源代码管理与提交图
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/settings-zh.webp" alt="外观设置与配色主题" width="100%"><br>
      外观设置与配色主题
    </td>
    <td width="50%" align="center">
      <img src="docs/diff-viewer-zh.webp" alt="并排差异对比" width="100%"><br>
      并排差异对比
    </td>
  </tr>
</table>

## 功能

- **编辑与文件**
  - 左右分屏对照编辑、可拖拽调整分栏宽度；胶囊式标签页支持固定、多行折行、溢出搜索与面包屑导航
  - 支持多种文本编码（`UTF-8`、`UTF-8 BOM`、`UTF-16 LE/BE`、`GBK`、`GB18030`、`Big5`、`Shift-JIS`、`Latin-1`）、`LF` / `CRLF` 换行符切换、缩进自动检测与可配置自动保存
  - 大文件安全保护（超过 20 MiB 自动以只读模式打开，超过 256 MiB 拦截打开）、二进制文件识别、外部磁盘修改冲突对比，以及原生图片预览（`PNG`、`JPEG`、`GIF`、`WebP`、`BMP`、`ICO`、`SVG`）
  - 工作区会话自动恢复，支持工作区文件与独立文件的未保存草稿持久化
  - 文件树支持实时监听、Material Icon Theme 文件图标与移入系统回收站

- **LSP 与语言智能**
  - 内置语言服务器协议客户端，开箱适配 Go（`gopls`）、TypeScript / JavaScript（`typescript-language-server`）、Python（`pyright`）、Rust（`rust-analyzer`）与 C / C++（`clangd`），并可在 `settings.json` 中配置自定义语言服务器
  - 支持语义高亮、智能补全、悬停文档、跳转定义（含多定义选择器）、行内诊断波浪线与可点击的问题面板
  - 自动检测本机语言服务器，缺失时提供一键复制的安装指引

- **导航与搜索**
  - 统一全能栏（`⌘P` / `Ctrl+P` 或双击 Shift），通过前缀无缝切换：文件、`>` 命令、`@` 符号、`:` 行号、`#` 全局搜索与 `?` 帮助
  - 多线程并发项目搜索与替换，支持正则表达式、区分大小写、路径过滤并自动遵循 `.gitignore`

- **Git**
  - 源代码管理面板支持文件变更标记、暂存 / 取消暂存、提交、分支切换与新建，以及带实时进度的推送 / 拉取 / 获取 / 同步
  - 多泳道提交历史图谱，可展开查看提交详情与单文件历史差异
  - 差异对比视图支持工作区修改、暂存区修改、历史提交与外部磁盘冲突对比
  - 丢弃更改前自动进行本地备份并支持恢复，同时提供工作区信任（Workspace Trust）保护

- **Markdown 预览**
  - 纯原生分屏实时预览，不依赖任何 WebView
  - 支持表格、任务列表、引用块、图片与语法高亮代码块，可拖拽调整分屏比例并自动跟随配色主题

- **集成终端**
  - 底部面板内置原生 PTY 终端，与“问题”和“输出”面板共用区域，支持拖拽高度与一键最大化
  - 支持多终端会话与自定义会话名称，16 色 ANSI 调色板自动同步当前编辑器主题，可自定义 Shell 与字号
  - 智能快捷键处理：终端聚焦时按键优先交给 Shell，白名单内的应用快捷键仍可正常触发
  - 支持 Windows Subsystem for Linux（`\wsl.localhost`）：直接打开发行版内的文件夹，Git 与语言服务器在发行版内原生运行，终端自动进入对应发行版

- **主题与定制**
  - 内置 17 套浅色与深色配色主题（Huncrow、GitHub、Catppuccin、Tokyo Night、One、Gruvbox、Solarized、Rosé Pine、Ayu、Everforest、Vitesse、Dracula、Nord、Monokai Pro、Kanagawa、Night Owl、Quiet Light），支持跟随系统外观自动切换
  - 支持导入本地 VS Code `.json` / `.vsix` 主题文件，或从 Open VSX、Visual Studio Marketplace 与直链远程导入，并支持细粒度颜色覆盖
  - 支持为整个窗口设置背景图片，可调节适配方式、模糊和不透明度，macOS 还支持窗口半透明
  - 支持热重载的 `settings.json` 与可自定义和弦快捷键的 `keybindings.json`

- **日常体验**
  - 纯 Go 原生界面渲染，无 WebView 与浏览器内核开销
  - 内嵌 JetBrains Mono 代码字体、Lucide 界面图标与 Material Icon Theme 文件图标
  - 内置 English、简体中文与繁體中文，支持放入外部 JSON 语言包扩展更多语言
  - 跨平台签名校验与增量应用内自动更新

### Vim 按键映射

从设置页打开 `settings.json` 并加入以下配置，普通模式下用 `gd`、`gi` 跳转到定义和实现，`gr` 查找引用，`gD`、`gI` 就地预览定义和实现

```json
{
  "editor.vimMode": true,
  "editor.vimMappings": [
    { "mode": "normal", "from": "gd", "command": "editor.definition" },
    { "mode": "normal", "from": "gi", "command": "editor.implementation" },
    { "mode": "normal", "from": "gr", "command": "editor.references" },
    { "mode": "normal", "from": "gD", "command": "editor.peekDefinition" },
    { "mode": "normal", "from": "gI", "command": "editor.peekImplementation" },
    { "mode": "normal", "from": "H", "to": "gg" },
    { "mode": "visual", "from": "H", "to": "0" },
    { "mode": "insert", "from": "jk", "to": "<Esc>" }
  ]
}
```

`mode` 可选 `normal`、`visual`、`visualLine` 或 `insert`，每条映射只填一个目标，`command` 只接受已注册的 `editor.*` 命令，不接受计数，`to` 按 Vim 原始按键执行，不再套用其他映射，上例中 `2H` 相当于 `2gg`，插入模式下半秒内连按 `jk` 返回普通模式，超时则按原文输入

`from` 区分大小写，同一模式下不能重复绑定，也不能同时绑定 `g` 和 `gd`，插入模式以外的前缀不能编辑文字、切换模式或打开提示栏，按 Esc 可取消未完成的命令

### Vim 搜索

在普通模式下输入 `:set ignorecase smartcase incsearch hlsearch`，仅对当前编辑器视图的 Vim 会话生效，用 `:set smartcase?` 查询选项状态，用 `/` 向下搜索、`?` 向上搜索，输入时实时预览匹配结果，`/foo` 忽略大小写，`/Foo` 区分大小写，按 Enter 跳转，按 Esc 返回原位置并保留上次搜索，`:noh` 或 `:nohlsearch` 临时隐藏高亮，再次搜索或按 `n`、`N` 即可恢复，用 `:set nohlsearch` 关闭高亮

## 安装

从 [Huncrow 官网下载页](https://huncrow.com/zh-hans/download/) 或 [GitHub Releases](https://github.com/Licoy/huncrow/releases) 下载对应平台的最新版本：

- **macOS（13 及以上）：** 提供已签名并公证的 Apple Silicon（`arm64`）与 Intel（`amd64`）`.dmg` 镜像
- **Windows：** 提供 `x64` 与 `Arm64` 用户级安装包（`.exe`，无需管理员权限）、绿色便携版 `.zip`，或通过 [Scoop](https://scoop.sh) 安装与更新：
  ```powershell
  scoop bucket add licoy https://github.com/Licoy/scoop-bucket
  scoop install licoy/huncrow
  # 后续更新到最新版本
  scoop update huncrow
  ```
- **Linux：** 提供 `amd64` 与 `arm64` 的 `.deb`、`.rpm` 与 `.tar.gz`（搭配 `install.sh` 可按用户安装到 `~/.local`）；使用原生界面，无需 WebKitGTK

每个发行版本均附带 `SHA256SUMS` 文件用于校验下载包完整性。

### Windows 便携版的用户数据

ZIP 版默认使用 `%APPDATA%\Huncrow`，如果环境变量 `HUNCROW_USER_DATA` 非空，则始终优先使用它指定的目录。

- 如需让设置和工作区状态随程序一起保存，请完全退出 Huncrow，在 `Huncrow.exe` 同级新建可写文件夹 `HuncrowData` 后重新启动。
- 如需切回默认目录，请完全退出后将 `HuncrowData` 改名，如果同名文件、链接或不可写目录导致启动失败，也可以通过改名恢复启动。

此操作仅更改用户数据目录，已有数据不会自动迁移，保存在 Windows 凭据管理器中的凭据也不会随文件夹移动。

## 开发

基于 [mygo](https://github.com/egoist/mygo) 构建，需要 Go 1.27.4（可借助 `GOTOOLCHAIN` 自动下载），不需要 cgo。

```sh
# 开发模式运行
go tool mygo dev

# 运行快照开发版 app；macOS 上优先使用 "Apple Development" 证书签名
# 稳定签名可减少钥匙串提示，自签名不能保证跨构建沿用授权
# macOS 仍可能要求重新授权
scripts/run-dev-app.sh

# 使用独立数据目录并在启动时打开指定文件夹
HUNCROW_USER_DATA=/tmp/huncrow-demo HUNCROW_OPEN=/path/to/repo go tool mygo dev

# 测试与检查
go test -race -count=1 ./...
go vet ./...
gofmt -l .

# 修改 locales/*.json 后重新生成多语言目录
go tool mygo generate

# 将 Linux 和 macOS 版本打包到 build/
go tool mygo build -platform linux/amd64,linux/arm64,darwin/arm64,darwin/amd64
```

构建 Windows 版本时，在独立的仓库副本中用 Git Bash 执行以下命令，复制操作会覆盖该副本的通用图标，让两种架构都使用无留白的任务栏图标。

```sh
cp internal/icons/logo.png resources/icon.png
go tool mygo build -platform windows/amd64,windows/arm64
```

开发约定见 [AGENTS.md](AGENTS.md)。

## 社区支持

- [LinuxDO](https://linux.do)
- [52PoJie](https://52pojie.cn)

## 开源协议

Huncrow 基于 [GNU Affero General Public License v3.0](LICENSE) 开源。

# Go + MyGo IDEA 风格代码编辑器 Demo

## 简介

本 Demo 基于 Go 与原生 GPU 桌面框架 MyGo（`github.com/egoist/mygo`）结合 Tree-sitter 与 Goldmark 语法解析器，从零构建了一个具备 35 条 IDEA 风格快捷键、可逆多光标与选区历史栈、AST 语义扩选、无选区按行复制/剪切、能力裁剪多语言切换及实时快捷键录制的独立桌面代码编辑器应用。

## 快速开始

### 环境要求

- Go 1.27 及以上版本（`mygo` 需要 Go toolchain 自动拉取或本机安装 1.27.3+）
- macOS 环境与 Xcode Command Line Tools（用于编译 `go-tree-sitter` 的 CGO 语法解析器扩展）

### 运行

```bash
# 下载依赖并运行测试
go test -v ./...

# 编译桌面可执行文件并启动
go build -o go-mygo-idea-style-editor-demo .
./go-mygo-idea-style-editor-demo
```

## 注意事项

- 应用启动后会加载当前仓库根目录下的 `keymap.json` 自定义快捷键配置（已加入 `.gitignore`）；可通过侧边栏右上角的「恢复默认」随时重置为全量 35 条 macOS IDEA 默认键位。
- Tree-sitter（TypeScript、Python、Go）依赖 CGO 编译运行；Markdown 借助 Goldmark 解析文档大纲并对围栏代码块注入 Tree-sitter 子树分析；Go 代码格式化调用标准库 `go/format`，TypeScript、Python 与 Markdown 使用内置结构化排版器，Plain Text 模式会自动裁剪注释、格式化与大纲能力。
- 本项目使用 `mygo v0.11.1` 的即时模式 `ui.Context` 与 `ui/editor` 原生编辑器组件，全套代码均在无网页内核的单一二进制内直接通过 GPU 渲染。

## 教程

### 1. 关键概念、背景

主流 IDE（如 IntelliJ IDEA）的高效编辑体验，并不只是单条快捷键的映射，而是一整套相互配合的状态机与可逆历史栈。

- **Smart Home 与词边界跳转**：按 `⌘←` 会在“当前行首个非空白字符”与“第 0 列”之间往返切换；按 `⌥←` / `⌥→` 则按空白、词字符与标点边界跳跃。
- **可逆多光标与列锚点**：按 `⌃⇧↓` / `⌃⇧↑` 扩展多行光标时，状态机记录初始锚点行与目标逻辑列号，即使途经较短的中间行也不会丢失列对齐，反向按键还能逐行精准收回。
- **语义化 AST 扩缩选区**：连续按 `⌘E` 时，选区会从词逐步扩展到内部代码块、花括号范围、AST 语法节点直至整份文档，并把每一步压入历史栈以供 `⇧⌘E` 原路回退。
- **非代码区隔离的括号导航**：利用真实语法树标出注释与字符串字面量区间，确保 `⌘[`、`⇧⌘[`、`⌘]` 在跳转到外层或配对括号时忽略注释与普通字符串中的假括号，同时对模板字符串插值保持穿透。
- **能力驱动的快捷键裁剪**：不同语言声明各自支持的能力集合（注释、大纲、AST、格式化），切换到纯文本模式时自动隐藏无效命令并停止拦截对应快捷键。

### 2. Demo 原理

应用在底层使用 MyGo 提供的原生 GPU 代码编辑器 `ui/editor` 负责文本 Rope 缓冲、像素级文本排版、逐行着色、原生 Find/Replace 与 GoToLine 浮层，以及多光标渲染和系统剪贴板、输入法集成。

在此之上，应用自建了一套独立的 IDEA 协调层：

1. **输入前置拦截**：通过 `editor.State.OnInput` 在编辑器默认按键处理前捕获物理按键，结合 `ui.Context.OnWindowShortcut` 接管面板级全局快捷键（`⌘F`、`⌘R`、`⌘G`、`⌘F12`）。
2. **双阶段按键匹配**：匹配器先遍历精确按键组合（避免 `⇧⌘[` 被错误拆解为 `⌘[` 加扩展选区），未命中时再尝试剥离“跳转时同时选中”控制符以驱动导航扩选。
3. **跨引擎语法快照**：每当缓冲版本号更新，语言插件通过 `go-tree-sitter` 或 `goldmark` 重建只读语法快照，提供大纲列表、非代码屏蔽区间以及从光标所在最小具名 AST 节点向上的父级范围序列，同时通过 `editor.SyntaxSelector` 与 `editor.BracketMatcher` 回注到 MyGo 原生视图。
4. **跨边界行候选过滤**：在计算 `⌘E` 扩选候选时，若当前单行或段落在语法结构上跨越了多行花括号或 AST 节点的边界（例如光标落在 `export class Foo {` 末尾之后），自动剔除半截行候选，直接命中 `{}` 内部文本与外层节点。

### 3. 关键代码解读

1. **快捷键协议与配置持久化（[keymap.go](keymap.go)）**
   定义全部 35 个 `CommandID`、分组顺序、语言能力依赖及 macOS 符号格式化工具；`MatchCommand` 实现“精确匹配优先 + 控制符剥离扩选”，`FindConflicts` 动态计算当前启用命令间的冲突警告，配置通过 JSON 持久化到仓库根目录下的 `keymap.json`。
2. **UTF-8 安全文本演算引擎（[document_ops.go](document_ops.go)）**
   所有行号列号、词边界与多光标合并均基于 `ClampOffset` 对齐 UTF-8 字符起点，确保中文注释或文本下不发生截断；`ComputeExpandedSelection` 结合 `crossesStructuralBoundary` 过滤跨块边界的半截行，保证括号内扩选与缩小栈的准确性。
3. **Tree-sitter 与 Goldmark 多语言插件（[lang_plugins.go](lang_plugins.go)）**
   分别为 TypeScript、Python、Go 接入官方 `go-tree-sitter` 语法树提取结构化大纲与非代码屏蔽区，为 Go 接入标准库 `go/format`；为 Markdown 接入 `goldmark` 提取标题层级并对围栏代码块执行二次 Tree-sitter 解析；Plain Text 模式则完全剥离语法能力以演示快捷键裁剪。
4. **无选区按行复制与剪切（[document_ops.go](document_ops.go)、[engine.go](engine.go)）**
   `ExtractClipboardText` 在全部光标折叠时按文档行号升序去重，每行补末尾 `\n` 写入剪贴板（空文档得到空串）；存在非空选区时只提取这些选区并以 `\n` 拼接。`CutSelections` 在折叠态复用 `DeleteLines` 的整行删除语义，在有选区时只移除非空区间，混排的折叠光标仅被前方删除的字节顶左。控制器同时接管 `Cmd+C` / `Cmd+X` 按键与系统「编辑」菜单回传的 `InputCommand("copy"/"cut")`，避免无选区时被原生文本系统当成空操作。
5. **状态机协调与可逆栈（[engine.go](engine.go)）**
   `EditorController` 持有 `columnAnchor`、`selectionHistory`、`bracketHistory` 与 `occurrenceHistory` 四组瞬态栈，在光标移动或任意文本编辑时自动清理失效栈；通过 `applyMinimalEdit` 仅向 `editor.Buffer` 提交公共前后缀之间的最小差异，保证每条行编辑命令都可单步 `⌘Z` 撤销。
6. **原生桌面布局与即时录制（[app_ui.go](app_ui.go)、[main.go](main.go)）**
   `EditorApp.Render` 构建顶部状态胶囊与语言切换栏、左侧 GPU 编辑区、右侧带冲突提示和内联按键录制器的命令面板，以及支持方向键上下切换的 `ui.Modal` 文件大纲弹窗。

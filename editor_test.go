package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// newTestController 构造隔离持久化配置、使用默认全量键位的测试控制器
func newTestController(lang LanguageID, src string) *EditorController {
	ctrl := NewEditorController(CreateLanguagePlugins())
	ctrl.Keymap = CreateDefaultKeymapConfig()
	for _, p := range ctrl.Plugins {
		if p.ID == lang {
			ctrl.ActivePlugin = p
			ctrl.SelectedLabel = p.Label
			ctrl.EditorState.Buffer.Reset(src)
			ctrl.EditorState.Buffer.SetLanguage(EditorLanguageForPlugin(p, ctrl.currentSnapshot))
			ctrl.applySelections([]Selection{Collapsed(0)})
			ctrl.analyzedVersion = 0
			ctrl.SyncAnalysis()
			return ctrl
		}
	}
	panic("unknown language: " + string(lang))
}

// TestSmartHomeAndNavigation 验证 Smart Home、词边界跳转与 Shift 扩选叠加
func TestSmartHomeAndNavigation(t *testing.T) {
	src := "  const value = 42\n  return value"
	// 初始光标停在第一行末尾
	sels := []Selection{Collapsed(18)}

	// 第一次 Smart Home 跳到首非空白字符（偏移 2）
	sels = MoveToLineStart(src, sels, false)
	if sels[0] != Collapsed(2) {
		t.Fatalf("期望 Smart Home 停在偏移 2，实际为 %+v", sels[0])
	}
	// 再次 Smart Home 跳到第 0 列
	sels = MoveToLineStart(src, sels, false)
	if sels[0] != Collapsed(0) {
		t.Fatalf("期望第二次 Smart Home 停在偏移 0，实际为 %+v", sels[0])
	}
	// 带 Shift 扩选跳回首非空白字符
	sels = MoveToLineStart(src, sels, true)
	if sels[0] != (Selection{Anchor: 0, Head: 2}) {
		t.Fatalf("期望 Shift+Home 选中前导缩进 [0,2]，实际为 %+v", sels[0])
	}

	// 词跳转与行尾跳转
	wordSels := MoveWordRight(src, []Selection{Collapsed(2)}, true)
	if wordSels[0] != (Selection{Anchor: 2, Head: 7}) {
		t.Fatalf("期望选中单词 const [2,7]，实际为 %+v", wordSels[0])
	}
	endSels := MoveToLineEnd(src, []Selection{Collapsed(2)}, false)
	if endSels[0] != Collapsed(18) {
		t.Fatalf("期望跳至第一行末尾 18，实际为 %+v", endSels[0])
	}
	fileEnd := MoveToFileEnd(src, []Selection{Collapsed(2)}, true)
	if fileEnd[0] != (Selection{Anchor: 2, Head: len(src)}) {
		t.Fatalf("期望 Shift+Cmd+Down 扩选至文末，实际为 %+v", fileEnd[0])
	}
}

// TestLineEditingOperations 验证删行、复制行、保持光标折行、合并行、上下插行、移动行与行注释
func TestLineEditingOperations(t *testing.T) {
	src := "  alpha()\n  beta()\n  gamma()"

	// 复制第 2 行到下方
	dup := DuplicateLines(src, []Selection{Collapsed(12)})
	if !strings.Contains(dup.Text, "  beta()\n  beta()") {
		t.Fatalf("复制行结果异常: %q", dup.Text)
	}

	// 删除第 2 行并保持列坐标
	del := DeleteLines(src, []Selection{Collapsed(13)})
	if del.Text != "  alpha()\n  gamma()" {
		t.Fatalf("删除行结果异常: %q", del.Text)
	}

	// 保持光标位置的折行（Cmd+Enter）
	spl := SplitLines("  hello world", []Selection{Collapsed(7)})
	if spl.Text != "  hello\n   world" && spl.Text != "  hello\n  world" {
		t.Fatalf("折行结果异常: %q", spl.Text)
	}
	if spl.Selections[0] != Collapsed(7) {
		t.Fatalf("折行后光标应停留在断点 7，实际为 %+v", spl.Selections[0])
	}

	// 合并相邻两行（Shift+Cmd+J）
	joined := JoinLines("  hello  \n    world", []Selection{Collapsed(2)})
	if joined.Text != "  hello world" || joined.Selections[0] != Collapsed(7) {
		t.Fatalf("合并行结果异常: text=%q sel=%+v", joined.Text, joined.Selections[0])
	}

	// 上/下插行与上/下移行
	below := InsertLineBelow("  line1\n  line2", []Selection{Collapsed(3)})
	if below.Text != "  line1\n  \n  line2" {
		t.Fatalf("下方插行异常: %q", below.Text)
	}
	above := InsertLineAbove("  line1\n  line2", []Selection{Collapsed(10)})
	if above.Text != "  line1\n  \n  line2" {
		t.Fatalf("上方插行异常: %q", above.Text)
	}
	movedUp := MoveLines(-1, "a\nb\nc", []Selection{Collapsed(2)})
	if movedUp.Text != "b\na\nc" {
		t.Fatalf("上移当前行异常: %q", movedUp.Text)
	}
	movedDown := MoveLines(1, "a\nb\nc", []Selection{Collapsed(2)})
	if movedDown.Text != "a\nc\nb" {
		t.Fatalf("下移当前行异常: %q", movedDown.Text)
	}

	// 切换行注释与取消注释
	commented := ToggleLineComments("  a := 1\n    b := 2", []Selection{{Anchor: 2, Head: 15}}, "//")
	if commented.Text != "  // a := 1\n  //   b := 2" {
		t.Fatalf("批量注释缩进对齐异常: %q", commented.Text)
	}
	uncommented := ToggleLineComments(commented.Text, commented.Selections, "//")
	if uncommented.Text != "  a := 1\n    b := 2" {
		t.Fatalf("取消注释还原异常: %q", uncommented.Text)
	}
}

// TestMultiCursorColumnMemoryAndOccurrences 验证可逆列光标记忆与匹配词增量/批量选中
func TestMultiCursorColumnMemoryAndOccurrences(t *testing.T) {
	// 中间为短行，验证向下列扩展再越过短行时依然记住目标第 6 列
	src := "abcdefg\nhi\n1234567"
	ctrl := newTestController(LangPlainText, src)
	ctrl.applySelections([]Selection{Collapsed(6)})

	ctrl.ExecuteCommand(CmdCloneCaretBelow, false, false)
	sels := ctrl.CurrentSelections()
	if len(sels) != 2 || sels[1] != Collapsed(10) {
		t.Fatalf("第 1 次向下克隆应停在短行行尾 10，实际为 %+v", sels)
	}

	ctrl.ExecuteCommand(CmdCloneCaretBelow, false, false)
	sels = ctrl.CurrentSelections()
	if len(sels) != 3 || sels[2] != Collapsed(17) {
		t.Fatalf("第 2 次向下克隆应恢复目标列 6（偏移 17），实际为 %+v", sels)
	}

	// 逆向按向上克隆应逐行收回而不是向第 0 行上方扩展
	ctrl.ExecuteCommand(CmdCloneCaretAbove, false, false)
	sels = ctrl.CurrentSelections()
	if len(sels) != 2 {
		t.Fatalf("反向按向上克隆应收回至 2 个光标，实际为 %+v", sels)
	}

	// 测试 Ctrl+G / Ctrl+Shift+G / Ctrl+Cmd+G 匹配项多光标
	occSrc := "item = 1\nitem = 2\nitem = 3"
	occCtrl := newTestController(LangPlainText, occSrc)
	occCtrl.applySelections([]Selection{Collapsed(1)}) // 位于首个 item 上

	occCtrl.ExecuteCommand(CmdSelectNextOccurrence, false, false)
	if got := occCtrl.CurrentSelections(); len(got) != 1 || got[0] != (Selection{Anchor: 0, Head: 4}) {
		t.Fatalf("首次 Ctrl+G 应选中当前词 [0,4]，实际为 %+v", got)
	}
	occCtrl.ExecuteCommand(CmdSelectNextOccurrence, false, false)
	if got := occCtrl.CurrentSelections(); len(got) != 2 {
		t.Fatalf("第二次 Ctrl+G 应追加第二个匹配，实际为 %+v", got)
	}
	occCtrl.ExecuteCommand(CmdUnselectOccurrence, false, false)
	if got := occCtrl.CurrentSelections(); len(got) != 1 {
		t.Fatalf("Ctrl+Shift+G 应回退上一个匹配，实际为 %+v", got)
	}
	occCtrl.ExecuteCommand(CmdSelectAllOccurrences, false, false)
	if got := occCtrl.CurrentSelections(); len(got) != 3 {
		t.Fatalf("Ctrl+Cmd+G 应选中全部 3 处匹配，实际为 %+v", got)
	}
}

// TestExpandSelectionAfterOpenBrace 验证回归修正：光标在 { 之后或紧贴 { 时直接扩选 {} 内部与整块，绝不选中半截行
func TestExpandSelectionAfterOpenBrace(t *testing.T) {
	src := "export class OrderRenderer {\n  name: string\n}"
	ctrl := newTestController(LangTypeScript, src)

	openIdx := strings.Index(src, "{")
	afterBrace := openIdx + 1 // export class OrderRenderer {|
	ctrl.applySelections([]Selection{Collapsed(afterBrace)})

	// 第 1 次 Cmd+E：必须跳过 "export class OrderRenderer {" 这一半截行，直接选中 {} 内部内容
	ctrl.ExecuteCommand(CmdExpandSelection, false, false)
	sel1 := ctrl.CurrentSelections()[0].Ordered()
	selected1 := src[sel1.Start:sel1.End]
	if selected1 != "\n  name: string\n" {
		t.Fatalf("第 1 次扩选应直接选中 {} 内部内容，实际选中 %q (%+v)", selected1, sel1)
	}

	// 第 2 次 Cmd+E：扩选包含花括号的 { ... } 类体
	ctrl.ExecuteCommand(CmdExpandSelection, false, false)
	sel2 := ctrl.CurrentSelections()[0].Ordered()
	selected2 := src[sel2.Start:sel2.End]
	if selected2 != "{\n  name: string\n}" {
		t.Fatalf("第 2 次扩选应选中完整 {...} 块，实际选中 %q (%+v)", selected2, sel2)
	}

	// 第 3 次 Cmd+E：扩选外层类声明或 export 语句
	ctrl.ExecuteCommand(CmdExpandSelection, false, false)
	sel3 := ctrl.CurrentSelections()[0].Ordered()
	selected3 := src[sel3.Start:sel3.End]
	if !strings.HasPrefix(selected3, "export class OrderRenderer") && !strings.HasPrefix(selected3, "class OrderRenderer") {
		t.Fatalf("第 3 次扩选应选中外层声明，实际选中 %q (%+v)", selected3, sel3)
	}

	// ShrinkSelection 应精确回退到第 2 步与第 1 步
	ctrl.ExecuteCommand(CmdShrinkSelection, false, false)
	if got := src[ctrl.CurrentSelections()[0].Ordered().Start:ctrl.CurrentSelections()[0].Ordered().End]; got != "{\n  name: string\n}" {
		t.Fatalf("第 1 次缩小选区应回到 {...}，实际为 %q", got)
	}
	ctrl.ExecuteCommand(CmdShrinkSelection, false, false)
	if got := src[ctrl.CurrentSelections()[0].Ordered().Start:ctrl.CurrentSelections()[0].Ordered().End]; got != "\n  name: string\n" {
		t.Fatalf("第 2 次缩小选区应回到 {} 内部，实际为 %q", got)
	}

	// 补充验证光标紧贴在 '{' 左侧（OrderRenderer {|）时也跳过单字符 '{' 节点和半截行
	ctrl.applySelections([]Selection{Collapsed(openIdx)})
	ctrl.ExecuteCommand(CmdExpandSelection, false, false)
	onBraceSel := ctrl.CurrentSelections()[0].Ordered()
	onBraceText := src[onBraceSel.Start:onBraceSel.End]
	if onBraceText == "{" || onBraceText == "export class OrderRenderer {" {
		t.Fatalf("光标在 { 处扩选不得停留于孤立 { 或半截行，实际为 %q", onBraceText)
	}
	if onBraceText != "{\n  name: string\n}" {
		t.Fatalf("光标在 { 处首次扩选应直接覆盖 {...} 块，实际为 %q", onBraceText)
	}
}

// TestBracketsAndNonCodeIsolation 验证括号跳转跳过注释与字符串假括号，且放行模板插值
func TestBracketsAndNonCodeIsolation(t *testing.T) {
	src := `function demo(x: string) {
  // 注释里的 (假括号 [测试])
  const text = "[假括号]"
  const ok = ` + "`[${x}]`" + `
  return ok
}`
	ctrl := newTestController(LangTypeScript, src)
	// 把光标放到 return 语句中
	retPos := strings.Index(src, "return ok")
	ctrl.applySelections([]Selection{Collapsed(retPos)})

	// Cmd+[ 跳到函数外层 '{'，不应被注释/字符串中的 '[' 或 '(' 误导
	ctrl.ExecuteCommand(CmdJumpToEnclosingOpenBracket, false, false)
	expectedOpen := strings.Index(src, "{\n")
	if got := ctrl.CurrentSelections()[0]; got != Collapsed(expectedOpen) {
		t.Fatalf("Cmd+[ 应跳到外层 '{' (%d)，实际停在 %+v", expectedOpen, got)
	}

	// Cmd+] 跳到匹配的 '}'
	ctrl.ExecuteCommand(CmdJumpToMatchingBracket, false, false)
	expectedClose := strings.LastIndex(src, "}")
	if got := ctrl.CurrentSelections()[0]; got != Collapsed(expectedClose) {
		t.Fatalf("Cmd+] 应跳到匹配的 '}' (%d)，实际停在 %+v", expectedClose, got)
	}

	// Cmd+[ 后按 Shift+Cmd+[ 应回到原来的 return 位置
	ctrl.applySelections([]Selection{Collapsed(retPos)})
	ctrl.ExecuteCommand(CmdJumpToEnclosingOpenBracket, false, false)
	ctrl.ExecuteCommand(CmdJumpToInnerBracket, false, false)
	if got := ctrl.CurrentSelections()[0]; got != Collapsed(retPos) {
		t.Fatalf("Shift+Cmd+[ 应还原回原位 %d，实际为 %+v", retPos, got)
	}
}

// TestASTOutlineFormattingAndPlainTextPruning 验证 Tree-sitter/Goldmark 大纲、gofmt 与纯文本能力裁剪
func TestASTOutlineFormattingAndPlainTextPruning(t *testing.T) {
	// 1. Go 语言大纲与 go/format 格式化
	goBad := "package main\ntype Item struct{ ID int }\nfunc main() {\nprintln(1)\n}"
	goCtrl := newTestController(LangGo, goBad)
	if len(goCtrl.OutlineItems) < 3 {
		t.Fatalf("Go 大纲应至少提取 Item/ID/main，实际为 %+v", goCtrl.OutlineItems)
	}
	goCtrl.ExecuteCommand(CmdNextOutlineItem, false, false)
	if goCtrl.CurrentSelections()[0].Head == 0 {
		t.Fatalf("Ctrl+Down 应跳转到首个 Go 大纲项")
	}
	goCtrl.ExecuteCommand(CmdFormatCode, false, false)
	if !strings.Contains(goCtrl.EditorState.Buffer.String(), "\tprintln(1)") {
		t.Fatalf("Alt+Cmd+L 应调用 go/format 格式化 Go 代码，实际为:\n%s", goCtrl.EditorState.Buffer.String())
	}

	// 2. Markdown Goldmark 标题大纲 + 内嵌 Go 代码块 AST 扩选
	mdCtrl := newTestController(LangMarkdown, sampleMarkdown)
	if len(mdCtrl.OutlineItems) < 3 {
		t.Fatalf("Markdown 大纲应提取 3 个标题，实际为 %+v", mdCtrl.OutlineItems)
	}
	greetPos := strings.Index(sampleMarkdown, "Greet")
	mdCtrl.applySelections([]Selection{Collapsed(greetPos)})
	_, _, _, nodeType := mdCtrl.CurrentCursorMeta()
	if nodeType == "document" {
		t.Fatalf("Markdown 围栏代码块内应识别出内嵌 Tree-sitter AST 节点，实际为 %q", nodeType)
	}

	// 3. Plain Text 能力裁剪：禁用注释/格式化/大纲命令且不拦截其按键
	plainCtrl := newTestController(LangPlainText, "hello\nworld")
	for _, id := range []CommandID{CmdToggleLineComment, CmdFormatCode, CmdShowOutline, CmdPrevOutlineItem, CmdNextOutlineItem} {
		if IsCommandEnabled(id, plainCtrl.ActivePlugin.Capabilities) {
			t.Fatalf("纯文本模式下命令 %s 应被裁剪禁用", id)
		}
	}
	// 纯文本下按 Cmd+/ 不应被状态机消费拦截
	if matched, ok := MatchCommand(plainCtrl.Keymap, ui.InputEvent{
		Kind: ui.InputKeyDown,
		Key:  ui.KeySlash,
		Code: ui.CodeSlash,
		Mods: ui.Cmd,
	}, plainCtrl.ActivePlugin.Capabilities); ok {
		t.Fatalf("纯文本模式下不应匹配 Cmd+/，实际命中 %+v", matched)
	}
}

// TestKeymapProtocolAndConflicts 验证精确匹配优先于 Shift 剥离、冲突检测与录制过滤纯修饰键
func TestKeymapProtocolAndConflicts(t *testing.T) {
	cfg := CreateDefaultKeymapConfig()
	caps := CreateLanguagePlugins()[0].Capabilities

	// ⇧⌘[ 必须先精确命中内收左括号，而非拆成 ⌘[ + Shift
	m, ok := MatchCommand(cfg, ui.InputEvent{
		Kind: ui.InputKeyDown,
		Key:  ui.KeyBracketLeft,
		Code: ui.CodeBracketLeft,
		Mods: ui.Shift | ui.Cmd,
	}, caps)
	if !ok || m.CommandID != CmdJumpToInnerBracket || m.ExtendSelection {
		t.Fatalf("⇧⌘[ 应精确命中 jumpToInnerBracket，实际为 %+v (ok=%v)", m, ok)
	}

	// ⇧⌘← 应剥离 Shift 命中 moveToLineStart 并标记 ExtendSelection=true
	m2, ok2 := MatchCommand(cfg, ui.InputEvent{
		Kind: ui.InputKeyDown,
		Key:  ui.KeyLeft,
		Code: ui.CodeArrowLeft,
		Mods: ui.Shift | ui.Cmd,
	}, caps)
	if !ok2 || m2.CommandID != CmdMoveToLineStart || !m2.ExtendSelection {
		t.Fatalf("⇧⌘← 应扩选命中 moveToLineStart，实际为 %+v (ok=%v)", m2, ok2)
	}

	// 录制过滤纯修饰键
	if _, captured := BindingFromInputEvent(ui.InputEvent{
		Kind: ui.InputKeyDown,
		Key:  ui.KeyUnknown,
		Code: ui.CodeShiftLeft,
		Mods: ui.Shift,
	}); captured {
		t.Fatal("纯修饰键事件不应生成快捷键绑定")
	}

	// 冲突检测
	cfg.Bindings[CmdDeleteLine] = cfg.Bindings[CmdDuplicateLine]
	conflicts := FindConflicts(cfg, CmdDeleteLine, caps)
	if len(conflicts) != 1 || conflicts[0] != CmdDuplicateLine {
		t.Fatalf("期望检测到与 duplicateLine 的冲突，实际为 %+v", conflicts)
	}
}

// TestHeadlessUIAppRender 使用 MyGo 内置无头 Tester 验证整套桌面界面构建、键盘交互、语言切换与大纲弹窗
func TestHeadlessUIAppRender(t *testing.T) {
	ctrl := newTestController(LangTypeScript, sampleTypeScript)
	app := NewEditorApp(ctrl)
	tester := ui.NewTester(app.Render, 1280, 820)

	tester.Frame()
	// 在编辑器聚焦态下发送 Cmd+E 验证真实按键流经 MyGo editor.OnInput 触发 AST 扩选
	tester.Key(ui.Cmd, ui.KeyE)
	if sel := ctrl.CurrentSelections()[0]; sel.Empty() {
		t.Fatal("聚焦编辑器后按 Cmd+E 应扩大选区")
	}

	// 通过真实快捷键触发 Cmd+F12 打开大纲弹窗，再按 Esc 关闭
	tester.Key(ui.Cmd, ui.KeyF12)
	if !ctrl.OutlineOpen {
		t.Fatal("按 Cmd+F12 后 OutlineOpen 应为 true")
	}
	tester.Key(0, ui.KeyEscape)
	if ctrl.OutlineOpen {
		t.Fatal("按 Esc 后 OutlineOpen 应关闭为 false")
	}

	// 验证点击“大纲”按钮同样打开弹窗
	if err := tester.Click("大纲"); err != nil {
		t.Fatalf("点击大纲按钮失败: %v", err)
	}
	if !ctrl.OutlineOpen {
		t.Fatal("点击大纲按钮后 OutlineOpen 应为 true")
	}
	tester.Frame()

	// 切换到 Plain Text 验证界面能力裁剪重绘无异常
	ctrl.SelectLanguageByLabel("Plain Text")
	tester.Frame()
	if ctrl.OutlineOpen {
		t.Fatal("切换语言后大纲弹窗应自动关闭")
	}
}

// TestKeymapConfigPathInRepoRoot 验证即便工作目录不在仓库根目录，keymap.json 仍定位在仓库 go.mod 同级目录
func TestKeymapConfigPathInRepoRoot(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.Chdir(os.TempDir()); err != nil {
		t.Fatal(err)
	}
	cfgPath, err := keymapConfigPath()
	if err != nil {
		t.Fatalf("keymapConfigPath 返回错误: %v", err)
	}
	repoDir := filepath.Dir(cfgPath)
	if filepath.Base(cfgPath) != "keymap.json" {
		t.Fatalf("配置文件名应为 keymap.json，实际为 %q", cfgPath)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "go.mod")); err != nil {
		t.Fatalf("keymap.json 所在目录 %q 未找到 go.mod: %v", repoDir, err)
	}
}

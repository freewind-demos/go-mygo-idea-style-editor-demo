package main

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// EditorController 管理编辑器状态、语言插件、快捷键配置以及可逆导航历史栈
type EditorController struct {
	// Plugins 保存全部注册的语言插件列表
	Plugins []*LanguagePlugin
	// SelectedLabel 与顶部语言下拉框双向绑定（存放插件的展示名称）
	SelectedLabel string
	// ActivePlugin 指向当前生效的语言插件
	ActivePlugin *LanguagePlugin
	// EditorState 为 MyGo 原生 GPU 编辑器状态
	EditorState *editor.State
	// Keymap 保存当前快捷键配置与跳转选中修饰键
	Keymap KeymapConfig
	// LastActionTitle 在顶部状态栏展示最近一次执行的命令名称
	LastActionTitle string
	// RecordingCmd 非空时表示右侧边栏正处于录制该命令快捷键的状态
	RecordingCmd CommandID

	// OutlineOpen 控制文件大纲模态弹窗的显示与隐藏
	OutlineOpen bool
	// OutlineItems 保存当前文档解析出的全部大纲条目
	OutlineItems []OutlineItem
	// OutlineActiveIndex 记录大纲弹窗中当前键盘高亮的条目索引
	OutlineActiveIndex int

	// 以下是 IDEA 风格编辑器的四组可逆瞬态导航栈
	columnAnchor      *ColumnCaretAnchor
	selectionHistory  []Selection
	bracketHistory    []Selection
	occurrenceHistory [][]Selection

	// 缓存最近一次语法分析对应的文本版本号与光标状态，避免重复解析
	analyzedVersion uint64
	analyzedLangID  LanguageID
	snapshot        *LanguageSnapshot
	lastSels        []Selection

	// focusEditorReq 置为 true 时在下一帧把焦点重新放回代码编辑区
	focusEditorReq bool
	// focusRecordReq 置为 true 时在下一帧将焦点交给快捷键录制捕获框
	focusRecordReq bool

	// writeClipboard 是写入系统剪贴板的端口，测试中可换成内存记录器
	writeClipboard func(string)
}

// NewEditorController 初始化包含默认语言插件与全量快捷键的编辑器控制器
func NewEditorController(plugins []*LanguagePlugin) *EditorController {
	if len(plugins) == 0 {
		plugins = CreateLanguagePlugins()
	}
	ctrl := &EditorController{
		Plugins:            plugins,
		ActivePlugin:       plugins[0],
		SelectedLabel:      plugins[0].Label,
		Keymap:             LoadKeymapConfig(),
		LastActionTitle:    "就绪",
		OutlineActiveIndex: -1,
		// 默认直接写 macOS 系统剪贴板，使复制内容可粘贴到其它应用
		writeClipboard: func(payload string) { mygo.Clipboard.WriteText(payload) },
	}
	buf := editor.NewBuffer(ctrl.ActivePlugin.Sample)
	ctrl.EditorState = &editor.State{
		Buffer:         buf,
		LineNumbers:    editor.LineNumbersOn,
		WrapGuides:     []int{100},
		KeepScrollbars: true,
		Font:           ui.Font{Size: 13.5},
		LineHeight:     1.55,
	}
	buf.SetLanguage(EditorLanguageForPlugin(ctrl.ActivePlugin, ctrl.currentSnapshot))
	ctrl.SyncAnalysis()
	return ctrl
}

// currentSnapshot 返回当前最新语言分析快照供 MyGo Highlighter 接口查询
func (c *EditorController) currentSnapshot() *LanguageSnapshot {
	return c.snapshot
}

// CurrentSelections 将 MyGo 编辑器的选区列表转换为控制器使用的 Selection 切片
func (c *EditorController) CurrentSelections() []Selection {
	raw := c.EditorState.Selections()
	out := make([]Selection, len(raw))
	for i, s := range raw {
		out[i] = Selection{Anchor: s.Anchor, Head: s.Head}
	}
	return NormalizeSelections(out, c.EditorState.Buffer.String())
}

// applySelections 将标准 Selection 切片写回 MyGo 编辑器（自动滚动可见）
func (c *EditorController) applySelections(sels []Selection) {
	edSels := make([]editor.Selection, len(sels))
	for i, s := range sels {
		edSels[i] = editor.Selection{Anchor: s.Anchor, Head: s.Head}
	}
	c.EditorState.SetSelections(edSels...)
	c.lastSels = slices.Clone(sels)
}

// applyMinimalEdit 将编辑后的新文本以最小差异区间写入 Buffer（保留单步 Undo）并同步新选区
func (c *EditorController) applyMinimalEdit(newText string, nextSels []Selection) {
	buf := c.EditorState.Buffer
	oldText := buf.String()
	if oldText != newText {
		prefix := 0
		limit := min(len(oldText), len(newText))
		for prefix < limit && oldText[prefix] == newText[prefix] {
			prefix++
		}
		// 将公共前缀回退到完整 UTF-8 边界
		prefix = ClampOffset(prefix, oldText)
		oldSuffix := len(oldText)
		newSuffix := len(newText)
		for oldSuffix > prefix && newSuffix > prefix && oldText[oldSuffix-1] == newText[newSuffix-1] {
			oldSuffix--
			newSuffix--
		}
		// 将后缀边界对齐到完整 UTF-8 字符起点
		oldSuffix = ClampOffset(oldSuffix, oldText)
		newSuffix = ClampOffset(newSuffix, newText)
		if oldSuffix < prefix {
			oldSuffix = prefix
		}
		if newSuffix < prefix {
			newSuffix = prefix
		}
		buf.Edit(editor.Edit{
			Start: prefix,
			End:   oldSuffix,
			Text:  newText[prefix:newSuffix],
		})
	}
	c.applySelections(nextSels)
}

// resetTransientStacks 清理除 keep 之外的所有可逆瞬态导航栈
func (c *EditorController) resetTransientStacks(keep string) {
	if keep != "column" {
		c.columnAnchor = nil
	}
	if keep != "selection" {
		c.selectionHistory = nil
	}
	if keep != "bracket" {
		c.bracketHistory = nil
	}
	if keep != "occurrence" {
		c.occurrenceHistory = nil
	}
}

// SyncAnalysis 在文档版本号、语言切换或光标发生变化时增量刷新 AST 与大纲
func (c *EditorController) SyncAnalysis() {
	ver := c.EditorState.Buffer.Version()
	if c.snapshot == nil || c.analyzedVersion != ver || c.analyzedLangID != c.ActivePlugin.ID {
		src := c.EditorState.Buffer.String()
		c.snapshot = c.ActivePlugin.Analyze(src)
		c.analyzedVersion = ver
		c.analyzedLangID = c.ActivePlugin.ID
		c.OutlineItems = c.snapshot.Outline
		c.resetTransientStacks("none")
	}
	curSels := c.CurrentSelections()
	if !selectionsEqual(curSels, c.lastSels) {
		c.lastSels = slices.Clone(curSels)
		c.resetTransientStacks("none")
	}
}

// selectionsEqual 判断两组选区切片是否完全一致
func selectionsEqual(a, b []Selection) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// CurrentCursorMeta 返回顶部状态栏所需的 1 基行列号、多光标数与当前 AST 节点名
func (c *EditorController) CurrentCursorMeta() (line1, col1, cursorCount int, nodeType string) {
	c.SyncAnalysis()
	text := c.EditorState.Buffer.String()
	sels := c.CurrentSelections()
	primary := sels[0]
	l, col := LineAndRuneCol(primary.Head, text)
	node := "text"
	if c.snapshot != nil && c.snapshot.NodeTypeFn != nil {
		node = c.snapshot.NodeTypeFn(primary.Ordered())
	}
	return l + 1, col + 1, len(sels), node
}

// SelectLanguageByLabel 切换当前激活语言并加载对应示例文档
func (c *EditorController) SelectLanguageByLabel(label string) {
	for _, p := range c.Plugins {
		if p.Label == label {
			c.ActivePlugin = p
			c.SelectedLabel = p.Label
			c.OutlineOpen = false
			c.RecordingCmd = ""
			c.EditorState.Buffer.Reset(p.Sample)
			c.EditorState.Buffer.SetLanguage(EditorLanguageForPlugin(p, c.currentSnapshot))
			c.applySelections([]Selection{Collapsed(0)})
			c.analyzedVersion = 0
			c.SyncAnalysis()
			c.LastActionTitle = "切换至 " + p.Label
			c.focusEditorReq = true
			return
		}
	}
}

// ResetSample 重置当前语言的示例文本、历史栈与大纲状态
func (c *EditorController) ResetSample() {
	c.OutlineOpen = false
	c.RecordingCmd = ""
	c.EditorState.Buffer.Set(c.ActivePlugin.Sample)
	c.applySelections([]Selection{Collapsed(0)})
	c.resetTransientStacks("none")
	c.SyncAnalysis()
	c.LastActionTitle = "已重置示例"
	c.focusEditorReq = true
}

// HandleEditorInput 拦截来自 MyGo 编辑器的原始键盘输入并按 IDEA 快捷键表分发
func (c *EditorController) HandleEditorInput(ev ui.InputEvent) bool {
	if c.RecordingCmd != "" {
		return true
	}
	// 系统「编辑」菜单的 Copy/Cut 以文本命令回传，同样需要走 IDEA 的按行语义，
	// 否则会被原生文本系统按「无选区即空操作」吃掉
	if ev.Kind == ui.InputCommand {
		switch ev.Text {
		case "copy":
			return c.ExecuteCommand(CmdCopy, false, false)
		case "cut":
			return c.ExecuteCommand(CmdCut, false, false)
		}
		return false
	}
	if ev.Kind != ui.InputKeyDown {
		return false
	}
	matched, ok := MatchCommand(c.Keymap, ev, c.ActivePlugin.Capabilities)
	if !ok {
		return false
	}
	if matched.CommandID == CmdCollapseToSingleCursor {
		return c.ExecuteCommand(CmdCollapseToSingleCursor, false, false)
	}
	return c.ExecuteCommand(matched.CommandID, matched.ExtendSelection, false)
}

// writeClipboardText 通过端口把文本写入系统剪贴板，未安装端口时静默跳过
func (c *EditorController) writeClipboardText(payload string) {
	if c.writeClipboard == nil {
		return
	}
	c.writeClipboard(payload)
}

// ExecuteCommand 执行指定的 IDEA 风格编辑/导航命令，并返回是否实际消费了事件
func (c *EditorController) ExecuteCommand(id CommandID, extendSelection, fromSidebar bool) bool {
	if !IsCommandEnabled(id, c.ActivePlugin.Capabilities) {
		return false
	}
	c.SyncAnalysis()
	spec, _ := GetCommandSpec(id)
	text := c.EditorState.Buffer.String()
	sels := c.CurrentSelections()
	primary := sels[0]

	if fromSidebar {
		c.focusEditorReq = true
	}

	switch id {
	case CmdOpenFind:
		c.OutlineOpen = false
		c.EditorState.Run(editor.Find)
		c.LastActionTitle = spec.Title
		return true

	case CmdOpenReplace:
		c.OutlineOpen = false
		c.EditorState.Run(editor.FindReplace)
		c.LastActionTitle = spec.Title
		return true

	case CmdGotoLine:
		c.OutlineOpen = false
		c.EditorState.Run(editor.GoToLine)
		c.LastActionTitle = spec.Title
		return true

	case CmdShowOutline:
		if len(c.OutlineItems) == 0 {
			c.OutlineOpen = false
			c.LastActionTitle = "当前文档无大纲"
			return true
		}
		c.OutlineOpen = !c.OutlineOpen
		if c.OutlineOpen {
			idx := ComputeActiveOutlineIndex(c.OutlineItems, primary.Head)
			if idx < 0 {
				idx = 0
			}
			c.OutlineActiveIndex = idx
		} else {
			c.focusEditorReq = true
		}
		c.LastActionTitle = spec.Title
		return true

	case CmdCollapseToSingleCursor:
		if c.OutlineOpen {
			c.OutlineOpen = false
			c.focusEditorReq = true
			c.LastActionTitle = "关闭大纲"
			return true
		}
		if c.EditorState.Run(editor.Cancel) {
			c.resetTransientStacks("none")
			c.lastSels = c.CurrentSelections()
			c.LastActionTitle = spec.Title
			return true
		}
		return false

	// 光标与词导航（支持 Shift 扩选叠加）
	case CmdMoveToLineStart:
		c.resetTransientStacks("none")
		c.applySelections(MoveToLineStart(text, sels, extendSelection))
	case CmdMoveToLineEnd:
		c.resetTransientStacks("none")
		c.applySelections(MoveToLineEnd(text, sels, extendSelection))
	case CmdMoveToFileStart:
		c.resetTransientStacks("none")
		c.applySelections(MoveToFileStart(text, sels, extendSelection))
	case CmdMoveToFileEnd:
		c.resetTransientStacks("none")
		c.applySelections(MoveToFileEnd(text, sels, extendSelection))
	case CmdMoveWordLeft:
		c.resetTransientStacks("none")
		c.applySelections(MoveWordLeft(text, sels, extendSelection))
	case CmdMoveWordRight:
		c.resetTransientStacks("none")
		c.applySelections(MoveWordRight(text, sels, extendSelection))

	// 行编辑
	case CmdCopy:
		// 复制不改变文本与光标，只把提取结果交给系统剪贴板
		c.writeClipboardText(ExtractClipboardText(text, sels))
	case CmdCut:
		// 先按与复制完全一致的规则写剪贴板，再删除文本，保证一次 Cmd+Z 可回退
		clipText, cutRes := CutSelections(text, sels)
		c.writeClipboardText(clipText)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(cutRes.Text, cutRes.Selections)
	case CmdDeleteLine:
		res := DeleteLines(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdDuplicateLine:
		res := DuplicateLines(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdSplitLine:
		res := SplitLines(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdJoinLines:
		res := JoinLines(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdInsertLineBelow:
		res := InsertLineBelow(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdInsertLineAbove:
		res := InsertLineAbove(text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdMoveLineUp:
		res := MoveLines(-1, text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdMoveLineDown:
		res := MoveLines(1, text, sels)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdToggleLineComment:
		res := ToggleLineComments(text, sels, c.ActivePlugin.CommentPrefix)
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
	case CmdFormatCode:
		if c.snapshot == nil || c.snapshot.FormatFn == nil {
			return false
		}
		res, msg, err := c.snapshot.FormatFn(text, sels)
		if err != nil {
			c.LastActionTitle = msg
			return true
		}
		c.resetTransientStacks("none")
		c.applyMinimalEdit(res.Text, res.Selections)
		c.SyncAnalysis()
		c.LastActionTitle = msg
		return true

	// 多光标（可逆列锚点与匹配项栈）
	case CmdCloneCaretBelow, CmdCloneCaretAbove:
		dir := -1
		if id == CmdCloneCaretBelow {
			dir = 1
		}
		nextSels, nextAnchor := UpdateColumnCarets(dir, text, sels, c.columnAnchor)
		c.resetTransientStacks("column")
		c.columnAnchor = &nextAnchor
		c.applySelections(nextSels)

	case CmdSelectNextOccurrence:
		nextSels := SelectNextOccurrence(text, sels)
		c.resetTransientStacks("occurrence")
		if !selectionsEqual(nextSels, sels) {
			c.occurrenceHistory = append(c.occurrenceHistory, slices.Clone(sels))
			c.applySelections(nextSels)
		}

	case CmdUnselectOccurrence:
		c.resetTransientStacks("occurrence")
		var nextSels []Selection
		if n := len(c.occurrenceHistory); n > 0 {
			nextSels = c.occurrenceHistory[n-1]
			c.occurrenceHistory = c.occurrenceHistory[:n-1]
		} else if len(sels) > 1 {
			nextSels = sels[:len(sels)-1]
		} else if !primary.Empty() {
			nextSels = []Selection{Collapsed(primary.Head)}
		} else {
			nextSels = sels
		}
		c.applySelections(nextSels)

	case CmdSelectAllOccurrences:
		c.resetTransientStacks("none")
		c.applySelections(SelectAllOccurrences(text, sels))

	// AST 扩缩选区、括号栈与大纲导航
	case CmdExpandSelection:
		var astScopes, nonCode []TextRange
		if c.snapshot != nil {
			if c.snapshot.AstScopesFn != nil {
				astScopes = c.snapshot.AstScopesFn(primary.Ordered())
			}
			nonCode = c.snapshot.NonCode
		}
		expanded := ComputeExpandedSelection(text, primary, astScopes, nonCode)
		c.resetTransientStacks("selection")
		if expanded != primary {
			c.selectionHistory = append(c.selectionHistory, primary)
			c.applySelections([]Selection{expanded})
		}

	case CmdShrinkSelection:
		c.resetTransientStacks("selection")
		if n := len(c.selectionHistory); n > 0 {
			prev := c.selectionHistory[n-1]
			c.selectionHistory = c.selectionHistory[:n-1]
			c.applySelections([]Selection{prev})
		}

	case CmdJumpToEnclosingOpenBracket:
		var nonCode []TextRange
		if c.snapshot != nil {
			nonCode = c.snapshot.NonCode
		}
		openOff, ok := FindEnclosingOpenBracket(primary.Head, text, nonCode)
		c.resetTransientStacks("bracket")
		if ok {
			c.bracketHistory = append(c.bracketHistory, primary)
			nextSel := Collapsed(openOff)
			if extendSelection {
				nextSel = Selection{Anchor: primary.Anchor, Head: openOff}
			}
			c.applySelections([]Selection{nextSel})
		}

	case CmdJumpToInnerBracket:
		c.resetTransientStacks("bracket")
		if n := len(c.bracketHistory); n > 0 {
			prev := c.bracketHistory[n-1]
			c.bracketHistory = c.bracketHistory[:n-1]
			c.applySelections([]Selection{prev})
		}

	case CmdJumpToMatchingBracket:
		var nonCode []TextRange
		if c.snapshot != nil {
			nonCode = c.snapshot.NonCode
		}
		c.resetTransientStacks("none")
		if matchOff, ok := FindMatchingBracketOffset(primary.Head, text, nonCode); ok {
			nextSel := Collapsed(matchOff)
			if extendSelection {
				nextSel = Selection{Anchor: primary.Anchor, Head: matchOff}
			}
			c.applySelections([]Selection{nextSel})
		}

	case CmdPrevOutlineItem:
		c.resetTransientStacks("none")
		for i := len(c.OutlineItems) - 1; i >= 0; i-- {
			if c.OutlineItems[i].Offset < primary.Head {
				c.applySelections([]Selection{Collapsed(c.OutlineItems[i].Offset)})
				break
			}
		}

	case CmdNextOutlineItem:
		c.resetTransientStacks("none")
		for _, item := range c.OutlineItems {
			if item.Offset > primary.Head {
				c.applySelections([]Selection{Collapsed(item.Offset)})
				break
			}
		}
	}

	c.SyncAnalysis()
	title := CommandTitle(spec, c.ActivePlugin.Capabilities)
	if extendSelection {
		title += "（选中）"
	}
	c.LastActionTitle = title
	return true
}

// JumpToOutlineItem 从大纲弹窗选中条目并跳转至对应偏移
func (c *EditorController) JumpToOutlineItem(idx int) {
	if idx < 0 || idx >= len(c.OutlineItems) {
		return
	}
	item := c.OutlineItems[idx]
	c.OutlineOpen = false
	c.resetTransientStacks("none")
	c.applySelections([]Selection{Collapsed(item.Offset)})
	c.SyncAnalysis()
	c.LastActionTitle = "跳转到 " + item.Name
	c.focusEditorReq = true
}

// StartRecording 开启指定命令的快捷键录制模式并请求焦点到捕获框
func (c *EditorController) StartRecording(id CommandID) {
	c.RecordingCmd = id
	c.focusRecordReq = true
}

// CancelRecording 取消当前快捷键录制并把焦点还给编辑器
func (c *EditorController) CancelRecording() {
	c.RecordingCmd = ""
	c.focusEditorReq = true
}

// ClearBinding 删除指定命令的快捷键绑定并持久化保存
func (c *EditorController) ClearBinding(id CommandID) {
	delete(c.Keymap.Bindings, id)
	c.RecordingCmd = ""
	SaveKeymapConfig(c.Keymap)
	c.focusEditorReq = true
}

// FinishRecording 保存录制到的物理按键绑定并退出录制状态
func (c *EditorController) FinishRecording(id CommandID, b KeyBinding) {
	if c.Keymap.Bindings == nil {
		c.Keymap.Bindings = make(map[CommandID]KeyBinding)
	}
	c.Keymap.Bindings[id] = b
	c.RecordingCmd = ""
	SaveKeymapConfig(c.Keymap)
	c.focusEditorReq = true
}

// ResetDefaultKeymap 恢复全部 35 条默认快捷键设置
func (c *EditorController) ResetDefaultKeymap() {
	c.RecordingCmd = ""
	c.Keymap = CreateDefaultKeymapConfig()
	SaveKeymapConfig(c.Keymap)
	c.LastActionTitle = "已恢复默认快捷键"
	c.focusEditorReq = true
}

// ClearAllKeymap 清空全部快捷键与跳转选中修饰键
func (c *EditorController) ClearAllKeymap() {
	c.RecordingCmd = ""
	c.Keymap = CreateEmptyKeymapConfig()
	SaveKeymapConfig(c.Keymap)
	c.LastActionTitle = "已清空全部快捷键"
	c.focusEditorReq = true
}

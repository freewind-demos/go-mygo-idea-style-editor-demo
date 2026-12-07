package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// CommandID 表示编辑器支持的 35 个标准 IDEA 风格命令标识
type CommandID string

// 定义全部 35 个编辑器命令常量
const (
	CmdCollapseToSingleCursor     CommandID = "collapseToSingleCursor"
	CmdCopy                       CommandID = "copy"
	CmdCut                        CommandID = "cut"
	CmdMoveToLineStart            CommandID = "moveToLineStart"
	CmdMoveToLineEnd              CommandID = "moveToLineEnd"
	CmdMoveToFileStart            CommandID = "moveToFileStart"
	CmdMoveToFileEnd              CommandID = "moveToFileEnd"
	CmdMoveWordLeft               CommandID = "moveWordLeft"
	CmdMoveWordRight              CommandID = "moveWordRight"
	CmdGotoLine                   CommandID = "gotoLine"
	CmdDeleteLine                 CommandID = "deleteLine"
	CmdDuplicateLine              CommandID = "duplicateLine"
	CmdSplitLine                  CommandID = "splitLine"
	CmdJoinLines                  CommandID = "joinLines"
	CmdInsertLineBelow            CommandID = "insertLineBelow"
	CmdInsertLineAbove            CommandID = "insertLineAbove"
	CmdMoveLineUp                 CommandID = "moveLineUp"
	CmdMoveLineDown               CommandID = "moveLineDown"
	CmdToggleLineComment          CommandID = "toggleLineComment"
	CmdFormatCode                 CommandID = "formatCode"
	CmdCloneCaretBelow            CommandID = "cloneCaretBelow"
	CmdCloneCaretAbove            CommandID = "cloneCaretAbove"
	CmdSelectNextOccurrence       CommandID = "selectNextOccurrence"
	CmdUnselectOccurrence         CommandID = "unselectOccurrence"
	CmdSelectAllOccurrences       CommandID = "selectAllOccurrences"
	CmdExpandSelection            CommandID = "expandSelection"
	CmdShrinkSelection            CommandID = "shrinkSelection"
	CmdJumpToEnclosingOpenBracket CommandID = "jumpToEnclosingOpenBracket"
	CmdJumpToInnerBracket         CommandID = "jumpToInnerBracket"
	CmdJumpToMatchingBracket      CommandID = "jumpToMatchingBracket"
	CmdShowOutline                CommandID = "showOutline"
	CmdPrevOutlineItem            CommandID = "prevOutlineItem"
	CmdNextOutlineItem            CommandID = "nextOutlineItem"
	CmdOpenFind                   CommandID = "openFind"
	CmdOpenReplace                CommandID = "openReplace"
)

// CommandGroup 表示右侧栏命令分组名称
type CommandGroup string

// 按界面展示顺序定义命令分组常量
const (
	GroupGeneral    CommandGroup = "通用控制"
	GroupNavigation CommandGroup = "光标与词导航"
	GroupLineEdit   CommandGroup = "行编辑"
	GroupMultiCaret CommandGroup = "多光标"
	GroupASTBracket CommandGroup = "AST 与括号"
	GroupSearch     CommandGroup = "查找与替换"
)

// CommandGroupOrder 定义右侧命令面板中各分组的固定渲染顺序
var CommandGroupOrder = []CommandGroup{
	GroupNavigation,
	GroupLineEdit,
	GroupMultiCaret,
	GroupASTBracket,
	GroupSearch,
}

// LanguageCapability 表示语言插件可提供的语义能力标识
type LanguageCapability string

// 定义四种可裁剪的语言语义能力
const (
	CapComment LanguageCapability = "comment"
	CapOutline LanguageCapability = "outline"
	CapAST     LanguageCapability = "ast"
	CapFormat  LanguageCapability = "format"
)

// KeyBinding 描述一条物理/逻辑按键绑定及展示标签
type KeyBinding struct {
	// Key 保存 MyGo 逻辑按键枚举，供快捷键匹配与窗口快捷键注册使用
	Key ui.Key `json:"key"`
	// Code 保存物理键位扫描码（USB HID Usage），区分键盘物理位置
	Code ui.KeyCode `json:"code"`
	// Mods 保存修饰键位掩码（Shift/Ctrl/Alt/Super）
	Mods ui.Modifiers `json:"mods"`
	// KeyLabel 保存主按键的可读展示符号，例如 "←"、"↩"、"["、"F12"
	KeyLabel string `json:"keyLabel"`
}

// CommandSpec 描述单条命令的元数据与默认按键绑定
type CommandSpec struct {
	// ID 为命令唯一标识符
	ID CommandID
	// Group 为所属界面分组
	Group CommandGroup
	// Title 为启用 AST 时的标准中文名称
	Title string
	// PlainTitle 为纯文本降级模式下展示的简化名称（可选）
	PlainTitle string
	// DefaultBinding 为 macOS 下的默认 IDEA 快捷键
	DefaultBinding KeyBinding
	// SupportsShiftExtend 表示该命令是否支持叠加“跳转选中修饰键”扩选
	SupportsShiftExtend bool
	// RequiresEditorFocus 表示该命令是否仅在编辑器获得焦点时生效
	RequiresEditorFocus bool
	// RequiredCap 指定命令依赖的语言能力，为空表示所有模式通用
	RequiredCap LanguageCapability
}

// KeymapConfig 保存用户当前的全部命令绑定与跳转选中修饰键配置
type KeymapConfig struct {
	// Bindings 按命令 ID 存储当前生效的快捷键绑定
	Bindings map[CommandID]KeyBinding `json:"bindings"`
	// HasSelectionMod 标记是否启用“跳转时同时选中”修饰键
	HasSelectionMod bool `json:"hasSelectionMod"`
	// SelectionMod 指定用于叠加扩选的修饰键（默认为 ui.Shift）
	SelectionMod ui.Modifiers `json:"selectionMod"`
}

// MatchedCommand 表示一次键盘事件匹配到的目标命令与是否叠加扩选
type MatchedCommand struct {
	CommandID       CommandID
	ExtendSelection bool
}

// CancelKeyPreset 表示“取消选区/多光标”下拉框提供的预设按键项
type CancelKeyPreset struct {
	ID      string
	Label   string
	Binding *KeyBinding
}

// kb 为内部构造 KeyBinding 的便捷函数
func kb(key ui.Key, code ui.KeyCode, mods ui.Modifiers, label string) KeyBinding {
	return KeyBinding{Key: key, Code: code, Mods: mods, KeyLabel: label}
}

// CommandSpecs 为全量 35 条命令的单一事实来源（SSOT）
var CommandSpecs = []CommandSpec{
	// 通用控制（在侧边栏顶部独立控件区域渲染）
	{
		ID:                  CmdCollapseToSingleCursor,
		Group:               GroupGeneral,
		Title:               "取消选区/多光标",
		DefaultBinding:      kb(ui.KeyEscape, ui.CodeEscape, 0, "⎋"),
		RequiresEditorFocus: true,
	},

	// 光标与词导航
	{
		ID:                  CmdMoveToLineStart,
		Group:               GroupNavigation,
		Title:               "跳到行首",
		DefaultBinding:      kb(ui.KeyLeft, ui.CodeArrowLeft, ui.Cmd, "←"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveToLineEnd,
		Group:               GroupNavigation,
		Title:               "跳到行尾",
		DefaultBinding:      kb(ui.KeyRight, ui.CodeArrowRight, ui.Cmd, "→"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveToFileStart,
		Group:               GroupNavigation,
		Title:               "跳到文件头",
		DefaultBinding:      kb(ui.KeyUp, ui.CodeArrowUp, ui.Cmd, "↑"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveToFileEnd,
		Group:               GroupNavigation,
		Title:               "跳到文件尾",
		DefaultBinding:      kb(ui.KeyDown, ui.CodeArrowDown, ui.Cmd, "↓"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveWordLeft,
		Group:               GroupNavigation,
		Title:               "前跳一个词",
		DefaultBinding:      kb(ui.KeyLeft, ui.CodeArrowLeft, ui.Alt, "←"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveWordRight,
		Group:               GroupNavigation,
		Title:               "后跳一个词",
		DefaultBinding:      kb(ui.KeyRight, ui.CodeArrowRight, ui.Alt, "→"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdGotoLine,
		Group:               GroupNavigation,
		Title:               "跳转到指定行",
		DefaultBinding:      kb(ui.KeyG, ui.CodeKeyG, ui.Cmd, "G"),
		RequiresEditorFocus: false,
	},

	// 行编辑
	{
		ID:                  CmdCopy,
		Group:               GroupLineEdit,
		Title:               "复制行/选区",
		DefaultBinding:      kb(ui.KeyC, ui.CodeKeyC, ui.Cmd, "C"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdCut,
		Group:               GroupLineEdit,
		Title:               "剪切行/选区",
		DefaultBinding:      kb(ui.KeyX, ui.CodeKeyX, ui.Cmd, "X"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdDeleteLine,
		Group:               GroupLineEdit,
		Title:               "删除当前行",
		DefaultBinding:      kb(ui.KeyY, ui.CodeKeyY, ui.Cmd, "Y"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdDuplicateLine,
		Group:               GroupLineEdit,
		Title:               "复制行到下方",
		DefaultBinding:      kb(ui.KeyD, ui.CodeKeyD, ui.Cmd, "D"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdSplitLine,
		Group:               GroupLineEdit,
		Title:               "折成两行但光标不变",
		DefaultBinding:      kb(ui.KeyEnter, ui.CodeEnter, ui.Cmd, "↩"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdJoinLines,
		Group:               GroupLineEdit,
		Title:               "合并相邻两行",
		DefaultBinding:      kb(ui.KeyJ, ui.CodeKeyJ, ui.Shift|ui.Cmd, "J"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdInsertLineBelow,
		Group:               GroupLineEdit,
		Title:               "下方插入新行",
		DefaultBinding:      kb(ui.KeyEnter, ui.CodeEnter, ui.Shift, "↩"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdInsertLineAbove,
		Group:               GroupLineEdit,
		Title:               "上方插入新行",
		DefaultBinding:      kb(ui.KeyEnter, ui.CodeEnter, ui.Shift|ui.Cmd, "↩"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveLineUp,
		Group:               GroupLineEdit,
		Title:               "向上移动行",
		DefaultBinding:      kb(ui.KeyUp, ui.CodeArrowUp, ui.Alt, "↑"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdMoveLineDown,
		Group:               GroupLineEdit,
		Title:               "向下移动行",
		DefaultBinding:      kb(ui.KeyDown, ui.CodeArrowDown, ui.Alt, "↓"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdToggleLineComment,
		Group:               GroupLineEdit,
		Title:               "注释/取消注释",
		DefaultBinding:      kb(ui.KeySlash, ui.CodeSlash, ui.Cmd, "/"),
		RequiresEditorFocus: true,
		RequiredCap:         CapComment,
	},
	{
		ID:                  CmdFormatCode,
		Group:               GroupLineEdit,
		Title:               "格式化代码",
		DefaultBinding:      kb(ui.KeyL, ui.CodeKeyL, ui.Alt|ui.Cmd, "L"),
		RequiresEditorFocus: true,
		RequiredCap:         CapFormat,
	},

	// 多光标
	{
		ID:                  CmdCloneCaretBelow,
		Group:               GroupMultiCaret,
		Title:               "向下增/收列光标",
		DefaultBinding:      kb(ui.KeyDown, ui.CodeArrowDown, ui.Ctrl|ui.Shift, "↓"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdCloneCaretAbove,
		Group:               GroupMultiCaret,
		Title:               "向上增/收列光标",
		DefaultBinding:      kb(ui.KeyUp, ui.CodeArrowUp, ui.Ctrl|ui.Shift, "↑"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdSelectNextOccurrence,
		Group:               GroupMultiCaret,
		Title:               "选中下一个匹配",
		DefaultBinding:      kb(ui.KeyG, ui.CodeKeyG, ui.Ctrl, "G"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdUnselectOccurrence,
		Group:               GroupMultiCaret,
		Title:               "回退上一个匹配",
		DefaultBinding:      kb(ui.KeyG, ui.CodeKeyG, ui.Ctrl|ui.Shift, "G"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdSelectAllOccurrences,
		Group:               GroupMultiCaret,
		Title:               "选中全部匹配",
		DefaultBinding:      kb(ui.KeyG, ui.CodeKeyG, ui.Ctrl|ui.Cmd, "G"),
		RequiresEditorFocus: true,
	},

	// AST 与括号
	{
		ID:                  CmdExpandSelection,
		Group:               GroupASTBracket,
		Title:               "AST 扩大选区",
		PlainTitle:          "扩大选区",
		DefaultBinding:      kb(ui.KeyE, ui.CodeKeyE, ui.Cmd, "E"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdShrinkSelection,
		Group:               GroupASTBracket,
		Title:               "AST 缩小选区",
		PlainTitle:          "缩小选区",
		DefaultBinding:      kb(ui.KeyE, ui.CodeKeyE, ui.Shift|ui.Cmd, "E"),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdJumpToEnclosingOpenBracket,
		Group:               GroupASTBracket,
		Title:               "跳到外层左括号",
		DefaultBinding:      kb(ui.KeyBracketLeft, ui.CodeBracketLeft, ui.Cmd, "["),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdJumpToInnerBracket,
		Group:               GroupASTBracket,
		Title:               "内收左括号",
		DefaultBinding:      kb(ui.KeyBracketLeft, ui.CodeBracketLeft, ui.Shift|ui.Cmd, "["),
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdJumpToMatchingBracket,
		Group:               GroupASTBracket,
		Title:               "跳到匹配括号",
		DefaultBinding:      kb(ui.KeyBracketRight, ui.CodeBracketRight, ui.Cmd, "]"),
		SupportsShiftExtend: true,
		RequiresEditorFocus: true,
	},
	{
		ID:                  CmdShowOutline,
		Group:               GroupASTBracket,
		Title:               "显示大纲",
		DefaultBinding:      kb(ui.KeyF12, ui.CodeF12, ui.Cmd, "F12"),
		RequiresEditorFocus: false,
		RequiredCap:         CapOutline,
	},
	{
		ID:                  CmdPrevOutlineItem,
		Group:               GroupASTBracket,
		Title:               "上一个大纲字段",
		DefaultBinding:      kb(ui.KeyUp, ui.CodeArrowUp, ui.Ctrl, "↑"),
		RequiresEditorFocus: true,
		RequiredCap:         CapOutline,
	},
	{
		ID:                  CmdNextOutlineItem,
		Group:               GroupASTBracket,
		Title:               "下一个大纲字段",
		DefaultBinding:      kb(ui.KeyDown, ui.CodeArrowDown, ui.Ctrl, "↓"),
		RequiresEditorFocus: true,
		RequiredCap:         CapOutline,
	},

	// 查找与替换
	{
		ID:                  CmdOpenFind,
		Group:               GroupSearch,
		Title:               "查找",
		DefaultBinding:      kb(ui.KeyF, ui.CodeKeyF, ui.Cmd, "F"),
		RequiresEditorFocus: false,
	},
	{
		ID:                  CmdOpenReplace,
		Group:               GroupSearch,
		Title:               "替换",
		DefaultBinding:      kb(ui.KeyR, ui.CodeKeyR, ui.Cmd, "R"),
		RequiresEditorFocus: false,
	},
}

// commandSpecMap 为按命令 ID 索引元数据提供的只读查找表
var commandSpecMap = func() map[CommandID]CommandSpec {
	m := make(map[CommandID]CommandSpec, len(CommandSpecs))
	for _, spec := range CommandSpecs {
		m[spec.ID] = spec
	}
	return m
}()

// GetCommandSpec 根据命令 ID 返回规范条目
func GetCommandSpec(id CommandID) (CommandSpec, bool) {
	spec, ok := commandSpecMap[id]
	return spec, ok
}

// CommandTitle 根据当前语言是否支持 AST 返回最贴合的中文标题
func CommandTitle(spec CommandSpec, caps map[LanguageCapability]bool) string {
	if !caps[CapAST] && spec.PlainTitle != "" {
		return spec.PlainTitle
	}
	return spec.Title
}

// IsCommandEnabled 判断指定命令在当前语言能力集合下是否启用
func IsCommandEnabled(id CommandID, caps map[LanguageCapability]bool) bool {
	spec, ok := commandSpecMap[id]
	if !ok {
		return false
	}
	if spec.RequiredCap == "" {
		return true
	}
	return caps[spec.RequiredCap]
}

// CreateDefaultKeymapConfig 构造包含全部 35 条 macOS IDEA 默认快捷键的初始配置
func CreateDefaultKeymapConfig() KeymapConfig {
	bindings := make(map[CommandID]KeyBinding, len(CommandSpecs))
	for _, spec := range CommandSpecs {
		bindings[spec.ID] = spec.DefaultBinding
	}
	return KeymapConfig{
		Bindings:        bindings,
		HasSelectionMod: true,
		SelectionMod:    ui.Shift,
	}
}

// CreateEmptyKeymapConfig 构造清空所有快捷键与跳转选中修饰键的空白配置
func CreateEmptyKeymapConfig() KeymapConfig {
	return KeymapConfig{
		Bindings:        make(map[CommandID]KeyBinding),
		HasSelectionMod: false,
		SelectionMod:    0,
	}
}

// CancelKeyPresets 提供“取消选区/多光标”下拉框所需的预设项
var CancelKeyPresets = []CancelKeyPreset{
	{ID: "escape", Label: "⎋ Esc", Binding: ptrBinding(kb(ui.KeyEscape, ui.CodeEscape, 0, "⎋"))},
	{ID: "ctrl_escape", Label: "⌃⎋", Binding: ptrBinding(kb(ui.KeyEscape, ui.CodeEscape, ui.Ctrl, "⎋"))},
	{ID: "alt_escape", Label: "⌥⎋", Binding: ptrBinding(kb(ui.KeyEscape, ui.CodeEscape, ui.Alt, "⎋"))},
	{ID: "shift_escape", Label: "⇧⎋", Binding: ptrBinding(kb(ui.KeyEscape, ui.CodeEscape, ui.Shift, "⎋"))},
	{ID: "none", Label: "无（关闭）", Binding: nil},
}

// ptrBinding 返回 KeyBinding 值拷贝的指针
func ptrBinding(b KeyBinding) *KeyBinding { return &b }

// SelectionModLabel 将修饰键格式化为“跳转时同时选中”下拉选项文本
func SelectionModLabel(has bool, mod ui.Modifiers) string {
	if !has || mod == 0 {
		return "无（关闭）"
	}
	switch mod {
	case ui.Shift:
		return "⇧ Shift"
	case ui.Ctrl:
		return "⌃ Control"
	case ui.Alt:
		return "⌥ Option"
	case ui.Cmd:
		return "⌘ Command"
	default:
		return FormatModifiers(mod)
	}
}

// ParseSelectionModLabel 根据下拉展示文本解析对应的修饰键配置
func ParseSelectionModLabel(label string) (bool, ui.Modifiers) {
	switch label {
	case "⇧ Shift":
		return true, ui.Shift
	case "⌃ Control":
		return true, ui.Ctrl
	case "⌥ Option":
		return true, ui.Alt
	case "⌘ Command":
		return true, ui.Cmd
	default:
		return false, 0
	}
}

// FormatModifiers 按 macOS 习惯顺序 ⌃⌥⇧⌘ 渲染修饰键符号
func FormatModifiers(mods ui.Modifiers) string {
	var b strings.Builder
	if mods&ui.Ctrl != 0 {
		b.WriteString("⌃")
	}
	if mods&ui.Alt != 0 {
		b.WriteString("⌥")
	}
	if mods&ui.Shift != 0 {
		b.WriteString("⇧")
	}
	if mods&ui.Cmd != 0 {
		b.WriteString("⌘")
	}
	return b.String()
}

// FormatKeyBinding 将单条快捷键渲染为类似 "⇧⌘[" 的可读标签
func FormatKeyBinding(binding KeyBinding) string {
	label := binding.KeyLabel
	if label == "" {
		label = ReadableKeyLabel(binding.Key, binding.Code)
	}
	return FormatModifiers(binding.Mods) + label
}

// ReadableKeyLabel 将 MyGo 的 ui.Key 或 ui.KeyCode 转换为简洁按键标签
func ReadableKeyLabel(key ui.Key, code ui.KeyCode) string {
	// 优先处理常见功能键与符号键
	special := map[ui.Key]string{
		ui.KeyEnter:        "↩",
		ui.KeyEscape:       "⎋",
		ui.KeyTab:          "⇥",
		ui.KeySpace:        "Space",
		ui.KeyBackspace:    "⌫",
		ui.KeyDelete:       "⌦",
		ui.KeyLeft:         "←",
		ui.KeyRight:        "→",
		ui.KeyUp:           "↑",
		ui.KeyDown:         "↓",
		ui.KeyHome:         "↖",
		ui.KeyEnd:          "↘",
		ui.KeyPageUp:       "⇞",
		ui.KeyPageDown:     "⇟",
		ui.KeyBracketLeft:  "[",
		ui.KeyBracketRight: "]",
		ui.KeyComma:        ",",
		ui.KeyPeriod:       ".",
		ui.KeySlash:        "/",
		ui.KeyBackslash:    "\\",
		ui.KeySemicolon:    ";",
		ui.KeyQuote:        "'",
		ui.KeyMinus:        "-",
		ui.KeyEqual:        "=",
		ui.KeyBackquote:    "`",
	}
	if s, ok := special[key]; ok {
		return s
	}
	if key >= ui.KeyA && key <= ui.KeyZ {
		return string(rune('A' + (key - ui.KeyA)))
	}
	if key >= ui.Key0 && key <= ui.Key9 {
		return string(rune('0' + (key - ui.Key0)))
	}
	if key >= ui.KeyF1 && key <= ui.KeyF12 {
		return fmt.Sprintf("F%d", int(key-ui.KeyF1)+1)
	}
	// 当仅拿到物理 KeyCode（例如跨布局字符键）时补充映射
	if code >= ui.CodeKeyA && code <= ui.CodeKeyZ {
		return string(rune('A' + (code - ui.CodeKeyA)))
	}
	return "?"
}

// isPureModifierEvent 判断输入事件是否仅为纯修饰键本身
func isPureModifierEvent(ev ui.InputEvent) bool {
	if ev.Key == ui.KeyUnknown && ev.Code == ui.CodeUnknown {
		return true
	}
	switch ev.Code {
	case ui.CodeShiftLeft, ui.CodeShiftRight,
		ui.CodeControlLeft, ui.CodeControlRight,
		ui.CodeAltLeft, ui.CodeAltRight,
		ui.CodeSuperLeft, ui.CodeSuperRight,
		ui.CodeCapsLock:
		return true
	}
	return ev.Key == ui.KeyUnknown
}

// BindingFromInputEvent 从一次真实按键事件生成可录制的 KeyBinding；纯修饰键返回 false
func BindingFromInputEvent(ev ui.InputEvent) (KeyBinding, bool) {
	if ev.Kind != ui.InputKeyDown || isPureModifierEvent(ev) {
		return KeyBinding{}, false
	}
	key := ev.Key
	if key == ui.KeyUnknown && ev.PhysicalKey != ui.KeyUnknown {
		key = ev.PhysicalKey
	}
	label := ReadableKeyLabel(key, ev.Code)
	return KeyBinding{
		Key:      key,
		Code:     ev.Code,
		Mods:     ev.Mods,
		KeyLabel: label,
	}, true
}

// IsSameKeyBinding 判断两条快捷键绑定是否指向同一个按键与修饰键组合
func IsSameKeyBinding(a, b KeyBinding) bool {
	if a.Mods != b.Mods {
		return false
	}
	// 双方均携带有效物理键码时优先按物理键位对比
	if a.Code != ui.CodeUnknown && b.Code != ui.CodeUnknown {
		return a.Code == b.Code
	}
	return a.Key != ui.KeyUnknown && a.Key == b.Key
}

// matchesEventKey 比较绑定主键与事件按键是否一致（兼容物理键码与逻辑键）
func matchesEventKey(binding KeyBinding, ev ui.InputEvent) bool {
	if binding.Code != ui.CodeUnknown && ev.Code != ui.CodeUnknown {
		return binding.Code == ev.Code
	}
	evKey := ev.Key
	if evKey == ui.KeyUnknown {
		evKey = ev.PhysicalKey
	}
	return binding.Key != ui.KeyUnknown && binding.Key == evKey
}

// MatchCommand 对物理键盘事件进行双阶段匹配：精确匹配优先，再尝试剥离跳转选中修饰键
func MatchCommand(cfg KeymapConfig, ev ui.InputEvent, caps map[LanguageCapability]bool) (MatchedCommand, bool) {
	if ev.Kind != ui.InputKeyDown || isPureModifierEvent(ev) {
		return MatchedCommand{}, false
	}
	// 第一阶段：精确匹配（确保 ⇧⌘[ 先命中“内收左括号”，而非拆成 ⌘[ + Shift）
	for _, spec := range CommandSpecs {
		if !IsCommandEnabled(spec.ID, caps) {
			continue
		}
		binding, exists := cfg.Bindings[spec.ID]
		if !exists {
			continue
		}
		if binding.Mods == ev.Mods && matchesEventKey(binding, ev) {
			return MatchedCommand{CommandID: spec.ID, ExtendSelection: false}, true
		}
	}
	// 第二阶段：剥离“跳转时同时选中”修饰键后匹配支持扩选的导航/括号命令
	if cfg.HasSelectionMod && cfg.SelectionMod != 0 && ev.Mods&cfg.SelectionMod != 0 {
		stripped := ev.Mods &^ cfg.SelectionMod
		for _, spec := range CommandSpecs {
			if !spec.SupportsShiftExtend || !IsCommandEnabled(spec.ID, caps) {
				continue
			}
			binding, exists := cfg.Bindings[spec.ID]
			if !exists {
				continue
			}
			// 若命令本身已包含该修饰键，则不允许再通过剥离命中
			if binding.Mods&cfg.SelectionMod != 0 {
				continue
			}
			if binding.Mods == stripped && matchesEventKey(binding, ev) {
				return MatchedCommand{CommandID: spec.ID, ExtendSelection: true}, true
			}
		}
	}
	return MatchedCommand{}, false
}

// FindConflicts 返回当前语言能力范围内与目标命令按键完全冲突的其他命令列表
func FindConflicts(cfg KeymapConfig, targetID CommandID, caps map[LanguageCapability]bool) []CommandID {
	if !IsCommandEnabled(targetID, caps) {
		return nil
	}
	target, ok := cfg.Bindings[targetID]
	if !ok {
		return nil
	}
	var conflicts []CommandID
	for _, spec := range CommandSpecs {
		if spec.ID == targetID || !IsCommandEnabled(spec.ID, caps) {
			continue
		}
		other, exists := cfg.Bindings[spec.ID]
		if exists && IsSameKeyBinding(target, other) {
			conflicts = append(conflicts, spec.ID)
		}
	}
	return conflicts
}

// findGoModRoot 从起始目录向上查找包含 go.mod 的仓库根目录
func findGoModRoot(startDir string) (string, bool) {
	dir := filepath.Clean(startDir)
	for dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

// keymapConfigPath 返回当前仓库根目录下的 keymap.json 持久化路径
func keymapConfigPath() (string, error) {
	// 1. 优先从可执行文件所在目录向上定位 go.mod，避免外部目录启动时写偏路径
	if exe, err := os.Executable(); err == nil {
		if root, ok := findGoModRoot(filepath.Dir(exe)); ok {
			return filepath.Join(root, "keymap.json"), nil
		}
	}
	// 2. 尝试从当前工作目录向上定位 go.mod
	if wd, err := os.Getwd(); err == nil {
		if root, ok := findGoModRoot(wd); ok {
			return filepath.Join(root, "keymap.json"), nil
		}
	}
	// 3. 回退到源码文件所在目录向上定位 go.mod
	if _, file, _, ok := runtime.Caller(0); ok {
		if root, found := findGoModRoot(filepath.Dir(file)); found {
			return filepath.Join(root, "keymap.json"), nil
		}
	}
	// 4. 最终回落到当前工作目录
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, "keymap.json"), nil
}

// autoRestoredCommands 列出旧配置文件可能缺失、但必须在加载时补齐的文本命令
// 它们对应 macOS 系统级 Copy/Cut，缺失会让无选区复制直接落到原生空操作
var autoRestoredCommands = []CommandID{CmdCopy, CmdCut}

// normalizeLoadedKeymap 为读到的配置补齐必需的文本命令与缺失的按键展示标签
// 只在内存里补，不写回磁盘，也不改动用户的 keymap.json；
// 除这两条文本命令外，其它命令被用户清空后仍保持清空状态。
func normalizeLoadedKeymap(loaded KeymapConfig, def KeymapConfig) KeymapConfig {
	if loaded.Bindings == nil {
		loaded.Bindings = map[CommandID]KeyBinding{}
	}
	for _, id := range autoRestoredCommands {
		if _, exists := loaded.Bindings[id]; !exists {
			loaded.Bindings[id] = def.Bindings[id]
		}
	}
	// 补齐早期版本写入时缺失的按键展示标签
	for id, b := range loaded.Bindings {
		if b.KeyLabel == "" {
			b.KeyLabel = ReadableKeyLabel(b.Key, b.Code)
			loaded.Bindings[id] = b
		}
	}
	return loaded
}

// LoadKeymapConfig 从仓库根目录 keymap.json 加载快捷键设置，若不存在则回退到默认配置
func LoadKeymapConfig() KeymapConfig {
	def := CreateDefaultKeymapConfig()
	path, err := keymapConfigPath()
	if err != nil {
		return def
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return def
	}
	var loaded KeymapConfig
	if err := json.Unmarshal(data, &loaded); err != nil {
		return def
	}
	return normalizeLoadedKeymap(loaded, def)
}

// SaveKeymapConfig 将当前快捷键配置序列化保存至仓库根目录 keymap.json
func SaveKeymapConfig(cfg KeymapConfig) {
	path, err := keymapConfigPath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	// 克隆后写入避免并发修改 map
	copied := KeymapConfig{
		Bindings:        make(map[CommandID]KeyBinding, len(cfg.Bindings)),
		HasSelectionMod: cfg.HasSelectionMod,
		SelectionMod:    cfg.SelectionMod,
	}
	for k, v := range cfg.Bindings {
		copied.Bindings[k] = v
	}
	data, err := json.MarshalIndent(copied, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o644)
}

// ConflictTooltip 生成冲突命令的中文提示文本
func ConflictTooltip(conflicts []CommandID, caps map[LanguageCapability]bool) string {
	if len(conflicts) == 0 {
		return ""
	}
	names := make([]string, 0, len(conflicts))
	for _, id := range conflicts {
		if spec, ok := GetCommandSpec(id); ok {
			names = append(names, CommandTitle(spec, caps))
		}
	}
	slices.Sort(names)
	return "与 " + strings.Join(names, "、") + " 冲突"
}

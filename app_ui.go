package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// EditorApp 封装原生 MyGo 桌面窗口的视图渲染与交互状态
type EditorApp struct {
	Ctrl        *EditorController
	editorHandle ui.Handle
	recordHandle ui.Handle
	outlineHandle ui.Handle
}

// NewEditorApp 创建绑定了编辑器控制器的 MyGo 界面应用实例
func NewEditorApp(ctrl *EditorController) *EditorApp {
	return &EditorApp{Ctrl: ctrl}
}

// Render 为 MyGo 每帧调用的主界面构建入口函数
func (a *EditorApp) Render(c *ui.Context) {
	t := c.Theme()
	a.Ctrl.SyncAnalysis()

	// 配置编辑器底层前置按键拦截，将 IDEA 快捷键分发给控制器
	a.Ctrl.EditorState.OnInput = a.Ctrl.HandleEditorInput

	// 非录制且非大纲弹窗打开时，注册全局面板级快捷键（支持焦点在工具栏或侧边栏时触发）
	if a.Ctrl.RecordingCmd == "" && !a.Ctrl.OutlineOpen {
		a.registerGlobalShortcuts(c)
	}

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		a.renderTopBar(c)
		ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
			a.renderEditorPane(c)
			a.renderKeymapSidebar(c)
		})
	})

	// 延迟到当前帧元素树构建完毕后处理焦点切换请求
	if a.Ctrl.focusEditorReq {
		a.Ctrl.focusEditorReq = false
		a.editorHandle.Focus(c)
	}
	if a.Ctrl.focusRecordReq {
		a.Ctrl.focusRecordReq = false
		a.recordHandle.Focus(c)
	}

	// 大纲弹窗采用原生 Modal 居中呈现，支持键盘上下导航与点击跳转
	a.renderOutlineModal(c)
}

// registerGlobalShortcuts 注册可在窗口任意焦点下触发的面板级命令快捷键
func (a *EditorApp) registerGlobalShortcuts(c *ui.Context) {
	panelCmds := []CommandID{CmdOpenFind, CmdOpenReplace, CmdGotoLine, CmdShowOutline}
	for _, id := range panelCmds {
		if !IsCommandEnabled(id, a.Ctrl.ActivePlugin.Capabilities) {
			continue
		}
		b, ok := a.Ctrl.Keymap.Bindings[id]
		if !ok || b.Key == ui.KeyUnknown {
			continue
		}
		cmdID := id
		c.OnWindowShortcut(b.Mods, b.Key, func() {
			a.Ctrl.ExecuteCommand(cmdID, false, false)
		})
	}
}

// renderTopBar 渲染顶部紧凑状态徽章与语言切换、操作按钮条
func (a *EditorApp) renderTopBar(c *ui.Context) {
	t := c.Theme()
	line, col, cursorCount, nodeType := a.Ctrl.CurrentCursorMeta()
	caps := a.Ctrl.ActivePlugin.Capabilities

	astLabel := fmt.Sprintf("AST: %s", nodeType)
	if !caps[CapAST] {
		astLabel = fmt.Sprintf("区间: %s", nodeType)
	}

	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		// 行列位置指标胶囊
		a.renderBadge(c, fmt.Sprintf("Ln %d, Col %d", line, col), t.Background, t.Text, t.Border)

		// 光标计数胶囊：多光标激活时采用强调色高亮提示
		if cursorCount > 1 {
			a.renderBadge(c, fmt.Sprintf("光标 %d", cursorCount), t.Accent, t.AccentText, t.Accent)
		} else {
			a.renderBadge(c, fmt.Sprintf("光标 %d", cursorCount), t.Background, t.TextMuted, t.Border)
		}

		// 当前光标所处的语法节点或文本层级提示
		a.renderBadge(c, astLabel, t.Background, t.TextMuted, t.Border)

		// 最近一次执行的命令回显
		ui.Text(c, a.Ctrl.LastActionTitle).FontSize(12).TextColor(t.TextMuted).SingleLine()

		ui.Spacer(c)

		// 语言模式下拉切换器
		langLabels := make([]string, len(a.Ctrl.Plugins))
		for i, p := range a.Ctrl.Plugins {
			langLabels[i] = p.Label
		}
		sel := ui.Select(c, &a.Ctrl.SelectedLabel, langLabels).KeepFocus()
		if sel.Changed() {
			a.Ctrl.SelectLanguageByLabel(a.Ctrl.SelectedLabel)
		}

		// 仅当当前语言启用大纲能力时显示大纲按钮
		if caps[CapOutline] {
			if ui.Button(c, "大纲").KeepFocus().Clicked() {
				a.Ctrl.ExecuteCommand(CmdShowOutline, false, true)
			}
		}
		if ui.Button(c, "查找").KeepFocus().Clicked() {
			a.Ctrl.ExecuteCommand(CmdOpenFind, false, true)
		}
		if ui.Button(c, "替换").KeepFocus().Clicked() {
			a.Ctrl.ExecuteCommand(CmdOpenReplace, false, true)
		}
		if ui.Button(c, "重置").KeepFocus().Clicked() {
			a.Ctrl.ResetSample()
		}
	})
}

// renderBadge 绘制顶部状态栏的小型圆角标签
func (a *EditorApp) renderBadge(c *ui.Context, text string, bg, fg, border ui.Color) {
	ui.Box(c).Padding(3, 8).Radius(6).Background(bg).Border(1, border).Children(func() {
		ui.Text(c, text).FontSize(11.5).TextColor(fg).SingleLine()
	})
}

// renderEditorPane 渲染左侧占满剩余空间的 MyGo GPU 代码编辑器画布
func (a *EditorApp) renderEditorPane(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).FillHeight().BorderWidth(0, 1, 0, 0).BorderColor(t.Border).Children(func() {
		ed := editor.View(c, a.Ctrl.EditorState).Bind(&a.editorHandle).Fill()
		ed.AutoFocus()
	})
}

// renderKeymapSidebar 渲染右侧紧凑命令与快捷键录制面板
func (a *EditorApp) renderKeymapSidebar(c *ui.Context) {
	t := c.Theme()
	caps := a.Ctrl.ActivePlugin.Capabilities

	ui.Column(c).Width(320).Shrink(0).FillHeight().Background(t.Surface).Children(func() {
		// 面板顶部：通用控制标题与清空/恢复默认操作
		ui.Row(c).FillWidth().Padding(10, 12).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
			ui.Text(c, string(GroupGeneral)).FontSize(12).Bold().TextColor(t.Text)
			ui.Spacer(c)
			if ui.Button(c, "清空全部").FontSize(11).Padding(3, 8).KeepFocus().Clicked() {
				a.Ctrl.ClearAllKeymap()
			}
			if ui.Button(c, "恢复默认").FontSize(11).Padding(3, 8).KeepFocus().Clicked() {
				a.Ctrl.ResetDefaultKeymap()
			}
		})

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Children(func() {
				// 跳转时同时选中控制符下拉配置
				selLabel := SelectionModLabel(a.Ctrl.Keymap.HasSelectionMod, a.Ctrl.Keymap.SelectionMod)
				selOpts := []string{"⇧ Shift", "⌃ Control", "⌥ Option", "⌘ Command", "无（关闭）"}
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "跳转时同时选中").FontSize(12).TextColor(t.Text).Grow(1).SingleLine()
					if ui.Select(c, &selLabel, selOpts).FontSize(11.5).KeepFocus().Changed() {
						has, mod := ParseSelectionModLabel(selLabel)
						a.Ctrl.Keymap.HasSelectionMod = has
						a.Ctrl.Keymap.SelectionMod = mod
						SaveKeymapConfig(a.Ctrl.Keymap)
						a.Ctrl.focusEditorReq = true
					}
				})

				// 取消选区/多光标命令与预设按键选择器
				cancelLabel := a.currentCancelPresetLabel()
				cancelOpts := make([]string, len(CancelKeyPresets))
				for i, p := range CancelKeyPresets {
					cancelOpts[i] = p.Label
				}
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					btn := ui.ButtonBase(c).Grow(1).Padding(4, 6).Radius(5).KeepFocus().
						Background(t.Surface).Justify(ui.Start)
					if btn.Hovered() {
						btn.Background(t.SurfaceHover)
					}
					btn.Children(func() {
						ui.Text(c, "取消选区/多光标").FontSize(12).TextColor(t.Text).SingleLine()
					})
					if btn.Clicked() {
						a.Ctrl.ExecuteCommand(CmdCollapseToSingleCursor, false, true)
					}

					if ui.Select(c, &cancelLabel, cancelOpts).FontSize(11.5).KeepFocus().Changed() {
						a.applyCancelPresetLabel(cancelLabel)
					}
				})

				// 按分组渲染当前语言能力允许的所有命令条目
				for _, group := range CommandGroupOrder {
					var cmds []CommandSpec
					for _, spec := range CommandSpecs {
						if spec.Group == group && IsCommandEnabled(spec.ID, caps) {
							cmds = append(cmds, spec)
						}
					}
					if len(cmds) == 0 {
						continue
					}
					groupTitle := string(group)
					if group == GroupASTBracket && !caps[CapAST] {
						groupTitle = "选区与括号"
					}
					ui.Box(c).FillWidth().Padding(8, 0, 2, 0).Children(func() {
						ui.Text(c, groupTitle).FontSize(11.5).Bold().TextColor(t.TextMuted)
					})
					for _, spec := range cmds {
						a.renderSidebarCommandRow(c, spec, caps)
					}
				}
			})
		})
	})
}

// currentCancelPresetLabel 根据当前绑定查找对应的取消键下拉展示文本
func (a *EditorApp) currentCancelPresetLabel() string {
	cur, ok := a.Ctrl.Keymap.Bindings[CmdCollapseToSingleCursor]
	if !ok {
		return "无（关闭）"
	}
	for _, p := range CancelKeyPresets {
		if p.Binding != nil && IsSameKeyBinding(cur, *p.Binding) {
			return p.Label
		}
	}
	return FormatKeyBinding(cur)
}

// applyCancelPresetLabel 将用户选中的取消键预设写回快捷键配置并持久化
func (a *EditorApp) applyCancelPresetLabel(label string) {
	for _, p := range CancelKeyPresets {
		if p.Label == label {
			if p.Binding == nil {
				delete(a.Ctrl.Keymap.Bindings, CmdCollapseToSingleCursor)
			} else {
				a.Ctrl.Keymap.Bindings[CmdCollapseToSingleCursor] = *p.Binding
			}
			SaveKeymapConfig(a.Ctrl.Keymap)
			a.Ctrl.focusEditorReq = true
			return
		}
	}
}

// renderSidebarCommandRow 渲染右侧栏单条命令的执行按钮、冲突标识与可录制快捷键徽章
func (a *EditorApp) renderSidebarCommandRow(c *ui.Context, spec CommandSpec, caps map[LanguageCapability]bool) {
	t := c.Theme()
	binding, hasBinding := a.Ctrl.Keymap.Bindings[spec.ID]
	isRecording := a.Ctrl.RecordingCmd == spec.ID
	conflicts := FindConflicts(a.Ctrl.Keymap, spec.ID, caps)

	rowBg := t.Surface
	if isRecording {
		rowBg = t.SurfacePressed
	}

	ui.Row(c).FillWidth().Gap(4).Padding(2, 4).Radius(6).Background(rowBg).AlignItems(ui.Center).Children(func() {
		// 左侧命令名称按钮：点击立即对编辑器执行该命令且不抢走光标焦点
		actionBtn := ui.ButtonBase(c).Grow(1).Padding(4, 6).Radius(5).KeepFocus().Justify(ui.Start)
		if actionBtn.Hovered() {
			actionBtn.Background(t.SurfaceHover)
		}
		actionBtn.Children(func() {
			ui.Text(c, CommandTitle(spec, caps)).FontSize(12).TextColor(t.Text).SingleLine()
		})
		if actionBtn.Clicked() {
			a.Ctrl.ExecuteCommand(spec.ID, false, true)
		}

		// 若存在同按键冲突，展示醒目警告图标与冲突详情提示
		if len(conflicts) > 0 {
			ui.Box(c).Padding(2, 4).Tooltip(ConflictTooltip(conflicts, caps)).Children(func() {
				ui.Text(c, "⚠").FontSize(12).TextColor(t.Warning)
			})
		}

		if isRecording {
			// 录制态：聚焦捕获框监听下一个非纯修饰键组合，Esc 取消，✕ 清除绑定
			recBtn := ui.ButtonBase(c).Bind(&a.recordHandle).Focusable().
				Padding(3, 8).Radius(5).Background(t.Accent).
				Tooltip("按新组合键，或按 Esc / 点击取消")
			recBtn.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				if ev.Key == ui.KeyEscape && ev.Mods == 0 {
					a.Ctrl.CancelRecording()
					return true
				}
				if captured, ok := BindingFromInputEvent(ev); ok {
					a.Ctrl.FinishRecording(spec.ID, captured)
					return true
				}
				return true
			})
			recBtn.Children(func() {
				ui.Text(c, "请按键...").FontSize(11.5).TextColor(t.AccentText).SingleLine()
			})
			if recBtn.Clicked() {
				a.Ctrl.CancelRecording()
			}

			clearBtn := ui.ButtonBase(c).Padding(3, 6).Radius(5).Background(t.Background).
				Border(1, t.Border).Tooltip("清除快捷键")
			clearBtn.Children(func() {
				ui.Text(c, "✕").FontSize(11).TextColor(t.TextMuted)
			})
			if clearBtn.Clicked() {
				a.Ctrl.ClearBinding(spec.ID)
			}
		} else {
			// 常态：点击快捷键徽章进入录制模式
			label := "-"
			fg := t.TextMuted
			if hasBinding {
				label = FormatKeyBinding(binding)
				fg = t.Text
			}
			tip := "点击录制快捷键"
			if hasBinding {
				tip = "点击修改快捷键"
			}
			badgeBtn := ui.ButtonBase(c).Padding(3, 8).Radius(5).
				Background(t.Background).Border(1, t.Border).Tooltip(tip)
			if badgeBtn.Hovered() {
				badgeBtn.Background(t.SurfaceHover)
			}
			badgeBtn.Children(func() {
				ui.Text(c, label).FontSize(11.5).TextColor(fg).SingleLine()
			})
			if badgeBtn.Clicked() {
				a.Ctrl.StartRecording(spec.ID)
			}
		}
	})
}

// renderOutlineModal 渲染无过滤框的悬浮文件大纲弹窗（支持方向键、Enter 与点击跳转）
func (a *EditorApp) renderOutlineModal(c *ui.Context) {
	if !a.Ctrl.OutlineOpen {
		return
	}
	t := c.Theme()
	items := a.Ctrl.OutlineItems

	m := ui.Modal(c, &a.Ctrl.OutlineOpen, func() {
		panel := ui.Column(c).Bind(&a.outlineHandle).Width(420).MaxHeight(460).Gap(8).
			Focusable().AutoFocus()

		// 捕获弹窗内键盘导航：↑/↓ 切换符号，Enter 跳转，Esc 或再次触发大纲快捷键关闭
		panel.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown {
				return false
			}
			if ev.Key == ui.KeyEscape && ev.Mods == 0 {
				a.Ctrl.OutlineOpen = false
				a.Ctrl.focusEditorReq = true
				return true
			}
			if matched, ok := MatchCommand(a.Ctrl.Keymap, ev, a.Ctrl.ActivePlugin.Capabilities); ok && matched.CommandID == CmdShowOutline {
				a.Ctrl.OutlineOpen = false
				a.Ctrl.focusEditorReq = true
				return true
			}
			if len(items) == 0 {
				return false
			}
			switch ev.Key {
			case ui.KeyDown:
				if ev.Mods == 0 {
					a.Ctrl.OutlineActiveIndex = (a.Ctrl.OutlineActiveIndex + 1) % len(items)
					return true
				}
			case ui.KeyUp:
				if ev.Mods == 0 {
					a.Ctrl.OutlineActiveIndex = (a.Ctrl.OutlineActiveIndex - 1 + len(items)) % len(items)
					return true
				}
			case ui.KeyEnter:
				if ev.Mods == 0 && a.Ctrl.OutlineActiveIndex >= 0 && a.Ctrl.OutlineActiveIndex < len(items) {
					a.Ctrl.JumpToOutlineItem(a.Ctrl.OutlineActiveIndex)
					return true
				}
			}
			return false
		})

		panel.Children(func() {
			// 弹窗顶部标题栏：展示文件名、当前大纲快捷键徽章与关闭按钮
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).
				Padding(0, 0, 6, 0).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
				ui.Text(c, a.Ctrl.ActivePlugin.FileName).FontSize(13.5).Bold().TextColor(t.Text)
				if b, ok := a.Ctrl.Keymap.Bindings[CmdShowOutline]; ok {
					a.renderBadge(c, FormatKeyBinding(b), t.Surface, t.TextMuted, t.Border)
				}
				ui.Spacer(c)
				if ui.Button(c, "✕").FontSize(11).Padding(2, 7).Clicked() {
					a.Ctrl.OutlineOpen = false
					a.Ctrl.focusEditorReq = true
				}
			})

			if len(items) == 0 {
				ui.Box(c).FillWidth().Padding(18, 8).Justify(ui.Center).Children(func() {
					ui.Text(c, "当前文档暂无大纲符号").FontSize(12.5).TextColor(t.TextMuted)
				})
				return
			}

			// 可滚动大纲符号层级列表
			ui.Scroll(c).FillWidth().MaxHeight(380).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for i, item := range items {
						isActive := i == a.Ctrl.OutlineActiveIndex
						rowBg := t.Background
						rowFg := t.Text
						if isActive {
							rowBg = t.Accent
							rowFg = t.AccentText
						}
						indent := float32(10 + item.Depth*16)
						rowBtn := ui.ButtonBase(c).FillWidth().Padding(5, 10, 5, indent).
							Radius(6).Background(rowBg).Gap(8).Justify(ui.Start)
						if !isActive && rowBtn.Hovered() {
							rowBtn.Background(t.SurfaceHover)
						}
						idx := i
						rowBtn.Children(func() {
							badgeLetter, badgeColor := outlineKindVisual(item.Kind, t)
							ui.Box(c).Width(18).Height(18).Radius(4).Background(badgeColor).
								AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								ui.Text(c, badgeLetter).FontSize(10.5).Bold().TextColor(ui.RGB(255, 255, 255))
							})
							ui.Text(c, item.Name).FontSize(12.5).TextColor(rowFg).Grow(1).SingleLine()
							lineColor := t.TextMuted
							if isActive {
								lineColor = t.AccentText
							}
							ui.Text(c, fmt.Sprintf(":%d", item.Line)).FontSize(11.5).TextColor(lineColor).SingleLine()
						})
						if rowBtn.Clicked() {
							a.Ctrl.JumpToOutlineItem(idx)
						}
					}
				})
			})
		})
	})
	if m.Dismissed() {
		a.Ctrl.focusEditorReq = true
	}
}

// outlineKindVisual 返回大纲节点类型的字母徽章与区分色
func outlineKindVisual(kind OutlineKind, t *ui.Theme) (string, ui.Color) {
	switch kind {
	case OutlineInterface:
		return "I", ui.Hex("#0ea5e9")
	case OutlineClass:
		return "C", ui.Hex("#f59e0b")
	case OutlineStruct:
		return "S", ui.Hex("#f97316")
	case OutlineFunction:
		return "F", ui.Hex("#8b5cf6")
	case OutlineMethod:
		return "M", ui.Hex("#ec4899")
	case OutlineProperty:
		return "P", ui.Hex("#10b981")
	case OutlineVariable:
		return "V", ui.Hex("#64748b")
	case OutlineHeading:
		return "H", ui.Hex("#3b82f6")
	default:
		return strings.ToUpper(string(kind[:1])), t.Accent
	}
}

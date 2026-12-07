package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	// 初始化支持五套语言与 Tree-sitter/Goldmark 解析器的编辑器控制器
	ctrl := NewEditorController(CreateLanguagePlugins())
	// 构造原生 MyGo 桌面视图控制器
	app := NewEditorApp(ctrl)

	mygo.App.WhenReady(func() {
		// 安装标准 macOS 应用、编辑与窗口菜单，使系统剪贴板与输入法编辑命令正常生效
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Role: mygo.RoleAppMenu},
			{Role: mygo.RoleEditMenu},
			{Role: mygo.RoleWindowMenu},
		}))
		// 打开 IDEA 风格双栏工作区主窗口
		mygo.NewWindow(mygo.WindowOptions{
			Title:     "IDEA Style Editor (MyGo + Tree-sitter)",
			Width:     1280,
			Height:    820,
			MinWidth:  920,
			MinHeight: 600,
			Content:   ui.View(app.Render),
		})
	})

	// 启动原生 GUI 主事件循环
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

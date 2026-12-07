package main

import (
	"fmt"
	"go/format"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"
	ts "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
	"github.com/yuin/goldmark"
	gmast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// LanguageID 表示演示编辑器支持的内置语言标识
type LanguageID string

// 定义五种内置示例语言（含纯文本兜底模式）
const (
	LangTypeScript LanguageID = "typescript"
	LangPython     LanguageID = "python"
	LangGo         LanguageID = "go"
	LangMarkdown   LanguageID = "markdown"
	LangPlainText  LanguageID = "plain_text"
)

// LanguageSnapshot 保存单次解析后的不可变语法分析结果（非代码区间、大纲、AST 树或 Markdown 章节）
type LanguageSnapshot struct {
	LangID       LanguageID
	Text         string
	NonCode      []TextRange
	Outline      []OutlineItem
	AstScopesFn  func(sel TextRange) []TextRange
	NodeTypeFn   func(sel TextRange) string
	FormatFn     func(text string, sels []Selection) (TextEditResult, string, error)
}

// LanguagePlugin 描述单个语言插件的元数据、示例文本、能力集与分析入口
type LanguagePlugin struct {
	ID            LanguageID
	Label         string
	FileName      string
	CommentPrefix string
	Capabilities  map[LanguageCapability]bool
	Sample        string
	// BaseSyntax 为 MyGo 内置词法语言定义，驱动 GPU 文本配色与基础括号符号
	BaseSyntax *editor.Language
	// Analyze 对指定源码文本执行 AST 解析，返回可供编辑器查询的只读快照
	Analyze func(source string) *LanguageSnapshot
}

// CreateLanguagePlugins 构建并返回应用内置的五套语言插件（含纯文本兜底）
func CreateLanguagePlugins() []*LanguagePlugin {
	return []*LanguagePlugin{
		newTypeScriptPlugin(),
		newPythonPlugin(),
		newGoPlugin(),
		newMarkdownPlugin(),
		newPlainTextPlugin(),
	}
}

// makeCapSet 将能力列表转为便于 O(1) 查询的集合
func makeCapSet(caps ...LanguageCapability) map[LanguageCapability]bool {
	set := make(map[LanguageCapability]bool, len(caps))
	for _, c := range caps {
		set[c] = true
	}
	return set
}

// newTreeSitterParser 初始化并绑定指定 Tree-sitter 语言的解析器
func newTreeSitterParser(lang *ts.Language) *ts.Parser {
	p := ts.NewParser()
	_ = p.SetLanguage(lang)
	return p
}

// collectTSNonCodeRanges 遍历 Tree-sitter CST 收集注释与非插值字符串主体区间
func collectTSNonCodeRanges(node *ts.Node, out *[]TextRange) {
	if node == nil {
		return
	}
	kind := node.Kind()
	// 注释节点整段视为非代码区
	if kind == "comment" || kind == "line_comment" || kind == "block_comment" {
		*out = append(*out, TextRange{Start: int(node.StartByte()), End: int(node.EndByte())})
		return
	}
	// 纯字符串内容节点与正则字面量直接标记为非代码区
	if kind == "string_fragment" || kind == "string_content" || kind == "raw_string_literal" || kind == "regex_pattern" {
		*out = append(*out, TextRange{Start: int(node.StartByte()), End: int(node.EndByte())})
		return
	}
	// 对可能含模板插值的字符串，仅在不含插值子节点时整段屏蔽括号扫描
	if kind == "string" || kind == "template_string" || kind == "interpreted_string_literal" {
		hasInterp := false
		for i := uint(0); i < node.NamedChildCount(); i++ {
			c := node.NamedChild(i)
			if c == nil {
				continue
			}
			ck := c.Kind()
			if ck == "template_substitution" || ck == "interpolation" || ck == "string_content" || ck == "string_fragment" {
				hasInterp = true
				break
			}
		}
		if !hasInterp {
			*out = append(*out, TextRange{Start: int(node.StartByte()), End: int(node.EndByte())})
			return
		}
	}
	for i := uint(0); i < node.ChildCount(); i++ {
		collectTSNonCodeRanges(node.Child(i), out)
	}
}

// isAnonBracketLeaf 判断 Tree-sitter 节点是否为孤立的单字符匿名标点/括号叶节点
func isAnonBracketLeaf(n *ts.Node, source string) bool {
	if n == nil || n.IsNamed() {
		return false
	}
	s := int(n.StartByte())
	e := int(n.EndByte())
	if e-s == 1 && s >= 0 && s < len(source) {
		switch source[s] {
		case '{', '}', '(', ')', '[', ']':
			return true
		}
	}
	return n.ChildCount() == 0
}

// collectTSAstScopes 从最小覆盖字节区间的 Tree-sitter 节点向上回溯收集全部父级 AST 范围
func collectTSAstScopes(root *ts.Node, source string, sel TextRange, offsetBias int) ([]TextRange, string) {
	if root == nil {
		return nil, "file"
	}
	startB := uint(max(0, sel.Start-offsetBias))
	endB := uint(max(0, sel.End-offsetBias))
	if endB < startB {
		endB = startB
	}
	node := root.NamedDescendantForByteRange(startB, endB)
	if node == nil {
		node = root.DescendantForByteRange(startB, endB)
	}
	// 跳过匿名标点叶节点（例如紧贴在 '{' 处的单字符标点），直接回溯到承载结构的具名父节点
	for node != nil && isAnonBracketLeaf(node, source) {
		node = node.Parent()
	}
	if node == nil {
		return nil, root.Kind()
	}

	nodeType := node.Kind()
	var scopes []TextRange
	for cur := node; cur != nil; cur = cur.Parent() {
		if isAnonBracketLeaf(cur, source) {
			continue
		}
		s := int(cur.StartByte()) + offsetBias
		e := int(cur.EndByte()) + offsetBias
		if e > s {
			scopes = append(scopes, TextRange{Start: s, End: e})
			// 若当前 AST 节点由成对定界符包裹，则额外加入去除定界符后的内部范围
			if e-s >= 2 && s >= 0 && e <= len(source) {
				pair := string([]byte{source[s], source[e-1]})
				if pair == "()" || pair == "[]" || pair == "{}" || pair == `""` || pair == "''" || pair == "``" {
					scopes = append(scopes, TextRange{Start: s + 1, End: e - 1})
				}
			}
		}
	}
	return scopes, nodeType
}

// newTypeScriptPlugin 构建基于 Tree-sitter TypeScript 语法树的语言插件
func newTypeScriptPlugin() *LanguagePlugin {
	lang := ts.NewLanguage(tsts.LanguageTypescript())
	return &LanguagePlugin{
		ID:            LangTypeScript,
		Label:         "TypeScript",
		FileName:      "taskFormatter.ts",
		CommentPrefix: "//",
		Capabilities:  makeCapSet(CapComment, CapOutline, CapAST, CapFormat),
		Sample:        sampleTypeScript,
		BaseSyntax:    editor.LanguageFor("taskFormatter.ts"),
		Analyze: func(source string) *LanguageSnapshot {
			parser := newTreeSitterParser(lang)
			defer parser.Close()
			tree := parser.Parse([]byte(source), nil)
			var nonCode []TextRange
			var outline []OutlineItem
			if tree != nil {
				root := tree.RootNode()
				collectTSNonCodeRanges(root, &nonCode)
				outline = extractTSOutline(root, source)
			}
			return &LanguageSnapshot{
				LangID:  LangTypeScript,
				Text:    source,
				NonCode: nonCode,
				Outline: outline,
				AstScopesFn: func(sel TextRange) []TextRange {
					if tree == nil {
						return nil
					}
					scopes, _ := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return scopes
				},
				NodeTypeFn: func(sel TextRange) string {
					if tree == nil {
						return "text"
					}
					_, kind := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return kind
				},
				FormatFn: func(src string, sels []Selection) (TextEditResult, string, error) {
					formatted := formatBraceIndentedCode(src, "  ")
					return remapSelectionsAfterFormat(src, formatted, sels), "已格式化 TypeScript 代码", nil
				},
			}
		},
	}
}

// extractTSOutline 利用 TypeScript CST 提取接口、类型、类、方法、属性与顶层函数/变量大纲
func extractTSOutline(root *ts.Node, source string) []OutlineItem {
	var items []OutlineItem
	seq := 0
	pushNode := func(nameNode *ts.Node, kind OutlineKind, depth int) {
		if nameNode == nil {
			return
		}
		start, end := int(nameNode.StartByte()), int(nameNode.EndByte())
		if start < 0 || end > len(source) || end <= start {
			return
		}
		name := strings.TrimSpace(source[start:end])
		if name == "" {
			return
		}
		seq++
		items = append(items, OutlineItem{
			ID:     fmt.Sprintf("ts-%d", seq),
			Name:   name,
			Kind:   kind,
			Depth:  depth,
			Offset: start,
			Line:   int(nameNode.StartPosition().Row) + 1,
		})
	}

	var walk func(n *ts.Node, depth int)
	walk = func(n *ts.Node, depth int) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "interface_declaration":
			pushNode(n.ChildByFieldName("name"), OutlineInterface, 0)
			for i := uint(0); i < n.NamedChildCount(); i++ {
				walk(n.NamedChild(i), 1)
			}
			return
		case "type_alias_declaration":
			pushNode(n.ChildByFieldName("name"), OutlineInterface, 0)
			return
		case "class_declaration":
			pushNode(n.ChildByFieldName("name"), OutlineClass, 0)
			for i := uint(0); i < n.NamedChildCount(); i++ {
				walk(n.NamedChild(i), 1)
			}
			return
		case "property_signature", "public_field_definition":
			pushNode(n.ChildByFieldName("name"), OutlineProperty, max(1, depth))
			return
		case "method_signature", "method_definition":
			pushNode(n.ChildByFieldName("name"), OutlineMethod, max(1, depth))
			return
		case "function_declaration":
			d := depth
			if p := n.Parent(); p != nil && (p.Kind() == "program" || p.Kind() == "export_statement") {
				d = 0
			}
			pushNode(n.ChildByFieldName("name"), OutlineFunction, d)
			return
		case "lexical_declaration", "variable_declaration":
			if p := n.Parent(); p != nil && (p.Kind() == "program" || p.Kind() == "export_statement") {
				for i := uint(0); i < n.NamedChildCount(); i++ {
					decl := n.NamedChild(i)
					if decl != nil && decl.Kind() == "variable_declarator" {
						pushNode(decl.ChildByFieldName("name"), OutlineVariable, 0)
					}
				}
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), depth)
		}
	}
	walk(root, 0)
	return items
}

// newPythonPlugin 构建基于 Tree-sitter Python 语法树的语言插件
func newPythonPlugin() *LanguagePlugin {
	lang := ts.NewLanguage(tspy.Language())
	return &LanguagePlugin{
		ID:            LangPython,
		Label:         "Python",
		FileName:      "task_formatter.py",
		CommentPrefix: "#",
		Capabilities:  makeCapSet(CapComment, CapOutline, CapAST, CapFormat),
		Sample:        samplePython,
		BaseSyntax:    editor.LanguageFor("task_formatter.py"),
		Analyze: func(source string) *LanguageSnapshot {
			parser := newTreeSitterParser(lang)
			defer parser.Close()
			tree := parser.Parse([]byte(source), nil)
			var nonCode []TextRange
			var outline []OutlineItem
			if tree != nil {
				root := tree.RootNode()
				collectTSNonCodeRanges(root, &nonCode)
				outline = extractPythonOutline(root, source)
			}
			return &LanguageSnapshot{
				LangID:  LangPython,
				Text:    source,
				NonCode: nonCode,
				Outline: outline,
				AstScopesFn: func(sel TextRange) []TextRange {
					if tree == nil {
						return nil
					}
					scopes, _ := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return scopes
				},
				NodeTypeFn: func(sel TextRange) string {
					if tree == nil {
						return "text"
					}
					_, kind := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return kind
				},
				FormatFn: func(src string, sels []Selection) (TextEditResult, string, error) {
					formatted := formatPythonCode(src)
					return remapSelectionsAfterFormat(src, formatted, sels), "已格式化 Python 代码", nil
				},
			}
		},
	}
}

// extractPythonOutline 利用 Python CST 提取类、方法、顶层函数与顶层变量赋值大纲
func extractPythonOutline(root *ts.Node, source string) []OutlineItem {
	var items []OutlineItem
	seq := 0
	pushNode := func(nameNode *ts.Node, kind OutlineKind, depth int) {
		if nameNode == nil {
			return
		}
		start, end := int(nameNode.StartByte()), int(nameNode.EndByte())
		if start < 0 || end > len(source) || end <= start {
			return
		}
		name := strings.TrimSpace(source[start:end])
		if name == "" {
			return
		}
		seq++
		items = append(items, OutlineItem{
			ID:     fmt.Sprintf("py-%d", seq),
			Name:   name,
			Kind:   kind,
			Depth:  depth,
			Offset: start,
			Line:   int(nameNode.StartPosition().Row) + 1,
		})
	}

	var walk func(n *ts.Node, inClass bool)
	walk = func(n *ts.Node, inClass bool) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "class_definition":
			pushNode(n.ChildByFieldName("name"), OutlineClass, 0)
			if body := n.ChildByFieldName("body"); body != nil {
				for i := uint(0); i < body.NamedChildCount(); i++ {
					walk(body.NamedChild(i), true)
				}
			}
			return
		case "function_definition":
			if inClass {
				pushNode(n.ChildByFieldName("name"), OutlineMethod, 1)
			} else {
				pushNode(n.ChildByFieldName("name"), OutlineFunction, 0)
			}
			return
		case "assignment":
			if p := n.Parent(); p != nil && p.Kind() == "expression_statement" {
				if gp := p.Parent(); gp != nil && gp.Kind() == "module" {
					left := n.ChildByFieldName("left")
					if left != nil && left.Kind() == "identifier" {
						pushNode(left, OutlineVariable, 0)
					}
				}
			}
			if inClass {
				if p := n.Parent(); p != nil && p.Kind() == "expression_statement" {
					left := n.ChildByFieldName("left")
					if left != nil && left.Kind() == "identifier" {
						pushNode(left, OutlineProperty, 1)
					}
				}
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), inClass)
		}
	}
	walk(root, false)
	return items
}

// newGoPlugin 构建基于 Tree-sitter Go CST 与标准库 go/format 的 Go 语言插件
func newGoPlugin() *LanguagePlugin {
	lang := ts.NewLanguage(tsgo.Language())
	return &LanguagePlugin{
		ID:            LangGo,
		Label:         "Go",
		FileName:      "task_formatter.go",
		CommentPrefix: "//",
		Capabilities:  makeCapSet(CapComment, CapOutline, CapAST, CapFormat),
		Sample:        sampleGo,
		BaseSyntax:    editor.LanguageFor("task_formatter.go"),
		Analyze: func(source string) *LanguageSnapshot {
			parser := newTreeSitterParser(lang)
			defer parser.Close()
			tree := parser.Parse([]byte(source), nil)
			var nonCode []TextRange
			var outline []OutlineItem
			if tree != nil {
				root := tree.RootNode()
				collectTSNonCodeRanges(root, &nonCode)
				outline = extractGoOutline(root, source)
			}
			return &LanguageSnapshot{
				LangID:  LangGo,
				Text:    source,
				NonCode: nonCode,
				Outline: outline,
				AstScopesFn: func(sel TextRange) []TextRange {
					if tree == nil {
						return nil
					}
					scopes, _ := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return scopes
				},
				NodeTypeFn: func(sel TextRange) string {
					if tree == nil {
						return "text"
					}
					_, kind := collectTSAstScopes(tree.RootNode(), source, sel, 0)
					return kind
				},
				FormatFn: func(src string, sels []Selection) (TextEditResult, string, error) {
					// 直接调用 Go 官方 go/format 进行语法级精确格式化
					out, err := format.Source([]byte(src))
					if err != nil {
						return TextEditResult{}, "格式化失败：Go 语法有误", err
					}
					formatted := string(out)
					return remapSelectionsAfterFormat(src, formatted, sels), "已使用 go/format 格式化", nil
				},
			}
		},
	}
}

// extractGoOutline 利用 Go Tree-sitter CST 提取结构体、接口、字段、方法、函数与包级变量大纲
func extractGoOutline(root *ts.Node, source string) []OutlineItem {
	var items []OutlineItem
	seq := 0
	pushNode := func(nameNode *ts.Node, kind OutlineKind, depth int) {
		if nameNode == nil {
			return
		}
		start, end := int(nameNode.StartByte()), int(nameNode.EndByte())
		if start < 0 || end > len(source) || end <= start {
			return
		}
		name := strings.TrimSpace(source[start:end])
		if name == "" {
			return
		}
		seq++
		items = append(items, OutlineItem{
			ID:     fmt.Sprintf("go-%d", seq),
			Name:   name,
			Kind:   kind,
			Depth:  depth,
			Offset: start,
			Line:   int(nameNode.StartPosition().Row) + 1,
		})
	}

	var walk func(n *ts.Node)
	walk = func(n *ts.Node) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "type_spec":
			typeNode := n.ChildByFieldName("type")
			kind := OutlineStruct
			if typeNode != nil && typeNode.Kind() == "interface_type" {
				kind = OutlineInterface
			}
			pushNode(n.ChildByFieldName("name"), kind, 0)
			if typeNode != nil && typeNode.Kind() == "struct_type" {
				for i := uint(0); i < typeNode.NamedChildCount(); i++ {
					fl := typeNode.NamedChild(i)
					if fl != nil && fl.Kind() == "field_declaration_list" {
						for j := uint(0); j < fl.NamedChildCount(); j++ {
							fd := fl.NamedChild(j)
							if fd != nil && fd.Kind() == "field_declaration" {
								pushNode(fd.ChildByFieldName("name"), OutlineProperty, 1)
							}
						}
					}
				}
			}
			if typeNode != nil && typeNode.Kind() == "interface_type" {
				for i := uint(0); i < typeNode.NamedChildCount(); i++ {
					spec := typeNode.NamedChild(i)
					if spec != nil && spec.Kind() == "method_elem" {
						pushNode(spec.ChildByFieldName("name"), OutlineMethod, 1)
					}
				}
			}
			return
		case "function_declaration":
			pushNode(n.ChildByFieldName("name"), OutlineFunction, 0)
			return
		case "method_declaration":
			pushNode(n.ChildByFieldName("name"), OutlineMethod, 0)
			return
		case "var_spec", "const_spec":
			pushNode(n.ChildByFieldName("name"), OutlineVariable, 0)
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return items
}

// newMarkdownPlugin 构建基于 Goldmark AST 与内嵌 Tree-sitter 代码块注入的 Markdown 语言插件
func newMarkdownPlugin() *LanguagePlugin {
	mdParser := goldmark.New().Parser()
	goLang := ts.NewLanguage(tsgo.Language())
	tsLang := ts.NewLanguage(tsts.LanguageTypescript())
	pyLang := ts.NewLanguage(tspy.Language())

	return &LanguagePlugin{
		ID:            LangMarkdown,
		Label:         "Markdown",
		FileName:      "guide.md",
		CommentPrefix: "//",
		Capabilities:  makeCapSet(CapComment, CapOutline, CapAST, CapFormat),
		Sample:        sampleMarkdown,
		BaseSyntax:    editor.LanguageFor("guide.md"),
		Analyze: func(source string) *LanguageSnapshot {
			srcBytes := []byte(source)
			doc := mdParser.Parse(text.NewReader(srcBytes))

			var outline []OutlineItem
			var nonCode []TextRange
			var blockRanges []struct {
				kind string
				r    TextRange
			}
			type headingMeta struct {
				level     int
				lineStart int
			}
			var headings []headingMeta
			type injectedFence struct {
				lang   string
				offset int
				code   string
			}
			var fences []injectedFence

			lineBounds := ComputeLineBounds(source)
			seq := 0

			_ = gmast.Walk(doc, func(n gmast.Node, entering bool) (gmast.WalkStatus, error) {
				if !entering {
					return gmast.WalkContinue, nil
				}
				switch node := n.(type) {
				case *gmast.Heading:
					segs := node.Lines()
					if segs.Len() > 0 {
						first := segs.At(0)
						last := segs.At(segs.Len() - 1)
						lineIdx, _ := LineAndRuneCol(first.Start, source)
						lineStart := lineBounds[lineIdx].Start
						title := strings.TrimSpace(source[first.Start:last.Stop])
						if title != "" {
							seq++
							outline = append(outline, OutlineItem{
								ID:     fmt.Sprintf("md-%d", seq),
								Name:   title,
								Kind:   OutlineHeading,
								Depth:  max(0, node.Level-1),
								Offset: first.Start,
								Line:   lineIdx + 1,
							})
							headings = append(headings, headingMeta{level: node.Level, lineStart: lineStart})
						}
						blockRanges = append(blockRanges, struct {
							kind string
							r    TextRange
						}{kind: fmt.Sprintf("heading_h%d", node.Level), r: TextRange{Start: lineStart, End: lineBounds[lineIdx].End}})
					}
				case *gmast.FencedCodeBlock:
					segs := node.Lines()
					if segs.Len() > 0 {
						codeStart := segs.At(0).Start
						codeEnd := segs.At(segs.Len() - 1).Stop
						langName := strings.ToLower(strings.TrimSpace(string(node.Language(srcBytes))))
						if codeEnd > codeStart && codeEnd <= len(source) {
							fences = append(fences, injectedFence{
								lang:   langName,
								offset: codeStart,
								code:   source[codeStart:codeEnd],
							})
							blockRanges = append(blockRanges, struct {
								kind string
								r    TextRange
							}{kind: "fenced_code_block", r: TextRange{Start: codeStart, End: codeEnd}})
						}
					}
				case *gmast.Paragraph, *gmast.Blockquote, *gmast.List, *gmast.ListItem:
					if b, ok := n.(interface{ Lines() *text.Segments }); ok {
						segs := b.Lines()
						if segs.Len() > 0 {
							s := segs.At(0).Start
							e := segs.At(segs.Len() - 1).Stop
							if e > s {
								blockRanges = append(blockRanges, struct {
									kind string
									r    TextRange
								}{kind: strings.ToLower(n.Kind().String()), r: TextRange{Start: s, End: e}})
							}
						}
					}
				case *gmast.CodeSpan:
					// 行内代码片段视为非代码文本以跳过括号嵌套匹配
					for c := node.FirstChild(); c != nil; c = c.NextSibling() {
						if txt, ok := c.(*gmast.Text); ok {
							seg := txt.Segment
							nonCode = append(nonCode, TextRange{Start: seg.Start, End: seg.Stop})
							blockRanges = append(blockRanges, struct {
								kind string
								r    TextRange
							}{kind: "code_span", r: TextRange{Start: seg.Start, End: seg.Stop}})
						}
					}
				}
				return gmast.WalkContinue, nil
			})

			// 计算每个标题对应的 Markdown 章节范围（直到下一个同级或更高级标题之前）
			var sectionRanges []TextRange
			for i, h := range headings {
				end := len(source)
				for j := i + 1; j < len(headings); j++ {
					if headings[j].level <= h.level {
						end = max(h.lineStart, headings[j].lineStart-1)
						break
					}
				}
				if end > h.lineStart {
					sectionRanges = append(sectionRanges, TextRange{Start: h.lineStart, End: end})
				}
			}

			// 对识别出语言的围栏代码块执行 Tree-sitter 二次解析，注入代码块内 AST 范围与非代码区间
			type fenceAST struct {
				offset int
				code   string
				tree   *ts.Tree
			}
			var parsedFences []fenceAST
			for _, f := range fences {
				var targetLang *ts.Language
				switch f.lang {
				case "go", "golang":
					targetLang = goLang
				case "ts", "typescript", "tsx", "js", "javascript":
					targetLang = tsLang
				case "py", "python":
					targetLang = pyLang
				}
				if targetLang == nil {
					continue
				}
				p := newTreeSitterParser(targetLang)
				ftree := p.Parse([]byte(f.code), nil)
				p.Close()
				if ftree != nil {
					var innerNonCode []TextRange
					collectTSNonCodeRanges(ftree.RootNode(), &innerNonCode)
					for _, r := range innerNonCode {
						nonCode = append(nonCode, TextRange{Start: r.Start + f.offset, End: r.End + f.offset})
					}
					parsedFences = append(parsedFences, fenceAST{offset: f.offset, code: f.code, tree: ftree})
				}
			}

			return &LanguageSnapshot{
				LangID:  LangMarkdown,
				Text:    source,
				NonCode: nonCode,
				Outline: outline,
				AstScopesFn: func(sel TextRange) []TextRange {
					var out []TextRange
					for _, pf := range parsedFences {
						if sel.Start >= pf.offset && sel.End <= pf.offset+len(pf.code) {
							scopes, _ := collectTSAstScopes(pf.tree.RootNode(), source, sel, pf.offset)
							out = append(out, scopes...)
						}
					}
					for _, br := range blockRanges {
						if br.r.Start <= sel.Start && br.r.End >= sel.End {
							out = append(out, br.r)
						}
					}
					for _, sr := range sectionRanges {
						if sr.Start <= sel.Start && sr.End >= sel.End {
							out = append(out, sr)
						}
					}
					return out
				},
				NodeTypeFn: func(sel TextRange) string {
					for _, pf := range parsedFences {
						if sel.Start >= pf.offset && sel.End <= pf.offset+len(pf.code) {
							_, kind := collectTSAstScopes(pf.tree.RootNode(), source, sel, pf.offset)
							return kind
						}
					}
					bestKind := "document"
					bestLen := len(source) + 1
					for _, br := range blockRanges {
						if br.r.Start <= sel.Start && br.r.End >= sel.End && (br.r.End-br.r.Start) < bestLen {
							bestLen = br.r.End - br.r.Start
							bestKind = br.kind
						}
					}
					return bestKind
				},
				FormatFn: func(src string, sels []Selection) (TextEditResult, string, error) {
					formatted := formatMarkdownDoc(src)
					return remapSelectionsAfterFormat(src, formatted, sels), "已规范化 Markdown 排版", nil
				},
			}
		},
	}
}

// newPlainTextPlugin 构建无 AST、无注释、无大纲、无格式化的纯文本降级模式插件
func newPlainTextPlugin() *LanguagePlugin {
	return &LanguagePlugin{
		ID:            LangPlainText,
		Label:         "Plain Text",
		FileName:      "notes.txt",
		CommentPrefix: "",
		Capabilities:  makeCapSet(),
		Sample:        samplePlainText,
		BaseSyntax:    nil,
		Analyze: func(source string) *LanguageSnapshot {
			return &LanguageSnapshot{
				LangID:  LangPlainText,
				Text:    source,
				NonCode: nil,
				Outline: nil,
				AstScopesFn: func(_ TextRange) []TextRange {
					return nil
				},
				NodeTypeFn: func(sel TextRange) string {
					if sel.End > sel.Start {
						return "selection"
					}
					if _, ok := WordRangeAt(sel.Start, source); ok {
						return "word"
					}
					return "line"
				},
			}
		},
	}
}

// EditorLanguageForPlugin 为 MyGo 编辑器生成带 Tree-sitter/Goldmark 结构能力的语法高亮语言配置
func EditorLanguageForPlugin(plugin *LanguagePlugin, currentSnap func() *LanguageSnapshot) *editor.Language {
	if plugin == nil || plugin.BaseSyntax == nil {
		return nil
	}
	base := *plugin.BaseSyntax
	// 若基础语言存在词法器，则包装为支持 AST SyntaxSelector 与 BracketMatcher 的 Highlighter
	if base.Tokenizer != nil {
		origTok := base.Tokenizer
		base.Highlighter = func(snap editor.Snapshot, invalidate func()) editor.Highlighter {
			return &ideaEditorHighlighter{
				inner:       editor.NewTokenHighlighter(origTok, snap),
				currentSnap: currentSnap,
			}
		}
	}
	return &base
}

// ideaEditorHighlighter 桥接 MyGo 默认词法高亮与我们的 Tree-sitter/Goldmark AST 扩选和括号配对能力
type ideaEditorHighlighter struct {
	inner       editor.Highlighter
	currentSnap func() *LanguageSnapshot
}

// Edit 将文本变更同步转发给底层逐行高亮器
func (h *ideaEditorHighlighter) Edit(oldSnap, newSnap editor.Snapshot, changes []editor.Change) {
	h.inner.Edit(oldSnap, newSnap, changes)
}

// Highlight 在每帧渲染预算内推进词法高亮状态机
func (h *ideaEditorHighlighter) Highlight(last int, budget time.Duration) bool {
	return h.inner.Highlight(last, budget)
}

// Tokens 返回第 i 行的语法着色 Token 序列
func (h *ideaEditorHighlighter) Tokens(i int, lineText string, dst []editor.Token) ([]editor.Token, bool) {
	return h.inner.Tokens(i, lineText, dst)
}

// Enclosing 实现 editor.SyntaxSelector，供 MyGo 原生选中扩展查询最小包裹 AST 节点
func (h *ideaEditorHighlighter) Enclosing(start, end int) (editor.Range, bool) {
	snap := h.currentSnap()
	if snap == nil || snap.AstScopesFn == nil {
		return editor.Range{}, false
	}
	scopes := snap.AstScopesFn(TextRange{Start: start, End: end})
	curLen := end - start
	var best *TextRange
	for i := range scopes {
		s := scopes[i]
		if s.Start <= start && s.End >= end && (s.End-s.Start) > curLen {
			if best == nil || (s.End-s.Start) < (best.End-best.Start) {
				cp := s
				best = &cp
			}
		}
	}
	if best == nil {
		return editor.Range{}, false
	}
	return editor.Range{Start: best.Start, End: best.End}, true
}

// EnclosingBrackets 实现 editor.BracketMatcher，基于非代码区间精准定位光标外层配对括号
func (h *ideaEditorHighlighter) EnclosingBrackets(start, end int) (editor.Range, editor.Range, bool) {
	snap := h.currentSnap()
	if snap == nil {
		return editor.Range{}, editor.Range{}, false
	}
	openIdx, ok := FindEnclosingOpenBracket(start, snap.Text, snap.NonCode)
	if !ok {
		return editor.Range{}, editor.Range{}, false
	}
	closeIdx, ok := FindMatchingBracketOffset(openIdx, snap.Text, snap.NonCode)
	if !ok || closeIdx < end-1 {
		return editor.Range{}, editor.Range{}, false
	}
	return editor.Range{Start: openIdx, End: openIdx + 1}, editor.Range{Start: closeIdx, End: closeIdx + 1}, true
}

// formatBraceIndentedCode 对大括号风格代码执行轻量级缩进规整（跳过字符串字面量）
func formatBraceIndentedCode(src, indentUnit string) string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	depth := 0
	prevBlank := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if !prevBlank && len(out) > 0 {
				out = append(out, "")
				prevBlank = true
			}
			continue
		}
		prevBlank = false
		leadingClose := 0
		for leadingClose < len(trimmed) && (trimmed[leadingClose] == '}' || trimmed[leadingClose] == ']' || trimmed[leadingClose] == ')') {
			leadingClose++
		}
		lineDepth := max(0, depth-leadingClose)
		out = append(out, strings.Repeat(indentUnit, lineDepth)+trimmed)
		depth = max(0, depth+netBraceDelta(trimmed))
	}
	res := strings.Join(out, "\n")
	if !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

// netBraceDelta 统计单行代码在非字符串/非行注释范围内的净括号层级变化
func netBraceDelta(line string) int {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") {
		return 0
	}
	delta := 0
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '{' || ch == '[' || ch == '(' {
			delta++
		} else if ch == '}' || ch == ']' || ch == ')' {
			delta--
		}
	}
	return delta
}

// formatPythonCode 规范化 Python 行尾空白与连续空行，保留原有结构缩进
func formatPythonCode(src string) string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blankCount := 0
	for _, raw := range lines {
		cleaned := strings.TrimRight(raw, " \t")
		if cleaned == "" {
			blankCount++
			if blankCount <= 2 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankCount = 0
		out = append(out, cleaned)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// formatMarkdownDoc 清理 Markdown 行尾多余空格与连续多空行，保证标题后排版整洁
func formatMarkdownDoc(src string) string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blankCount := 0
	inFence := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			blankCount = 0
			out = append(out, strings.TrimRight(raw, " \t"))
			continue
		}
		if inFence {
			out = append(out, strings.TrimRight(raw, " \t"))
			continue
		}
		cleaned := strings.TrimRight(raw, " \t")
		if cleaned == "" {
			blankCount++
			if blankCount <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankCount = 0
		out = append(out, cleaned)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// remapSelectionsAfterFormat 格式化前后按行列位置尽量还原光标或选区位置，并返回完整编辑结果
func remapSelectionsAfterFormat(oldText, newText string, sels []Selection) TextEditResult {
	norm := NormalizeSelections(sels, oldText)
	out := make([]Selection, len(norm))
	for i, s := range norm {
		aLine, aCol := LineAndRuneCol(s.Anchor, oldText)
		hLine, hCol := LineAndRuneCol(s.Head, oldText)
		out[i] = Selection{
			Anchor: OffsetAtLineRuneCol(aLine, aCol, newText),
			Head:   OffsetAtLineRuneCol(hLine, hCol, newText),
		}
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(out, newText),
	}
}

// 五套开箱即用示例源码（涵盖注释假括号、嵌套结构、多光标目标词与 Markdown 内嵌代码块）
const sampleTypeScript = `// 示例：包含 (注释里的假括号) 与嵌套结构，用于测试 AST 与括号跳转
export interface TaskItem {
  id: number
  title: string
  tags: string[]
}

export class TaskFormatter {
  private readonly prefix: string

  constructor(prefix: string) {
    this.prefix = prefix
  }

  formatItem(item: TaskItem): string {
    const cleanTitle = item.title.trim()
    // 字符串中的 "[测试]" 不应干扰外层括号匹配
    return ` + "`[${this.prefix}] ${cleanTitle} (${item.tags.length})`" + `
  }

  renderAll(items: TaskItem[]): string[] {
    const activeItems = items.filter((item) => {
      return item.title.length > 0 && item.tags.length > 0
    })

    return activeItems.map((item) => this.formatItem(item))
  }
}

const sampleItems: TaskItem[] = [
  { id: 1, title: "实现 AST 扩大选区", tags: ["ast", "select"] },
  { id: 2, title: "支持 IDEA 可逆多光标", tags: ["cursor", "keymap"] },
  { id: 3, title: "高亮全部匹配标识符", tags: ["highlight", "search"] },
]

const formatter = new TaskFormatter("IDEA")
for (const line of formatter.renderAll(sampleItems)) {
  console.log(line)
}
`

const samplePython = `# 示例：包含 (注释里的假括号) 与缩进块，演示 Python 大纲与编辑操作
from dataclasses import dataclass


@dataclass
class TaskItem:
    id: int
    title: str
    tags: list[str]


class TaskFormatter:
    prefix: str

    def __init__(self, prefix: str) -> None:
        self.prefix = prefix

    def format_item(self, item: TaskItem) -> str:
        clean_title = item.title.strip()
        # 字符串中的 "[测试]" 不应干扰括号匹配
        return f"[{self.prefix}] {clean_title} ({len(item.tags)})"

    def render_all(self, items: list[TaskItem]) -> list[str]:
        active = [item for item in items if item.title and item.tags]
        return [self.format_item(item) for item in active]


sample_items = [
    TaskItem(1, "实现 Python AST 扩选", ["python", "outline"]),
    TaskItem(2, "支持 IDEA 可逆多光标", ["cursor", "keymap"]),
    TaskItem(3, "演示字段上下快速跳转", ["ctrl-up", "ctrl-down"]),
]

formatter = TaskFormatter("IDEA")
for text in formatter.render_all(sample_items):
    print(text)
`

const sampleGo = `// 示例：包含 (注释里的假括号) 与结构体，演示 Go 大纲、gofmt 与字段跳转
package main

import (
	"fmt"
	"strings"
)

type TaskItem struct {
	ID    int
	Title string
	Tags  []string
}

type TaskFormatter struct {
	prefix string
}

func (f *TaskFormatter) FormatItem(item TaskItem) string {
	cleanTitle := strings.TrimSpace(item.Title)
	// 字符串中的 "[测试]" 不应干扰括号匹配
	return fmt.Sprintf("[%s] %s (%d)", f.prefix, cleanTitle, len(item.Tags))
}

func (f *TaskFormatter) RenderAll(items []TaskItem) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		if item.Title != "" && len(item.Tags) > 0 {
			result = append(result, f.FormatItem(item))
		}
	}
	return result
}

var sampleItems = []TaskItem{
	{ID: 1, Title: "实现 Go 结构体大纲", Tags: []string{"go", "struct"}},
	{ID: 2, Title: "支持 Ctrl+上下跳字段", Tags: []string{"outline", "jump"}},
}

func main() {
	formatter := &TaskFormatter{prefix: "IDEA"}
	for _, line := range formatter.RenderAll(sampleItems) {
		fmt.Println(line)
	}
}
`

const sampleMarkdown = `# IDEA 风格编辑器 Markdown 演示

本示例展示 Goldmark AST 大纲层级、章节级扩选与内嵌代码块 Tree-sitter 解析能力。

## 1. 基础导航与括号跳转

- 行首 Smart Home：按 Cmd+Left 在缩进与第 0 列之间切换
- 括号配对：在 [链接文本](https://example.com) 或代码块括号间使用 Cmd+[ / Cmd+]
- 行内代码 ` + "`(假括号 [测试])`" + ` 会被自动识别为非代码区

## 2. 内嵌 Go 代码块 AST

` + "```go" + `
package demo

func Greet(name string) string {
	// 注释里的 (假括号) 不会干扰跳转
	return "Hello, " + name
}
` + "```" + `

## 3. 内嵌 TypeScript 代码块

` + "```typescript" + `
export function sumTags(items: string[]): number {
  return items.filter((t) => t.length > 0).length
}
` + "```" + `
`

const samplePlainText = `纯文本模式能力裁剪演示：

1. 自动隐藏并停用 注释、大纲 与 格式化 命令，其快捷键直接放行。
2. 保留全部光标导航、多光标（列扩展与匹配选词）、行编辑及查找替换。
3. 扩大选区自动退化为：单词 -> 有效行 -> 整行 -> 段落 -> 全文。

尝试选中任意单词并连续按下 Cmd+E / Shift+Cmd+E 观察选区逐级扩大与缩小。
或者使用 Ctrl+Shift+Down 在下方三行同时放置列光标：
item_alpha = 100
item_beta  = 200
item_gamma = 300
`

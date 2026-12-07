package main

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TextRange 表示左闭右开 UTF-8 字节区间 [Start, End)
type TextRange struct {
	Start int
	End   int
}

// Selection 表示带方向的编辑器光标或选区（Anchor 为锚点，Head 为活动端）
type Selection struct {
	Anchor int
	Head   int
}

// Ordered 返回起止有序的字符区间
func (s Selection) Ordered() TextRange {
	if s.Anchor <= s.Head {
		return TextRange{Start: s.Anchor, End: s.Head}
	}
	return TextRange{Start: s.Head, End: s.Anchor}
}

// Empty 判断当前选区是否折叠为单点光标
func (s Selection) Empty() bool {
	return s.Anchor == s.Head
}

// TextEditResult 封装一次文本编辑后产生的新文本与光标集合
type TextEditResult struct {
	Text       string
	Selections []Selection
}

// ColumnCaretAnchor 记录可逆列光标的起止行号与目标字符列索引
type ColumnCaretAnchor struct {
	AnchorLine int
	HeadLine   int
	TargetCol  int
}

// OutlineKind 表示语言无关的代码大纲条目种类
type OutlineKind string

// 定义标准大纲条目类别常量
const (
	OutlineInterface OutlineKind = "interface"
	OutlineClass     OutlineKind = "class"
	OutlineStruct    OutlineKind = "struct"
	OutlineFunction  OutlineKind = "function"
	OutlineMethod    OutlineKind = "method"
	OutlineProperty  OutlineKind = "property"
	OutlineVariable  OutlineKind = "variable"
	OutlineHeading   OutlineKind = "heading"
)

// OutlineItem 表示大纲弹窗中的一条符号或标题节点
type OutlineItem struct {
	ID     string
	Name   string
	Kind   OutlineKind
	Depth  int
	Offset int
	Line   int
}

// ClampOffset 将字节偏移量安全钳制到 [0, len(text)] 且对齐到有效 UTF-8 边界
func ClampOffset(offset int, text string) int {
	if offset <= 0 {
		return 0
	}
	if offset >= len(text) {
		return len(text)
	}
	// 若恰好落在多字节 UTF-8 续字节上，向左退回到字符起始字节
	for offset > 0 && !utf8.RuneStart(text[offset]) {
		offset--
	}
	return offset
}

// Collapsed 构造指定字节偏移处的折叠光标
func Collapsed(offset int) Selection {
	return Selection{Anchor: offset, Head: offset}
}

// NormalizeSelections 对多光标集合按位置排序并合并重叠或相邻折叠光标
func NormalizeSelections(sels []Selection, text string) []Selection {
	if len(sels) == 0 {
		return []Selection{Collapsed(0)}
	}
	clamped := make([]Selection, len(sels))
	for i, s := range sels {
		clamped[i] = Selection{
			Anchor: ClampOffset(s.Anchor, text),
			Head:   ClampOffset(s.Head, text),
		}
	}
	slices.SortFunc(clamped, func(a, b Selection) int {
		ra, rb := a.Ordered(), b.Ordered()
		if ra.Start != rb.Start {
			return ra.Start - rb.Start
		}
		return ra.End - rb.End
	})
	merged := make([]Selection, 0, len(clamped))
	for _, cur := range clamped {
		if len(merged) == 0 {
			merged = append(merged, cur)
			continue
		}
		last := merged[len(merged)-1]
		prevR, curR := last.Ordered(), cur.Ordered()
		prevEmpty := prevR.Start == prevR.End
		curEmpty := curR.Start == curR.End
		var overlaps bool
		switch {
		case prevEmpty && curEmpty:
			overlaps = prevR.Start == curR.Start
		case prevEmpty || curEmpty:
			overlaps = curR.Start >= prevR.Start && curR.End <= prevR.End
		default:
			overlaps = curR.Start <= prevR.End
		}
		if !overlaps {
			merged = append(merged, cur)
			continue
		}
		start := min(prevR.Start, curR.Start)
		end := max(prevR.End, curR.End)
		backward := last.Head < last.Anchor || cur.Head < cur.Anchor
		if backward {
			merged[len(merged)-1] = Selection{Anchor: end, Head: start}
		} else {
			merged[len(merged)-1] = Selection{Anchor: start, Head: end}
		}
	}
	return merged
}

// ComputeLineBounds 计算每一行不含换行符的字节区间切片
func ComputeLineBounds(text string) []TextRange {
	bounds := make([]TextRange, 0, 32)
	lineStart := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			bounds = append(bounds, TextRange{Start: lineStart, End: i})
			lineStart = i + 1
		}
	}
	bounds = append(bounds, TextRange{Start: lineStart, End: len(text)})
	return bounds
}

// LineAndRuneCol 返回偏移量所在 0 基行号与字符（rune）列号
func LineAndRuneCol(offset int, text string) (line int, runeCol int) {
	safe := ClampOffset(offset, text)
	bounds := ComputeLineBounds(text)
	for i, b := range bounds {
		if safe >= b.Start && safe <= b.End {
			return i, utf8.RuneCountInString(text[b.Start:safe])
		}
	}
	last := bounds[len(bounds)-1]
	return len(bounds) - 1, utf8.RuneCountInString(text[last.Start:last.End])
}

// OffsetAtLineRuneCol 将 0 基行号与字符（rune）列号转换为安全 UTF-8 字节偏移
func OffsetAtLineRuneCol(line int, runeCol int, text string) int {
	bounds := ComputeLineBounds(text)
	if len(bounds) == 0 {
		return 0
	}
	safeLine := max(0, min(line, len(bounds)-1))
	b := bounds[safeLine]
	if runeCol <= 0 {
		return b.Start
	}
	pos := b.Start
	for count := 0; count < runeCol && pos < b.End; count++ {
		_, size := utf8.DecodeRuneInString(text[pos:b.End])
		pos += size
	}
	return pos
}

// leadingIndentBytes 计算指定行起首空白字符（空格与 Tab）占据的字节长度
func leadingIndentBytes(text string, bound TextRange) int {
	pos := bound.Start
	for pos < bound.End && (text[pos] == ' ' || text[pos] == '\t') {
		pos++
	}
	return pos - bound.Start
}

// uniqueSelectedLines 收集选区触及的升序唯一行号列表
func uniqueSelectedLines(text string, sels []Selection) []int {
	bounds := ComputeLineBounds(text)
	seen := make(map[int]bool)
	norm := NormalizeSelections(sels, text)
	for _, s := range norm {
		r := s.Ordered()
		startLine, _ := LineAndRuneCol(r.Start, text)
		endLine, _ := LineAndRuneCol(r.End, text)
		// 选区恰好停在下一行行首时，不把下一行算入受影响行
		if r.End > r.Start && endLine < len(bounds) && r.End == bounds[endLine].Start {
			endLine--
		}
		for l := startLine; l <= max(startLine, endLine); l++ {
			seen[l] = true
		}
	}
	lines := make([]int, 0, len(seen))
	for l := range seen {
		lines = append(lines, l)
	}
	slices.Sort(lines)
	return lines
}

// runeCategory 将 Unicode 字符划分为空白、单词字符或标点三类
type runeCategory uint8

const (
	catSpace runeCategory = iota
	catWord
	catPunct
)

// isWordRune 判断字符是否属于标识符或汉字等词字符
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

// classifyRune 返回字符类别
func classifyRune(r rune) runeCategory {
	if unicode.IsSpace(r) {
		return catSpace
	}
	if isWordRune(r) {
		return catWord
	}
	return catPunct
}

// WordRangeAt 返回光标位置所在的单词字节区间，若不在单词上则返回 false
func WordRangeAt(offset int, text string) (TextRange, bool) {
	if len(text) == 0 {
		return TextRange{}, false
	}
	safe := ClampOffset(offset, text)
	anchor := safe
	if anchor >= len(text) {
		_, size := utf8.DecodeLastRuneInString(text)
		anchor = len(text) - size
	}
	r, _ := utf8.DecodeRuneInString(text[anchor:])
	if !isWordRune(r) && anchor > 0 {
		prevR, prevSize := utf8.DecodeLastRuneInString(text[:anchor])
		if isWordRune(prevR) {
			anchor -= prevSize
			r = prevR
		}
	}
	if !isWordRune(r) {
		return TextRange{}, false
	}
	start := anchor
	for start > 0 {
		prevR, size := utf8.DecodeLastRuneInString(text[:start])
		if !isWordRune(prevR) {
			break
		}
		start -= size
	}
	_, curSize := utf8.DecodeRuneInString(text[anchor:])
	end := anchor + curSize
	for end < len(text) {
		nextR, size := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(nextR) {
			break
		}
		end += size
	}
	return TextRange{Start: start, End: end}, true
}

// SearchRanges 查找子串在文本中的全部非重叠出现位置
func SearchRanges(query, text string) []TextRange {
	if query == "" || len(query) > len(text) {
		return nil
	}
	var out []TextRange
	pos := 0
	for pos <= len(text)-len(query) {
		idx := strings.Index(text[pos:], query)
		if idx < 0 {
			break
		}
		abs := pos + idx
		out = append(out, TextRange{Start: abs, End: abs + len(query)})
		pos = abs + len(query)
	}
	return out
}

// MoveToLineStart 实现 IDEA Smart Home：在首非空白字符与第 0 列之间切换
func MoveToLineStart(text string, sels []Selection, extend bool) []Selection {
	bounds := ComputeLineBounds(text)
	norm := NormalizeSelections(sels, text)
	out := make([]Selection, len(norm))
	for i, s := range norm {
		line, _ := LineAndRuneCol(s.Head, text)
		b := bounds[line]
		smart := b.Start + leadingIndentBytes(text, b)
		target := smart
		if s.Head == smart {
			target = b.Start
		}
		if extend {
			out[i] = Selection{Anchor: s.Anchor, Head: target}
		} else {
			out[i] = Collapsed(target)
		}
	}
	return out
}

// MoveToLineEnd 将每个光标移动到当前行尾
func MoveToLineEnd(text string, sels []Selection, extend bool) []Selection {
	bounds := ComputeLineBounds(text)
	norm := NormalizeSelections(sels, text)
	out := make([]Selection, len(norm))
	for i, s := range norm {
		line, _ := LineAndRuneCol(s.Head, text)
		target := bounds[line].End
		if extend {
			out[i] = Selection{Anchor: s.Anchor, Head: target}
		} else {
			out[i] = Collapsed(target)
		}
	}
	return out
}

// MoveToFileStart 跳转到文件开头，支持扩选时保留主锚点
func MoveToFileStart(text string, sels []Selection, extend bool) []Selection {
	if !extend {
		return []Selection{Collapsed(0)}
	}
	norm := NormalizeSelections(sels, text)
	return []Selection{{Anchor: norm[0].Anchor, Head: 0}}
}

// MoveToFileEnd 跳转到文件末尾，支持扩选时保留最末锚点
func MoveToFileEnd(text string, sels []Selection, extend bool) []Selection {
	if !extend {
		return []Selection{Collapsed(len(text))}
	}
	norm := NormalizeSelections(sels, text)
	return []Selection{{Anchor: norm[len(norm)-1].Anchor, Head: len(text)}}
}

// stepWordLeft 向左跳过空白后跨过同一类别的连续字符
func stepWordLeft(text string, offset int) int {
	pos := ClampOffset(offset, text)
	for pos > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:pos])
		if classifyRune(r) != catSpace {
			break
		}
		pos -= size
	}
	if pos > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:pos])
		cat := classifyRune(r)
		for pos > 0 {
			prev, size := utf8.DecodeLastRuneInString(text[:pos])
			if classifyRune(prev) != cat {
				break
			}
			pos -= size
		}
	}
	return pos
}

// stepWordRight 向右跳过空白后跨过同一类别的连续字符
func stepWordRight(text string, offset int) int {
	pos := ClampOffset(offset, text)
	for pos < len(text) {
		r, size := utf8.DecodeRuneInString(text[pos:])
		if classifyRune(r) != catSpace {
			break
		}
		pos += size
	}
	if pos < len(text) {
		r, _ := utf8.DecodeRuneInString(text[pos:])
		cat := classifyRune(r)
		for pos < len(text) {
			next, size := utf8.DecodeRuneInString(text[pos:])
			if classifyRune(next) != cat {
				break
			}
			pos += size
		}
	}
	return pos
}

// MoveWordLeft 向左跳转一个词边界
func MoveWordLeft(text string, sels []Selection, extend bool) []Selection {
	norm := NormalizeSelections(sels, text)
	out := make([]Selection, len(norm))
	for i, s := range norm {
		next := stepWordLeft(text, s.Head)
		if extend {
			out[i] = Selection{Anchor: s.Anchor, Head: next}
		} else {
			out[i] = Collapsed(next)
		}
	}
	return out
}

// MoveWordRight 向右跳转一个词边界
func MoveWordRight(text string, sels []Selection, extend bool) []Selection {
	norm := NormalizeSelections(sels, text)
	out := make([]Selection, len(norm))
	for i, s := range norm {
		next := stepWordRight(text, s.Head)
		if extend {
			out[i] = Selection{Anchor: s.Anchor, Head: next}
		} else {
			out[i] = Collapsed(next)
		}
	}
	return out
}

// GotoLine 跳转到指定 1 基行号的首非空白字符处
func GotoLine(text string, line1Based int) []Selection {
	bounds := ComputeLineBounds(text)
	idx := max(0, min(line1Based-1, len(bounds)-1))
	b := bounds[idx]
	return []Selection{Collapsed(b.Start + leadingIndentBytes(text, b))}
}

// DeleteLines 删除选区触及的全部行，并保持各光标原有的逻辑列位置
func DeleteLines(text string, sels []Selection) TextEditResult {
	lines := strings.Split(text, "\n")
	norm := NormalizeSelections(sels, text)
	targetLines := uniqueSelectedLines(text, norm)
	_, primaryCol := LineAndRuneCol(norm[0].Head, text)

	for i := len(targetLines) - 1; i >= 0; i-- {
		idx := targetLines[i]
		if len(lines) == 1 {
			lines[0] = ""
		} else {
			lines = slices.Delete(lines, idx, idx+1)
		}
	}

	newText := strings.Join(lines, "\n")
	nextSels := make([]Selection, 0, len(targetLines))
	for removed, origLine := range targetLines {
		adj := min(origLine-removed, len(lines)-1)
		nextSels = append(nextSels, Collapsed(OffsetAtLineRuneCol(adj, primaryCol, newText)))
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// ExtractClipboardText 按 IDEA 语义提取写往系统剪贴板的文本
// 全部光标折叠时按行复制：按文档行号升序去重，每行带末尾换行符，完全空文档得到空串；
// 存在非空选区时只提取这些选区，按顺序以换行符拼接，折叠光标不参与。
func ExtractClipboardText(text string, sels []Selection) string {
	norm := NormalizeSelections(sels, text)
	var blocks []string
	for _, s := range norm {
		if s.Empty() {
			continue
		}
		r := s.Ordered()
		blocks = append(blocks, text[r.Start:r.End])
	}
	if len(blocks) > 0 {
		return strings.Join(blocks, "\n")
	}
	// 完全空文档没有行可复制，返回空串，而不是一个孤立的换行符
	if text == "" {
		return ""
	}
	bounds := ComputeLineBounds(text)
	var b strings.Builder
	// uniqueSelectedLines 已保证行号升序且唯一，多个光标落在同一行只出现一次
	for _, idx := range uniqueSelectedLines(text, norm) {
		b.WriteString(text[bounds[idx].Start:bounds[idx].End])
		b.WriteByte('\n')
	}
	return b.String()
}

// CutSelections 剪切当前选区，返回写往剪贴板的文本与剪切后的文本和光标
// 全部光标折叠时等同「复制行 + 删除这些行」，删除结果复用 DeleteLines 的整行语义；
// 存在非空选区时仅移除非空区间，折叠光标只是被前方删掉的字节顶左，不额外吞掉字符。
func CutSelections(text string, sels []Selection) (string, TextEditResult) {
	clipText := ExtractClipboardText(text, sels)
	norm := NormalizeSelections(sels, text)
	hasNonEmpty := slices.ContainsFunc(norm, func(s Selection) bool { return !s.Empty() })
	if !hasNonEmpty {
		return clipText, DeleteLines(text, norm)
	}

	var b strings.Builder
	cursor := 0
	removed := 0
	nextSels := make([]Selection, 0, len(norm))
	// norm 按位置升序且已合并重叠选区，一趟扫描即可拼接剩余文本
	for _, s := range norm {
		r := s.Ordered()
		if s.Empty() {
			// 折叠光标前面被删掉多少字节，它自己就向左挪多少字节
			nextSels = append(nextSels, Collapsed(s.Head-removed))
			continue
		}
		b.WriteString(text[cursor:r.Start])
		cursor = r.End
		// 折叠位置为该选区起点减去它前面已删除的字节数
		nextSels = append(nextSels, Collapsed(r.Start-removed))
		removed += r.End - r.Start
	}
	b.WriteString(text[cursor:])
	newText := b.String()
	return clipText, TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// DuplicateLines 将选区触及的行复制到紧邻下方，光标跟随落到复制行
func DuplicateLines(text string, sels []Selection) TextEditResult {
	lines := strings.Split(text, "\n")
	norm := NormalizeSelections(sels, text)
	targetLines := uniqueSelectedLines(text, norm)
	inserted := 0
	type caretPos struct{ line, col int }
	carets := make([]caretPos, 0, len(targetLines))

	for _, origLine := range targetLines {
		curIdx := origLine + inserted
		col := 0
		for _, s := range norm {
			l, c := LineAndRuneCol(s.Head, text)
			if l == origLine {
				col = c
				break
			}
		}
		lines = slices.Insert(lines, curIdx+1, lines[curIdx])
		inserted++
		carets = append(carets, caretPos{line: curIdx + 1, col: col})
	}

	newText := strings.Join(lines, "\n")
	nextSels := make([]Selection, len(carets))
	for i, c := range carets {
		nextSels[i] = Collapsed(OffsetAtLineRuneCol(c.line, c.col, newText))
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// SplitLines 在光标处断行并继承缩进，但保持光标停留在原行断点处
func SplitLines(text string, sels []Selection) TextEditResult {
	norm := NormalizeSelections(sels, text)
	bounds := ComputeLineBounds(text)
	var buf strings.Builder
	cursorPos := 0
	carets := make([]Selection, 0, len(norm))

	for _, s := range norm {
		r := s.Ordered()
		line, _ := LineAndRuneCol(r.Start, text)
		indent := text[bounds[line].Start : bounds[line].Start+leadingIndentBytes(text, bounds[line])]
		buf.WriteString(text[cursorPos:r.Start])
		carets = append(carets, Collapsed(buf.Len()))
		buf.WriteByte('\n')
		buf.WriteString(indent)
		cursorPos = r.End
	}
	buf.WriteString(text[cursorPos:])
	newText := buf.String()
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(carets, newText),
	}
}

// JoinLines 将当前行与下一行拼接并自动清理多余空白，光标落在拼接缝处
func JoinLines(text string, sels []Selection) TextEditResult {
	lines := strings.Split(text, "\n")
	targetLines := uniqueSelectedLines(text, sels)
	type caretPos struct{ line, col int }
	carets := make([]caretPos, 0, len(targetLines))
	merged := 0

	for _, origLine := range targetLines {
		idx := origLine - merged
		if idx < 0 || idx >= len(lines)-1 {
			safeIdx := max(0, min(idx, len(lines)-1))
			carets = append(carets, caretPos{line: safeIdx, col: utf8.RuneCountInString(lines[safeIdx])})
			continue
		}
		first := strings.TrimRight(lines[idx], " \t\r")
		second := strings.TrimLeft(lines[idx+1], " \t\r")
		sep := ""
		if first != "" && second != "" {
			sep = " "
		}
		caretCol := utf8.RuneCountInString(first)
		lines[idx] = first + sep + second
		lines = slices.Delete(lines, idx+1, idx+2)
		merged++
		carets = append(carets, caretPos{line: idx, col: caretCol})
	}

	newText := strings.Join(lines, "\n")
	nextSels := make([]Selection, len(carets))
	for i, c := range carets {
		nextSels[i] = Collapsed(OffsetAtLineRuneCol(c.line, c.col, newText))
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// insertBlankLine 共享在当前行上方或下方插入带缩进新行的逻辑
func insertBlankLine(text string, sels []Selection, above bool) TextEditResult {
	lines := strings.Split(text, "\n")
	targetLines := uniqueSelectedLines(text, sels)
	inserted := 0
	type caretPos struct{ line, col int }
	carets := make([]caretPos, 0, len(targetLines))

	for _, origLine := range targetLines {
		idx := origLine + inserted
		lineText := lines[idx]
		indentEnd := 0
		for indentEnd < len(lineText) && (lineText[indentEnd] == ' ' || lineText[indentEnd] == '\t') {
			indentEnd++
		}
		indent := lineText[:indentEnd]
		insertPos := idx + 1
		if above {
			insertPos = idx
		}
		lines = slices.Insert(lines, insertPos, indent)
		inserted++
		carets = append(carets, caretPos{line: insertPos, col: utf8.RuneCountInString(indent)})
	}

	newText := strings.Join(lines, "\n")
	nextSels := make([]Selection, len(carets))
	for i, c := range carets {
		nextSels[i] = Collapsed(OffsetAtLineRuneCol(c.line, c.col, newText))
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// InsertLineBelow 在当前行下方插入继承缩进的新行
func InsertLineBelow(text string, sels []Selection) TextEditResult {
	return insertBlankLine(text, sels, false)
}

// InsertLineAbove 在当前行上方插入继承缩进的新行
func InsertLineAbove(text string, sels []Selection) TextEditResult {
	return insertBlankLine(text, sels, true)
}

// MoveLines 将选中的连续行块整体向上（dir < 0）或向下（dir > 0）移动一行
func MoveLines(dir int, text string, sels []Selection) TextEditResult {
	lines := strings.Split(text, "\n")
	norm := NormalizeSelections(sels, text)
	if len(lines) <= 1 {
		return TextEditResult{Text: text, Selections: norm}
	}
	selected := uniqueSelectedLines(text, norm)
	startLine := selected[0]
	endLine := selected[len(selected)-1]
	delta := 0

	if dir < 0 {
		if startLine <= 0 {
			return TextEditResult{Text: text, Selections: norm}
		}
		// 将上方紧邻一行抽出来插到块尾之后，等效于整个块上移一行
		above := lines[startLine-1]
		lines = slices.Delete(lines, startLine-1, startLine)
		lines = slices.Insert(lines, endLine, above)
		delta = -1
	} else {
		if endLine >= len(lines)-1 {
			return TextEditResult{Text: text, Selections: norm}
		}
		// 将下方紧邻一行抽出来插到块首之前，等效于整个块下移一行
		below := lines[endLine+1]
		lines = slices.Delete(lines, endLine+1, endLine+2)
		lines = slices.Insert(lines, startLine, below)
		delta = 1
	}

	newText := strings.Join(lines, "\n")
	nextSels := make([]Selection, len(norm))
	for i, s := range norm {
		aLine, aCol := LineAndRuneCol(s.Anchor, text)
		hLine, hCol := LineAndRuneCol(s.Head, text)
		nextSels[i] = Selection{
			Anchor: OffsetAtLineRuneCol(aLine+delta, aCol, newText),
			Head:   OffsetAtLineRuneCol(hLine+delta, hCol, newText),
		}
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// ToggleLineComments 按语言注释前缀对选中行执行统一行注释或取消注释
func ToggleLineComments(text string, sels []Selection, prefix string) TextEditResult {
	norm := NormalizeSelections(sels, text)
	if prefix == "" {
		return TextEditResult{Text: text, Selections: norm}
	}
	lines := strings.Split(text, "\n")
	targetLines := uniqueSelectedLines(text, norm)
	var nonEmpty []int
	for _, idx := range targetLines {
		if strings.TrimSpace(lines[idx]) != "" {
			nonEmpty = append(nonEmpty, idx)
		}
	}
	checkLines := targetLines
	if len(nonEmpty) > 0 {
		checkLines = nonEmpty
	}

	markerSpace := prefix + " "
	allCommented := true
	for _, idx := range checkLines {
		if !strings.HasPrefix(strings.TrimLeft(lines[idx], " \t"), prefix) {
			allCommented = false
			break
		}
	}

	type lineAdj struct{ colThresh, delta int }
	adjustments := make(map[int]lineAdj, len(targetLines))

	if allCommented {
		for _, idx := range checkLines {
			line := lines[idx]
			trimmed := strings.TrimLeft(line, " \t")
			indentBytes := len(line) - len(trimmed)
			indentRunes := utf8.RuneCountInString(line[:indentBytes])
			removeBytes := len(prefix)
			removeRunes := utf8.RuneCountInString(prefix)
			if strings.HasPrefix(trimmed, markerSpace) {
				removeBytes = len(markerSpace)
				removeRunes = utf8.RuneCountInString(markerSpace)
			}
			lines[idx] = line[:indentBytes] + line[indentBytes+removeBytes:]
			adjustments[idx] = lineAdj{colThresh: indentRunes, delta: -removeRunes}
		}
	} else {
		minIndentBytes := -1
		for _, idx := range checkLines {
			line := lines[idx]
			indentBytes := len(line) - len(strings.TrimLeft(line, " \t"))
			if minIndentBytes == -1 || indentBytes < minIndentBytes {
				minIndentBytes = indentBytes
			}
		}
		if minIndentBytes < 0 {
			minIndentBytes = 0
		}
		markerRunes := utf8.RuneCountInString(markerSpace)
		for _, idx := range targetLines {
			line := lines[idx]
			padCount := 0
			if len(line) < minIndentBytes {
				padCount = minIndentBytes - len(line)
			}
			insertAt := min(minIndentBytes, len(line))
			pad := strings.Repeat(" ", padCount)
			lines[idx] = line[:insertAt] + pad + markerSpace + line[insertAt:]
			threshRunes := utf8.RuneCountInString(line[:insertAt])
			adjustments[idx] = lineAdj{colThresh: threshRunes, delta: padCount + markerRunes}
		}
	}

	newText := strings.Join(lines, "\n")
	adjustOffset := func(off int) int {
		l, col := LineAndRuneCol(off, text)
		adj, ok := adjustments[l]
		if !ok {
			return OffsetAtLineRuneCol(l, col, newText)
		}
		nextCol := col
		if adj.delta > 0 {
			if col >= adj.colThresh {
				nextCol = col + adj.delta
			}
		} else if col > adj.colThresh {
			nextCol = max(adj.colThresh, col+adj.delta)
		}
		return OffsetAtLineRuneCol(l, nextCol, newText)
	}

	nextSels := make([]Selection, len(norm))
	for i, s := range norm {
		nextSels[i] = Selection{
			Anchor: adjustOffset(s.Anchor),
			Head:   adjustOffset(s.Head),
		}
	}
	return TextEditResult{
		Text:       newText,
		Selections: NormalizeSelections(nextSels, newText),
	}
}

// UpdateColumnCarets 实现带列记忆锚点的可逆多光标扩展与回退
func UpdateColumnCarets(dir int, text string, current []Selection, anchor *ColumnCaretAnchor) ([]Selection, ColumnCaretAnchor) {
	bounds := ComputeLineBounds(text)
	norm := NormalizeSelections(current, text)
	primaryLine, primaryCol := LineAndRuneCol(norm[0].Head, text)

	base := ColumnCaretAnchor{
		AnchorLine: primaryLine,
		HeadLine:   primaryLine,
		TargetCol:  primaryCol,
	}
	if anchor != nil {
		base = *anchor
	}

	nextHead := base.HeadLine
	if dir > 0 {
		nextHead = min(len(bounds)-1, base.HeadLine+1)
	} else {
		nextHead = max(0, base.HeadLine-1)
	}

	lo := min(base.AnchorLine, nextHead)
	hi := max(base.AnchorLine, nextHead)
	out := make([]Selection, 0, hi-lo+1)
	for line := lo; line <= hi; line++ {
		out = append(out, Collapsed(OffsetAtLineRuneCol(line, base.TargetCol, text)))
	}
	base.HeadLine = nextHead
	return out, base
}

// SelectNextOccurrence 选中当前单词或向后追加下一个匹配选区
func SelectNextOccurrence(text string, sels []Selection) []Selection {
	norm := NormalizeSelections(sels, text)
	first := norm[0]
	if len(norm) == 1 && first.Empty() {
		if word, ok := WordRangeAt(first.Head, text); ok {
			return []Selection{{Anchor: word.Start, Head: word.End}}
		}
		return norm
	}

	var seed *Selection
	for i := range norm {
		if !norm[i].Empty() {
			seed = &norm[i]
			break
		}
	}
	if seed == nil {
		return norm
	}
	seedR := seed.Ordered()
	needle := text[seedR.Start:seedR.End]
	matches := SearchRanges(needle, text)
	if len(matches) == 0 {
		return norm
	}

	existing := make(map[TextRange]bool, len(norm))
	for _, s := range norm {
		existing[s.Ordered()] = true
	}

	lastEnd := norm[len(norm)-1].Ordered().End
	var candidates []TextRange
	for _, m := range matches {
		if m.Start >= lastEnd {
			candidates = append(candidates, m)
		}
	}
	for _, m := range matches {
		if m.Start < lastEnd {
			candidates = append(candidates, m)
		}
	}
	for _, cand := range candidates {
		if !existing[cand] {
			next := append(slices.Clone(norm), Selection{Anchor: cand.Start, Head: cand.End})
			return NormalizeSelections(next, text)
		}
	}
	return norm
}

// SelectAllOccurrences 选中全篇与当前选区或光标词完全一致的所有出现位置
func SelectAllOccurrences(text string, sels []Selection) []Selection {
	norm := NormalizeSelections(sels, text)
	primary := norm[0]
	ordered := primary.Ordered()

	var needle string
	if ordered.End > ordered.Start {
		needle = text[ordered.Start:ordered.End]
	} else if word, ok := WordRangeAt(ordered.Start, text); ok {
		needle = text[word.Start:word.End]
	}
	if needle == "" {
		return norm
	}
	matches := SearchRanges(needle, text)
	if len(matches) == 0 {
		return norm
	}
	out := make([]Selection, len(matches))
	for i, m := range matches {
		out[i] = Selection{Anchor: m.Start, Head: m.End}
	}
	return NormalizeSelections(out, text)
}

// isInNonCode 判断偏移量是否落在注释或字符串内部非代码区
func isInNonCode(offset int, nonCode []TextRange) bool {
	for _, r := range nonCode {
		if offset >= r.Start && offset < r.End {
			return true
		}
	}
	return false
}

// matchingCloseFor 返回与括号对应的配对括号字符
func matchingBracketFor(ch byte) (byte, bool) {
	switch ch {
	case '(':
		return ')', true
	case '[':
		return ']', true
	case '{':
		return '}', true
	case ')':
		return '(', true
	case ']':
		return '[', true
	case '}':
		return '{', true
	default:
		return 0, false
	}
}

// isOpenBracket 判断字节是否为左括号
func isOpenBracket(ch byte) bool {
	return ch == '(' || ch == '[' || ch == '{'
}

// isCloseBracket 判断字节是否为右括号
func isCloseBracket(ch byte) bool {
	return ch == ')' || ch == ']' || ch == '}'
}

// FindEnclosingOpenBracket 向左查找最近未闭合的外层左括号偏移（跳过注释和字符串）
func FindEnclosingOpenBracket(offset int, text string, nonCode []TextRange) (int, bool) {
	var closeStack []byte
	for i := min(offset, len(text)) - 1; i >= 0; i-- {
		if isInNonCode(i, nonCode) {
			continue
		}
		ch := text[i]
		if isCloseBracket(ch) {
			closeStack = append(closeStack, ch)
		} else if isOpenBracket(ch) {
			expected, _ := matchingBracketFor(ch)
			if n := len(closeStack); n > 0 && closeStack[n-1] == expected {
				closeStack = closeStack[:n-1]
			} else {
				return i, true
			}
		}
	}
	return 0, false
}

// FindMatchingBracketOffset 查找光标当前所在或紧邻括号的配对括号位置
func FindMatchingBracketOffset(offset int, text string, nonCode []TextRange) (int, bool) {
	for _, pos := range []int{offset, offset - 1} {
		if pos < 0 || pos >= len(text) || isInNonCode(pos, nonCode) {
			continue
		}
		ch := text[pos]
		if !isOpenBracket(ch) && !isCloseBracket(ch) {
			continue
		}
		target, _ := matchingBracketFor(ch)
		step := -1
		if isOpenBracket(ch) {
			step = 1
		}
		depth := 0
		for idx := pos + step; idx >= 0 && idx < len(text); idx += step {
			if isInNonCode(idx, nonCode) {
				continue
			}
			cur := text[idx]
			if cur == ch {
				depth++
			} else if cur == target {
				if depth == 0 {
					return idx, true
				}
				depth--
			}
		}
	}
	return 0, false
}

// CollectBracketPairRanges 收集全篇配对括号的含括号与不含括号内部区间，供扩选使用
func CollectBracketPairRanges(text string, nonCode []TextRange) []TextRange {
	type stackEntry struct {
		ch    byte
		start int
	}
	var stack []stackEntry
	var ranges []TextRange
	for i := 0; i < len(text); i++ {
		if isInNonCode(i, nonCode) {
			continue
		}
		ch := text[i]
		if isOpenBracket(ch) {
			stack = append(stack, stackEntry{ch: ch, start: i})
		} else if isCloseBracket(ch) {
			expected, _ := matchingBracketFor(ch)
			for s := len(stack) - 1; s >= 0; s-- {
				if stack[s].ch == expected {
					openStart := stack[s].start
					stack = stack[:s]
					ranges = append(ranges, TextRange{Start: openStart, End: i + 1})
					if i > openStart+1 {
						ranges = append(ranges, TextRange{Start: openStart + 1, End: i})
					}
					break
				}
			}
		}
	}
	return ranges
}

// crossesStructuralBoundary 判断行级或段落候选区间是否与任意多行 AST 节点/配对括号发生跨边界部分重叠
func crossesStructuralBoundary(r TextRange, structural []TextRange, docLen int) bool {
	for _, s := range structural {
		// 跳过覆盖整篇文档的根节点，避免误杀首行与末行的正常行级扩选
		if s.Start == 0 && s.End == docLen {
			continue
		}
		if (s.Start >= r.Start && s.Start < r.End && s.End > r.End) ||
			(s.Start < r.Start && s.End > r.Start && s.End <= r.End) {
			return true
		}
	}
	return false
}

// collectTextHierarchyRanges 收集纯文本语义层级的候选扩选范围（词→去缩进行→整行→段落→全文），并过滤跨语法块边界的半截行/段
func collectTextHierarchyRanges(text string, sel Selection, structural []TextRange) []TextRange {
	var candidates []TextRange
	ordered := sel.Ordered()
	if word, ok := WordRangeAt(ordered.Start, text); ok {
		candidates = append(candidates, word)
	}
	bounds := ComputeLineBounds(text)
	line, _ := LineAndRuneCol(ordered.Start, text)
	if line >= 0 && line < len(bounds) {
		b := bounds[line]
		trimmedStart := b.Start + leadingIndentBytes(text, b)
		if trimmedStart < b.End {
			trimmed := TextRange{Start: trimmedStart, End: b.End}
			if !crossesStructuralBoundary(trimmed, structural, len(text)) {
				candidates = append(candidates, trimmed)
			}
		}
		if !crossesStructuralBoundary(b, structural, len(text)) {
			candidates = append(candidates, b)
		}
	}
	// 收集由非空行组成的连续段落区间，同样不可破坏多行语法块边界
	paraStart := line
	for paraStart > 0 && strings.TrimSpace(text[bounds[paraStart-1].Start:bounds[paraStart-1].End]) != "" {
		paraStart--
	}
	paraEnd := line
	for paraEnd < len(bounds)-1 && strings.TrimSpace(text[bounds[paraEnd+1].Start:bounds[paraEnd+1].End]) != "" {
		paraEnd++
	}
	if paraEnd >= paraStart && paraStart >= 0 && paraEnd < len(bounds) {
		para := TextRange{Start: bounds[paraStart].Start, End: bounds[paraEnd].End}
		if !crossesStructuralBoundary(para, structural, len(text)) {
			candidates = append(candidates, para)
		}
	}
	if len(text) > 0 {
		candidates = append(candidates, TextRange{Start: 0, End: len(text)})
	}
	return candidates
}

// ComputeExpandedSelection 在 AST 节点、括号范围与文本层级中挑出严格大于当前选区的最小父范围
func ComputeExpandedSelection(text string, sel Selection, astScopes, nonCode []TextRange) Selection {
	ordered := sel.Ordered()
	bracketRanges := CollectBracketPairRanges(text, nonCode)
	structural := make([]TextRange, 0, len(bracketRanges)+len(astScopes))
	structural = append(structural, bracketRanges...)
	structural = append(structural, astScopes...)

	candidates := collectTextHierarchyRanges(text, sel, structural)
	candidates = append(candidates, structural...)

	curLen := ordered.End - ordered.Start
	var best *TextRange
	for i := range candidates {
		c := candidates[i]
		if c.Start <= ordered.Start && c.End >= ordered.End && (c.End-c.Start) > curLen && (c.Start < ordered.Start || c.End > ordered.End) {
			if best == nil || (c.End-c.Start) < (best.End-best.Start) {
				copyC := c
				best = &copyC
			}
		}
	}
	if best == nil {
		return sel
	}
	if sel.Head < sel.Anchor {
		return Selection{Anchor: best.End, Head: best.Start}
	}
	return Selection{Anchor: best.Start, Head: best.End}
}

// ComputeActiveOutlineIndex 查找光标之前最近的大纲条目下标
func ComputeActiveOutlineIndex(items []OutlineItem, cursorOffset int) int {
	if len(items) == 0 {
		return -1
	}
	active := -1
	for i, item := range items {
		if item.Offset <= cursorOffset {
			active = i
		} else {
			break
		}
	}
	return active
}

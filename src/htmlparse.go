package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// ---------- 编码识别 ----------
//
// 规则（v1.3 H03）：
//   - BOM 最优先；
//   - 其次只认真实 <meta> 声明（注释、脚本里的假 meta 不算）；
//   - 声明与字节冲突（声明 UTF-8 但字节无效、声明旧编码但解码有字符丢失）
//     直接报错，不生成可能乱码的文件；
//   - 没有声明且不是 UTF-8 时按 GB18030 推断读取，但把不确定性
//     作为文件级提醒返回（uncertain），由 convertFile 标「需检查」；
//   - 声明出现得太晚（>4096 字节）也按声明读，但同样提醒核对。
// 解析层警告（warnings）不含编码推断提醒，避免把推断当成已损坏。

var charsetRe = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-zA-Z0-9_\-]+)`)

// decodeHTML 返回解码文本、编码不确定提醒（空表示确定）和错误。
func decodeHTML(data []byte) (string, string, error) {
	// BOM
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		body := data[3:]
		if !utf8.Valid(body) {
			return "", "", fmt.Errorf("文件带 UTF-8 标记但内容不是有效的 UTF-8，无法可靠读取，请重新导出或核对编码")
		}
		return string(body), "", nil
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) {
		return decodeUTF16Checked(data[2:], true)
	}
	if bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return decodeUTF16Checked(data[2:], false)
	}
	// 真实 meta 声明
	if charset, offset, found := findMetaCharset(data); found {
		s, loss, ok := decodeWithCharset(data, charset)
		if ok {
			if charset == "utf-8" || charset == "utf8" {
				if !utf8.Valid(data) {
					return "", "", fmt.Errorf("文件声明为 UTF-8 但内容不是有效的 UTF-8，无法可靠读取，请核对编码后重试")
				}
				return s, lateNote(offset), nil
			}
			if loss {
				return "", "", fmt.Errorf("文件声明的编码（%s）与内容对不上，有字符读不出来，无法可靠读取，请核对编码后重试", charset)
			}
			note := lateNote(offset)
			// 声明旧编码、字节却也能按 UTF-8 无损读出且结果不同：
			// 两种读法都成立，不能静默当已完成，标需检查核对中文。
			// 不凭有效 UTF-8 强制改写，仍按声明读；纯 ASCII 两边相同不提醒。
			if !strings.HasPrefix(charset, "utf-16") && utf8.Valid(data) && string(data) != s {
				amb := fmt.Sprintf("文件声明的编码（%s）与内容可能对不上：内容也能按 UTF-8 读取，已按声明读取，需检查，请核对中文", charset)
				if note != "" {
					note += "；" + amb
				} else {
					note = amb
				}
			}
			return s, note, nil
		}
		// 声明了不认识的编码：按推断读，但提醒核对
		s, note := decodeInferred(data)
		if note == "" {
			note = fmt.Sprintf("文件声明的编码（%s）不认识，已按推断读取，需检查，请核对中文", charset)
		}
		return s, note, nil
	}
	s, note := decodeInferred(data)
	return s, note, nil
}

func lateNote(offset int) string {
	if offset > 4096 {
		return "编码声明出现得太晚，已按声明读取，需检查，请核对中文"
	}
	return ""
}

// decodeInferred 无声明时推断：UTF-8 有效就确定；否则按 GB18030 读并提醒。
func decodeInferred(data []byte) (string, string) {
	if utf8.Valid(data) {
		return string(data), ""
	}
	s, loss, ok := decodeWithCharset(data, "gb18030")
	if !ok {
		return string(data), "文件没有声明编码且无法确定编码，需检查，请核对中文"
	}
	note := "文件没有声明编码，已按 GB18030 推断读取，需检查，请核对中文"
	if loss {
		note = "文件没有声明编码，已按 GB18030 推断读取且有字符读不出来，需检查，请核对中文"
	}
	return s, note
}

func decodeUTF16Checked(data []byte, littleEndian bool) (string, string, error) {
	if len(data)%2 != 0 {
		return "", "", fmt.Errorf("文件是 UTF-16 但字节数不对，无法可靠读取，请重新导出")
	}
	u16 := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if littleEndian {
			u16 = append(u16, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u16 = append(u16, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	// 未配对的代理项说明内容损坏
	for i := 0; i < len(u16); i++ {
		c := u16[i]
		if c >= 0xD800 && c <= 0xDBFF {
			if i+1 >= len(u16) || u16[i+1] < 0xDC00 || u16[i+1] > 0xDFFF {
				return "", "", fmt.Errorf("文件是 UTF-16 但内容有损坏，无法可靠读取，请重新导出")
			}
			i++
		} else if c >= 0xDC00 && c <= 0xDFFF {
			return "", "", fmt.Errorf("文件是 UTF-16 但内容有损坏，无法可靠读取，请重新导出")
		}
	}
	return string(utf16.Decode(u16)), "", nil
}

// findMetaCharset 扫描真实 <meta> 标签里的 charset 声明。
// 跳过注释和 script/style/title/textarea 的原始文本，假 meta 不算。
// 返回小写 charset、标签字节偏移、是否找到。
func findMetaCharset(data []byte) (string, int, bool) {
	src := string(data)
	i := 0
	n := len(src)
	for i < n {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			break
		}
		i += lt
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		if i+1 >= n || !isTagStart(src[i+1]) {
			i++
			continue
		}
		end := findTagEnd(src, i)
		if end < 0 {
			break
		}
		content := src[i+1 : end]
		name, closing := tagNameOf(content)
		if !closing && (name == "script" || name == "style" || name == "title" || name == "textarea") {
			i = skipRawText(src, end+1, name)
			continue
		}
		if !closing && name == "meta" {
			attrs := parseAttrs(tagAttrText(content))
			if cs := strings.ToLower(strings.TrimSpace(attrs["charset"])); cs != "" {
				return cs, i, true
			}
			// 只有 http-equiv=Content-Type 时才从 content 取编码，
			// description 等普通 meta 里出现 charset 字样不算声明。
			if strings.EqualFold(strings.TrimSpace(attrs["http-equiv"]), "content-type") {
				if m := charsetRe.FindStringSubmatch(attrs["content"]); m != nil {
					return strings.ToLower(m[1]), i, true
				}
			}
		}
		i = end + 1
	}
	return "", 0, false
}

// decodeWithCharset 按指定编码解码。loss 表示解码时有字符丢失（变成 �）。
func decodeWithCharset(data []byte, charset string) (string, bool, bool) {
	var enc encoding.Encoding
	switch charset {
	case "utf-8", "utf8":
		return string(data), !utf8.Valid(data), true
	case "utf-16le", "utf-16":
		s, _, err := decodeUTF16Checked(data, true)
		return s, err != nil, err == nil
	case "utf-16be":
		s, _, err := decodeUTF16Checked(data, false)
		return s, err != nil, err == nil
	case "gbk", "gb2312", "gb-2312", "x-gbk", "chinese", "csiso58gb231280":
		enc = simplifiedchinese.GBK
	case "gb18030":
		enc = simplifiedchinese.GB18030
	case "big5", "big5-hkscs", "cn-big5":
		enc = traditionalchinese.Big5
	case "shift_jis", "shift-jis", "sjis", "windows-31j":
		enc = japanese.ShiftJIS
	case "euc-jp":
		enc = japanese.EUCJP
	case "euc-kr", "windows-949", "ks_c_5601-1987":
		enc = korean.EUCKR
	case "windows-1252", "cp1252":
		enc = charmap.Windows1252
	case "windows-1251", "cp1251":
		enc = charmap.Windows1251
	case "iso-8859-1", "latin1", "iso8859-1":
		enc = charmap.ISO8859_1
	case "iso-8859-2", "latin2":
		enc = charmap.ISO8859_2
	case "koi8-r":
		enc = charmap.KOI8R
	default:
		return "", false, false
	}
	out, _, err := transform.Bytes(enc.NewDecoder(), data)
	if err != nil && len(out) == 0 {
		return "", false, false
	}
	s := string(out)
	return s, strings.ContainsRune(s, '�'), true
}

// ---------- 标签与属性 ----------

func isTagStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '/' || c == '!' || c == '?'
}

// tagNameOf 从标签内容（不含 < >）取小写标签名和是否结束标签
func tagNameOf(content string) (string, bool) {
	s := strings.TrimLeft(content, " \t\r\n")
	closing := false
	if strings.HasPrefix(s, "/") {
		closing = true
		s = strings.TrimLeft(s[1:], " \t\r\n")
	}
	i := 0
	for i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9' || s[i] == '-') {
		i++
	}
	return strings.ToLower(s[:i]), closing
}

// tagAttrText 返回标签内容里标签名之后的属性部分
func tagAttrText(content string) string {
	s := strings.TrimLeft(content, " \t\r\n")
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimLeft(s, " \t\r\n")
	i := 0
	for i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9' || s[i] == '-') {
		i++
	}
	return s[i:]
}

// parseAttrs 解析属性，含布尔属性（如 hidden，值为 ""）。重复属性取第一个。
func parseAttrs(s string) map[string]string {
	attrs := map[string]string{}
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == '/') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' && s[i] != '=' && s[i] != '/' && s[i] != '>' {
			i++
		}
		if i == start {
			i++
			continue
		}
		name := strings.ToLower(s[start:i])
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		value := ""
		if i < n && s[i] == '=' {
			i++
			for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
				i++
			}
			if i < n && (s[i] == '"' || s[i] == '\'') {
				quote := s[i]
				i++
				start = i
				for i < n && s[i] != quote {
					i++
				}
				value = s[start:i]
				if i < n {
					i++
				}
			} else {
				start = i
				for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' && s[i] != '>' {
					i++
				}
				value = s[start:i]
			}
		}
		if _, exists := attrs[name]; !exists {
			attrs[name] = html.UnescapeString(value)
		}
	}
	return attrs
}

// isHiddenAttrs 判断显式隐藏：hidden 布尔属性，或行内最终生效的
// display:none / visibility:hidden。显式 hidden 不被 display 覆盖。
// 不识别外部样式表和脚本动态隐藏（v1.3 范围外，界面会提示核对）。
func isHiddenAttrs(attrs map[string]string) bool {
	if _, ok := attrs["hidden"]; ok {
		return true
	}
	style := attrs["style"]
	if style == "" {
		return false
	}
	// 同一属性重复声明：important 优先，同等重要性后者胜
	type declVal struct {
		value     string
		important bool
		set       bool
	}
	var display, visibility declVal
	apply := func(dst *declVal, value string, important bool) {
		if !dst.set || important || !dst.important {
			*dst = declVal{value: value, important: important, set: true}
		}
	}
	for _, decl := range splitStyleDecls(stripCSSComments(style)) {
		prop, value, important, ok := parseStyleDecl(decl)
		if !ok {
			continue
		}
		switch prop {
		case "display":
			apply(&display, value, important)
		case "visibility":
			apply(&visibility, value, important)
		}
	}
	if display.set && display.value == "none" {
		return true
	}
	return visibility.set && (visibility.value == "hidden" || visibility.value == "collapse")
}

// stripCSSComments 去掉 /* */ 注释（换成一个空格，避免把分开的标识符拼起来），
// 引号里的内容不动。未闭合的注释吞掉其后全部（CSS 规则）。
func stripCSSComments(s string) string {
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			b.WriteByte(' ')
			if end < 0 {
				break
			}
			i += 2 + end + 1 // 循环再 i++ 跳过 '/'
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// splitStyleDecls 按引号外的 ';' 切分声明
func splitStyleDecls(s string) []string {
	var out []string
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		} else if c == ';' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// parseStyleDecl 解析一条声明，返回小写属性名、单个标识符值和是否 important。
// 值带引号或多余词元的声明视为无效（ok=false），不参与判定。
func parseStyleDecl(decl string) (prop, value string, important, ok bool) {
	// 找引号外的第一个 ':'
	var quote byte
	colon := -1
	for i := 0; i < len(decl); i++ {
		c := decl[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		} else if c == ':' {
			colon = i
			break
		}
	}
	if colon < 0 {
		return "", "", false, false
	}
	prop = strings.ToLower(strings.TrimSpace(decl[:colon]))
	if prop == "" || strings.ContainsAny(prop, " \t\r\n\"'") {
		return "", "", false, false
	}
	raw := strings.TrimSpace(decl[colon+1:])
	// important 标志：! 与 important 之间可有空白（注释已换成空格）
	if bang := strings.LastIndex(raw, "!"); bang >= 0 {
		if strings.EqualFold(strings.TrimSpace(raw[bang+1:]), "important") {
			important = true
			raw = strings.TrimSpace(raw[:bang])
		}
	}
	value = strings.ToLower(raw)
	if value == "" || strings.ContainsAny(value, " \t\r\n\"'!") {
		return "", "", false, false
	}
	return prop, value, important, true
}

var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"source": true, "track": true, "wbr": true,
}

// skipRawText 从 start 处按原始文本跳到 </name> 结束标签之后（忽略大小写，
// 要求标签名后是空白、/ 或 >，避免 </scriptx> 误判）。找不到则到文末。
func skipRawText(src string, start int, name string) int {
	for i := start; i+1 < len(src); i++ {
		if src[i] != '<' || src[i+1] != '/' {
			continue
		}
		j := i + 2
		k := 0
		for k < len(name) && j+k < len(src) && lowerByte(src[j+k]) == name[k] {
			k++
		}
		if k != len(name) {
			continue
		}
		after := j + len(name)
		if after >= len(src) {
			return len(src)
		}
		c := src[after]
		if c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			end := findTagEnd(src, i)
			if end < 0 {
				return len(src)
			}
			return end + 1
		}
	}
	return len(src)
}

func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

// ---------- 表格解析 ----------

type imgSpec struct {
	src   string
	alt   string
	dispW int
	dispH int
}

type rawCell struct {
	text    strings.Builder
	header  bool
	bold    bool
	align   string
	colSpan int
	rowSpan int
	hidden  bool
	imgs    []imgSpec // 先记规格，确认不隐藏后才真正读图
	link    string
}

type tableCtx struct {
	rows      [][]*rawCell
	rowHidden []bool
	curRow    []*rawCell
	curRowHid bool
	curCell   *rawCell
	caption   string
	captHid   bool
	inCapt    bool
	captText  strings.Builder
	heading   *headingCand // 表格前最近的标题候选（来源遮罩确定后才命名）
	nested    bool
	hidden    bool // 整表隐藏

	colHidden    []bool
	sectionStack []bool // thead/tbody/tfoot 是否隐藏
	inColGroup   bool
	colGroupHid  bool
	colGroupSpan int
	colGroupCols int

	parentCell  *rawCell
	parentTable *tableCtx

	placed map[*rawCell][2]int
	masked map[*rawCell]bool
}

// headingCand 表名候选标题，保留来源。标题在表内时要等所属表、行、列、
// 格的遮罩确定后才允许命名，隐藏范围里的标题不得成为后续表名。
type headingCand struct {
	text   string
	table  *tableCtx // 所在表，表外标题为 nil
	cell   *rawCell  // 所在单元格，不在格内为 nil
	masked bool      // 解析时已确定被屏蔽（整表/整格隐藏）
}

func (tc *tableCtx) sectionHidden() bool {
	for _, h := range tc.sectionStack {
		if h {
			return true
		}
	}
	return false
}

type hiddenElem struct {
	name    string
	sameTag int
	cell    *rawCell  // 在哪个单元格里打开的（收尾清理用）
	table   *tableCtx // 在哪张表里打开的
}

type parser struct {
	baseDir  string
	tables   []*tableCtx
	stack    []*tableCtx
	title    string
	inTitle  bool
	titleHid bool
	titleBuf strings.Builder
	heading  *headingCand // 最近的 h1-h3 候选
	inHead   int          // 正在收集的标题级别，0=无
	headHid  bool
	headBuf  strings.Builder
	headTbl  *tableCtx // 标题所在表（表外为 nil）
	headCell *rawCell  // 标题所在单元格（不在格内为 nil）

	hiddenStack   []hiddenElem
	hiddenSkipped bool // 跳过过隐藏内容（要告知用户）
	warnings      []string
	warnSeen      map[string]bool
}

func (p *parser) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if p.warnSeen[msg] {
		return
	}
	p.warnSeen[msg] = true
	p.warnings = append(p.warnings, msg)
}

func (p *parser) cur() *tableCtx {
	if len(p.stack) == 0 {
		return nil
	}
	return p.stack[len(p.stack)-1]
}

func (p *parser) inHidden() bool { return len(p.hiddenStack) > 0 }

// parseHTMLTables 解析 HTML，返回表格列表和警告（不含编码推断提醒）。
func parseHTMLTables(data []byte, baseDir string) ([]*Table, []string, error) {
	tables, warnings, _, err := parseHTMLTablesInfo(data, baseDir)
	return tables, warnings, err
}

// parseHTMLTablesInfo 同 parseHTMLTables，另返回编码不确定提醒（文件级）。
func parseHTMLTablesInfo(data []byte, baseDir string) ([]*Table, []string, string, error) {
	src, encNote, err := decodeHTML(data)
	if err != nil {
		return nil, nil, "", err
	}
	p := &parser{baseDir: baseDir, warnSeen: map[string]bool{}}
	p.tokenize(src)
	for len(p.stack) > 0 {
		p.closeTable()
	}
	tables, err := p.buildTables()
	if err != nil {
		return nil, p.warnings, encNote, err
	}
	if p.hiddenSkipped {
		p.warn("跳过了隐藏内容（隐藏的行、列或单元格未导出），请核对后再转发")
	}
	if len(tables) == 0 {
		if p.hiddenSkipped {
			return nil, p.warnings, encNote, fmt.Errorf("表格内容都是隐藏的，已跳过，没有可转换的内容")
		}
		return nil, p.warnings, encNote, fmt.Errorf("这个 HTML 里没有找到表格（<table>），无法转换")
	}
	return tables, p.warnings, encNote, nil
}

func (p *parser) tokenize(src string) {
	i := 0
	n := len(src)
	for i < n {
		if src[i] == '<' {
			if strings.HasPrefix(src[i:], "<!--") {
				end := strings.Index(src[i+4:], "-->")
				if end < 0 {
					break
				}
				i += 4 + end + 3
				continue
			}
			if i+1 >= n || !isTagStart(src[i+1]) {
				// 裸小于号是普通文字，如 a < b
				p.text("<")
				i++
				continue
			}
			end := findTagEnd(src, i)
			if end < 0 {
				p.text(src[i:])
				break
			}
			tagContent := src[i+1 : end]
			name, closing := tagNameOf(tagContent)
			// script/style 是原始文本：整体跳到对应结束标签，
			// 里面的 < 不当标签解析（H01）。HTML 里 <script/> 也算开标签。
			if !closing && (name == "script" || name == "style") {
				i = skipRawText(src, end+1, name)
				continue
			}
			i = end + 1
			p.tag(tagContent)
		} else {
			next := strings.IndexByte(src[i:], '<')
			if next < 0 {
				p.text(src[i:])
				break
			}
			p.text(src[i : i+next])
			i += next
		}
	}
}

// findTagEnd 找 '>'，跳过引号内的 '>'
func findTagEnd(src string, start int) int {
	var quote byte
	for i := start + 1; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		} else if c == '>' {
			return i
		}
	}
	return -1
}

func (p *parser) text(s string) {
	s = html.UnescapeString(s)
	if p.inTitle {
		if !p.titleHid && !p.inHidden() {
			p.titleBuf.WriteString(s)
		}
		return
	}
	if p.inHead > 0 && !p.headHid && !p.inHidden() {
		p.headBuf.WriteString(s)
		// 标题在表格内时也进单元格（下面继续走）
	}
	tc := p.cur()
	if tc == nil {
		return
	}
	if tc.inCapt {
		if tc.captHid || p.inHidden() {
			if strings.TrimSpace(s) != "" {
				p.hiddenSkipped = true
			}
			return
		}
		tc.captText.WriteString(s)
		return
	}
	if tc.curCell != nil {
		if p.inHidden() {
			if strings.TrimSpace(s) != "" {
				p.hiddenSkipped = true
			}
			return
		}
		tc.curCell.text.WriteString(s)
	}
}

func (p *parser) tag(content string) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || strings.HasPrefix(trimmed, "!") || strings.HasPrefix(trimmed, "?") {
		return
	}
	name, closing := tagNameOf(trimmed)
	if name == "" {
		return
	}
	selfClose := strings.HasSuffix(trimmed, "/")
	attrs := map[string]string{}
	if !closing {
		attrs = parseAttrs(tagAttrText(trimmed))
	}
	hidden := !closing && isHiddenAttrs(attrs)

	switch name {
	case "title":
		if closing {
			p.inTitle = false
			if !p.titleHid {
				p.title = cleanText(p.titleBuf.String())
			}
		} else {
			p.inTitle = true
			p.titleHid = hidden || p.inHidden()
			p.titleBuf.Reset()
		}
		return
	case "h1", "h2", "h3":
		if closing {
			// 关掉标题自身登记的隐藏祖先（格内隐藏小标题的整个子树被屏蔽）
			if len(p.hiddenStack) > 0 && p.hiddenStack[len(p.hiddenStack)-1].name == name {
				top := &p.hiddenStack[len(p.hiddenStack)-1]
				top.sameTag--
				if top.sameTag <= 0 {
					p.hiddenStack = p.hiddenStack[:len(p.hiddenStack)-1]
				}
			}
			if p.inHead > 0 {
				if !p.headHid {
					if t := cleanText(p.headBuf.String()); t != "" {
						cand := &headingCand{text: t, table: p.headTbl, cell: p.headCell}
						if p.headTbl != nil && (p.headTbl.hidden || (p.headCell != nil && p.headCell.hidden)) {
							cand.masked = true
						}
						p.heading = cand
					}
				}
				p.inHead = 0
				p.headTbl = nil
				p.headCell = nil
			}
		} else {
			p.inHead = int(name[1] - '0')
			p.headHid = hidden || p.inHidden()
			p.headBuf.Reset()
			p.headTbl = p.cur()
			p.headCell = nil
			if p.headTbl != nil {
				p.headCell = p.headTbl.curCell
			}
			// 标题自身隐藏且在格内：登记隐藏祖先，文字和图片都不进工作簿
			if hidden && p.headCell != nil {
				p.hiddenStack = append(p.hiddenStack, hiddenElem{name: name, sameTag: 1, cell: p.headCell, table: p.headTbl})
			} else if len(p.hiddenStack) > 0 && p.hiddenStack[len(p.hiddenStack)-1].name == name {
				p.hiddenStack[len(p.hiddenStack)-1].sameTag++
			}
		}
		return
	case "table":
		if closing {
			if len(p.stack) > 0 {
				p.closeTable()
			}
		} else {
			parent := p.cur()
			tc := &tableCtx{
				heading:     p.heading,
				nested:      parent != nil,
				hidden:      hidden || p.inHidden(),
				parentTable: parent,
			}
			if parent != nil {
				tc.parentCell = parent.curCell
				if parent.curCell != nil && parent.curCell.hidden {
					tc.hidden = true
				}
			}
			p.stack = append(p.stack, tc)
			if selfClose {
				p.closeTable()
			}
		}
		return
	case "caption":
		if tc := p.cur(); tc != nil {
			if closing {
				tc.inCapt = false
				if !tc.captHid {
					tc.caption = cleanText(tc.captText.String())
				}
			} else {
				tc.inCapt = true
				tc.captHid = hidden || p.inHidden()
				tc.captText.Reset()
			}
		}
		return
	case "colgroup":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeColGroup(tc)
			} else {
				p.closeColGroup(tc)
				tc.inColGroup = true
				tc.colGroupHid = hidden || p.inHidden()
				tc.colGroupSpan = clampSpan(attrs["span"])
				tc.colGroupCols = 0
				if selfClose {
					p.closeColGroup(tc)
				}
			}
		}
		return
	case "col":
		// col 是空元素，只在开始标签计列，</col> 不占一列
		if closing {
			return
		}
		if tc := p.cur(); tc != nil {
			span := clampSpan(attrs["span"])
			hid := hidden || p.inHidden() || (tc.inColGroup && tc.colGroupHid)
			for k := 0; k < span && len(tc.colHidden) < 4096; k++ {
				tc.colHidden = append(tc.colHidden, hid)
			}
			if tc.inColGroup {
				tc.colGroupCols += span
			}
		}
		return
	case "thead", "tbody", "tfoot":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeRow(tc)
				if len(tc.sectionStack) > 0 {
					tc.sectionStack = tc.sectionStack[:len(tc.sectionStack)-1]
				}
			} else {
				// 行组结束标签可省略：开始下一同级行组即结束上一组，
				// 上一组的隐藏状态不带到下一组
				p.closeRow(tc)
				tc.sectionStack = []bool{hidden || p.inHidden()}
			}
		}
		return
	case "tr":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeRow(tc)
			} else {
				p.closeRow(tc) // 上一行没闭合先收尾
				tc.curRow = []*rawCell{}
				tc.curRowHid = hidden || p.inHidden() || tc.sectionHidden()
			}
		}
		return
	case "td", "th":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeCell(tc)
			} else {
				p.closeCell(tc)
				if tc.curRow == nil {
					tc.curRow = []*rawCell{}
					tc.curRowHid = tc.sectionHidden() || p.inHidden()
				}
				c := &rawCell{
					header:  name == "th",
					colSpan: clampSpan(attrs["colspan"]),
					rowSpan: clampSpan(attrs["rowspan"]),
					align:   cellAlign(attrs),
					hidden:  hidden || p.inHidden(),
				}
				tc.curCell = c
				if selfClose {
					p.closeCell(tc)
				}
			}
		}
		return
	}

	// 单元格内的普通元素
	tc := p.cur()
	inCell := tc != nil && tc.curCell != nil
	if closing {
		// 关掉对应的隐藏祖先
		if len(p.hiddenStack) > 0 && p.hiddenStack[len(p.hiddenStack)-1].name == name {
			top := &p.hiddenStack[len(p.hiddenStack)-1]
			top.sameTag--
			if top.sameTag <= 0 {
				p.hiddenStack = p.hiddenStack[:len(p.hiddenStack)-1]
			}
		}
		return
	}
	// 开标签：先处理内容类标签，再登记隐藏祖先
	switch name {
	case "br":
		if inCell && !hidden && !p.inHidden() {
			tc.curCell.text.WriteString("\n")
		}
	case "p", "div", "li", "ul", "ol", "blockquote":
		if inCell && !hidden && !p.inHidden() {
			tc.curCell.text.WriteString("\n")
		}
	case "b", "strong":
		if inCell && !hidden && !p.inHidden() {
			tc.curCell.bold = true
		}
	case "a":
		if inCell && tc.curCell.link == "" {
			if hidden || p.inHidden() {
				if strings.TrimSpace(attrs["href"]) != "" {
					p.hiddenSkipped = true
				}
			} else {
				tc.curCell.link = strings.TrimSpace(attrs["href"])
			}
		}
	case "img":
		p.handleImg(attrs, hidden)
	}
	if voidTags[name] {
		return
	}
	if hidden {
		var cell *rawCell
		if inCell {
			cell = tc.curCell
		}
		p.hiddenStack = append(p.hiddenStack, hiddenElem{name: name, sameTag: 1, cell: cell, table: tc})
	} else if len(p.hiddenStack) > 0 && p.hiddenStack[len(p.hiddenStack)-1].name == name {
		// 隐藏元素内同名嵌套，关闭时要对齐层数
		p.hiddenStack[len(p.hiddenStack)-1].sameTag++
	}
}

func (p *parser) closeColGroup(tc *tableCtx) {
	if !tc.inColGroup {
		return
	}
	if tc.colGroupCols == 0 && tc.colGroupSpan > 0 {
		for k := 0; k < tc.colGroupSpan && len(tc.colHidden) < 4096; k++ {
			tc.colHidden = append(tc.colHidden, tc.colGroupHid)
		}
	}
	tc.inColGroup = false
	tc.colGroupHid = false
	tc.colGroupSpan = 0
	tc.colGroupCols = 0
}

func clampSpan(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 {
		return 1
	}
	if n > 256 {
		return 256
	}
	return n
}

var textAlignRe = regexp.MustCompile(`(?i)text-align\s*:\s*(left|center|right)`)

func cellAlign(attrs map[string]string) string {
	if a := strings.ToLower(strings.TrimSpace(attrs["align"])); a == "left" || a == "center" || a == "right" {
		return a
	}
	if m := textAlignRe.FindStringSubmatch(attrs["style"]); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func (p *parser) closeCell(tc *tableCtx) {
	if tc.curCell == nil {
		return
	}
	cell := tc.curCell
	if tc.curRow == nil {
		tc.curRow = []*rawCell{}
	}
	tc.curRow = append(tc.curRow, cell)
	tc.curCell = nil
	// 清掉在该单元格里打开但没关的隐藏元素
	kept := p.hiddenStack[:0]
	for _, e := range p.hiddenStack {
		if e.cell != cell {
			kept = append(kept, e)
		}
	}
	p.hiddenStack = kept
}

func (p *parser) closeRow(tc *tableCtx) {
	p.closeCell(tc)
	if tc.curRow != nil {
		if len(tc.curRow) > 0 {
			tc.rows = append(tc.rows, tc.curRow)
			tc.rowHidden = append(tc.rowHidden, tc.curRowHid)
		}
		tc.curRow = nil
		tc.curRowHid = false
	}
}

func (p *parser) closeTable() {
	tc := p.cur()
	if tc == nil {
		return
	}
	p.closeRow(tc)
	p.closeColGroup(tc)
	p.stack = p.stack[:len(p.stack)-1]
	p.tables = append(p.tables, tc)
	// 清掉在这张表里打开但没关的隐藏元素
	kept := p.hiddenStack[:0]
	for _, e := range p.hiddenStack {
		if e.table != tc {
			kept = append(kept, e)
		}
	}
	p.hiddenStack = kept
	// 嵌套表格在父单元格留个标记（父格隐藏时不留，免得泄露存在感也无妨，但保持干净）
	if tc.nested && !tc.hidden {
		if parent := p.cur(); parent != nil && parent.curCell != nil && !parent.curCell.hidden && !p.inHidden() {
			parent.curCell.text.WriteString("\n[嵌套表格，见后面的工作表]\n")
		}
	}
}

// handleImg 只登记图片规格，不读图。确认单元格不隐藏后（buildTables）才读，
// 隐藏区域的图片不会被读取、不会入库。
func (p *parser) handleImg(attrs map[string]string, hidden bool) {
	tc := p.cur()
	if tc == nil || tc.curCell == nil {
		return
	}
	src := strings.TrimSpace(attrs["src"])
	if src == "" {
		return
	}
	if hidden || p.inHidden() {
		p.hiddenSkipped = true
		return
	}
	tc.curCell.imgs = append(tc.curCell.imgs, imgSpec{
		src:   src,
		alt:   cleanText(attrs["alt"]),
		dispW: parsePx(attrs["width"]),
		dispH: parsePx(attrs["height"]),
	})
}

func parsePx(s string) int {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "px"))
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func (p *parser) loadImage(src, alt string) (*ImageRef, error) {
	var data []byte
	if strings.HasPrefix(strings.ToLower(src), "data:") {
		comma := strings.Index(src, ",")
		if comma < 0 {
			return nil, fmt.Errorf("data 图片格式不对")
		}
		meta := strings.ToLower(src[:comma])
		payload := src[comma+1:]
		if strings.Contains(meta, ";base64") {
			b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
			if err != nil {
				return nil, fmt.Errorf("data 图片解码失败")
			}
			data = b
		} else {
			return nil, fmt.Errorf("data 图片不是 base64")
		}
	} else if strings.HasPrefix(strings.ToLower(src), "http://") || strings.HasPrefix(strings.ToLower(src), "https://") || strings.HasPrefix(src, "//") {
		return nil, fmt.Errorf("网络图片不下载")
	} else {
		// 本地相对路径
		path := src
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path = path[:i]
		}
		if unesc, err := decodePercent(path); err == nil {
			path = unesc
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.baseDir, filepath.FromSlash(path))
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("本地图片文件找不到")
		}
		data = b
	}
	return makeImageRef(data, alt)
}

func decodePercent(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}

func makeImageRef(data []byte, alt string) (*ImageRef, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("图片数据太小")
	}
	img := &ImageRef{Alt: alt}
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}):
		img.Kind = "png"
		img.Data = data
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8}):
		img.Kind = "jpeg"
		img.Data = data
	case bytes.HasPrefix(data, []byte("GIF8")):
		// GIF 转 PNG（.xls 图片库不支持 GIF）
		decoded, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("GIF 解码失败")
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, decoded); err != nil {
			return nil, fmt.Errorf("GIF 转 PNG 失败")
		}
		img.Kind = "png"
		img.Data = buf.Bytes()
	case bytes.HasPrefix(data, []byte("BM")):
		// BMP 去掉 14 字节文件头就是 DIB
		if len(data) < 54 {
			return nil, fmt.Errorf("BMP 数据不完整")
		}
		img.Kind = "dib"
		img.Data = data[14:]
		img.Width = int(int32(uint32(data[18]) | uint32(data[19])<<8 | uint32(data[20])<<16 | uint32(data[21])<<24))
		img.Height = int(int32(uint32(data[22]) | uint32(data[23])<<8 | uint32(data[24])<<16 | uint32(data[25])<<24))
		if img.Height < 0 {
			img.Height = -img.Height
		}
		if img.Width <= 0 || img.Height <= 0 {
			return nil, fmt.Errorf("BMP 尺寸不对")
		}
		return img, nil
	default:
		return nil, fmt.Errorf("不支持的图片格式")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(img.Data))
	if err != nil {
		return nil, fmt.Errorf("图片尺寸读不出来")
	}
	img.Width, img.Height = cfg.Width, cfg.Height
	if img.Width <= 0 || img.Height <= 0 {
		return nil, fmt.Errorf("图片尺寸不对")
	}
	return img, nil
}

// ---------- 建表：先定源网格，再屏蔽隐藏内容 ----------

func (p *parser) buildTables() ([]*Table, error) {
	// 第一遍：每张表算网格位置和每个单元格是否被隐藏屏蔽
	for _, tc := range p.tables {
		if err := p.placeCells(tc); err != nil {
			return nil, err
		}
	}
	// 第二遍：决定整表去留（整表隐藏、或父单元格被屏蔽的嵌套表，整张跳过）
	dropped := map[*tableCtx]bool{}
	var decide func(tc *tableCtx) bool
	decide = func(tc *tableCtx) bool {
		if d, ok := dropped[tc]; ok {
			return d
		}
		d := tc.hidden || len(tc.rows) == 0
		if !d && tc.parentTable != nil {
			if decide(tc.parentTable) {
				d = true
			} else if tc.parentCell != nil && tc.parentTable.masked[tc.parentCell] {
				d = true
			}
		}
		dropped[tc] = d
		if d && (tc.hidden || tc.parentCell != nil) && len(tc.rows) > 0 {
			p.hiddenSkipped = true
		}
		return d
	}
	// 先把每张表的去留都定下来，表名候选的来源遮罩才有依据
	for _, tc := range p.tables {
		decide(tc)
	}
	var tables []*Table
	for _, tc := range p.tables {
		if decide(tc) {
			continue
		}
		t := p.finalizeTable(tc, len(tables), dropped)
		if t != nil {
			tables = append(tables, t)
		}
	}
	return tables, nil
}

// placeCells 按 colspan/rowspan 占位定网格，并标记被隐藏屏蔽的单元格。
// 合并单元格跨着隐藏与可见范围、又不是整格隐藏时，无法安全映射，拒绝整份文件。
func (p *parser) placeCells(tc *tableCtx) error {
	tc.placed = map[*rawCell][2]int{}
	tc.masked = map[*rawCell]bool{}
	occupied := map[[2]int]bool{}
	for r, row := range tc.rows {
		col := 0
		for _, rc := range row {
			for occupied[[2]int{r, col}] {
				col++
			}
			tc.placed[rc] = [2]int{r, col}
			for dr := 0; dr < rc.rowSpan; dr++ {
				for dc := 0; dc < rc.colSpan; dc++ {
					occupied[[2]int{r + dr, col + dc}] = true
				}
			}
			// 隐藏判定
			rowHid := r < len(tc.rowHidden) && tc.rowHidden[r]
			colsHid, colsVis := 0, 0
			for dc := 0; dc < rc.colSpan; dc++ {
				if col+dc < len(tc.colHidden) && tc.colHidden[col+dc] {
					colsHid++
				} else {
					colsVis++
				}
			}
			rowsHid, rowsVis := 0, 0
			for dr := 0; dr < rc.rowSpan; dr++ {
				if r+dr < len(tc.rowHidden) && tc.rowHidden[r+dr] {
					rowsHid++
				} else {
					rowsVis++
				}
			}
			wholeHidden := rc.hidden || tc.hidden
			if !wholeHidden && !rowHid && colsHid > 0 && colsVis > 0 {
				return fmt.Errorf("有合并单元格跨着隐藏列，无法安全转换这份文件，请先在来源里取消隐藏或拆开合并后重试")
			}
			if !wholeHidden && rowsHid > 0 && rowsVis > 0 {
				return fmt.Errorf("有合并单元格跨着隐藏行，无法安全转换这份文件，请先在来源里取消隐藏或拆开合并后重试")
			}
			masked := wholeHidden || rowHid || colsVis == 0 || rowsVis == 0
			if masked {
				tc.masked[rc] = true
				p.hiddenSkipped = true
			}
			col += rc.colSpan
		}
	}
	return nil
}

// resolveHeading 标题候选能否用作表名：来源表被整张跳过、或标题所在
// 单元格被行/列/格遮罩屏蔽时，标题不命名（防隐藏内容经表名泄漏）。
func resolveHeading(c *headingCand, dropped map[*tableCtx]bool) string {
	if c == nil || c.masked {
		return ""
	}
	if c.table != nil {
		if dropped[c.table] {
			return ""
		}
		if c.cell != nil && c.table.masked[c.cell] {
			return ""
		}
	}
	return c.text
}

func (p *parser) finalizeTable(tc *tableCtx, index int, dropped map[*tableCtx]bool) *Table {
	t := &Table{}
	maxCol := 0
	for _, row := range tc.rows {
		for _, rc := range row {
			pos := tc.placed[rc]
			r, col := pos[0], pos[1]
			cell := &Cell{
				Header:  rc.header,
				Bold:    rc.bold,
				Align:   rc.align,
				ColSpan: rc.colSpan,
				RowSpan: rc.rowSpan,
			}
			if !tc.masked[rc] {
				// 确认保留后才读图；读不到的保留替代文字并提醒
				for _, spec := range rc.imgs {
					img, err := p.loadImage(spec.src, spec.alt)
					if err != nil {
						p.warn("有图片没能嵌入（%s），已保留替代文字", err.Error())
						if spec.alt != "" {
							rc.text.WriteString("[" + spec.alt + "]")
						} else {
							rc.text.WriteString("[图片]")
						}
						continue
					}
					if spec.dispW > 0 {
						img.DispW = spec.dispW
					}
					if spec.dispH > 0 {
						img.DispH = spec.dispH
					}
					cell.Images = append(cell.Images, img)
				}
				cell.Text = finalizeCellText(rc)
			}
			// 被屏蔽的单元格保留空位，防后面的列错位
			t.Cells = append(t.Cells, PlacedCell{Row: r, Col: col, Cell: cell})
			if rc.colSpan > 1 || rc.rowSpan > 1 {
				t.Merges = append(t.Merges, Merge{
					R1: r, R2: r + rc.rowSpan - 1,
					C1: col, C2: col + rc.colSpan - 1,
				})
			}
			if col+rc.colSpan > maxCol {
				maxCol = col + rc.colSpan
			}
		}
	}
	t.RowCount = len(tc.rows)
	for _, m := range t.Merges {
		if m.R2+1 > t.RowCount {
			t.RowCount = m.R2 + 1
		}
	}
	t.ColCount = maxCol
	if t.ColCount == 0 {
		return nil
	}
	// 表头行：开头连续整行 th
	cellAt := map[[2]int]*Cell{}
	for _, pc := range t.Cells {
		cellAt[[2]int{pc.Row, pc.Col}] = pc.Cell
	}
	for r := 0; r < t.RowCount; r++ {
		allHeader := true
		any := false
		for c := 0; c < t.ColCount; c++ {
			if cell, ok := cellAt[[2]int{r, c}]; ok {
				any = true
				if !cell.Header {
					allHeader = false
				}
			}
		}
		if any && allHeader {
			t.HeaderRows++
		} else {
			break
		}
	}
	// 表名：caption > 可见标题 > 页面标题（首表）> 表格N
	heading := resolveHeading(tc.heading, dropped)
	switch {
	case tc.caption != "":
		t.Name = tc.caption
	case heading != "":
		t.Name = heading
	case index == 0 && p.title != "":
		t.Name = p.title
	default:
		t.Name = fmt.Sprintf("表格%d", index+1)
	}
	return t
}

func finalizeCellText(rc *rawCell) string {
	text := cleanText(rc.text.String())
	link := rc.link
	if link != "" && (strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "mailto:")) {
		if text == "" {
			text = link
		} else if text != link && !strings.Contains(text, link) {
			text = text + "\n" + link
		}
	}
	return text
}

// cleanText 整理空白：行内多空格合一，空行去掉，首尾修剪
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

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

var charsetRe = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-zA-Z0-9_\-]+)`)

func decodeHTML(data []byte) string {
	// BOM
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		return string(data[3:])
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) {
		return decodeUTF16(data[2:], true)
	}
	if bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return decodeUTF16(data[2:], false)
	}
	// meta charset（只看头部）
	head := data
	if len(head) > 4096 {
		head = head[:4096]
	}
	if m := charsetRe.FindSubmatch(head); m != nil {
		if s, ok := decodeWithCharset(data, strings.ToLower(string(m[1]))); ok {
			return s
		}
	}
	if utf8.Valid(data) {
		return string(data)
	}
	// 中文用户兜底：GB18030
	if s, ok := decodeWithCharset(data, "gb18030"); ok {
		return s
	}
	return string(data)
}

func decodeUTF16(data []byte, littleEndian bool) string {
	u16 := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if littleEndian {
			u16 = append(u16, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u16 = append(u16, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return string(utf16.Decode(u16))
}

func decodeWithCharset(data []byte, charset string) (string, bool) {
	var enc encoding.Encoding
	switch charset {
	case "utf-8", "utf8":
		return string(data), true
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
		return "", false
	}
	out, _, err := transform.Bytes(enc.NewDecoder(), data)
	if err != nil && len(out) == 0 {
		return "", false
	}
	return string(out), true
}

// ---------- 表格解析 ----------

type rawCell struct {
	text    strings.Builder
	header  bool
	bold    bool
	align   string
	colSpan int
	rowSpan int
	images  []*ImageRef
	link    string
}

type tableCtx struct {
	rows     [][]*rawCell
	curRow   []*rawCell
	curCell  *rawCell
	caption  string
	inCapt   bool
	captText strings.Builder
	heading  string // 表格前最近的标题
	nested   bool
}

type parser struct {
	baseDir  string
	tables   []*tableCtx
	stack    []*tableCtx
	title    string
	inTitle  bool
	titleBuf strings.Builder
	heading  string // 最近的 h1-h3 文本
	inHead   int    // 正在收集的标题级别，0=无
	headBuf  strings.Builder
	skipTag  string // script/style 跳过中
	warnings []string
	warnSeen map[string]bool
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

// parseHTMLTables 解析 HTML，返回表格列表和警告。
func parseHTMLTables(data []byte, baseDir string) ([]*Table, []string, error) {
	p := &parser{baseDir: baseDir, warnSeen: map[string]bool{}}
	src := decodeHTML(data)
	p.tokenize(src)
	// 未闭合的表格也收尾
	for len(p.stack) > 0 {
		p.closeTable()
	}
	var tables []*Table
	for i, tc := range p.tables {
		t := p.buildTable(tc, i)
		if t != nil {
			tables = append(tables, t)
		}
	}
	if len(tables) == 0 {
		return nil, p.warnings, fmt.Errorf("这个 HTML 里没有找到表格（<table>），无法转换")
	}
	return tables, p.warnings, nil
}

var tagNameRe = regexp.MustCompile(`^/?\s*([a-zA-Z][a-zA-Z0-9]*)`)
var attrRe = regexp.MustCompile(`([a-zA-Z_:][a-zA-Z0-9_:.\-]*)\s*=\s*("[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+)`)

func parseAttrs(s string) map[string]string {
	attrs := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(s, -1) {
		v := m[2]
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
			v = v[1 : len(v)-1]
		}
		attrs[strings.ToLower(m[1])] = html.UnescapeString(v)
	}
	return attrs
}

func (p *parser) tokenize(src string) {
	i := 0
	n := len(src)
	for i < n {
		if src[i] == '<' {
			// 注释
			if strings.HasPrefix(src[i:], "<!--") {
				end := strings.Index(src[i+4:], "-->")
				if end < 0 {
					break
				}
				i += 4 + end + 3
				continue
			}
			end := findTagEnd(src, i)
			if end < 0 {
				p.text(src[i:])
				break
			}
			tagContent := src[i+1 : end]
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
	if p.skipTag != "" {
		return
	}
	s = html.UnescapeString(s)
	if p.inTitle {
		p.titleBuf.WriteString(s)
		return
	}
	if p.inHead > 0 {
		p.headBuf.WriteString(s)
		// 标题在表格内时也进单元格
	}
	tc := p.cur()
	if tc == nil {
		return
	}
	if tc.inCapt {
		tc.captText.WriteString(s)
		return
	}
	if tc.curCell != nil {
		tc.curCell.text.WriteString(s)
	}
}

func (p *parser) tag(content string) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || strings.HasPrefix(trimmed, "!") || strings.HasPrefix(trimmed, "?") {
		return
	}
	closing := strings.HasPrefix(trimmed, "/")
	m := tagNameRe.FindStringSubmatch(trimmed)
	if m == nil {
		return
	}
	name := strings.ToLower(m[1])
	selfClose := strings.HasSuffix(trimmed, "/")

	if p.skipTag != "" {
		if closing && name == p.skipTag {
			p.skipTag = ""
		}
		return
	}
	if !closing && (name == "script" || name == "style") && !selfClose {
		p.skipTag = name
		return
	}

	attrs := map[string]string{}
	if !closing {
		attrs = parseAttrs(trimmed[len(m[0]):])
	}

	switch name {
	case "title":
		if closing {
			p.inTitle = false
			p.title = cleanText(p.titleBuf.String())
		} else {
			p.inTitle = true
			p.titleBuf.Reset()
		}
	case "h1", "h2", "h3":
		if closing {
			if p.inHead > 0 {
				if t := cleanText(p.headBuf.String()); t != "" {
					p.heading = t
				}
				p.inHead = 0
			}
		} else {
			p.inHead = int(name[1] - '0')
			p.headBuf.Reset()
		}
	case "table":
		if closing {
			if len(p.stack) > 0 {
				p.closeTable()
			}
		} else {
			tc := &tableCtx{heading: p.heading, nested: len(p.stack) > 0}
			p.stack = append(p.stack, tc)
			if selfClose {
				p.closeTable()
			}
		}
	case "caption":
		if tc := p.cur(); tc != nil {
			if closing {
				tc.inCapt = false
				tc.caption = cleanText(tc.captText.String())
			} else {
				tc.inCapt = true
				tc.captText.Reset()
			}
		}
	case "tr":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeRow(tc)
			} else {
				p.closeRow(tc) // 上一行没闭合先收尾
				tc.curRow = []*rawCell{}
			}
		}
	case "td", "th":
		if tc := p.cur(); tc != nil {
			if closing {
				p.closeCell(tc)
			} else {
				p.closeCell(tc)
				if tc.curRow == nil {
					tc.curRow = []*rawCell{}
				}
				c := &rawCell{
					header:  name == "th",
					colSpan: clampSpan(attrs["colspan"]),
					rowSpan: clampSpan(attrs["rowspan"]),
					align:   cellAlign(attrs),
				}
				tc.curCell = c
				if selfClose {
					p.closeCell(tc)
				}
			}
		}
	case "br":
		if tc := p.cur(); tc != nil && tc.curCell != nil {
			tc.curCell.text.WriteString("\n")
		}
	case "p", "div", "li", "ul", "ol", "blockquote":
		if tc := p.cur(); tc != nil && tc.curCell != nil {
			tc.curCell.text.WriteString("\n")
		}
	case "b", "strong":
		if !closing {
			if tc := p.cur(); tc != nil && tc.curCell != nil {
				tc.curCell.bold = true
			}
		}
	case "a":
		if !closing {
			if tc := p.cur(); tc != nil && tc.curCell != nil && tc.curCell.link == "" {
				tc.curCell.link = strings.TrimSpace(attrs["href"])
			}
		}
	case "img":
		if !closing {
			p.handleImg(attrs)
		}
	}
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
	if tc.curRow == nil {
		tc.curRow = []*rawCell{}
	}
	tc.curRow = append(tc.curRow, tc.curCell)
	tc.curCell = nil
}

func (p *parser) closeRow(tc *tableCtx) {
	p.closeCell(tc)
	if tc.curRow != nil {
		if len(tc.curRow) > 0 {
			tc.rows = append(tc.rows, tc.curRow)
		}
		tc.curRow = nil
	}
}

func (p *parser) closeTable() {
	tc := p.cur()
	if tc == nil {
		return
	}
	p.closeRow(tc)
	p.stack = p.stack[:len(p.stack)-1]
	p.tables = append(p.tables, tc)
	// 嵌套表格在父单元格留个标记
	if tc.nested {
		if parent := p.cur(); parent != nil && parent.curCell != nil {
			parent.curCell.text.WriteString("\n[嵌套表格，见后面的工作表]\n")
		}
	}
}

func (p *parser) handleImg(attrs map[string]string) {
	tc := p.cur()
	if tc == nil || tc.curCell == nil {
		return
	}
	src := strings.TrimSpace(attrs["src"])
	alt := cleanText(attrs["alt"])
	if src == "" {
		return
	}
	img, err := p.loadImage(src, alt)
	if err != nil {
		p.warn("有图片没能嵌入（%s），已保留替代文字", err.Error())
		if alt != "" {
			tc.curCell.text.WriteString("[" + alt + "]")
		} else {
			tc.curCell.text.WriteString("[图片]")
		}
		return
	}
	if w := parsePx(attrs["width"]); w > 0 {
		img.DispW = w
	}
	if h := parsePx(attrs["height"]); h > 0 {
		img.DispH = h
	}
	tc.curCell.images = append(tc.curCell.images, img)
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

// ---------- 建表：处理 colspan/rowspan 占位 ----------

func (p *parser) buildTable(tc *tableCtx, index int) *Table {
	if len(tc.rows) == 0 {
		return nil
	}
	t := &Table{}
	occupied := map[[2]int]bool{}
	maxCol := 0
	for r, row := range tc.rows {
		col := 0
		for _, rc := range row {
			for occupied[[2]int{r, col}] {
				col++
			}
			cell := &Cell{
				Text:    finalizeCellText(rc),
				Header:  rc.header,
				Bold:    rc.bold,
				Align:   rc.align,
				Images:  rc.images,
				ColSpan: rc.colSpan,
				RowSpan: rc.rowSpan,
			}
			t.Cells = append(t.Cells, PlacedCell{Row: r, Col: col, Cell: cell})
			if rc.colSpan > 1 || rc.rowSpan > 1 {
				t.Merges = append(t.Merges, Merge{
					R1: r, R2: r + rc.rowSpan - 1,
					C1: col, C2: col + rc.colSpan - 1,
				})
			}
			for dr := 0; dr < rc.rowSpan; dr++ {
				for dc := 0; dc < rc.colSpan; dc++ {
					occupied[[2]int{r + dr, col + dc}] = true
				}
			}
			col += rc.colSpan
			if col > maxCol {
				maxCol = col
			}
		}
	}
	t.RowCount = len(tc.rows)
	// rowspan 可能撑出额外行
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
	// 表名
	switch {
	case tc.caption != "":
		t.Name = tc.caption
	case tc.heading != "":
		t.Name = tc.heading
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

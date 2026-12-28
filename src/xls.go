package main

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"
)

// ---------- 布局 ----------

const (
	maxRowsPerSheet = 65536
	maxColsPerSheet = 256
	maxCellChars    = 32767
)

type sheetLayout struct {
	table      *Table
	name       string
	colWidths  []float64 // 字符单位
	rowHeights []float64 // 磅，0=默认
	images     []placedImage
	drawing    *drawingInfo
}

func runeDisplayWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if r < 0x20 {
		return 0
	}
	// 全角/宽字符范围（常用段）
	if (r >= 0x1100 && r <= 0x115F) || // 韩文 Jamo
		(r >= 0x2E80 && r <= 0x9FFF) || // CJK
		(r >= 0xA000 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) || // 韩文音节
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) || // 全角符号
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x3FFFD) {
		return 2
	}
	return 1
}

func textDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeDisplayWidth(r)
	}
	return w
}

func maxLineWidth(s string) int {
	max := 0
	for _, line := range strings.Split(s, "\n") {
		if w := textDisplayWidth(line); w > max {
			max = w
		}
	}
	return max
}

// imageDisplaySize 决定图片显示尺寸（像素）
func imageDisplaySize(img *ImageRef) (int, int) {
	w, h := img.Width, img.Height
	if img.DispW > 0 && img.DispH > 0 {
		w, h = img.DispW, img.DispH
	} else if img.DispW > 0 {
		h = h * img.DispW / maxInt(w, 1)
		w = img.DispW
	} else if img.DispH > 0 {
		w = w * img.DispH / maxInt(h, 1)
		h = img.DispH
	}
	// 上限：宽 220、高 190，保证二维码够大能扫，又不撑爆表格
	const maxW, maxH = 220, 190
	if w > maxW || h > maxH {
		scale := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
		w = int(float64(w) * scale)
		h = int(float64(h) * scale)
	}
	if w < 12 {
		w = 12
	}
	if h < 12 {
		h = 12
	}
	return w, h
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func layoutSheet(t *Table) *sheetLayout {
	sl := &sheetLayout{table: t}
	sl.colWidths = make([]float64, t.ColCount)
	sl.rowHeights = make([]float64, t.RowCount)
	for i := range sl.colWidths {
		sl.colWidths[i] = 8
	}
	// 图片显示尺寸与同格堆叠偏移
	for _, pc := range t.Cells {
		off := 0
		for _, img := range pc.Cell.Images {
			img.dispWPx, img.dispHPx = imageDisplaySize(img)
			img.stackOff = off
			off += img.dispHPx + 4
			sl.images = append(sl.images, placedImage{img: img, row: pc.Row, col: pc.Col})
		}
	}
	// 列宽：文字
	for _, pc := range t.Cells {
		if pc.Cell.ColSpan > 1 {
			continue
		}
		need := float64(maxLineWidth(pc.Cell.Text))*1.12 + 2.5
		if need > 55 {
			need = 55
		}
		if need > sl.colWidths[pc.Col] {
			sl.colWidths[pc.Col] = need
		}
	}
	// 列宽：图片（像素 -> 字符单位，1 字符约 7px + 5px 边距）
	for _, pi := range sl.images {
		need := float64(pi.img.dispWPx+8-5) / 7
		if need > 64 {
			need = 64
		}
		if need > sl.colWidths[pi.col] {
			sl.colWidths[pi.col] = need
		}
	}
	// 行高：文字换行估算 + 图片
	cellAt := map[[2]int]*Cell{}
	for _, pc := range t.Cells {
		cellAt[[2]int{pc.Row, pc.Col}] = pc.Cell
	}
	for r := 0; r < t.RowCount; r++ {
		height := 0.0
		if r < t.HeaderRows {
			height = 22
		}
		for c := 0; c < t.ColCount; c++ {
			cell, ok := cellAt[[2]int{r, c}]
			if !ok || cell.Text == "" {
				continue
			}
			effWidth := 0.0
			for dc := 0; dc < cell.ColSpan && c+dc < t.ColCount; dc++ {
				effWidth += sl.colWidths[c+dc]
			}
			if effWidth < 4 {
				effWidth = 4
			}
			lines := 0
			for _, line := range strings.Split(cell.Text, "\n") {
				lw := float64(textDisplayWidth(line))
				n := int(math.Ceil(lw / (effWidth - 1)))
				if n < 1 {
					n = 1
				}
				lines += n
			}
			// 跨行合并的文字高度摊到各行，这里只算首行并除以跨行数
			h := float64(lines) * 15 / float64(cell.RowSpan)
			if h > height {
				height = h
			}
		}
		sl.rowHeights[r] = height
	}
	// 行高：图片（同格多图总高）
	imgRowHeight := map[int]float64{}
	for _, pi := range sl.images {
		cell := cellAt[[2]int{pi.row, pi.col}]
		span := 1
		if cell != nil {
			span = cell.RowSpan
		}
		need := (float64(pi.img.stackOff+pi.img.dispHPx+8) * 0.75) / float64(span)
		if need > imgRowHeight[pi.row] {
			imgRowHeight[pi.row] = need
		}
	}
	for r, h := range imgRowHeight {
		if h > sl.rowHeights[r] {
			sl.rowHeights[r] = h
		}
	}
	for i, h := range sl.rowHeights {
		if h > 409 {
			sl.rowHeights[i] = 409
		}
		if h <= 15 && i >= t.HeaderRows {
			sl.rowHeights[i] = 0 // 用默认行高
		}
	}
	return sl
}

func colWidthPx(chars float64) float64 {
	return chars*7 + 5
}

func rowHeightPx(pt float64) float64 {
	if pt == 0 {
		pt = 15
	}
	return pt * 96 / 72
}

// anchorFor 计算图片的 ClientAnchor 字段
func (sl *sheetLayout) anchorFor(pi placedImage) [9]uint16 {
	const inset = 4.0
	startCol, startRow := pi.col, pi.row
	xOff := inset
	yOff := inset + float64(pi.img.stackOff)
	endX := xOff + float64(pi.img.dispWPx)
	endY := yOff + float64(pi.img.dispHPx)

	// 起点偏移（可能跨列/行）
	col1, dx1 := offsetInCells(sl.colWidths, startCol, xOff, 1024, colWidthPx)
	row1, dy1 := offsetInCells(sl.rowHeights, startRow, yOff, 256, rowHeightPx)
	col2, dx2 := offsetInCells(sl.colWidths, startCol, endX, 1024, colWidthPx)
	row2, dy2 := offsetInCells(sl.rowHeights, startRow, endY, 256, rowHeightPx)
	return [9]uint16{0, uint16(col1), uint16(dx1), uint16(row1), uint16(dy1),
		uint16(col2), uint16(dx2), uint16(row2), uint16(dy2)}
}

// offsetInCells 把从 start 单元格起的像素偏移换算成 (单元格序号, 单元格内偏移单位)
func offsetInCells(sizes []float64, start int, px float64, units int, toPx func(float64) float64) (int, int) {
	idx := start
	remaining := px
	for {
		size := 8.43
		if idx < len(sizes) {
			size = sizes[idx]
		}
		cellPx := toPx(size)
		if remaining < cellPx || idx >= 65535 {
			off := int(remaining / cellPx * float64(units))
			if off >= units {
				off = units - 1
			}
			if off < 0 {
				off = 0
			}
			return idx, off
		}
		remaining -= cellPx
		idx++
	}
}

// ---------- 工作表名 ----------

// BIFF8 的字符数以 UTF-16 代码单元为单位，截断时保持代理对完整。
func limitUTF16(s string, limit int) string {
	for i, r := range s {
		limit -= utf16.RuneLen(r)
		if limit < 0 {
			return s[:i]
		}
	}
	return s
}

func sanitizeSheetName(name string, fallback string) string {
	replacer := strings.NewReplacer("[", "(", "]", ")", ":", "：", "*", " ", "?", " ", "/", " ", "\\", " ")
	name = strings.TrimSpace(replacer.Replace(name))
	name = strings.TrimSpace(strings.Trim(name, "'"))
	name = strings.TrimRight(strings.TrimSpace(limitUTF16(name, 31)), "'")
	if name == "" {
		return fallback
	}
	return name
}

// ---------- 把表格切成可写入的工作表（行列上限） ----------

func prepareSheets(tables []*Table, warnings *[]string) []*sheetLayout {
	var sheets []*sheetLayout
	usedNames := map[string]int{}
	for ti, t := range tables {
		if t.ColCount > maxColsPerSheet {
			*warnings = append(*warnings, fmt.Sprintf("表格「%s」有 %d 列，超过 .xls 上限 256 列，超出的列已截断", t.Name, t.ColCount))
			t = truncateCols(t, maxColsPerSheet)
		}
		chunks := splitRows(t)
		if len(chunks) > 1 {
			*warnings = append(*warnings, fmt.Sprintf("表格「%s」行数超过 .xls 上限，已拆成 %d 张工作表", t.Name, len(chunks)))
		}
		for ci, chunk := range chunks {
			sl := layoutSheet(chunk)
			base := sanitizeSheetName(chunk.Name, fmt.Sprintf("表格%d", ti+1))
			if ci > 0 {
				suffix := fmt.Sprintf("-%d", ci+1)
				base = limitUTF16(base, 31-len(suffix)) + suffix
			}
			name := base
			key := strings.ToLower(base)
			// 顺延得到的名字也要占位，避免再遇到原名为“表-2”的工作表。
			for n := usedNames[key]; usedNames[strings.ToLower(name)] != 0; n++ {
				suffix := fmt.Sprintf("-%d", n+1)
				name = limitUTF16(base, 31-len(suffix)) + suffix
				usedNames[key] = n + 1
			}
			usedNames[strings.ToLower(name)] = 1
			sl.name = name
			sheets = append(sheets, sl)
		}
	}
	return sheets
}

func truncateCols(t *Table, maxCols int) *Table {
	nt := &Table{Name: t.Name, RowCount: t.RowCount, ColCount: maxCols, HeaderRows: t.HeaderRows}
	for _, pc := range t.Cells {
		if pc.Col >= maxCols {
			continue
		}
		cell := *pc.Cell
		if pc.Col+cell.ColSpan > maxCols {
			cell.ColSpan = maxCols - pc.Col
		}
		nt.Cells = append(nt.Cells, PlacedCell{Row: pc.Row, Col: pc.Col, Cell: &cell})
	}
	for _, m := range t.Merges {
		if m.C1 >= maxCols {
			continue
		}
		if m.C2 >= maxCols {
			m.C2 = maxCols - 1
		}
		if m.C2 > m.C1 || m.R2 > m.R1 {
			nt.Merges = append(nt.Merges, m)
		}
	}
	return nt
}

func splitRows(t *Table) []*Table {
	if t.RowCount <= maxRowsPerSheet {
		return []*Table{t}
	}
	var chunks []*Table
	header := t.HeaderRows
	start := 0
	first := true
	for start < t.RowCount {
		capacity := maxRowsPerSheet
		if !first {
			capacity -= header
		}
		end := start + capacity
		if end > t.RowCount {
			end = t.RowCount
		}
		chunk := &Table{Name: t.Name, ColCount: t.ColCount, HeaderRows: header}
		rowOffset := 0
		if !first && header > 0 {
			// 重复表头行
			for _, pc := range t.Cells {
				if pc.Row < header {
					chunk.Cells = append(chunk.Cells, pc)
				}
			}
			for _, m := range t.Merges {
				if m.R2 < header {
					chunk.Merges = append(chunk.Merges, m)
				}
			}
			rowOffset = header
		}
		for _, pc := range t.Cells {
			if pc.Row >= start && pc.Row < end {
				if !first && pc.Row < header {
					continue
				}
				np := pc
				np.Row = pc.Row - start + rowOffset
				chunk.Cells = append(chunk.Cells, np)
			}
		}
		for _, m := range t.Merges {
			if m.R1 >= start && m.R1 < end {
				if !first && m.R2 < header {
					continue
				}
				nm := m
				nm.R1 = m.R1 - start + rowOffset
				nm.R2 = m.R2 - start + rowOffset
				if nm.R2 >= maxRowsPerSheet {
					nm.R2 = maxRowsPerSheet - 1
				}
				chunk.Merges = append(chunk.Merges, nm)
			}
		}
		chunk.RowCount = end - start + rowOffset
		if first {
			chunk.RowCount = end - start
		}
		chunks = append(chunks, chunk)
		start = end
		first = false
	}
	return chunks
}

// ---------- BIFF8 写入 ----------

const (
	xfHeaderCenter = 21
	xfNormal       = 22
	xfCenter       = 23
	xfRight        = 24
	xfBold         = 25
	xfHeaderLeft   = 26
	xfHeaderRight  = 27
	xfNormalAlt    = 28
	xfCenterAlt    = 29
	xfRightAlt     = 30
	xfBoldAlt      = 31
)

func cellXF(cell *Cell, row, headerRows int) int {
	alt := row >= headerRows && (row-headerRows)%2 == 1
	if cell.Header {
		switch cell.Align {
		case "left":
			return xfHeaderLeft
		case "right":
			return xfHeaderRight
		default:
			return xfHeaderCenter
		}
	}
	if cell.Bold && cell.Align == "" {
		if alt {
			return xfBoldAlt
		}
		return xfBold
	}
	switch cell.Align {
	case "center":
		if alt {
			return xfCenterAlt
		}
		return xfCenter
	case "right":
		if alt {
			return xfRightAlt
		}
		return xfRight
	default:
		if alt {
			return xfNormalAlt
		}
		return xfNormal
	}
}

type biffWriter struct {
	buf bytes.Buffer
}

func (w *biffWriter) rec(id uint16, payload []byte) {
	var hdr [4]byte
	binary.LittleEndian.PutUint16(hdr[0:], id)
	binary.LittleEndian.PutUint16(hdr[2:], uint16(len(payload)))
	w.buf.Write(hdr[:])
	w.buf.Write(payload)
}

// recSplit 大记录拆成首记录 + CONTINUE
func (w *biffWriter) recSplit(id uint16, data []byte) {
	const maxPayload = 8224
	first := true
	for len(data) > 0 || first {
		n := len(data)
		if n > maxPayload {
			n = maxPayload
		}
		rid := id
		if !first {
			rid = 0x003C // CONTINUE
		}
		w.rec(rid, data[:n])
		data = data[n:]
		first = false
	}
}

func u16s(vals ...uint16) []byte {
	out := make([]byte, len(vals)*2)
	for i, v := range vals {
		binary.LittleEndian.PutUint16(out[i*2:], v)
	}
	return out
}

// buildWorkbook 生成 Workbook 流
func buildWorkbook(sheets []*sheetLayout, warnings *[]string) []byte {
	// 图片库去重
	blipMap := map[[16]byte]*blip{}
	var blips []*blip
	var drawings []drawingInfo
	for _, sl := range sheets {
		if len(sl.images) == 0 {
			continue
		}
		drawingID := len(drawings) + 1
		base := 1024 * drawingID
		info := drawingInfo{
			id:          drawingID,
			shapeCount:  len(sl.images) + 1,
			baseShapeID: base,
			lastShapeID: base + len(sl.images),
		}
		sl.drawing = &info
		drawings = append(drawings, info)
		for i := range sl.images {
			pi := &sl.images[i]
			pi.objID = i + 1
			pi.shapeID = base + i + 1
			key := md5.Sum(pi.img.Data)
			bl, ok := blipMap[key]
			if !ok {
				bl = &blip{img: pi.img, index: len(blips) + 1}
				blipMap[key] = bl
				blips = append(blips, bl)
			}
			bl.refs++
			pi.img.blipIdx = bl.index
		}
	}

	// SST 收集
	sstIndex := map[string]int{}
	var sstStrings []string
	totalLabels := 0
	truncated := 0
	for _, sl := range sheets {
		for _, pc := range sl.table.Cells {
			if pc.Cell.Text == "" {
				continue
			}
			totalLabels++
			text := pc.Cell.Text
			if clipped := limitUTF16(text, maxCellChars); len(clipped) < len(text) {
				text = clipped
				pc.Cell.Text = text
				truncated++
			}
			if _, ok := sstIndex[text]; !ok {
				sstIndex[text] = len(sstStrings)
				sstStrings = append(sstStrings, text)
			}
		}
	}
	if truncated > 0 {
		*warnings = append(*warnings, fmt.Sprintf("有 %d 个单元格文字超过 .xls 单格上限 32767 字，已截断", truncated))
	}

	// 先生成各表数据（不含 BOUNDSHEET 偏移），再拼全局区
	sheetData := make([][]byte, len(sheets))
	for i, sl := range sheets {
		sheetData[i] = buildSheet(sl, sstIndex, i == 0)
	}

	globals := buildGlobals(sheets, blips, drawings, sstStrings, totalLabels, nil)
	// 算出每张表偏移后重建全局区（偏移字段长度不变，总长不变）
	offsets := make([]int, len(sheets))
	pos := len(globals)
	for i := range sheets {
		offsets[i] = pos
		pos += len(sheetData[i])
	}
	globals = buildGlobals(sheets, blips, drawings, sstStrings, totalLabels, offsets)

	var out bytes.Buffer
	out.Write(globals)
	for _, sd := range sheetData {
		out.Write(sd)
	}
	return out.Bytes()
}

func buildGlobals(sheets []*sheetLayout, blips []*blip, drawings []drawingInfo, sstStrings []string, totalLabels int, offsets []int) []byte {
	w := &biffWriter{}
	// BOF workbook
	w.rec(0x0809, []byte{0x00, 0x06, 0x05, 0x00, 0xBB, 0x0D, 0xCC, 0x07, 0, 0, 0, 0, 0x06, 0, 0, 0})
	w.rec(0x00E1, u16s(1200)) // INTERFACEHDR
	w.rec(0x00C1, u16s(0))    // MMS
	w.rec(0x00E2, nil)        // INTERFACEEND
	// WRITEACCESS：用户名
	wa := make([]byte, 112)
	name := "html2xls"
	binary.LittleEndian.PutUint16(wa[0:], uint16(len(name)))
	wa[2] = 0
	copy(wa[3:], name)
	for i := 3 + len(name); i < len(wa); i++ {
		wa[i] = ' '
	}
	w.rec(0x005C, wa)
	w.rec(0x0042, u16s(1200)) // CODEPAGE UTF-16
	w.rec(0x0161, u16s(0))    // DSF
	w.rec(0x01C0, nil)        // FNGROUPCOUNT
	// TABID
	tabID := make([]byte, 2*len(sheets))
	for i := range sheets {
		binary.LittleEndian.PutUint16(tabID[i*2:], uint16(i+1))
	}
	w.rec(0x013D, tabID)
	w.rec(0x009C, u16s(14)) // FNGROUPCOUNT? 对照 LibreOffice 常量
	w.rec(0x01AF, u16s(0))
	w.rec(0x01BC, u16s(0))
	// WINDOW1
	win1 := make([]byte, 18)
	binary.LittleEndian.PutUint16(win1[4:], 0x4000)
	binary.LittleEndian.PutUint16(win1[6:], 0x2000)
	binary.LittleEndian.PutUint16(win1[8:], 0x0038)
	binary.LittleEndian.PutUint16(win1[14:], 1)
	binary.LittleEndian.PutUint16(win1[16:], 0x0258)
	w.rec(0x003D, win1)
	w.rec(0x0040, u16s(0)) // BACKUP
	w.rec(0x008D, u16s(0)) // HIDEOBJ
	w.rec(0x0022, u16s(0)) // DATEMODE 1900
	w.rec(0x000E, u16s(1)) // PRECISION
	w.rec(0x01B7, u16s(0)) // REFRESHALL
	w.rec(0x00DA, u16s(0)) // BOOKBOOL

	// FONT：0 Calibri, 1-3 Arial（4 号保留跳过）, 5 微软雅黑粗白, 6 雅黑, 7 雅黑粗
	w.rec(0x0031, fontRecord(220, 8, 400, 2, 1, "Calibri"))
	for i := 0; i < 3; i++ {
		w.rec(0x0031, fontRecord(200, 0x7FFF, 400, 0, 0, "Arial"))
	}
	w.rec(0x0031, fontRecord(220, 9, 700, 0, 1, "Microsoft YaHei"))
	w.rec(0x0031, fontRecord(220, 0x7FFF, 400, 0, 1, "Microsoft YaHei"))
	w.rec(0x0031, fontRecord(220, 0x7FFF, 700, 0, 1, "Microsoft YaHei"))

	// FORMAT 164 = General（对照 LibreOffice，单元格按文本存）
	w.rec(0x041E, append(u16s(164, 7), append([]byte{0}, []byte("General")...)...))

	// XF：0-15 样式，16-20 命名样式，21 起单元格样式
	for _, xf := range styleXFs() {
		w.rec(0x00E0, xf)
	}
	for _, xf := range cellXFs() {
		w.rec(0x00E0, xf)
	}
	// STYLE
	for _, s := range [][2]uint16{{0, 0xFF00}, {16, 0xFF03}, {17, 0xFF06}, {18, 0xFF04}, {19, 0xFF07}, {20, 0xFF05}} {
		// 实际字节对照 LibreOffice：ixfe 低位 + 0x80 标记 + 内置样式号
		payload := []byte{byte(s[0]), 0x80, byte(s[1]), 0xFF}
		w.rec(0x0293, payload)
	}
	// PALETTE
	w.rec(0x0092, paletteRecord())
	w.rec(0x0160, u16s(0)) // USESELFS

	// BOUNDSHEET
	for i, sl := range sheets {
		offset := 0
		if offsets != nil {
			offset = offsets[i]
		}
		w.rec(0x0085, boundSheetRecord(offset, sl.name))
	}
	w.rec(0x008C, u16s(1, 1)) // COUNTRY

	// 图片库
	if len(blips) > 0 {
		w.recSplit(0x00EB, buildDrawingGroup(blips, drawings))
	}
	// SST
	if len(sstStrings) > 0 {
		writeSST(w, sstStrings, totalLabels)
	}
	w.rec(0x000A, nil) // EOF
	return w.buf.Bytes()
}

func fontRecord(heightTwips, color, weight int, family, charset byte, name string) []byte {
	var b bytes.Buffer
	b.Write(u16s(uint16(heightTwips), 0, uint16(color), uint16(weight), 0))
	b.WriteByte(0)       // underline
	b.WriteByte(family)  // family
	b.WriteByte(charset) // charset
	b.WriteByte(0)       // reserved
	runes := []rune(name)
	b.WriteByte(byte(len(runes)))
	b.WriteByte(1) // unicode
	b.Write(utf16Bytes(name))
	return b.Bytes()
}

// xfRecord 拼 XF 记录
func xfRecord(font, format int, protection uint16, align, usedAttr byte, border bool, fillPattern, fillFG, fillBG int) []byte {
	out := make([]byte, 20)
	binary.LittleEndian.PutUint16(out[0:], uint16(font))
	binary.LittleEndian.PutUint16(out[2:], uint16(format))
	binary.LittleEndian.PutUint16(out[4:], protection)
	out[6] = align
	out[9] = usedAttr
	if border {
		out[10] = 0x11 // 左右细边框
		out[11] = 0x11 // 上下细边框
		// 边框颜色 22（浅灰），四边相同
		binary.LittleEndian.PutUint16(out[12:], 22|(22<<7))
		binary.LittleEndian.PutUint16(out[14:], 22|(22<<7))
	}
	binary.LittleEndian.PutUint16(out[16:], uint16(fillPattern<<10))
	binary.LittleEndian.PutUint16(out[18:], uint16(fillFG|(fillBG<<7)))
	return out
}

func styleXFs() [][]byte {
	var xfs [][]byte
	// 0: Normal
	xfs = append(xfs, xfRecord(0, 164, 0xFFF5, 0x20, 0, false, 0, 64, 65))
	// 1-14
	fonts := []int{1, 1, 2, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	for _, f := range fonts {
		xfs = append(xfs, xfRecord(f, 0, 0xFFF5, 0x20, 0xF4, false, 0, 64, 65))
	}
	// 15: 默认单元格
	xfs = append(xfs, xfRecord(0, 164, 0x0001, 0x20, 0, false, 0, 64, 65))
	// 16-20 命名样式（Comma / Currency 等，对照 LibreOffice）
	for _, format := range []int{0x2B, 0x29, 0x2C, 0x2A, 0x09} {
		xfs = append(xfs, xfRecord(1, format, 0xFFF5, 0x20, 0xF0, false, 0, 64, 65))
	}
	return xfs
}

func cellXFs() [][]byte {
	// align 字节：低3位水平（0一般 1左 2中 3右），bit3 换行，bit4-6 垂直（1中）
	const (
		alignGeneral = 0x18 // 一般+换行+垂直居中
		alignLeft    = 0x19
		alignCenter  = 0x1A
		alignRight   = 0x1B
	)
	// 填充：表头实心 3066CC（调色板 48），隔行浅灰 F2F2F2（调色板 63，见 paletteRecord）
	return [][]byte{
		xfRecord(5, 164, 1, alignCenter, 0x78, true, 1, 48, 30),  // 21 表头居中
		xfRecord(6, 164, 1, alignGeneral, 0x38, true, 0, 64, 65), // 22 普通
		xfRecord(6, 164, 1, alignCenter, 0x38, true, 0, 64, 65),  // 23 居中
		xfRecord(6, 164, 1, alignRight, 0x38, true, 0, 64, 65),   // 24 右对齐
		xfRecord(7, 164, 1, alignGeneral, 0x38, true, 0, 64, 65), // 25 加粗
		xfRecord(5, 164, 1, alignLeft, 0x78, true, 1, 48, 30),    // 26 表头左
		xfRecord(5, 164, 1, alignRight, 0x78, true, 1, 48, 30),   // 27 表头右
		xfRecord(6, 164, 1, alignGeneral, 0x78, true, 1, 63, 30), // 28 普通隔行
		xfRecord(6, 164, 1, alignCenter, 0x78, true, 1, 63, 30),  // 29 居中隔行
		xfRecord(6, 164, 1, alignRight, 0x78, true, 1, 63, 30),   // 30 右对齐隔行
		xfRecord(7, 164, 1, alignGeneral, 0x78, true, 1, 63, 30), // 31 加粗隔行
	}
}

func paletteRecord() []byte {
	colors := []uint32{
		0x000000, 0xFFFFFF, 0xFF0000, 0x00FF00, 0x0000FF, 0xFFFF00, 0xFF00FF, 0x00FFFF,
		0x800000, 0x008000, 0x000080, 0x808000, 0x800080, 0x008080, 0xB0B0B0, 0x808080,
		0x9999FF, 0x993366, 0xFFFFCC, 0xCCFFFF, 0x660066, 0xFF8080, 0x0066CC, 0xCCCCFF,
		0x000080, 0xFF00FF, 0xFFFF00, 0x00FFFF, 0x800080, 0x800000, 0x008080, 0x0000FF,
		0x00CCFF, 0xCCFFFF, 0xCCFFCC, 0xFFFF99, 0x99CCFF, 0xFF99CC, 0xCC99FF, 0xFFCC99,
		0x3066CC, 0x33CCCC, 0x99CC00, 0xFFCC00, 0xFF9900, 0xFF6600, 0x666699, 0x969696,
		0x003366, 0x339966, 0x003300, 0x333300, 0x993300, 0x993366, 0x333399, 0xF2F2F2,
	}
	out := make([]byte, 2+len(colors)*4)
	binary.LittleEndian.PutUint16(out[0:], uint16(len(colors)))
	for i, c := range colors {
		out[2+i*4] = byte(c >> 16)
		out[2+i*4+1] = byte(c >> 8)
		out[2+i*4+2] = byte(c)
	}
	return out
}

func boundSheetRecord(offset int, name string) []byte {
	var b bytes.Buffer
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], uint32(offset))
	b.Write(tmp[:])
	b.Write(u16s(0)) // 可见 + 工作表
	if strings.IndexFunc(name, func(r rune) bool { return r > 127 }) < 0 {
		b.WriteByte(byte(len(name)))
		b.WriteByte(0)
		b.WriteString(name)
	} else {
		data := utf16Bytes(name)
		b.WriteByte(byte(len(data) / 2))
		b.WriteByte(1)
		b.Write(data)
	}
	return b.Bytes()
}

// writeSST 写共享字符串表，超长时用 CONTINUE 分片（字符串中间分片带标记字节）
func writeSST(w *biffWriter, stringsList []string, total int) {
	const maxPayload = 8224
	var cur bytes.Buffer
	first := true
	flush := func() {
		rid := uint16(0x003C)
		if first {
			rid = 0x00FC
			first = false
		}
		w.rec(rid, cur.Bytes())
		cur.Reset()
	}
	// 头部：总数 + 唯一数
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:], uint32(total))
	binary.LittleEndian.PutUint32(hdr[4:], uint32(len(stringsList)))
	cur.Write(hdr[:])

	for _, s := range stringsList {
		units := utf16.Encode([]rune(s))
		is16 := false
		for _, u := range units {
			if u > 255 {
				is16 = true
				break
			}
		}
		// 字符串头 3 字节不能被分片切开
		if cur.Len()+3 > maxPayload {
			flush()
		}
		var sh [3]byte
		binary.LittleEndian.PutUint16(sh[0:], uint16(len(units)))
		if is16 {
			sh[2] = 1
		}
		cur.Write(sh[:])
		// 字符数据可分片
		pos := 0
		for pos < len(units) {
			unitSize := 1
			if is16 {
				unitSize = 2
			}
			space := maxPayload - cur.Len()
			fit := space / unitSize
			if fit == 0 {
				flush()
				// CONTINUE 开头标记字节说明后续字符宽度
				if is16 {
					cur.WriteByte(1)
				} else {
					cur.WriteByte(0)
				}
				continue
			}
			if fit > len(units)-pos {
				fit = len(units) - pos
			}
			for _, u := range units[pos : pos+fit] {
				if is16 {
					cur.WriteByte(byte(u))
					cur.WriteByte(byte(u >> 8))
				} else {
					cur.WriteByte(byte(u))
				}
			}
			pos += fit
			if pos < len(units) {
				flush()
				if is16 {
					cur.WriteByte(1)
				} else {
					cur.WriteByte(0)
				}
			}
		}
	}
	flush()
}

// ---------- 单张工作表 ----------

func buildSheet(sl *sheetLayout, sstIndex map[string]int, selected bool) []byte {
	w := &biffWriter{}
	t := sl.table
	// BOF worksheet
	w.rec(0x0809, []byte{0x00, 0x06, 0x10, 0x00, 0xBB, 0x0D, 0xCC, 0x07, 0, 0, 0, 0, 0x06, 0, 0, 0})
	w.rec(0x000C, u16s(100)) // CALCCOUNT
	w.rec(0x000F, u16s(1))   // CALCMODE
	w.rec(0x0011, u16s(0))   // ITERATION
	delta := make([]byte, 8)
	binary.LittleEndian.PutUint64(delta, math.Float64bits(0.001))
	w.rec(0x0010, delta)           // DELTA
	w.rec(0x005F, u16s(1))         // SAVERECALC
	w.rec(0x0080, make([]byte, 8)) // GUTS
	// DEFAULTROWHEIGHT
	drh := make([]byte, 4)
	binary.LittleEndian.PutUint16(drh[2:], 300) // 15 磅
	w.rec(0x0225, drh)
	w.rec(0x0081, u16s(0x05C1)) // WSBOOL（对照 LibreOffice，含适合页面）
	w.rec(0x002A, u16s(0))      // PRINTHEADERS
	w.rec(0x002B, u16s(0))      // PRINTGRIDLINES
	w.rec(0x0082, u16s(1))      // GRIDSET
	w.rec(0x0014, nil)          // HEADER
	w.rec(0x0015, nil)          // FOOTER
	w.rec(0x0083, u16s(0))      // HCENTER
	w.rec(0x0084, u16s(0))      // VCENTER
	// 页边距（英寸）
	for _, m := range []struct {
		id  uint16
		val float64
	}{{0x0026, 0.75}, {0x0027, 0.75}, {0x0028, 1.0}, {0x0029, 1.0}} {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint64(b, math.Float64bits(m.val))
		w.rec(m.id, b)
	}
	// PAGESETUP：A4，宽表横向，适合一页宽
	ps := make([]byte, 34)
	binary.LittleEndian.PutUint16(ps[0:], 9)   // A4
	binary.LittleEndian.PutUint16(ps[2:], 100) // scale
	binary.LittleEndian.PutUint16(ps[6:], 1)   // fit width
	binary.LittleEndian.PutUint16(ps[8:], 0)   // fit height 不限
	grbit := uint16(0)
	if t.ColCount > 6 {
		grbit |= 0x0002 // 横向
	}
	binary.LittleEndian.PutUint16(ps[10:], grbit)
	binary.LittleEndian.PutUint16(ps[12:], 300)
	binary.LittleEndian.PutUint16(ps[14:], 300)
	binary.LittleEndian.PutUint64(ps[16:], math.Float64bits(0.3))
	binary.LittleEndian.PutUint64(ps[24:], math.Float64bits(0.3))
	binary.LittleEndian.PutUint16(ps[32:], 1)
	w.rec(0x00A1, ps)
	w.rec(0x0055, u16s(8)) // DEFCOLWIDTH

	// COLINFO
	for c, width := range sl.colWidths {
		payload := make([]byte, 12)
		binary.LittleEndian.PutUint16(payload[0:], uint16(c))
		binary.LittleEndian.PutUint16(payload[2:], uint16(c))
		binary.LittleEndian.PutUint16(payload[4:], uint16(width*256))
		binary.LittleEndian.PutUint16(payload[6:], 15)
		w.rec(0x007D, payload)
	}
	// 其余列默认宽
	if t.ColCount < 256 {
		payload := make([]byte, 12)
		binary.LittleEndian.PutUint16(payload[0:], uint16(t.ColCount))
		binary.LittleEndian.PutUint16(payload[2:], 256)
		binary.LittleEndian.PutUint16(payload[4:], 2158) // 8.43 字符
		binary.LittleEndian.PutUint16(payload[6:], 15)
		w.rec(0x007D, payload)
	}

	// DIMENSION
	dim := make([]byte, 14)
	binary.LittleEndian.PutUint32(dim[0:], 0)
	binary.LittleEndian.PutUint32(dim[4:], uint32(t.RowCount))
	binary.LittleEndian.PutUint16(dim[8:], 0)
	binary.LittleEndian.PutUint16(dim[10:], uint16(t.ColCount))
	w.rec(0x0200, dim)

	// ROW 记录（全部在单元格之前，对照 LibreOffice）
	for r := 0; r < t.RowCount; r++ {
		payload := make([]byte, 16)
		binary.LittleEndian.PutUint16(payload[0:], uint16(r))
		binary.LittleEndian.PutUint16(payload[2:], 0)
		binary.LittleEndian.PutUint16(payload[4:], uint16(t.ColCount))
		height := sl.rowHeights[r]
		custom := height > 0
		if !custom {
			height = 15
		}
		binary.LittleEndian.PutUint16(payload[6:], uint16(height*20))
		opts := uint32(0x000F0100) // 默认 XF 15
		if custom {
			opts |= 0x40 // fCustomHeight
		}
		binary.LittleEndian.PutUint32(payload[12:], opts)
		w.rec(0x0208, payload)
	}

	// 单元格：网格内每个位置都写（空的写 BLANK 保证边框/底色）
	cellAt := map[[2]int]*Cell{}
	for _, pc := range t.Cells {
		cellAt[[2]int{pc.Row, pc.Col}] = pc.Cell
	}
	// 合并区域的从属单元格样式跟随左上角
	mergeOwner := map[[2]int][2]int{}
	for _, m := range t.Merges {
		for r := m.R1; r <= m.R2; r++ {
			for c := m.C1; c <= m.C2; c++ {
				if r != m.R1 || c != m.C1 {
					mergeOwner[[2]int{r, c}] = [2]int{m.R1, m.C1}
				}
			}
		}
	}
	for r := 0; r < t.RowCount; r++ {
		for c := 0; c < t.ColCount; c++ {
			cell := cellAt[[2]int{r, c}]
			styleCell := cell
			if cell == nil {
				if owner, ok := mergeOwner[[2]int{r, c}]; ok {
					styleCell = cellAt[owner]
				}
			}
			xf := xfNormal
			if styleCell != nil {
				xf = cellXF(styleCell, r, t.HeaderRows)
			} else if r >= t.HeaderRows && (r-t.HeaderRows)%2 == 1 {
				xf = xfNormalAlt
			}
			if cell != nil && cell.Text != "" {
				payload := make([]byte, 10)
				binary.LittleEndian.PutUint16(payload[0:], uint16(r))
				binary.LittleEndian.PutUint16(payload[2:], uint16(c))
				binary.LittleEndian.PutUint16(payload[4:], uint16(xf))
				binary.LittleEndian.PutUint32(payload[6:], uint32(sstIndex[cell.Text]))
				w.rec(0x00FD, payload) // LABELSST
			} else {
				payload := make([]byte, 6)
				binary.LittleEndian.PutUint16(payload[0:], uint16(r))
				binary.LittleEndian.PutUint16(payload[2:], uint16(c))
				binary.LittleEndian.PutUint16(payload[4:], uint16(xf))
				w.rec(0x0201, payload) // BLANK
			}
		}
	}

	// MERGEDCELLS
	if len(t.Merges) > 0 {
		// 每条记录最多放 (8224-2)/8 个
		for start := 0; start < len(t.Merges); start += 1000 {
			end := start + 1000
			if end > len(t.Merges) {
				end = len(t.Merges)
			}
			payload := make([]byte, 2+(end-start)*8)
			binary.LittleEndian.PutUint16(payload[0:], uint16(end-start))
			for i, m := range t.Merges[start:end] {
				off := 2 + i*8
				binary.LittleEndian.PutUint16(payload[off:], uint16(m.R1))
				binary.LittleEndian.PutUint16(payload[off+2:], uint16(m.R2))
				binary.LittleEndian.PutUint16(payload[off+4:], uint16(m.C1))
				binary.LittleEndian.PutUint16(payload[off+6:], uint16(m.C2))
			}
			w.rec(0x00E5, payload)
		}
	}

	// 图片：MSODRAWING 分片 + OBJ 交替
	if sl.drawing != nil && len(sl.images) > 0 {
		chunks := buildSheetDrawing(*sl.drawing, sl.images, sl.anchorFor)
		for i, chunk := range chunks {
			w.recSplit(0x00EC, chunk)
			w.rec(0x005D, buildOBJ(sl.images[i].objID))
		}
	}

	// WINDOW2 + 冻结表头
	win2 := make([]byte, 18)
	opts := uint16(0x00B6)
	if selected {
		opts |= 0x0600 // 仅首表选中、活动，与 WINDOW1 一致
	}
	if t.HeaderRows > 0 {
		opts |= 0x0008 // fFrozen
	}
	binary.LittleEndian.PutUint16(win2[0:], opts)
	binary.LittleEndian.PutUint16(win2[6:], 0x0040) // 网格线颜色自动
	binary.LittleEndian.PutUint16(win2[10:], 60)    // page break zoom（对照 LibreOffice）
	binary.LittleEndian.PutUint16(win2[12:], 100)   // normal zoom
	w.rec(0x023E, win2)
	if t.HeaderRows > 0 {
		pane := make([]byte, 10)
		binary.LittleEndian.PutUint16(pane[0:], 0) // xSplit
		binary.LittleEndian.PutUint16(pane[2:], uint16(t.HeaderRows))
		binary.LittleEndian.PutUint16(pane[4:], uint16(t.HeaderRows)) // topRow
		binary.LittleEndian.PutUint16(pane[6:], 0)                    // leftCol
		pane[8] = 2                                                   // activePane = bottom-left
		w.rec(0x0041, pane)
		// SELECTION：冻结区 + 活动区
		w.rec(0x001D, selectionRecord(3, 0, 0))
		w.rec(0x001D, selectionRecord(2, t.HeaderRows, 0))
	} else {
		w.rec(0x001D, selectionRecord(3, 0, 0))
	}

	w.rec(0x000A, nil) // EOF
	return w.buf.Bytes()
}

func selectionRecord(pane byte, row, col int) []byte {
	out := make([]byte, 15)
	out[0] = pane
	binary.LittleEndian.PutUint16(out[1:], uint16(row))
	binary.LittleEndian.PutUint16(out[3:], uint16(col))
	binary.LittleEndian.PutUint16(out[5:], 0) // irefAct
	binary.LittleEndian.PutUint16(out[7:], 1) // cref
	binary.LittleEndian.PutUint16(out[9:], uint16(row))
	binary.LittleEndian.PutUint16(out[11:], uint16(row))
	out[13] = byte(col)
	out[14] = byte(col)
	return out
}

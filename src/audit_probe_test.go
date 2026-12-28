package main

// v1.2 离线回归探针。失败表示约定未满足。所有磁盘样本位于 TMPDIR 下。
import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

func auditFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func auditHTML(inner string) string { return "<table><tr><td>" + inner + "</td></tr></table>" }
func auditTables(t *testing.T, html string) ([]*Table, []string) {
	t.Helper()
	tabs, w, err := parseHTMLTables([]byte(html), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return tabs, w
}
func auditTexts(tab *Table) []string {
	var out []string
	for _, pc := range tab.Cells {
		out = append(out, pc.Cell.Text)
	}
	return out
}
func auditBuild(t *testing.T, html string) ([]*sheetLayout, []byte, []string) {
	t.Helper()
	tabs, w := auditTables(t, html)
	sl := prepareSheets(tabs, &w)
	wb := buildWorkbook(sl, &w)
	return sl, wb, w
}
func auditRead(t *testing.T, p string) []byte {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// 只读本工具产生的单流 v3 CFB。循目录、DIFAT、FAT 和 miniFAT，
// 不使用写端分配顺序或写端常量，最终逐字节比对 Workbook。
var auditLE = binary.LittleEndian

func audit32(b []byte) int { return int(auditLE.Uint32(b)) }
func audit16(b []byte) int { return int(auditLE.Uint16(b)) }
func auditUnpack(t *testing.T, raw []byte) []byte {
	t.Helper()
	const end = 0xfffffffe
	if len(raw) < 512 || len(raw)%512 != 0 || string(raw[:8]) != "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1" || audit16(raw[26:]) != 3 || audit16(raw[30:]) != 9 || audit16(raw[32:]) != 6 || audit32(raw[56:]) != 4096 {
		t.Fatal("CFB header")
	}
	sector := func(i int) []byte {
		if i < 0 || i >= len(raw)/512-1 {
			t.Fatalf("bad sector %d", i)
		}
		return raw[(i+1)*512 : (i+2)*512]
	}
	var ids, dids []int
	addIDs := func(b []byte) {
		for len(b) >= 4 {
			if n := audit32(b); n != 0xffffffff {
				ids = append(ids, n)
			}
			b = b[4:]
		}
	}
	addIDs(raw[76:512])
	i := audit32(raw[68:])
	for j := 0; j < audit32(raw[72:]); j++ {
		dids = append(dids, i)
		sec := sector(i)
		addIDs(sec[:508])
		i = audit32(sec[508:])
	}
	if i != end || len(ids) != audit32(raw[44:]) {
		t.Fatal("DIFAT chain")
	}
	var fat []byte
	for _, id := range ids {
		fat = append(fat, sector(id)...)
	}
	for _, id := range ids {
		if audit32(fat[id*4:]) != 0xfffffffd {
			t.Fatal("FAT marker")
		}
	}
	for _, id := range dids {
		if audit32(fat[id*4:]) != 0xfffffffc {
			t.Fatal("DIFAT marker")
		}
	}
	chain := func(idx int, table []byte, get func(int) []byte) []byte {
		var out []byte
		for count := 0; idx != end; count++ {
			if count >= len(table)/4 || idx >= len(table)/4 {
				t.Fatal("bad chain")
			}
			out = append(out, get(idx)...)
			idx = audit32(table[idx*4:])
		}
		return out
	}
	dir := chain(audit32(raw[48:]), fat, sector)
	ent := dir[128:256]
	if dir[66] != 5 || audit32(dir[76:]) != 1 || ent[66] != 2 || string(ent[:16]) != "W\x00o\x00r\x00k\x00b\x00o\x00o\x00k\x00" {
		t.Fatal("directory")
	}
	size := int(auditLE.Uint64(ent[120:]))
	start := audit32(ent[116:])
	var wb []byte
	step := 512
	if size < 4096 {
		step = 64
		mini := chain(audit32(raw[60:]), fat, sector)
		root := chain(audit32(dir[116:]), fat, sector)
		if len(mini) != 512*audit32(raw[64:]) || int(auditLE.Uint64(dir[120:])) != (size+63)/64*64 {
			t.Fatal("mini directory")
		}
		wb = chain(start, mini, func(s int) []byte { return root[64*s : 64*(s+1)] })
	} else {
		wb = chain(start, fat, sector)
	}
	if len(wb) != (size+step-1)/step*step {
		t.Fatal("stream length")
	}
	return wb[:size]
}

type auditRecord struct {
	id, pos int
	data    []byte
}

func auditRecords(t *testing.T, wb []byte) []auditRecord {
	t.Helper()
	var records []auditRecord
	for i := 0; i < len(wb); {
		if i+4 > len(wb) {
			t.Fatal("short BIFF header")
		}
		n := audit16(wb[i+2:])
		if i+4+n > len(wb) || n > 8224 {
			t.Fatalf("BIFF id=%04x at %d length=%d", audit16(wb[i:]), i, n)
		}
		records = append(records, auditRecord{audit16(wb[i:]), i, wb[i+4 : i+4+n]})
		i += 4 + n
	}
	return records
}

// 解析普通字符串和 CONTINUE，按 LABELSST 引用顺序还原非空格。
func auditLabels(t *testing.T, wb []byte) []string {
	t.Helper()
	records := auditRecords(t, wb)
	var values, out []string
	total := 0
	for i, r := range records {
		switch r.id {
		case 0xfc:
			total = audit32(r.data)
			n := audit32(r.data[4:])
			cur := r.data[8:]
			more := func() {
				i++
				if i >= len(records) || records[i].id != 0x3c {
					t.Fatal("missing CONTINUE")
				}
				cur = records[i].data
			}
			for len(values) < n {
				if len(cur) == 0 {
					more()
				}
				if len(cur) < 3 {
					t.Fatal("short string header")
				}
				count, width := audit16(cur), 1+int(cur[2]&1)
				cur = cur[3:]
				units := make([]uint16, 0, count)
				for len(units) < count {
					if len(cur) == 0 {
						more()
						width = 1 + int(cur[0]&1)
						cur = cur[1:]
					}
					if len(cur) < width {
						t.Fatal("partial code unit")
					}
					u := uint16(cur[0])
					if width == 2 {
						u = auditLE.Uint16(cur)
					}
					units = append(units, u)
					cur = cur[width:]
				}
				values = append(values, string(utf16.Decode(units)))
			}
			if len(cur) != 0 {
				t.Fatal("trailing SST data")
			}
		case 0xfd:
			if len(r.data) != 10 || audit32(r.data[6:]) >= len(values) {
				t.Fatal("bad label index")
			}
			out = append(out, values[audit32(r.data[6:])])
		case 0x06, 0x0206, 0x0406, 0x0203, 0x027e, 0xbd:
			t.Fatalf("unexpected formula or numeric record %04x", r.id)
		}
	}
	if total != len(out) {
		t.Fatalf("SST count=%d, labels=%d", total, len(out))
	}
	return out
}

func TestAuditTextStorage(t *testing.T) {
	want := []string{"0000123", "2026-02-03", "12345678901234567890", "00000000-0000-0000-0000-000000000000", "=1+1", "+123", "-123", "@sample", "88.20", "0000123", "汉😀"}
	d := t.TempDir()
	src := auditFile(t, d, "text.html", []byte(auditHTML(strings.Join(want, "</td><td>"))))
	r, err := convertFile(src, "")
	if err != nil || len(r.Warnings) > 0 {
		t.Fatalf("convert %v %v", err, r.Warnings)
	}
	got := auditLabels(t, auditUnpack(t, auditRead(t, r.Output)))
	if !slices.Equal(got, want) {
		t.Fatalf("round-trip %q", got)
	}
}
func TestAuditCFBChains(t *testing.T) {
	for _, size := range []int{1, 63, 64, 65, 4095, 4096, 4097, 8 << 20, 16<<20 + 1} {
		b := make([]byte, size)
		for i := range b {
			b[i] = byte(i*3 + i/512)
		}
		raw := writeCFB(b)
		if !bytes.Equal(auditUnpack(t, raw), b) {
			t.Fatalf("stream %d", size)
		}
		t.Logf("stream=%d FAT=%d DIFAT=%d", size, audit32(raw[44:]), audit32(raw[72:]))
	}
}
func TestAuditTablesAndOffsets(t *testing.T) {
	html := "<title>页</title>" + auditHTML("1") + "<h2>标题</h2>" + auditHTML("2") + "<table><caption>首&amp;选</caption><tr><td>3</td></tr></table>"
	sl, wb, w := auditBuild(t, html)
	if len(w) != 0 || len(sl) != 3 || sl[0].name != "页" || sl[1].name != "标题" || sl[2].name != "首&选" {
		t.Fatal("caption/heading/title")
	}
	count := 0
	for _, r := range auditRecords(t, wb) {
		if r.id == 0x85 {
			offset := audit32(r.data)
			if offset >= len(wb)-8 || audit16(wb[offset:]) != 0x809 || audit16(wb[offset+6:]) != 0x10 {
				t.Fatal("BOUNDSHEET offset")
			}
			count++
		}
	}
	if count != 3 || !slices.Equal(auditLabels(t, wb), []string{"1", "2", "3"}) {
		t.Fatal("sheet data")
	}
}
func TestAuditEmptyAndRecovery(t *testing.T) {
	for _, h := range []string{"<p>abc</p>", "<table></table>", "<table><tr></tr></table>"} {
		if _, _, e := parseHTMLTables([]byte(h), t.TempDir()); e == nil {
			t.Fatal("no usable table")
		}
	}
	sl, wb, _ := auditBuild(t, "<table><tr><td><td>二<tr><td>三<td>")
	if sl[0].table.RowCount != 2 || sl[0].table.ColCount != 2 || !slices.Equal(auditLabels(t, wb), []string{"二", "三"}) {
		t.Fatal("missing end tags")
	}
	blanks := 0
	for _, r := range auditRecords(t, wb) {
		if r.id == 0x201 {
			blanks++
		}
	}
	if blanks != 2 {
		t.Fatal("empty cells")
	}
}
func TestAuditEntitiesAndLink(t *testing.T) {
	_, wb, _ := auditBuild(t, auditHTML(" A&nbsp; &amp; &#20013;<br>B<br><br><a href='https://example.invalid/a?x=1&amp;y=2'>查看</a>"))
	if got := auditLabels(t, wb); !slices.Equal(got, []string{"A & 中\nB\n查看\nhttps://example.invalid/a?x=1&y=2"}) {
		t.Fatalf("got=%q", got)
	}
}
func TestAuditNestedOrder(t *testing.T) {
	tabs, _ := auditTables(t, "<table><caption>外</caption><tr><td>前"+auditHTML("内")+"后</td></tr></table>")
	if len(tabs) != 2 {
		t.Fatal("nested count")
	}
	if strings.Contains(auditTexts(tabs[1])[0], "后面的工作表") {
		t.Fatalf("last sheet refers forward: %q -> %q", tabs[0].Name, tabs[1].Name)
	}
}
func TestAuditSectionOrder(t *testing.T) {
	tabs, _ := auditTables(t, "<table><thead><tr><th>头</th></tr></thead><tfoot><tr><td>总</td></tr></tfoot><tbody><tr><td>明细</td></tr></tbody></table>")
	if got := auditTexts(tabs[0]); !slices.Equal(got, []string{"头", "明细", "总"}) {
		t.Fatalf("row order %q", got)
	}
}
func TestAuditEmptyRow(t *testing.T) {
	sl, _, w := auditBuild(t, "<table><tr><td>A</td></tr><tr></tr><tr><td>B</td></tr></table>")
	if sl[0].table.RowCount != 3 && len(w) == 0 {
		t.Fatalf("row count=%d; no notice", sl[0].table.RowCount)
	}
}
func TestAuditMultipleLinks(t *testing.T) {
	_, wb, w := auditBuild(t, auditHTML("<a href='https://example.invalid/1'>一</a><a href='https://example.invalid/2'>二</a>"))
	got := auditLabels(t, wb)[0]
	if !strings.Contains(got, "/2") && len(w) == 0 {
		t.Fatalf("missing second address %q", got)
	}
}
func TestAuditHiddenNotice(t *testing.T) {
	html := "<table><colgroup><col><col style='display:none'></colgroup><tr><td>A</td><td>B</td></tr><tr hidden><td>C</td></tr><tr style='display:none'><td>D</td></tr><tr><td hidden>E</td></tr></table>"
	_, wb, w := auditBuild(t, html)
	if got := auditLabels(t, wb); len(got) > 1 && len(w) == 0 {
		t.Fatalf("hidden values exported without notice: %q", got)
	}
}
func TestAuditScriptLessThan(t *testing.T) {
	h := "<script>if (a < b) foo()</script>" + auditHTML("一") + "<script></script>" + auditHTML("二")
	_, wb, w := auditBuild(t, h)
	if got := auditLabels(t, wb); len(got) != 2 && len(w) == 0 {
		t.Fatalf("tables silently lost; labels=%q", got)
	}
}
func TestAuditSpanIntersection(t *testing.T) {
	sl, _, w := auditBuild(t, "<table><tr><td>A</td><td rowspan='2'>B</td></tr><tr><td colspan='2'>C</td></tr></table>")
	occupied := map[[2]int]bool{}
	for _, m := range sl[0].table.Merges {
		for i := m.R1; i <= m.R2; i++ {
			for j := m.C1; j <= m.C2; j++ {
				if occupied[[2]int{i, j}] {
					t.Fatalf("overlap (%d,%d), merges=%v warnings=%v", i, j, sl[0].table.Merges, w)
				}
				occupied[[2]int{i, j}] = true
			}
		}
	}
}
func TestAuditRowSpanBounds(t *testing.T) {
	for _, v := range []string{"0", "257"} {
		h := "<table><tbody><tr><td rowspan='" + v + "'>X</td><td>Y</td></tr>" + strings.Repeat("<tr><td>Z</td></tr>", 256) + "</tbody></table>"
		tabs, w := auditTables(t, h)
		tb := tabs[0]
		if tb.Cells[len(tb.Cells)-1].Col != 1 && len(w) == 0 {
			t.Errorf("rowspan=%s, actual span=%d, last cell in column A", v, tb.Cells[0].Cell.RowSpan)
		}
	}
}
func TestAuditSheetNames(t *testing.T) {
	h := ""
	for _, name := range []string{"Data", "DATA", "Data-2", "a/b:c*d?e[f]g\\h", strings.Repeat("长", 40), strings.Repeat("长", 39)} {
		h += "<table><caption>" + name + "</caption><tr><td>X</td></tr></table>"
	}
	sl, _, _ := auditBuild(t, h)
	seen := map[string]bool{}
	for _, s := range sl {
		key := strings.ToLower(s.name)
		if seen[key] || len([]rune(key)) > 31 || strings.ContainsAny(key, "/:*?[]\\") {
			t.Errorf("invalid or duplicate name %q", s.name)
		}
		seen[key] = true
	}
}
func TestAuditUnicodeSheetLength(t *testing.T) {
	_, wb, _ := auditBuild(t, "<table><caption>"+strings.Repeat("😀", 16)+"</caption><tr><td>X</td></tr></table>")
	for _, r := range auditRecords(t, wb) {
		if r.id == 0x85 {
			n := int(r.data[6])
			written := (len(r.data) - 8) / (1 + int(r.data[7]&1))
			if n != written || written > 31 {
				t.Fatalf("BOUNDSHEET cch=%d, stored UTF-16 units=%d", n, written)
			}
			return
		}
	}
	t.Fatal("no sheet")
}

func TestAuditTextLimitAndContinues(t *testing.T) {
	for _, unit := range []string{"a", "汉"} {
		for _, n := range []int{8209, 8210, 8211, 8212, 8213, 32767, 32768} {
			s := strings.Repeat(unit, n)
			_, wb, w := auditBuild(t, auditHTML(s+"</td><td>末列"))
			got := auditLabels(t, wb)
			if !slices.Equal(got, []string{strings.Repeat(unit, min(n, 32767)), "末列"}) || (n > 32767) != (len(w) > 0) {
				t.Fatalf("%s count=%d warnings=%v", unit, n, w)
			}
		}
	}
}
func TestAuditSSTUnicodeLimit(t *testing.T) {
	_, wb, w := auditBuild(t, auditHTML(strings.Repeat("😀", 16384)))
	for _, r := range auditRecords(t, wb) {
		if r.id == 0xfc {
			count := audit16(r.data[8:])
			if count > 32767 || len(w) == 0 {
				t.Fatalf("SST cch=%d, warnings=%v", count, w)
			}
			return
		}
	}
	t.Fatal("missing SST")
}
func TestAuditRowLimit(t *testing.T) {
	h := "<table><tr><th>头</th></tr>" + strings.Repeat("<tr><td>X</td></tr>", 65534) + "<tr><td>末</td></tr><tr><td>次</td></tr></table>"
	sl, wb, w := auditBuild(t, h)
	if len(sl) != 2 || sl[0].table.RowCount != 65536 || sl[1].table.RowCount != 2 || len(w) == 0 {
		t.Fatal("row split")
	}
	labels := auditLabels(t, wb)
	if len(labels) != 65538 || !slices.Equal(labels[65535:], []string{"末", "头", "次"}) {
		t.Fatal("header or data missing")
	}
	t.Logf("source=65537 exported=%d", len(labels))
}
func TestAuditColumnLimit(t *testing.T) {
	for _, n := range []int{256, 257} {
		h := "<table><tr>" + strings.Repeat("<td>A</td>", n-1) + "<td>末</td></tr></table>"
		sl, wb, w := auditBuild(t, h)
		labels := auditLabels(t, wb)
		if len(sl) != 1 || len(labels) != 256 || (n == 256) != (labels[255] == "末") || (n == 257) != (len(w) > 0) {
			t.Fatalf("cols=%d warnings=%v", n, w)
		}
	}
}
func TestAuditSplitMerge(t *testing.T) {
	// 仅构造分界处的几行，验证拆表函数对跨页合并的处理。
	tb := &Table{RowCount: 65537, ColCount: 2, Cells: []PlacedCell{
		{Row: 65535, Col: 0, Cell: &Cell{Text: "分组", RowSpan: 2, ColSpan: 1}},
		{Row: 65536, Col: 1, Cell: &Cell{Text: "数据", RowSpan: 1, ColSpan: 1}},
	}, Merges: []Merge{{R1: 65535, R2: 65536, C1: 0, C2: 0}}}
	chunks := splitRows(tb)
	if len(chunks) != 2 {
		t.Fatal("expected 2 pieces")
	}
	t.Logf("merges=%v, next labels=%q", chunks[0].Merges, auditTexts(chunks[1]))
	if !slices.Contains(auditTexts(chunks[1]), "分组") {
		t.Error("lost owner at row boundary")
	}
	for _, m := range chunks[0].Merges {
		if m.R1 == m.R2 && m.C1 == m.C2 {
			t.Error("degenerate merge")
		}
	}
}
func TestAuditEncodingKnown(t *testing.T) {
	gbk, e := simplifiedchinese.GBK.NewEncoder().String("中文")
	if e != nil {
		t.Fatal(e)
	}
	gb, e := simplifiedchinese.GB18030.NewEncoder().String("中文𠀀")
	if e != nil {
		t.Fatal(e)
	}
	big, e := traditionalchinese.Big5.NewEncoder().String("繁體中文")
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct{ head, data, want string }{
		{"", "中文", "中文"}, {"\xef\xbb\xbf<meta charset=big5>", "中文", "中文"},
		{"<meta charset=gbk>", gbk, "中文"}, {"", gbk, "中文"},
		{"<meta charset=gb18030>", gb, "中文𠀀"}, {"", gb, "中文𠀀"},
		{"<meta charset='big5'>", big, "繁體中文"},
	} {
		_, wb, w := auditBuild(t, c.head+auditHTML(c.data))
		if got := auditLabels(t, wb); !slices.Equal(got, []string{c.want}) || len(w) != 0 {
			t.Errorf("header=%q got=%q warnings=%v", c.head, got, w)
		}
	}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		var buf bytes.Buffer
		if err := binary.Write(&buf, order, utf16.Encode([]rune("\ufeff"+auditHTML("甲")))); err != nil {
			t.Fatal(err)
		}
		_, wb, _ := auditBuild(t, buf.String())
		if !slices.Equal(auditLabels(t, wb), []string{"甲"}) {
			t.Error("UTF16 BOM")
		}
	}
}
func TestAuditEncodingUncertain(t *testing.T) {
	big, err := traditionalchinese.Big5.NewEncoder().String("繁體中文")
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	for _, c := range []struct{ kind, h, want string }{
		{"big5", auditHTML(big), "繁體中文"},
		{"late", strings.Repeat(" ", 4100) + "<meta charset=big5>" + auditHTML(big), "繁體中文"},
		{"comment", "<!-- charset=gbk --><meta charset=utf-8>" + auditHTML("中文"), "中文"},
		{"wrong", "<meta charset=utf-8>" + auditHTML(big), "繁體中文"},
	} {
		src := auditFile(t, d, c.kind+".htm", []byte(c.h))
		res, e := convertFile(src, "")
		if e != nil {
			t.Logf("%s rejected: %v", c.kind, e)
			continue
		}
		got := auditLabels(t, auditUnpack(t, auditRead(t, res.Output)))
		if !slices.Equal(got, []string{c.want}) && len(res.Warnings) == 0 {
			t.Errorf("%s: saved without warning, got %q", c.kind, got)
		}
	}
}

func auditImage(t *testing.T, kind string) []byte {
	t.Helper()
	// 黑白格子仅验证图像字节、锚点，不代表能扫码。
	im := image.NewGray(image.Rect(0, 0, 21, 21))
	for y := 0; y < 21; y++ {
		for x := 0; x < 21; x++ {
			if (x+y)%2 == 0 {
				im.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	var buf bytes.Buffer
	var err error
	switch kind {
	case "gif":
		err = gif.Encode(&buf, im, nil)
	case "jpeg":
		err = jpeg.Encode(&buf, im, nil)
	case "bmp":
		data := make([]byte, 58)
		copy(data, "BM")
		for offset, v := range map[int]uint32{2: 58, 10: 54, 14: 40, 18: 1, 22: 1, 34: 4} {
			auditLE.PutUint32(data[offset:], v)
		}
		data[26], data[28] = 1, 24
		return data
	default:
		err = png.Encode(&buf, im)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func auditInline(b []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)
}
func TestAuditImageRoundTrip(t *testing.T) {
	d := t.TempDir()
	pngData := auditImage(t, "png")
	jpg := auditImage(t, "jpeg")
	auditFile(t, d, "a b.png", pngData)
	absolute := auditFile(t, d, "b.jpg", jpg)
	h := auditHTML("<img src='" + auditInline(pngData) + "'></td><td><img src='a%20b.png?v=1#x'></td><td><img src='" + absolute + "'>")
	src := auditFile(t, d, "images.html", []byte(h))
	res, err := convertFile(src, "")
	if err != nil || res.Images != 3 || len(res.Warnings) > 0 {
		t.Fatalf("%v images=%d warnings=%v", err, res.Images, res.Warnings)
	}
	wb := auditUnpack(t, auditRead(t, res.Output))
	if bytes.Count(wb, pngData) != 1 || !bytes.Contains(wb, jpg) {
		t.Fatal("PNG/JPEG content or deduplication")
	}
	objects := 0
	for _, r := range auditRecords(t, wb) {
		if r.id == 0x5d {
			objects++
		}
	}
	if objects != 3 {
		t.Fatalf("OBJ count %d", objects)
	}
	for _, format := range []string{"gif", "bmp"} {
		ref, e := makeImageRef(auditImage(t, format), "")
		if e != nil || format == "gif" && ref.Kind != "png" || format == "bmp" && ref.Kind != "dib" {
			t.Errorf("%s %v", format, e)
		}
	}
}
func TestAuditImageFallback(t *testing.T) {
	for _, src := range []string{"https://example.invalid/img", "HTTP://example.invalid/img", "//example.invalid/img", "data:image/png;base64,!!!", "data:image/png,xyz", auditInline([]byte("<svg></svg>")), "missing.jpg"} {
		sl, wb, w := auditBuild(t, auditHTML("<img alt='备选' src='"+src+"'>"))
		if len(sl[0].images) != 0 || len(w) == 0 || !slices.Equal(auditLabels(t, wb), []string{"[备选]"}) {
			t.Fatalf("fallback failed for %s", src)
		}
	}
}
func TestAuditImageTruncated(t *testing.T) {
	data := auditImage(t, "png")[:33] // 只有 PNG 签名与完整 IHDR
	if _, err := png.Decode(bytes.NewReader(data)); err == nil {
		t.Fatal("sample must lack pixels")
	}
	sl, _, w := auditBuild(t, auditHTML("<img alt='格子' src='"+auditInline(data)+"'>"))
	if len(sl[0].images) > 0 && len(w) == 0 {
		t.Fatalf("header only: images=%d warnings=%v", len(sl[0].images), w)
	}
}
func TestAuditImageScaleAndStack(t *testing.T) {
	src := auditInline(auditImage(t, "png"))
	tag := "<img width='2100' height='2100' src='" + src + "'>"
	sl, _, w := auditBuild(t, "<table><tr><td>"+strings.Repeat(tag, 3)+"</td></tr><tr><td>下一行</td></tr></table>")
	s := sl[0]
	if len(s.images) != 3 {
		t.Fatal("image count")
	}
	if x, y := s.images[0].img.dispWPx, s.images[0].img.dispHPx; x != 190 || y != 190 {
		t.Fatalf("size %d %d", x, y)
	}
	a := s.anchorFor(s.images[2])
	if a[7] > 0 && len(w) == 0 {
		t.Fatalf("row height=%.1f; third anchor=%v crosses next row", s.rowHeights[0], a)
	}
}
func TestAuditShapeIDs(t *testing.T) {
	tag := "<tr><td><img src='" + auditInline(auditImage(t, "png")) + "'></td></tr>"
	sl, _, _ := auditBuild(t, "<table>"+strings.Repeat(tag, 1024)+"</table><table>"+tag+"</table>")
	ids := map[int]bool{}
	for _, s := range sl {
		if ids[s.drawing.baseShapeID] {
			t.Errorf("group ID %d already in use", s.drawing.baseShapeID)
		}
		ids[s.drawing.baseShapeID] = true
		for _, pi := range s.images {
			if ids[pi.shapeID] {
				t.Errorf("duplicate picture ID %d", pi.shapeID)
				return
			}
			ids[pi.shapeID] = true
		}
	}
}
func TestAuditDrawingCounts(t *testing.T) {
	// 直接验证写端字段宽度，用小数据隔离计数风险。
	img := &ImageRef{Data: auditImage(t, "png"), Kind: "png"}
	blips := make([]*blip, 4096)
	for i := range blips {
		blips[i] = &blip{img: img, index: i + 1, refs: 1}
	}
	dg := buildDrawingGroup(blips, nil)
	off := 16 + audit32(dg[12:])
	if audit16(dg[off+2:]) != 0xf001 {
		t.Fatal("BStore missing")
	}
	if count := audit16(dg[off:]) >> 4; count != len(blips) {
		t.Errorf("BStore entries=%d, encoded=%d", len(blips), count)
	}
	if id := audit16(buildOBJ(65536)[6:]); id == 0 {
		t.Error("OBJ 65536 encoded as zero")
	}
}
func TestAuditTabIDSize(t *testing.T) {
	sl := make([]*sheetLayout, 4113)
	for i := range sl {
		sl[i] = &sheetLayout{name: fmt.Sprintf("Sheet%d", i)}
	}
	globals := buildGlobals(sl, nil, nil, nil, 0, nil)
	auditRecords(t, globals)
}

func TestAuditBatchAndOutput(t *testing.T) {
	d := t.TempDir()
	inner := filepath.Join(d, "sub")
	if e := os.Mkdir(inner, 0700); e != nil {
		t.Fatal(e)
	}
	good := []byte(auditHTML("a"))
	a := auditFile(t, d, "a.htm", good)
	b := auditFile(t, d, "b.HTML", good)
	bad := auditFile(t, d, "c.html", []byte("<p>无表</p>"))
	auditFile(t, inner, "deep.html", good)
	auditFile(t, d, "ignore.txt", good)
	files, f := expandPaths([]string{d})
	if len(f) != 0 || !slices.Equal(files, []string{a, b, bad}) {
		t.Fatalf("folder expansion %v %v", files, f)
	}
	dest := filepath.Join(d, "new", "out")
	res, f := convertPaths([]string{a, bad, b}, dest)
	if len(res) != 2 || len(f) != 1 || res[1].Source != b || !strings.Contains(f[0], "c.html") || !strings.Contains(f[0], "没有找到表格") {
		t.Fatalf("batch %v %v", res, f)
	}
	if _, err := os.Stat(filepath.Join(dest, "b.xls")); err != nil {
		t.Fatal(err)
	}
	res, f = convertPaths([]string{a, b}, a)
	if len(res) != 0 || len(f) != 1 || !bytes.Equal(auditRead(t, a), good) {
		t.Fatal("file as output directory")
	}
}
func TestAuditSequentialNames(t *testing.T) {
	d := t.TempDir()
	data := []byte(auditHTML("A"))
	a := auditFile(t, d, "a.htm", data)
	b := auditFile(t, d, "a.HTML", data)
	prior := auditFile(t, d, "a.xls", []byte("existing"))
	res, f := convertPaths([]string{a, b}, "")
	if len(f) > 0 || len(res) != 2 || filepath.Base(res[0].Output) != "a-1.xls" || filepath.Base(res[1].Output) != "a-2.xls" || string(auditRead(t, prior)) != "existing" {
		t.Fatal("sequential overwrite")
	}
	// CLI 接受显式指定的任意扩展名；合成一份扩展名已为 .xls 的 HTML。
	same := auditFile(t, d, "same.xls", data)
	res, f = convertPaths([]string{same}, "")
	if len(f) > 0 || len(res) != 1 || filepath.Base(res[0].Output) != "same-1.xls" || !bytes.Equal(auditRead(t, same), data) {
		t.Fatal("same path input")
	}
}
func TestAuditDuplicateCLI(t *testing.T) {
	d := t.TempDir()
	a := auditFile(t, d, "a.htm", []byte(auditHTML("第一张")))
	res, f := convertPaths([]string{a, a}, "")
	if len(f) == 0 && len(res) != 1 {
		t.Fatalf("same input converted %d times", len(res))
	}
}
func TestAuditLateWarning(t *testing.T) {
	results := make([]ConvertResult, 21)
	for i := range results {
		results[i].Source = fmt.Sprintf("sample%d.html", i+1)
	}
	results[20].Warnings = []string{"末列已截断"}
	msg := resultMessage(results, []string{"bad.html：没有表格"})
	if !strings.Contains(msg, "末列已截断") || !strings.Contains(msg, "bad.html") {
		t.Fatalf("warning visible=%t; failures visible=%t; all done=%t", strings.Contains(msg, "末列已截断"), strings.Contains(msg, "bad.html"), strings.Contains(msg, "全部转换完成"))
	}
}
func TestAuditRowSummary(t *testing.T) {
	d := t.TempDir()
	src := auditFile(t, d, "count.htm", []byte("<table><tr><th>头</th></tr>"+strings.Repeat("<tr><td>A</td></tr>", 65536)+"</table>"))
	res, err := convertFile(src, "")
	if err != nil {
		t.Fatal(err)
	}
	msg := resultMessage([]ConvertResult{res}, nil)
	if res.Rows != 65537 && !strings.Contains(msg, "重复表头") {
		t.Fatalf("source rows=65537, displayed=%d without repeated-header note", res.Rows)
	}
}
func TestAuditSelectionConsistency(t *testing.T) {
	_, wb, _ := auditBuild(t, auditHTML("A")+auditHTML("B"))
	declared, selected := 0, 0
	for _, r := range auditRecords(t, wb) {
		switch r.id {
		case 0x3d:
			declared = audit16(r.data[14:])
		case 0x23e:
			if audit16(r.data)&0x200 != 0 {
				selected++
			}
		}
	}
	if declared != selected {
		t.Fatalf("WINDOW1 ctabSel=%d, WINDOW2 fSelected count=%d", declared, selected)
	}
}

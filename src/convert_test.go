package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestParseBasicTable(t *testing.T) {
	html := `<html><head><title>导出</title></head><body><h1>导出</h1>
	<table><tr><th>名称</th><th>值</th></tr>
	<tr><td>甲 &amp; 乙</td><td>00123</td></tr></table></body></html>`
	tables, _, err := parseHTMLTables([]byte(html), ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || tables[0].Name != "导出" {
		t.Fatalf("表名不对: %+v", tables)
	}
	if tables[0].HeaderRows != 1 || tables[0].RowCount != 2 || tables[0].ColCount != 2 {
		t.Fatalf("尺寸不对: %+v", tables[0])
	}
	found := false
	for _, pc := range tables[0].Cells {
		if pc.Cell.Text == "00123" {
			found = true
		}
	}
	if !found {
		t.Fatal("前导零单元格丢了")
	}
}

func TestParseMergeAndImage(t *testing.T) {
	// 1x1 PNG
	pngB64 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8Xw8AAwMCAO+ip1sAAAAASUVORK5CYII="
	if _, err := base64.StdEncoding.DecodeString(pngB64); err != nil {
		t.Fatal(err)
	}
	html := `<table><tr><th colspan="2">头</th></tr>
	<tr><td rowspan="2">跨行</td><td><img src="data:image/png;base64,` + pngB64 + `"></td></tr>
	<tr><td>下</td></tr></table>`
	tables, warnings, err := parseHTMLTables([]byte(html), ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("不该有警告: %v", warnings)
	}
	tb := tables[0]
	if len(tb.Merges) != 2 {
		t.Fatalf("合并数不对: %v", tb.Merges)
	}
	imgs := 0
	for _, pc := range tb.Cells {
		imgs += len(pc.Cell.Images)
	}
	if imgs != 1 {
		t.Fatalf("图片数不对: %d", imgs)
	}
}

func TestNoTable(t *testing.T) {
	if _, _, err := parseHTMLTables([]byte(`<p>hi</p>`), "."); err == nil {
		t.Fatal("没表格应该报错")
	}
}

func TestGBKDecode(t *testing.T) {
	// "中文" 的 GBK 编码
	data := []byte("<html><head><meta charset=gbk></head><body><table><tr><td>\xd6\xd0\xce\xc4</td></tr></table></body></html>")
	tables, _, err := parseHTMLTables(data, ".")
	if err != nil {
		t.Fatal(err)
	}
	if tables[0].Cells[0].Cell.Text != "中文" {
		t.Fatalf("GBK 解码不对: %q", tables[0].Cells[0].Cell.Text)
	}
}

func TestBuildWorkbookAndCFB(t *testing.T) {
	html := `<table><tr><th>A</th></tr><tr><td>` + strings.Repeat("长", 9000) + `</td></tr></table>`
	tables, warnings, err := parseHTMLTables([]byte(html), ".")
	if err != nil {
		t.Fatal(err)
	}
	sheets := prepareSheets(tables, &warnings)
	workbook := buildWorkbook(sheets, &warnings)
	if len(workbook) < 1000 {
		t.Fatalf("Workbook 太小: %d", len(workbook))
	}
	xls := writeCFB(workbook)
	if !bytes.HasPrefix(xls, []byte{0xD0, 0xCF, 0x11, 0xE0}) {
		t.Fatal("CFB 签名不对")
	}
	if len(xls)%512 != 0 {
		t.Fatalf("CFB 长度不是 512 倍数: %d", len(xls))
	}
	// 小流走 mini 流
	small := writeCFB([]byte("hello"))
	if len(small)%512 != 0 || !bytes.HasPrefix(small, []byte{0xD0, 0xCF, 0x11, 0xE0}) {
		t.Fatal("小流 CFB 不对")
	}
}

func TestSheetNameSanitize(t *testing.T) {
	if got := sanitizeSheetName("a/b:c*d?e[f]g\\h", "表格1"); strings.ContainsAny(got, "/:*?[]\\") {
		t.Fatalf("非法字符没清掉: %q", got)
	}
	long := strings.Repeat("长", 40)
	if got := sanitizeSheetName(long, "表格1"); len([]rune(got)) > 31 {
		t.Fatalf("表名太长: %q", got)
	}
}

func TestOutputDir(t *testing.T) {
	dir := t.TempDir()
	src := dir + "/a.html"
	if err := writeTestFile(src, `<table><tr><td>x</td></tr></table>`); err != nil {
		t.Fatal(err)
	}
	// 默认：与 html 同目录
	results, failures := convertPaths([]string{src}, "")
	if len(failures) != 0 || len(results) != 1 {
		t.Fatalf("默认输出失败: %v %v", results, failures)
	}
	if results[0].Output != dir+"/a.xls" {
		t.Fatalf("默认输出路径不对: %s", results[0].Output)
	}
	// 指定输出目录（不存在则创建），同名自动加 -1
	outDir := dir + "/out/deep"
	results, failures = convertPaths([]string{src}, outDir)
	if len(failures) != 0 || results[0].Output != outDir+"/a.xls" {
		t.Fatalf("指定输出失败: %v %v", results, failures)
	}
	results, _ = convertPaths([]string{src}, outDir)
	if results[0].Output != outDir+"/a-1.xls" {
		t.Fatalf("同名去重不对: %s", results[0].Output)
	}
}

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0644)
}

// v1.3 H01：脚本含 a < b 时后续表格不丢，顺序正确，无伪警告
func TestScriptLessThanKeepsTables(t *testing.T) {
	h := "<script>if (a < b) foo()</script><table><tr><td>一</td></tr></table>" +
		"<STYLE>.x > .y { color: red }</STYLE><table><tr><td>二</td></tr></table>"
	tables, warnings, err := parseHTMLTables([]byte(h), ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("不该有警告: %v", warnings)
	}
	if len(tables) != 2 || tables[0].Cells[0].Cell.Text != "一" || tables[1].Cells[0].Cell.Text != "二" {
		t.Fatalf("两张表顺序不对: %+v", tables)
	}
}

// v1.3 H02：隐藏内容跳过并告知，非空值只剩 A
func TestHiddenContentSkipped(t *testing.T) {
	h := "<table><colgroup><col><col style='display:none'></colgroup>" +
		"<tr><td>A</td><td>B</td></tr><tr hidden><td>C</td></tr>" +
		"<tr style='visibility:hidden'><td>D</td></tr><tr><td hidden>E</td></tr></table>"
	tables, warnings, err := parseHTMLTables([]byte(h), ".")
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, pc := range tables[0].Cells {
		if pc.Cell.Text != "" {
			texts = append(texts, pc.Cell.Text)
		}
	}
	if len(texts) != 1 || texts[0] != "A" {
		t.Fatalf("非空值应只剩 A，实际 %q", texts)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "隐藏") {
			found = true
		}
		if strings.ContainsAny(w, "BCDE") {
			t.Fatalf("警告不该回显隐藏内容: %q", w)
		}
	}
	if !found {
		t.Fatalf("应有隐藏跳过提醒: %v", warnings)
	}
	// 隐藏区图片不读取：不存在的本地图在隐藏格里不应产生图片警告
	h2 := "<table><tr><td>甲</td><td hidden><img src='不存在.png'></td></tr></table>"
	_, warnings, err = parseHTMLTables([]byte(h2), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range warnings {
		if strings.Contains(w, "图片") {
			t.Fatalf("隐藏区图片不该被读取: %v", warnings)
		}
	}
	// 合并跨隐藏列：明确拒绝
	h3 := "<table><colgroup><col><col hidden></colgroup><tr><td colspan='2'>跨</td></tr></table>"
	if _, _, err := parseHTMLTables([]byte(h3), "."); err == nil {
		t.Fatal("合并跨隐藏列应该拒绝转换")
	}
}

// v1.3 H03：编码不确定标需检查，声明冲突明确失败，正常 UTF-8 零提示
func TestEncodingUncertainNotice(t *testing.T) {
	dir := t.TempDir()
	// 正常 UTF-8：无警告
	src := dir + "/ok.html"
	if err := writeTestFile(src, "<meta charset=utf-8><table><tr><td>中文</td></tr></table>"); err != nil {
		t.Fatal(err)
	}
	res, err := convertFile(src, "")
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("正常 UTF-8 不该有警告: %v %v", err, res.Warnings)
	}
	// 注释里的假 meta 不算，真实 meta 生效
	src2 := dir + "/comment.html"
	if err := writeTestFile(src2, "<!-- charset=gbk --><meta charset=utf-8><table><tr><td>中文</td></tr></table>"); err != nil {
		t.Fatal(err)
	}
	tables, _, err := parseHTMLTables([]byte("<!-- charset=gbk --><meta charset=utf-8><table><tr><td>中文</td></tr></table>"), ".")
	if err != nil || tables[0].Cells[0].Cell.Text != "中文" {
		t.Fatalf("注释假 meta 干扰: %v %+v", err, tables)
	}
	res, err = convertFile(src2, "")
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("注释样本不该有警告: %v %v", err, res.Warnings)
	}
	// 无声明旧编码：生成但标需检查请核对中文
	src3 := dir + "/gbk.html"
	data := []byte("<table><tr><td>\xd6\xd0\xce\xc4</td></tr></table>")
	if err := os.WriteFile(src3, data, 0644); err != nil {
		t.Fatal(err)
	}
	res, err = convertFile(src3, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.NeedsCheck() || !strings.Contains(strings.Join(res.Warnings, " "), "核对中文") {
		t.Fatalf("无声明旧编码应标需检查: %v", res.Warnings)
	}
	// 声明与字节冲突：明确失败
	src4 := dir + "/wrong.html"
	bad := append([]byte("<meta charset=utf-8><table><tr><td>"), 0xC1, 0x63, 0xC5, 0xE9)
	bad = append(bad, []byte("</td></tr></table>")...)
	if err := os.WriteFile(src4, bad, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := convertFile(src4, ""); err == nil {
		t.Fatal("声明 UTF-8 但字节无效应该明确失败")
	}
}

// v1.3 H06/M04：汇总互斥计数，第 21 个警告不消失，裁剪归需检查
func TestResultMessageCounts(t *testing.T) {
	results := make([]ConvertResult, 21)
	for i := range results {
		results[i].Source = "s.html"
	}
	results[20].Warnings = []string{"末列已截断"}
	msg := resultMessage(results, []string{"bad.html：没有表格"})
	if !strings.Contains(msg, "已完成 20 个，需检查 1 个，失败 1 个") {
		t.Fatalf("互斥计数不对: %s", msg)
	}
	if !strings.Contains(msg, "末列已截断") || strings.Contains(msg, "全部转换完成") {
		t.Fatalf("警告应可见且不说全部完成: %s", msg)
	}
}

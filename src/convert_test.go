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

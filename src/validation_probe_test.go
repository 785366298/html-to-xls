package main

// v1.3 验收。红色断言表示未达到验收期望。合成样本和临时文件都在 scratch。
import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// 读实际保存的 Workbook，分别核对表名、SST 引用、单元格坐标和图片对象。
type validationBook struct {
	ConvertResult
	wb            []byte
	names, labels []string
	coords        [][2]int
	objects       int
}

func validateRead(t *testing.T, r ConvertResult) validationBook {
	t.Helper()
	b := validationBook{ConvertResult: r, wb: auditUnpack(t, auditRead(t, r.Output))}
	b.labels = auditLabels(t, b.wb)
	for _, rec := range auditRecords(t, b.wb) {
		d := rec.data
		switch rec.id {
		case 0x85:
			name := string(d[8:])
			if d[7]&1 != 0 {
				var units []uint16
				for k := 8; k < len(d); k += 2 {
					units = append(units, auditLE.Uint16(d[k:]))
				}
				name = string(utf16.Decode(units))
			}
			b.names = append(b.names, name)
		case 0xfd:
			b.coords = append(b.coords, [2]int{audit16(d), audit16(d[2:])})
		case 0x5d:
			b.objects++
		}
	}
	if len(b.names) != r.Sheets || b.objects != r.Images {
		t.Fatalf("disk vs result: sheets %d/%d, images %d/%d", len(b.names), r.Sheets, b.objects, r.Images)
	}
	return b
}
func validateConvert(t *testing.T, dir, h string) validationBook {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	src := auditFile(t, dir, "sample.htm", []byte(h))
	r, err := convertFile(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != src || r.Output != filepath.Join(dir, "sample.xls") {
		t.Fatalf("paths %+v", r)
	}
	return validateRead(t, r)
}
func (b validationBook) check(t *testing.T, sheets int, note string, want ...string) {
	t.Helper()
	w := strings.Join(b.Warnings, " ")
	if b.Sheets != sheets || !slices.Equal(b.labels, want) || b.NeedsCheck() != (note != "") || !strings.Contains(w, note) {
		t.Errorf("names=%q labels=%q warnings=%q; want %d sheets, %q, notice %q", b.names, b.labels, b.Warnings, sheets, want, note)
	}
}
func validateReject(t *testing.T, h, reason string) {
	t.Helper()
	d := t.TempDir()
	r, e := convertFile(auditFile(t, d, "no.htm", []byte(h)), "")
	files, err := os.ReadDir(d)
	if e == nil || !strings.Contains(e.Error(), reason) || r.Output != "" || err != nil || len(files) != 1 {
		t.Errorf("expected rejection %q without output, got %+v err=%v files=%v", reason, r, e, files)
	} else {
		t.Log(e)
	}
}

func TestValidateScript(t *testing.T) {
	a, b := auditHTML("一"), auditHTML("二")
	for _, c := range []struct {
		name, h string
		values  []string
	}{
		{"original", "<script>if (a < b) foo()</script>" + a + "<script></script>" + b, []string{"一", "二"}},
		{"upperStyle", `<SCRIPT defer>if(i<n)print()</sCrIpT >` + a + `<STYLE>.n:before{content:"<10"} /* <td> */</STYLE>` + b, []string{"一", "二"}},
		{"escaped", `<script>let src="<\/script></scriptx><table><tr><td>样板</td></tr></table>"</SCRIPT>` + a, []string{"一"}},
		// 原始 HTML 的字面结束标记会关掉脚本，不能指望 JS 引号保护它。这里只要求后面的真表还在。
		{"literal", `<script>const end="</script>";</script>` + a, []string{"一"}},
		{"mixed", a + `<script src="offline.js"></script><script>if(n<1){}</script>` + b + `<STYLE>@media (width < 640px) {}</style>` + auditHTML("三"), []string{"一", "二", "三"}},
		{"inside", auditHTML(`前<script>if (a<b) format("<td>")</script>后<style>.n:after{content:"<"}</style>`) + b, []string{"前后", "二"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := validateConvert(t, "", c.h)
			got.check(t, len(c.values), "", c.values...)
			var bySheet []string
			pos := 0
			for _, r := range auditRecords(t, got.wb) {
				if r.id == 0x809 && audit16(r.data[2:]) == 0x10 {
					bySheet = append(bySheet, "")
				}
				if r.id == 0xfd {
					bySheet[len(bySheet)-1] += got.labels[pos]
					pos++
				}
			}
			if !slices.Equal(bySheet, c.values) {
				t.Errorf("sheet assignment %q", bySheet)
			}
		})
	}
}

func TestValidateHiddenGrid(t *testing.T) {
	for _, c := range []struct {
		name, h string
		want    []string
		coords  [][2]int
	}{
		{"original", `<table><colgroup><col><col style='display:none'></colgroup><tr><td>A</td><td>B</td></tr><tr hidden><td>C</td></tr><tr style='display:none'><td>D</td></tr><tr><td hidden>E</td></tr></table>`, []string{"A"}, [][2]int{{0, 0}}},
		{"sections", `<table><thead HIDDEN><tr><th>内部</th></tr></thead><tbody hidden><tr><td>内部</td></tr></tbody><tbody><tr><td>公开</td></tr></tbody><tfoot style="DISPLAY: NONE"><tr><td>内部</td></tr></tfoot></table>`, []string{"公开"}, [][2]int{{2, 0}}},
		{"groupSpan", `<table><colgroup span="1"></colgroup><colgroup hidden span="2"></colgroup><col><tr><td>A</td><td colspan="2">内部</td><td>D</td></tr><tr><td>a</td><td>b</td><td>c</td><td>d</td></tr></table>`, []string{"A", "D", "a", "d"}, [][2]int{{0, 0}, {0, 3}, {1, 0}, {1, 3}}},
		{"groupChildren", `<table><colgroup hidden><col><col></colgroup><colgroup><col></colgroup><tr><td>内部</td><td>内部</td><td>可见</td></tr></table>`, []string{"可见"}, [][2]int{{0, 2}}},
		{"rowspan", `<table><col><col hidden><col><tr><td rowspan="2">A</td><td>内部</td><td>C</td></tr><tr><td>内部</td><td>D</td></tr></table>`, []string{"A", "C", "D"}, [][2]int{{0, 0}, {0, 2}, {1, 2}}},
		{"inline", auditHTML(`A<span style="DISPLAY: NONE !IMPORTANT">内部</span><a hidden href="https://example.invalid/hidden">内部</a></td><td style="display :none">内部</td><td>C`), []string{"A", "C"}, [][2]int{{0, 0}, {0, 2}}},
		{"ancestor", `<div hidden><div>段</div>` + auditHTML("内部") + `</div>` + auditHTML("保留"), []string{"保留"}, [][2]int{{0, 0}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := validateConvert(t, "", c.h)
			b.check(t, 1, "隐藏", c.want...)
			if !slices.Equal(b.coords, c.coords) || len(b.Warnings) != 1 || strings.Contains(strings.Join(b.Warnings, ""), "内部") {
				t.Errorf("coords=%v warnings=%q", b.coords, b.Warnings)
			}
			if strings.ContainsAny(strings.Join(b.Warnings, ""), "BCDE") || !strings.Contains(resultMessage([]ConvertResult{b.ConvertResult}, nil), "已完成 0 个，需检查 1 个，失败 0 个") {
				t.Error("warning or classification")
			}
			for _, rec := range auditRecords(t, b.wb) {
				if rec.id == 0xfc && audit32(rec.data[4:]) != len(c.want) {
					t.Error("extra SST values")
				}
			}
		})
	}
}

func TestValidateHiddenImages(t *testing.T) {
	d := t.TempDir()
	hide := auditImage(t, "jpeg")
	keep := auditImage(t, "png")
	auditFile(t, d, "masked-local.jpg", hide)
	auditFile(t, d, "visible-local.png", keep)
	im := `<img alt="内部" src="masked-local.jpg"><img src="missing-hidden.png"><img src="` + auditInline(hide) + `">`
	h := `<table><col><col hidden><tr><td>可见<img src="visible-local.png"></td><td>` + im + auditHTML(im) + `</td></tr><tr hidden><td>` + im + `</td></tr><tr><td><span hidden>` + im + `</span></td><td hidden>` + im + `</td></tr></table>`
	b := validateConvert(t, d, h)
	b.check(t, 1, "隐藏", "可见")
	if b.Images != 1 || bytes.Contains(b.wb, hide) || !bytes.Contains(b.wb, keep) || len(b.Warnings) != 1 {
		t.Errorf("hidden picture leaked or opened: %d %q", b.Images, b.Warnings)
	}
}

func TestValidateHiddenMerge(t *testing.T) {
	validateReject(t, `<table><colgroup hidden span="2"></colgroup><col><tr><th colspan="3">总览</th></tr></table>`, "隐藏列")
	validateReject(t, `<table><tr><td rowspan="2">跨</td><td>甲</td></tr><tr hidden><td>乙</td></tr></table>`, "隐藏行")
	b := validateConvert(t, "", `<table><col><col hidden><tr><td hidden colspan="2">内部</td><td>保留</td></tr></table>`)
	b.check(t, 1, "隐藏", "保留")
}
func TestValidateVisibilityExtra(t *testing.T) {
	// 超出承诺，只记录实现扩展及其边界。
	for _, style := range []string{"visibility:hidden", "visibility: collapse"} {
		b := validateConvert(t, "", auditHTML(`A</td><td style="`+style+`">B`))
		t.Logf("%s -> %q %q", style, b.labels, b.Warnings)
	}
}

func TestValidateHiddenHeadings(t *testing.T) {
	t.Run("self", func(t *testing.T) {
		d := t.TempDir()
		auditFile(t, d, "heading-hidden.jpg", auditImage(t, "jpeg"))
		b := validateConvert(t, d, auditHTML(`公开<h3 hidden>内部<img src="heading-hidden.jpg"></h3>`))
		b.check(t, 1, "隐藏", "公开")
		if b.Images != 0 {
			t.Error("hidden heading image in XLS")
		}
	})
	for _, c := range []struct{ name, start string }{
		{"cell", `<table><tr><td hidden>`},
		{"col", `<table><col hidden><col><tr><td>`},
		{"row", `<table><tr hidden><td>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := validateConvert(t, "", c.start+`<h3>内部示例</h3></td><td>B</td></tr><tr><td></td><td>保留</td></tr></table>`+auditHTML("下一表"))
			if strings.Contains(strings.Join(b.names, ""), "内部") || strings.Contains(strings.Join(b.labels, ""), "内部") || !b.NeedsCheck() {
				t.Errorf("names=%q labels=%q warnings=%q", b.names, b.labels, b.Warnings)
			}
		})
	}
}

func TestValidateDisplaySyntax(t *testing.T) {
	for _, style := range []string{"display: none ! important", "display:none /*打印隐藏*/", "/*内部列*/ display: none"} {
		t.Run(style, func(t *testing.T) {
			b := validateConvert(t, "", auditHTML(`公开</td><td style="`+style+`">内部`))
			b.check(t, 1, "隐藏", "公开")
		})
	}
}
func TestValidateVisibleOverrides(t *testing.T) {
	for _, style := range []string{"display:none;display:table-cell", "display:table-cell !important;display:none"} {
		b := validateConvert(t, "", auditHTML(`公开</td><td style="`+style+`">保留`))
		b.check(t, 1, "", "公开", "保留")
	}
}
func TestValidateImplicitGroups(t *testing.T) {
	// HTML 允许省略这些行组的结束标签，下一组不得继承 hidden。
	for _, group := range []string{"thead", "tbody"} {
		h := "<table><" + group + ` hidden><tr><th>内部</th></tr><tbody><tr><td>可见正文</td></tr></tbody></table>`
		b := validateConvert(t, "", h)
		b.check(t, 1, "隐藏", "可见正文")
	}
}
func TestValidateFullyMaskedMerge(t *testing.T) {
	// 合并本身完全在已屏蔽范围，没有任何要映射到可见区域的内容。
	t.Run("wholeColumn", func(t *testing.T) {
		b := validateConvert(t, "", `<table><col hidden><col><tr><td rowspan="2">内部</td><td>保留</td></tr><tr hidden><td>内部</td></tr></table>`)
		b.check(t, 1, "隐藏", "保留")
	})
	t.Run("nested", func(t *testing.T) {
		b := validateConvert(t, "", `<table><col><col hidden><tr><td>保留</td><td><table><col><col hidden><tr><td colspan="2">内部</td></tr></table></td></tr></table>`)
		b.check(t, 1, "隐藏", "保留")
	})
}

func TestValidateEncodings(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String("单据编号")
	if err != nil {
		t.Fatal(err)
	}
	big5, err := traditionalchinese.Big5.NewEncoder().String("繁體中文")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, head, raw, want, note string }{
		{"httpEquiv", `<META HTTP-EQUIV="Content-Type" content='text/html; CHARSET = "GBK"'>`, gbk, "单据编号", ""},
		{"direct", `<meta CHARSET = '  GbK  '>`, gbk, "单据编号", ""},
		{"quoted", `<meta content="text/html; charset = ' UTF-8 '" http-equiv="content-type">`, "单据编号", "单据编号", ""},
		{"utf8", "", "单据编号", "单据编号", ""},
		{"bomVsGbk", "\xef\xbb\xbf<meta charset=gbk>", "单据编号", "单据编号", ""},
		{"scriptAndComment", `<!-- charset=gbk --><script>let s="<meta charset=gbk>"</script><meta charset=utf-8>`, "中文", "中文", ""},
		{"inferredGBK", "", gbk, "单据编号", "核对中文"},
		{"lateBig5", strings.Repeat(" ", 4100) + "<meta charset=big5>", big5, "繁體中文", "核对中文"},
		{"unknown", "<meta charset=unknown>", "清单", "清单", "核对中文"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := c.head + auditHTML(c.raw)
			b := validateConvert(t, "", h)
			b.check(t, 1, c.note, c.want)
			if c.note != "" {
				t.Logf("labels=%q warnings=%q", b.labels, b.Warnings)
			}
			if c.name == "inferredGBK" {
				_, w, e := parseHTMLTables([]byte(h), t.TempDir())
				if e != nil || len(w) != 0 {
					t.Error("inference should be file-level only")
				}
			}
		})
	}
	b := validateConvert(t, "", auditHTML(big5))
	t.Logf("no-meta Big5 labels=%q warnings=%q", b.labels, b.Warnings)
	if !strings.Contains(strings.Join(b.Warnings, ""), "核对中文") {
		t.Error("no encoding warning")
	}
	validateReject(t, "<meta charset=utf-8>"+auditHTML(big5), "UTF-8")
	validateReject(t, "\xef\xbb\xbf<meta charset=gbk>"+auditHTML(gbk), "UTF-8")
}
func TestValidateWrongLegacyDeclaration(t *testing.T) {
	for _, s := range []string{"数据", "中文", "编号", "订单明细", "中"} {
		t.Run(s, func(t *testing.T) {
			d := t.TempDir()
			r, err := convertFile(auditFile(t, d, "conflict.html", []byte("<meta charset=gbk>"+auditHTML(s))), "")
			if err != nil {
				if !strings.Contains(err.Error(), "编码") {
					t.Fatal(err)
				}
				t.Log(err)
				return
			}
			b := validateRead(t, r)
			if !slices.Equal(b.labels, []string{s}) && !strings.Contains(strings.Join(r.Warnings, ""), "核对中文") {
				t.Errorf("UTF-8 %q stored as %q warnings=%q", s, b.labels, b.Warnings)
			}
		})
	}
}
func TestValidateNonEncodingMeta(t *testing.T) {
	for _, content := range []string{"导出参数 charset=gbk", "text/html; charset=gbk"} {
		// 普通描述和生成器信息不是 Content-Type。
		b := validateConvert(t, "", `<meta name="description" content="`+content+`"><meta charset="utf-8">`+auditHTML("数据"))
		b.check(t, 1, "", "数据")
	}
}

func TestValidateClippedState(t *testing.T) {
	for _, c := range []struct {
		name, h string
		n, w    int
	}{
		{"mergeAtEdge", `<table><tr>` + strings.Repeat("<td>X</td>", 255) + `<td colspan="2">末</td></tr></table>`, 256, 1},
		{"twoLimits", auditHTML(strings.Repeat("长", 32780)) + `<table><tr>` + strings.Repeat("<td>X</td>", 259) + "</tr></table>", 257, 2},
		{"exact", auditHTML(strings.Repeat("长", 32767)) + "<table><tr>" + strings.Repeat("<td>X</td>", 256) + "</tr></table>", 257, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := validateConvert(t, "", c.h)
			msg := resultMessage([]ConvertResult{b.ConvertResult}, nil)
			want := "已完成 0 个，需检查 1 个，失败 0 个"
			if c.w == 0 {
				want = "已完成 1 个，需检查 0 个，失败 0 个"
			}
			if !strings.HasPrefix(msg, want) || len(b.labels) != c.n || len(b.Warnings) != c.w || strings.Count(msg, "已截断") != c.w {
				t.Error(msg)
			}
			if c.name != "mergeAtEdge" && len([]rune(b.labels[0])) != 32767 {
				t.Error("length")
			}
		})
	}
}
func TestValidateAllWarnings(t *testing.T) {
	for _, clean := range []int{0, 23} {
		var rs []ConvertResult
		for i := 0; i < clean; i++ {
			rs = append(rs, ConvertResult{Source: fmt.Sprintf("clean%02d.htm", i)})
		}
		for i := 1; i <= 24; i++ {
			rs = append(rs, ConvertResult{Source: fmt.Sprintf("check%02d.htm", i), Output: fmt.Sprintf("check%02d-1.xls", i), Warnings: []string{fmt.Sprintf("警告%02d", i), fmt.Sprintf("另因%02d", i)}})
		}
		msg := resultMessage(rs, []string{"badA", "badB"})
		if !strings.HasPrefix(msg, fmt.Sprintf("已完成 %d 个，需检查 24 个，失败 2 个", clean)) || strings.Contains(msg, "全部转换完成") || !strings.Contains(msg, "badA") || !strings.Contains(msg, "badB") || strings.Count(msg, "clean") != min(clean, 20) {
			t.Fatal("incorrect totals or cap")
		}
		for _, r := range rs[clean:] {
			for _, s := range []string{r.Output, r.Warnings[0], r.Warnings[1]} {
				if strings.Count(msg, s) != 1 {
					t.Errorf("lost/duplicate %s", s)
				}
			}
		}
	}
}
func TestValidateSameNames(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	a := auditFile(t, d1, "清单.htm", []byte(auditHTML("一")))
	b := auditFile(t, d2, "清单.htm", []byte(auditHTML("二<span hidden>内部</span>")))
	old := auditFile(t, d1, "清单.xls", []byte("existing"))
	for _, dest := range []string{"", t.TempDir()} {
		rs, f := convertPaths([]string{a, b}, dest)
		if len(rs) != 2 || len(f) != 0 || string(auditRead(t, old)) != "existing" {
			t.Fatal(rs, f)
		}
		targets := []string{filepath.Join(d1, "清单-1.xls"), filepath.Join(d2, "清单.xls")}
		if dest != "" {
			targets = []string{filepath.Join(dest, "清单.xls"), filepath.Join(dest, "清单-1.xls")}
		}
		for i, r := range rs {
			if r.Output != targets[i] || r.Source != []string{a, b}[i] || !strings.Contains(resultMessage(rs, nil), r.Output) {
				t.Error("source/output mismatch", r)
			}
			validateRead(t, r).check(t, 1, []string{"", "隐藏"}[i], []string{"一", "二"}[i])
		}
	}
}
func TestValidateFallbackOrder(t *testing.T) {
	single := validateConvert(t, "", auditHTML(`属于<img src="absent.png" alt="甲组">的清单`))
	single.check(t, 1, "图片", "属于[甲组]的清单")
	for _, src := range []string{"missing.png", "data:image/png;base64,!!!"} {
		b := validateConvert(t, "", auditHTML(`原码<img src="`+src+`" alt="A">，新码<img src="`+src+`" alt="B">，结束`))
		b.check(t, 1, "图片", "原码[A]，新码[B]，结束")
	}
}

// 两份输入与两张参考图由 scratch/make_samples.py 离线生成。
func TestValidateDailyExport(t *testing.T) {
	for _, enc := range []string{"utf-8", "gbk"} {
		t.Run(enc, func(t *testing.T) {
			h := auditRead(t, "../scratch/export-"+enc+".html")
			b := validateConvert(t, "", string(h))
			want := []string{"离线出库单"}
			coords := [][2]int{{0, 0}}
			appendRow := func(row int, values ...string) {
				for c, v := range values {
					want = append(want, v)
					coords = append(coords, [2]int{row, c})
				}
			}
			appendRow(1, strings.Fields("单号 区域 批次 UUID 日期 商品 型号 数量 单位 仓区 备注 二维码")...)
			appendRow(2, "00001", "东区", "12345678901234567891", "00000000-0000-4000-8000-000000000001", "2026-01-02", "样品", "A01", "1", "件", "甲", "正常")
			appendRow(3, "00002", "西区", "12345678901234567892", "00000000-0000-4000-8000-000000000002", "2026-01-02", "样品", "A02", "2", "件", "甲", "正常")
			b.check(t, 1, "", want...)
			if b.Rows != 4 || b.Images != 2 || !slices.Equal(coords, b.coords) {
				t.Fatalf("rows=%d images=%d coordinates=%v", b.Rows, b.Images, b.coords)
			}
			merged, frozen, images := false, false, 0
			for _, r := range auditRecords(t, b.wb) {
				switch r.id {
				case 0xe5:
					merged = bytes.Equal(r.data, []byte{1, 0, 0, 0, 0, 0, 0, 0, 11, 0})
				case 0x41:
					frozen = audit16(r.data[2:]) == 2
				case 0xec:
					// 此样本每个 MSODRAWING 分片有一个 OPT 图片库编号和一个 ClientAnchor。
					j := bytes.Index(r.data, []byte{0, 0, 0x10, 0xf0, 18, 0, 0, 0})
					k := bytes.Index(r.data, []byte{4, 0x41})
					if j < 0 || k < 0 || audit32(r.data[k+2:]) != images+1 || audit16(r.data[j+10:]) != 11 || audit16(r.data[j+14:]) != images+2 {
						t.Errorf("picture %d: blip/anchor mismatch", images+1)
					}
					images++
				}
			}
			one := auditRead(t, "../scratch/qr1.png")
			two := auditRead(t, "../scratch/qr2.png")
			if !merged || !frozen || images != 2 || bytes.Count(b.wb, one) != 1 || bytes.Count(b.wb, two) != 1 || bytes.Index(b.wb, one) >= bytes.Index(b.wb, two) {
				t.Errorf("merge=%t pane=%t images=%d or bytes/order mismatch", merged, frozen, images)
			}
		})
	}
}
func TestValidateMixedBatch(t *testing.T) {
	d := t.TempDir()
	write := func(name string, h []byte) string { return auditFile(t, d, name, h) }
	a := write("清单.html", auditRead(t, "../scratch/export-utf-8.html"))
	b := write("无表.htm", []byte("<p>无表</p>"))
	c := write("明细.htm", []byte(auditHTML("A<span hidden>B</span>")))
	e := write("存档.HTM", auditRead(t, "../scratch/export-gbk.html"))
	rs, f := convertPaths([]string{a, b, c, e}, "")
	msg := resultMessage(rs, f)
	if len(rs) != 3 || len(f) != 1 || !strings.Contains(f[0], "无表.htm") || !strings.HasPrefix(msg, "已完成 2 个，需检查 1 个，失败 1 个") || strings.Contains(msg, "全部转换完成") {
		t.Fatal(msg)
	}
	for i, r := range rs {
		bk := validateRead(t, r)
		if r.Source != []string{a, c, e}[i] || r.NeedsCheck() != (i == 1) || filepath.Dir(r.Output) != d {
			t.Fatal(msg)
		}
		if i == 1 {
			bk.check(t, 1, "隐藏", "A")
		} else if r.Images != 2 || len(bk.labels) != 35 {
			t.Fatal("partial result")
		}
	}
	if _, err := os.Stat(filepath.Join(d, "无表.xls")); !os.IsNotExist(err) {
		t.Fatal("unexpected failed output")
	}
}

// Windows 文件受构建标签限制。用 AST 原样提取状态方法和指定消息分支，在
// 临时程序中运行。文件转换仍调用真实实现。Win32 API 只记录调用或返回设定值。
// 不模拟实际消息泵、控件绘制、键盘、DPI 或 Shell 行为。
func TestValidateGUI(t *testing.T) {
	src := auditRead(t, "gui_windows.go")
	fs := token.NewFileSet()
	f, err := goparser.ParseFile(fs, "gui_windows.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	code.WriteString(validationShims)
	copyNode := func(n ast.Node) {
		code.Write(src[fs.Position(n.Pos()).Offset:fs.Position(n.End()).Offset])
		code.WriteByte('\n')
	}
	methods := strings.Fields("sc dropZoneProc selectedIndex rowLabel rowText shortReason updateRow rebuildList markDirty addPaths removeSelected clearFiles counts refreshAll refreshButtons refreshSummary refreshDetail showRowDetail openSelectedFolder editText outputDir setOutputDir startConvert drainEvents applyEvent messageBox confirmBox")
	for _, decl := range f.Decls {
		switch v := decl.(type) {
		case *ast.GenDecl:
			if v.Tok == token.TYPE || v.Tok == token.CONST {
				copyNode(v)
			}
		case *ast.FuncDecl:
			if slices.Contains(methods, v.Name.Name) {
				copyNode(v)
			}
			if v.Name.Name == "layout" {
				// 从 sc := a.sc 起直接运行坐标计算，跳过依赖 HWND 的 GetClientRect。
				code.WriteString("func (a *guiApp) measure(w,h int) {\n")
				started := false
				for _, stmt := range v.Body.List {
					if v, ok := stmt.(*ast.AssignStmt); ok && len(v.Lhs) == 1 {
						if id, ok := v.Lhs[0].(*ast.Ident); ok && id.Name == "sc" {
							started = true
						}
					}
					if started {
						copyNode(stmt)
					}
				}
				code.WriteString("}\n")
			}
			if v.Name.Name == "wndProc" {
				code.WriteString("func dispatch(hwnd uintptr,message uint32,wParam,lParam uintptr) uintptr { switch message {\n")
				for _, stmt := range v.Body.List[0].(*ast.SwitchStmt).Body.List {
					c := stmt.(*ast.CaseClause)
					if len(c.List) > 0 && slices.Contains([]string{"wmClose", "wmCommand", "wmDropFiles", "wmConvertEvent"}, c.List[0].(*ast.Ident).Name) {
						copyNode(c)
					}
				}
				code.WriteString("};return 0 }\n")
			}
		}
	}
	code.WriteString(validationScenario)
	dir := t.TempDir()
	args := []string{"run", "-buildvcs=false"}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, o := range bi.Settings {
			if o.Key == "-race" && o.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	t.Log("temporary harness", args)
	args = append(args, auditFile(t, dir, "testgui.go", []byte(code.String())))
	for _, file := range []string{"main.go", "htmlparse.go", "xls.go", "escher.go", "cfb.go", "model.go"} {
		args = append(args, auditFile(t, dir, file, auditRead(t, file)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", append(args, dir)...).CombinedOutput()
	if err != nil {
		t.Fatalf("Win32 shim: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 36 {
		t.Fatalf("missing results: %s", out)
	}
	for _, line := range lines {
		name, rest, _ := strings.Cut(line, " ")
		t.Run(name, func(t *testing.T) {
			if !strings.HasPrefix(rest, "true ") {
				t.Error(rest)
			} else {
				t.Log(rest)
			}
		})
	}
}

const validationShims = `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"
)

var app guiApp
var enabled = map[uintptr]bool{}
var texts = map[uintptr]string{}
var previousText, lastText, box, folder, pidlPath string
var selected, dialogs, destroyed, finished, timers, opens, frees int
var answer, flags uintptr
var posts atomic.Int64
var penTrace []uintptr
var moves [][4]int
var progress []string

func utf16Ptr(s string) *uint16            { previousText, lastText = lastText, s; return nil }
func windowText(h uintptr) string          { return texts[h] }
func (a *guiApp) ellipsis(s string) string { return s }
func pickFiles(h uintptr) ([]string, bool) { dialogs++; return nil, false }
func pickFolder(h uintptr) (string, bool)  { dialogs++; return folder, true }
func droppedPaths(h uintptr) []string      { return []string{folder} }

type api string

func (a api) Find() error { return nil }
func (a api) Call(x ...uintptr) (uintptr, uintptr, error) {
	var r uintptr
	switch a {
	case "post":
		posts.Add(1)
		return 0, 0, nil // 所有 PostMessage 均投递失败
	case "timer":
		timers++
		r = 1
	case "kill":
		timers--
	case "move":
		moves = append(moves, [4]int{int(x[1]), int(x[2]), int(x[3]), int(x[4])})
	case "text":
		texts[x[0]] = lastText
		if x[0] == 201 {
			progress = append(progress, lastText)
		}
	case "enable":
		enabled[x[0]] = x[1] != 0
	case "send":
		switch x[1] {
		case lbGetCurSel:
			r = uintptr(selected)
		case lbSetCurSel:
			selected = int(x[2])
		case lbResetContent:
			selected = -1
		}
	case "finish":
		finished++
	case "box":
		flags = x[3]
		box = previousText
		r = answer
	case "destroy":
		destroyed++
	case "pidl":
		pidlPath = lastText
		r = 55
	case "open":
		if slices.Equal(x, []uintptr{55, 0, 0, 0}) {
			opens++
		}
	case "free":
		if x[0] == 55 {
			frees++
		}
	case "pen":
		penTrace = append(penTrace, x...)
		r = 88
	case "select":
		if x[1] == 88 || x[1] == 99 {
			penTrace = append(penTrace, x[1])
		}
		if x[1] == 88 {
			r = 99
		}
	case "delete":
		if x[0] == 88 {
			penTrace = append(penTrace, 100)
		}
	}
	return r, 0, nil
}

const (
	procMoveWindow       api = "move"
	procPostMessageW     api = "post"
	procSetTimer         api = "timer"
	procKillTimer        api = "kill"
	procSetWindowTextW   api = "text"
	procEnableWindow     api = "enable"
	procSendMessageW     api = "send"
	procDragFinish       api = "finish"
	procMessageBoxW      api = "box"
	procDestroyWindow    api = "destroy"
	procILCreatePath     api = "pidl"
	procOpenFolderSel    api = "open"
	procILFree           api = "free"
	procCreatePen        api = "pen"
	procSelectObject     api = "select"
	procDeleteObject     api = "delete"
	procInvalidateRect   api = ""
	procBeginPaint       api = ""
	procEndPaint         api = ""
	procGetClientRect    api = ""
	procCreateSolidBrush api = ""
	procFillRect         api = ""
	procGetStockObject   api = ""
	procRectangle        api = ""
	procSetBkMode        api = ""
	procSetTextColor     api = ""
	procDrawTextW        api = ""
	procGetParent        api = ""
	procDefWindowProcW   api = ""
)

func report(name string, ok bool, detail ...any) {
	fmt.Printf("%s %v %q\n", name, ok, fmt.Sprint(detail...))
}
func command(id, n uintptr) { dispatch(1, wmCommand, id|(n<<16), 0) }
func complete(n int64) {
	end := time.Now().Add(5 * time.Second)
	for posts.Load() < n {
		if time.Now().After(end) {
			panic("missing event")
		}
		time.Sleep(time.Millisecond)
	}
	dispatch(1, wmTimer, idTimer, 0)
	posts.Store(0)
}
func counts() []int { d, c, f, p := app.counts(); return []int{d, c, f, p} }
`

const validationScenario = `
func runApp(paths []string, _ string) int {
	dir := paths[0]
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			panic(e)
		}
		return p
	}
	table := func(s string) string { return "<table><tr><td>" + s + "</td></tr></table>" }
	a := &app
	*a = guiApp{list: idList, edit: idEdit, btnAdd: idAdd, btnRemove: idRemove, btnChoose: idChoose,
		btnClear: idClear, btnDefault: idDefault, btnOpen: idOpen, btnConvert: idConvert,
		hwnd: 1, summary: 201, subSummary: 202, detail: 203, scale: 1}
	selected = -1
	a.refreshAll()
	report("Empty", !enabled[idConvert] && !enabled[idOpen] && !enabled[idRemove] && !enabled[idClear] && texts[201] == "添加文件后即可转换", texts[201])
	a.measure(800, 552)
	report("LayoutBase", a.sepY == 460 && slices.Equal(moves, [][4]int{
		{20, 16, 760, 80}, {636, 38, 128, 36}, {20, 108, 534, 32}, {566, 108, 112, 32}, {686, 108, 94, 32},
		{20, 148, 760, 228}, {20, 382, 760, 22}, {20, 414, 72, 34}, {100, 414, 456, 34}, {564, 414, 112, 34}, {684, 414, 96, 34},
		{20, 476, 424, 24}, {20, 502, 424, 22}, {456, 482, 152, 36}, {620, 476, 160, 48}}), moves, a.sepY)
	moves = nil
	a.measure(660, 450)
	report("LayoutMin", a.sepY == 358 && slices.Equal(moves, [][4]int{
		{20, 16, 620, 80}, {496, 38, 128, 36}, {20, 108, 394, 32}, {426, 108, 112, 32}, {546, 108, 94, 32},
		{20, 148, 620, 126}, {20, 280, 620, 22}, {20, 312, 72, 34}, {100, 312, 316, 34}, {424, 312, 112, 34}, {544, 312, 96, 34},
		{20, 374, 284, 24}, {20, 400, 284, 22}, {316, 380, 152, 36}, {480, 374, 160, 48}}), moves, a.sepY)
	for _, s := range []float64{1, 1.5} {
		a.scale = s
		penTrace = nil
		dropZoneProc(1, wmPaint, 0, 0)
		report(fmt.Sprintf("Pen%g", s), slices.Equal(penTrace, []uintptr{1, 1, colBlue, 88, 99, 100}), penTrace)
	}
	one := write("清单.htm", table("甲"))
	write("清单.xls", "existing")
	two := write("明细.htm", table("乙<span hidden>内部</span><img src='absent.png'>"))
	bad := write("无表.htm", "<p>空</p>")
	folder = write("新.htm", table("新"))
	a.addPaths([]string{one, two, bad})
	command(idConvert, 0)
	before := a.events
	busy := true
	for _, id := range []uintptr{idAdd, idRemove, idClear, idChoose, idDefault, idOpen, idConvert, idEdit} {
		if enabled[id] {
			busy = false
		}
	}
	report("BusyDisabled", busy && texts[idConvert] == "转换中…" && timers == 1, texts[idConvert])
	command(idList, lbnDblClk)
	detail := box
	dispatch(1, wmDropFiles, 10, 0)
	for _, id := range []uintptr{1, idConvert, idRemove, idClear, idAdd, idChoose, idDefault, idOpen} {
		command(id, 0)
	}
	command(idEdit, enChange)
	report("BusyEntrances", finished == 1 && dialogs == 0 && len(a.rows) == 3 && before == a.events && !a.dirty && a.outputDir() == "" && strings.Contains(detail, "来源") && a.batchTotal == 3, finished, dialogs, len(a.rows), detail)
	answer = 7
	dispatch(1, wmClose, 0, 0)
	report("CloseNo", destroyed == 0 && flags == 0x134 && strings.Contains(box, "不完整") && a.converting, flags, box)
	answer = 6
	dispatch(1, wmClose, 0, 0)
	report("CloseYes", destroyed == 1, destroyed)
	box = ""
	complete(7)
	report("ProgressNames", slices.Contains(progress, "正在转换 1/3 · 清单.htm") && slices.Contains(progress, "正在转换 2/3 · 明细.htm") && slices.Contains(progress, "正在转换 3/3 · 无表.htm"), "all 3 started")
	report("ProgressPair", !slices.Contains(progress, "正在转换 2/3 · 清单.htm") && !slices.Contains(progress, "正在转换 3/3 · 明细.htm"), progress)
	report("TimerMixed", !a.converting && timers == 0 && selected == 2 && !enabled[idOpen] && enabled[idConvert] && texts[idConvert] == "重试失败 1" && texts[201] == "完成 1 · 需检查 1 · 失败 1" && a.summaryColor == colRed && box == "", texts[201], texts[idConvert], selected)
	report("BusyDropNote", !strings.Contains(texts[202], "转换中"), texts[202])
	selected = 0
	command(idList, lbnSelChange)
	original := a.rows[0].output
	initial, err := os.Stat(original)
	if err != nil {
		panic(err)
	}
	command(idOpen, 0)
	report("LocateSuffix", enabled[idOpen] && pidlPath == filepath.Join(dir, "清单-1.xls") && opens == 1 && frees == 1 && strings.Contains(a.rowText(0), "清单-1.xls") && strings.Contains(texts[203], original), a.rowText(0), opens, frees)
	selected = 1
	command(idList, lbnSelChange)
	command(idList, lbnDblClk)
	report("DetailAll", enabled[idOpen] && strings.Contains(box, "隐藏") && strings.Contains(box, "图片") && strings.Contains(box, a.rows[1].output) && strings.Contains(texts[201], "失败 1"), box)
	checked := a.rows[1].output
	check0, err := os.Stat(checked)
	if err != nil {
		panic(err)
	}
	write("无表.htm", table("修好"))
	command(1, 0)
	report("RetryRange", slices.Equal(a.batchIndices, []int{2}) && a.batchTotal == 1, a.batchIndices)
	complete(3)
	now, err := os.Stat(original)
	if err != nil {
		panic(err)
	}
	check1, err := os.Stat(checked)
	if err != nil {
		panic(err)
	}
	outs, _ := filepath.Glob(filepath.Join(dir, "*.xls"))
	report("RetryPreserves", len(outs) == 4 && now.ModTime() == initial.ModTime() && check0.ModTime() == check1.ModTime() && a.rows[0].output == original && a.rows[1].output == checked && slices.Equal(counts(), []int{2, 1, 0, 0}) && timers == 0 && texts[idConvert] == "再次转换", texts[201], len(outs), texts[idConvert])
	report("RetrySelection", selected >= 0 && selected < len(a.rows), selected, " selected after retry, check row = 1")
	a.addPaths([]string{folder})
	report("DirtyListScope", a.dirty && texts[idConvert] == "开始转换" && a.rows[0].output == original, texts[idConvert])
	report("DirtyListHint", strings.Contains(texts[202], "处理全部"), texts[202])
	write("无表.htm", "<p>空</p>")
	command(idConvert, 0)
	report("ListFullRun", slices.Equal(a.batchIndices, []int{0, 1, 2, 3}), a.batchIndices)
	complete(9)
	folder = filepath.Join(dir, "out")
	command(idChoose, 0)
	report("DirtyDirHint", strings.Contains(texts[202], "处理全部"), texts[202])
	report("DirButton", texts[idConvert] == "开始转换", texts[idConvert])
	command(idConvert, 0)
	report("DirtyDirScope", slices.Equal(a.batchIndices, []int{0, 1, 2, 3}), a.batchIndices)
	complete(9)
	report("ChangedDirOutput", a.rows[0].output == filepath.Join(folder, "清单.xls") && texts[idConvert] == "重试失败 1", texts[idConvert], a.rows[0].output)
	command(idChoose, 0)
	button := texts[idConvert]
	command(idConvert, 0)
	scope := a.batchIndices
	complete(int64(2*len(scope) + 1))
	report("SameFolderRetry", button == "重试失败 1" && slices.Equal(scope, []int{2}), button, scope, filepath.Base(a.rows[0].output))
	command(idChoose, 0)
	texts[idEdit] = one
	command(idEdit, enChange)
	report("EditedDirHint", strings.Contains(texts[202], "处理全部") && !strings.Contains(texts[202], folder), texts[202])
	command(idConvert, 0)
	complete(5)
	report("MkdirFailure", slices.Equal(counts(), []int{0, 0, 4, 0}) && !enabled[idOpen] && !a.converting && timers == 0 && a.rows[0].output == "" && texts[201] == "失败 4 个", counts(), texts[201])
	command(idDefault, 0)
	command(idClear, 0)
	clip := write("裁剪.htm", table(strings.Repeat("甲", 32769)))
	a.addPaths([]string{clip})
	command(idConvert, 0)
	complete(3)
	report("ClipState", strings.HasPrefix(a.rowText(0), "[需检查]") && texts[201] == "已生成，1 个需检查" && a.summaryColor == colBrown && enabled[idOpen] && texts[idConvert] == "再次转换", texts[201], a.rowText(0))
	if err := os.Remove(a.rows[0].output); err != nil {
		panic(err)
	}
	command(idOpen, 0)
	report("LocateMissing", opens == 1 && strings.Contains(a.note, "不在原位置"), a.note)
	if err := os.Mkdir(a.rows[0].output, 0700); err != nil {
		panic(err)
	}
	command(idOpen, 0)
	report("LocateDirectory", opens == 1, opens, " calls, want 1")
	a.applyEvent(convertEvent{idx: 0, errText: "未确认保存成功，请检查输出目录（是否只读、空间是否足够）"})
	command(idList, lbnDblClk)
	report("SaveFailureWording", !strings.Contains(texts[203]+box, "未生成文件"), texts[203], box)
	command(idClear, 0)
	a.addPaths([]string{one})
	command(idConvert, 0)
	complete(3)
	report("SingleDone", selected == 0 && enabled[idOpen] && texts[201] == "已生成 1 个文件" && a.summaryColor == colGreen && texts[idConvert] == "再次转换", texts[201], selected)
	command(idClear, 0)
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, write(fmt.Sprintf("ok%02d.htm", i), table("导出")))
	}
	a.addPaths(append(many, two, bad))
	command(idConvert, 0)
	complete(47)
	selected = 21
	command(idList, lbnSelChange)
	command(idList, lbnDblClk)
	report("LateDetail", len(a.rows[21].warnings) == 2 && strings.Contains(box, "隐藏") && strings.Contains(box, "图片") && a.rows[22].errText != "" && texts[201] == "完成 21 · 需检查 1 · 失败 1", texts[201], box)
	command(idClear, 0)
	otherDir := filepath.Join(dir, "other")
	if err := os.Mkdir(otherDir, 0700); err != nil {
		panic(err)
	}
	other := write(filepath.Join("other", "清单.htm"), table("另一张"))
	a.addPaths([]string{one, other})
	a.setOutputDir(otherDir)
	command(idConvert, 0)
	complete(5)
	report("SameNameRows", a.rows[0].source == one && a.rows[1].source == other && a.rows[0].output == filepath.Join(otherDir, "清单.xls") && a.rows[1].output == filepath.Join(otherDir, "清单-1.xls") && a.rowText(0) != a.rowText(1), a.rowText(0), a.rowText(1))
	dispatch(1, wmClose, 0, 0)
	report("IdleClose", destroyed == 2, destroyed)
	return 0
}
`

// 一些模板用成对标签序列化列。HTML 的 col 是空元素，结束标记不应占一列。
func TestValidatePairedCols(t *testing.T) {
	for _, cols := range []string{`<col></col><col hidden></col><col></col>`, `<col span="2"></col><col style="display:none"></col>`} {
		b := validateConvert(t, "", `<table><colgroup>`+cols+`</colgroup><tr><td>A</td><td>B</td><td>C</td></tr></table>`)
		if strings.Contains(cols, "span") {
			b.check(t, 1, "隐藏", "A", "B")
		} else {
			b.check(t, 1, "隐藏", "A", "C")
		}
	}
}
func TestValidateLateUTF8(t *testing.T) {
	h := "<style>" + strings.Repeat(".export {width:100%}\n", 210) + "</style><meta charset=utf-8>" + auditHTML("正常中文")
	b := validateConvert(t, "", h)
	if !slices.Equal(b.labels, []string{"正常中文"}) {
		t.Error("changed text")
	}
	t.Logf("UTF-8 late meta policy: %q", b.Warnings)
}

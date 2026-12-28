package main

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

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 验真正写出的 CFB/BIFF，连未引用的文字、图和面向用户的提示也检查。
func fixHidden(t *testing.T, h string, sheets int, values ...string) validationBook {
	t.Helper()
	b := validateConvert(t, "", h)
	b.check(t, sheets, "隐藏", values...)
	msg := resultMessage([]ConvertResult{b.ConvertResult}, nil)
	if len(b.Warnings) != 1 || b.objects != 0 || bytes.Contains(b.wb, utf16Bytes("内部")) ||
		strings.Contains(strings.Join(b.names, "")+msg, "内部") || !strings.HasPrefix(msg, "已完成 0 个，需检查 1 个，失败 0 个") {
		t.Errorf("names=%q objects=%d warnings=%q", b.names, b.objects, b.Warnings)
	}
	return b
}

func TestFixHeadings(t *testing.T) {
	payload := `<b>内部</b><img src="` + auditInline(auditImage(t, "png")) + `"><img src="absent.png">`
	for _, c := range []struct {
		name, h       string
		names, values []string
	}{
		{"CaptionChild", `<table><caption>公开<h2 hidden>` + payload + `</h2></caption><tr><td>保留</td></tr></table>`, []string{"公开"}, []string{"保留"}},
		{"CaptionParent", `<table><caption hidden><h1>内部</h1></caption><tr><td>保留</td></tr></table>` + auditHTML("下一表"), []string{"表格1", "表格2"}, []string{"保留", "下一表"}},
		{"CaptionImplicit", `<table><caption hidden><h2>内部</h2><tbody><tr><td>正文</table>`, []string{"表格1"}, []string{"正文"}},
		{"PreviousVisible", `<h2>公开</h2><table><caption>第一表</caption><col hidden><col><tr><td><h3>内部</h3><td>保留</table>` + auditHTML("下一表"), []string{"第一表", "公开"}, []string{"保留", "下一表"}},
		{"ColumnSVG", `<title>公开</title><table><col hidden><col><tr><td><svg><title>内部</title></svg></td><td>保留</td></tr></table>`, []string{"公开"}, []string{"保留"}},
		{"MaskedNested", `<table><col hidden><col><tr><td>` + auditHTML("<h2>"+payload+"</h2>") + `</td><td>保留</td></tr></table>` + auditHTML("下一表"), []string{"表格1", "表格2"}, []string{"保留", "下一表"}},
		{"Inline", auditHTML(`前<h2 hidden><em>` + payload + `</em></h2>后`), []string{"表格1"}, []string{"前后"}},
		{"BeforeTable", `<h2>公开</h2><h3 hidden>内部</h3>` + auditHTML("可见"), []string{"公开"}, []string{"可见"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := fixHidden(t, c.h, len(c.names), c.values...)
			if !slices.Equal(b.names, c.names) {
				t.Errorf("sheet names %q", b.names)
			}
		})
	}
	for _, k := range []string{"cell", "row", "col"} {
		t.Run(k, func(t *testing.T) {
			start := map[string]string{"cell": "<tr><td hidden>", "row": "<tr hidden><td>", "col": "<col hidden><col><tr><td>"}[k]
			want := []string{"B", "保留", "下一表"}
			if k == "row" {
				want = want[1:]
			}
			b := fixHidden(t, "<table>"+start+"<h3>"+payload+"</h3><td>B<tr><td><td>保留</table>"+auditHTML("下一表"), 2, want...)
			if !slices.Equal(b.names, []string{"表格1", "表格2"}) || b.coords[len(want)-2] != [2]int{1, 1} || k != "row" && b.coords[0] != [2]int{0, 1} {
				t.Errorf("names=%q coords=%v", b.names, b.coords)
			}
		})
	}
}

func TestFixInline(t *testing.T) {
	for _, c := range []struct{ name, attr string }{
		{"Escaped", `style="d\69 splay:n\6f ne !/**/ \69 mportant;display:block"`},
		{"FormFeed", "class=x\fstyle=\"display/**/:none ! \fIMPORTANT\""},
		{"Comments", `style="--label:';display:block'; /****/DiSpLaY: none ! /*a*/ Important"`},
		{"Function", `style="display:none;--x:fn(a;display:block;b)"`},
		{"Entity", `style="display&#58;NONE&#33; &#105;mportant;display:inline"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			hide, show := auditImage(t, "jpeg"), auditImage(t, "png")
			auditFile(t, d, "hide.jpg", hide)
			auditFile(t, d, "show.png", show)
			b := validateConvert(t, d, auditHTML(`前<img src="show.png"><span `+c.attr+`><a href="https://example.invalid/private">内部</a><img src="hide.jpg"><img src="bad.png"></span>后`))
			b.check(t, 1, "隐藏", "前后")
			if len(b.Warnings) != 1 || b.objects != 1 || !bytes.Contains(b.wb, show) || bytes.Contains(b.wb, hide) || bytes.Contains(b.wb, utf16Bytes("内部")) {
				t.Errorf("objects=%d warnings=%q", b.objects, b.Warnings)
			}
		})
	}
}

func TestFixDisplayOrder(t *testing.T) {
	for _, c := range []struct {
		name, style string
		hidden      bool
	}{
		{"InvalidLast", "display:none;display:bogus !important", true},
		{"InvalidFirst", "display:bogus !important;display:none", true},
		{"InvalidVisibility", "visibility:collapse;visibility:bogus", true},
		{"ImportantPair", "display:none !important; display:table-cell ! /**/ IMPORTANT", false},
		{"MultiValue", "display:none;display:inline /**/ flex", false},
		{"Reversed", "display:flow-root block ! important;display:none", false},
		{"SplitToken", `display:no/**/ne;--x:";display:none;"`, false},
		{"Quoted", `display:none;display:"block"`, true},
		{"NonCSSSpace", "display:none\u00a0", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := `公开</td><td style='` + c.style + `'>`
			if c.hidden {
				fixHidden(t, auditHTML(h+"内部"), 1, "公开")
			} else {
				validateConvert(t, "", auditHTML(h+"保留")).check(t, 1, "", "公开", "保留")
			}
		})
	}
}

func TestFixLegacy(t *testing.T) {
	for _, c := range []struct{ name, head, word string }{
		{"GB2312", `<META CHARSET="gb2312">`, "编号数据"},
		{"LateHTTP", strings.Repeat(" ", 4200) + `<meta content="text/html;charset='gbk'" HTTP-EQUIV=Content-Type>`, "订单明细"},
		{"Latin", `<meta charset=iso-8859-1>`, "中文"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := validateConvert(t, "", c.head+auditHTML(c.word))
			msg := resultMessage([]ConvertResult{b.ConvertResult}, nil)
			if len(b.labels) != 1 || len(b.Warnings) != 1 || !b.NeedsCheck() || !strings.Contains(msg, "核对中文") || !strings.Contains(msg, "UTF-8") || !strings.HasPrefix(msg, "已完成 0 个，需检查 1 个，失败 0 个") || (c.name == "LateHTTP" && !strings.Contains(msg, "太晚")) {
				t.Errorf("%q %s", b.labels, msg)
			}
		})
	}
	t.Run("ASCIIBOM", func(t *testing.T) {
		validateConvert(t, "", `<meta charset=gbk>`+auditHTML("0001")).check(t, 1, "", "0001")
		validateConvert(t, "", "\xef\xbb\xbf<meta charset=gb2312>"+auditHTML("编号数据")).check(t, 1, "", "编号数据")
	})
	t.Run("Loss", func(t *testing.T) { validateReject(t, `<meta charset=x-gbk>`+auditHTML("中"), "编码") })
}

func TestFixMeta(t *testing.T) {
	for _, c := range []struct{ name, head string }{
		{"Suffix", `<meta http-equiv="Content-Type" content="text/html; notcharset=gbk; charset=UTF-8">`},
		{"Generator", `<meta name=generator content="charset=big5"><meta charset=UTF-8>`},
		{"Refresh", `<meta content="0;url=charset=GBK" http-equiv=refresh><meta charset=utf8>`},
		{"ParamName", `<meta name=description content="charset=gbk"><meta http-equiv=content-type content="text/html;x-charset=gbk; charset=UTF-8">`},
		{"QuotedParam", `<meta http-equiv=Content-Type content='text/html; info="; charset=gbk"; charset="UTF-8"'>`},
	} {
		t.Run(c.name, func(t *testing.T) { validateConvert(t, "", c.head+auditHTML("数据")).check(t, 1, "", "数据") })
	}
	t.Run("LegacyParameter", func(t *testing.T) {
		s, err := simplifiedchinese.GBK.NewEncoder().String("数据")
		if err != nil {
			t.Fatal(err)
		}
		validateConvert(t, "", `<meta http-equiv=Content-Type content="text/html; x-charset=iso-8859-1; charset=gbk">`+auditHTML(s)).check(t, 1, "", "数据")
	})
	t.Run("RealGBK", func(t *testing.T) {
		s, err := simplifiedchinese.GBK.NewEncoder().String("普通中文")
		if err != nil {
			t.Fatal(err)
		}
		validateConvert(t, "", `<meta name="description" content="charset=utf-8"><META HTTP-EQUIV=' Content-Type ' CONTENT='text/html; charset = " GBK "'>`+auditHTML(s)).check(t, 1, "", "普通中文")
	})
}

func TestFixPairedCols(t *testing.T) {
	for _, c := range []struct{ name, cols string }{
		{"MixedCase", `<colgroup><COL span=2></cOL ><col HIDDEN></COL><col/></colgroup>`},
		{"Groups", `<colgroup span=2></colgroup><colgroup hidden><col></col></colgroup><colgroup><col></col></colgroup>`},
		{"CompactSpan", `<col span=2/></col><col hidden></col><col></col>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := fixHidden(t, `<table>`+c.cols+`<tr><td>A<td>B<td>内部<td>D</table>`, 1, "A", "B", "D")
			if !slices.Equal(b.coords, [][2]int{{0, 0}, {0, 1}, {0, 3}}) {
				t.Error(b.coords)
			}
		})
	}
}

func TestFixGroups(t *testing.T) {
	for _, c := range []struct {
		name, h string
		values  []string
		coords  [][2]int
	}{
		{"ImplicitCells", `<thead hidden><tr><th>内部<tbody><tr><td>正文<tfoot><tr><td>尾`, []string{"正文", "尾"}, [][2]int{{1, 0}, {2, 0}}},
		{"Nested", `<tbody hidden><tr><td>` + auditHTML("内部") + `<tbody><tr><td>正文<tbody hidden><tr><td>内部<tfoot><tr><td>尾`, []string{"正文", "尾"}, [][2]int{{1, 0}, {3, 0}}},
		{"ZeroSpan", `<col><col hidden><tbody><tr><td rowspan="0">甲<td>内部<tr><td>内部<tbody><tr><td>正文<td>内部`, []string{"甲", "正文"}, [][2]int{{0, 0}, {2, 0}}},
		{"EmptyRow", `<col><col hidden><tbody><tr><td rowspan=2>甲<td>内部<tr></tr><tr><td>乙<td>内部<tbody><tr><td>正文<td>内部`, []string{"甲", "乙", "正文"}, [][2]int{{0, 0}, {2, 0}, {3, 0}}},
		{"Boundary", `<col><col hidden><tbody><tr><td rowspan=2>甲<td>内部<tbody><tr><td>正文<td>内部`, []string{"甲", "正文"}, [][2]int{{0, 0}, {1, 0}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := fixHidden(t, "<table>"+c.h+"</table>", 1, c.values...)
			if !slices.Equal(b.coords, c.coords) {
				t.Errorf("coords=%v", b.coords)
			}
		})
	}
}

func TestFixDaily(t *testing.T) {
	for _, enc := range []string{"utf-8", "gbk"} {
		t.Run(enc, func(t *testing.T) {
			h := auditRead(t, "../scratch/export-"+enc+".html")
			b := validateConvert(t, "", `<meta name="description" content="charset=big5">`+string(h))
			if b.NeedsCheck() || b.Rows != 4 || b.Sheets != 1 || len(b.labels) != 35 || b.labels[13] != "00001" || b.labels[24] != "00002" || b.labels[34] != "正常" || b.coords[34] != [2]int{3, 10} || b.objects != 2 || b.names[0] != "出库明细" {
				t.Fatalf("labels=%q names=%q images=%d warnings=%q", b.labels, b.names, b.objects, b.Warnings)
			}
			for i := 1; i <= 2; i++ {
				if bytes.Count(b.wb, auditRead(t, fmt.Sprintf("../scratch/qr%d.png", i))) != 1 {
					t.Error("QR", i)
				}
			}
		})
	}
}

// 和 TestValidateGUI 共用 Win32 替身，仅抽取此次场景用到的生产方法。
// 单独编译后才限写，文件系统错误由实际写入产生。
func fixGUI(t *testing.T) string {
	t.Helper()
	src := auditRead(t, "gui_windows.go")
	fs := token.NewFileSet()
	f, e := goparser.ParseFile(fs, "gui_windows.go", src, 0)
	if e != nil {
		t.Fatal(e)
	}
	var code strings.Builder
	code.WriteString(validationShims)
	copyNode := func(n ast.Node) {
		code.Write(src[fs.Position(n.Pos()).Offset:fs.Position(n.End()).Offset])
		code.WriteByte('\n')
	}
	methods := strings.Fields("selectedIndex rowLabel rowText shortReason updateRow rebuildList markDirty addPaths removeSelected clearFiles counts refreshAll refreshButtons refreshSummary refreshDetail showRowDetail openSelectedFolder editText outputDir setOutputDir startConvert drainEvents applyEvent messageBox confirmBox")
	for _, d := range f.Decls {
		switch v := d.(type) {
		case *ast.GenDecl:
			if v.Tok == token.TYPE || v.Tok == token.CONST {
				copyNode(v)
			}
		case *ast.FuncDecl:
			if slices.Contains(methods, v.Name.Name) {
				copyNode(v)
			}
			if v.Name.Name == "wndProc" {
				code.WriteString("func dispatch(hwnd uintptr,message uint32,wParam,lParam uintptr) uintptr {switch message {\n")
				for _, c := range v.Body.List[0].(*ast.SwitchStmt).Body.List {
					clause := c.(*ast.CaseClause)
					if len(clause.List) > 0 && slices.Contains([]string{"wmCommand", "wmDropFiles", "wmConvertEvent"}, clause.List[0].(*ast.Ident).Name) {
						copyNode(c)
					}
				}
				code.WriteString("};return 0}\n")
			}
		}
	}
	code.WriteString(fixScenario)
	dir := t.TempDir()
	bin := filepath.Join(dir, "gui")
	args := []string{"build", "-buildvcs=false", "-o", bin}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "-race" && s.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	args = append(args, auditFile(t, dir, "shim.go", []byte(code.String())))
	for _, file := range []string{"main.go", "htmlparse.go", "xls.go", "escher.go", "cfb.go", "model.go"} {
		args = append(args, auditFile(t, dir, file, auditRead(t, file)))
	}
	if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return bin
}

const fixScenario = `
func runApp(paths []string, _ string) int {
    dir,mode:=paths[0],paths[1]
    a:=&app
    *a=guiApp{list:idList,edit:idEdit,btnOpen:idOpen,btnConvert:idConvert,hwnd:1,summary:201,subSummary:202,detail:203}
    selected=-1
    src:=filepath.Join(dir,"demo.htm")
    if mode=="NameLimit"{src=filepath.Join(dir,strings.Repeat("n",251)+".htm")}
    a.addPaths([]string{src})
    switch mode{
    case "EditBefore":
        folder=filepath.Join(dir,"old")
        command(idChoose,0)
        texts[idEdit]=filepath.Join(dir,"new")
        command(idEdit,enChange)
        sub:=texts[202]
        command(idConvert,0)
        complete(3)
        report(mode,!strings.Contains(sub,folder)&&a.rows[0].output==filepath.Join(dir,"new","demo.xls")&&enabled[idOpen],sub,a.rows[0].output)
    case "DirtyMissing":
        command(idConvert,0)
        complete(3)
        folder=filepath.Join(dir,"elsewhere")
        command(idChoose,0)
        if err:=os.Remove(a.rows[0].output);err!=nil{panic(err)}
        command(idOpen,0)
        report(mode,opens==0 && strings.Contains(texts[202],"处理全部")&&strings.Contains(texts[202],"不在原位置"),texts[202])
    case "DirtyAdd":
        command(idConvert,0)
        complete(3)
        a.addPaths([]string{src, filepath.Join(dir,"next.htm")})
        sub:=texts[202]
        command(idConvert,0)
        complete(5)
        report(mode,strings.Contains(sub,"处理全部")&&strings.Contains(sub,"重复")&&a.batchTotal==2&&a.rows[0].output==filepath.Join(dir,"demo-1.xls"),sub,a.rows[0].output)
    case "BusyCheck":
        command(idConvert,0)
        dispatch(1,wmDropFiles,2,0)
        complete(3)
        command(idList,lbnDblClk)
        report(mode,!strings.Contains(texts[202],"转换中")&&strings.Contains(texts[202],"重新拖入")&&strings.Contains(box,"隐藏")&&strings.Contains(box,"核对中文")&&strings.HasPrefix(a.rowText(0),"[需检查]")&&texts[201]=="已生成，1 个需检查",texts[202],box)
    case "Limited","LimitedSuffix","NameLimit":
        command(idConvert,0)
        complete(3)
        command(idList,lbnDblClk)
        command(idOpen,0)
        ok:=texts[201]=="失败 1 个" && !enabled[idOpen] && opens==0 && a.rows[0].output=="" && strings.HasPrefix(a.rowText(0),"[失败]")
        for _,s:=range []string{texts[203],box,resultMessage(nil,[]string{a.rows[0].errText})}{
            ok=ok&&strings.Contains(s,"未确认保存成功")&&strings.Contains(s,"检查输出目录")&&strings.Contains(s,"不要转发")&&!strings.Contains(s,"未生成文件")
        }
        report(mode,ok,texts[203],box)
    }
    return 0
}
`

func TestFixGUI(t *testing.T) {
	bin := fixGUI(t)
	for _, mode := range []string{"EditBefore", "DirtyMissing", "DirtyAdd", "BusyCheck", "Limited", "LimitedSuffix", "NameLimit"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			data := auditHTML("公开")
			if mode == "BusyCheck" {
				data = "<meta charset=gbk>" + auditHTML("数据<span hidden>0001</span>")
			}
			auditFile(t, dir, "demo.htm", []byte(data))
			auditFile(t, dir, "next.htm", []byte(auditHTML("新增")))
			if mode == "LimitedSuffix" {
				auditFile(t, dir, "demo.xls", []byte("old"))
			}
			if mode == "NameLimit" {
				// 源文件和已有同名件均恰好 255 字节，顺延名超限。
				name := strings.Repeat("n", 251)
				auditFile(t, dir, name+".htm", []byte(data))
				auditFile(t, dir, name+".xls", []byte("old"))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, dir, mode)
			if strings.HasPrefix(mode, "Limited") {
				cmd = exec.CommandContext(ctx, "bash", "-c", `trap '' XFSZ; ulimit -f 1; exec "$@"`, "limit", bin, dir, mode)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.HasPrefix(string(out), mode+" true ") {
				t.Errorf("GUI %v: %s", err, out)
			}
			switch mode {
			case "Limited", "LimitedSuffix":
				name := "demo.xls"
				if mode == "LimitedSuffix" {
					if string(auditRead(t, filepath.Join(dir, name))) != "old" {
						t.Error("old file replaced")
					}
					name = "demo-1.xls"
				}
				if n := len(auditRead(t, filepath.Join(dir, name))); n != 1024 {
					t.Errorf("partial write %d", n)
				}
			case "NameLimit":
				if string(auditRead(t, filepath.Join(dir, strings.Repeat("n", 251)+".xls"))) != "old" {
					t.Error("old file replaced")
				}
			case "DirtyMissing":
				if _, err := os.Stat(filepath.Join(dir, "demo.xls")); !os.IsNotExist(err) {
					t.Error("unexpected output")
				}
			case "EditBefore", "BusyCheck", "DirtyAdd":
				check := func(name, expected string) {
					got := auditLabels(t, auditUnpack(t, auditRead(t, filepath.Join(dir, name))))
					if !slices.Equal(got, []string{expected}) {
						t.Errorf("disk=%q", got)
					}
				}
				if mode == "EditBefore" {
					check("new/demo.xls", "公开")
				} else if mode == "DirtyAdd" {
					check("demo-1.xls", "公开")
					check("next.xls", "新增")
				} else {
					word, err := simplifiedchinese.GBK.NewDecoder().String("数据")
					if err != nil {
						t.Fatal(err)
					}
					check("demo.xls", word)
				}
			}
		})
	}
}

// 只覆盖与本轮输出安全直接相关的几个延期边界。
func TestFixWorkbook(t *testing.T) {
	t.Run("MixedFallback", func(t *testing.T) {
		png := auditImage(t, "png")
		b := validateConvert(t, "", auditHTML(`甲<img src="lost.png" alt="缺一">乙<img src="`+auditInline(png)+`"><span hidden><img src="bad.png" alt="内部"></span>丙<img src="lost2.png" alt="缺二">尾`))
		b.check(t, 1, "隐藏", "甲[缺一]乙丙[缺二]尾")
		if b.Images != 1 || !bytes.Contains(b.wb, png) || len(b.Warnings) != 2 || bytes.Contains(b.wb, utf16Bytes("内部")) {
			t.Errorf("images=%d warnings=%q", b.Images, b.Warnings)
		}
	})
	t.Run("SheetTitles", func(t *testing.T) {
		var h strings.Builder
		for _, s := range []string{"记录", "记录", "记录-2", strings.Repeat("😀", 16), strings.Repeat("😀", 16)} {
			h.WriteString("<h2>" + s + "</h2>" + auditHTML("正文"))
		}
		b := validateConvert(t, "", h.String())
		b.check(t, 5, "", "正文", "正文", "正文", "正文", "正文")
		seen := map[string]bool{}
		for _, name := range b.names {
			if seen[name] || len(utf16Bytes(name)) > 62 || strings.ContainsRune(name, '�') {
				t.Errorf("bad or duplicate %q", name)
			}
			seen[name] = true
		}
		sheets := 0
		for _, rec := range auditRecords(t, b.wb) {
			switch rec.id {
			case 0x85:
				if int(rec.data[6])*(1+int(rec.data[7]&1)) != len(rec.data)-8 {
					t.Error("BOUNDSHEET length")
				}
			case 0x23e:
				if (audit16(rec.data)&0x200 != 0) != (sheets == 0) {
					t.Errorf("selection on sheet %d", sheets)
				}
				sheets++
			}
		}
		if sheets != 5 {
			t.Error("missing WINDOW2")
		}
	})
	t.Run("TextUnits", func(t *testing.T) {
		s := strings.Repeat("😀", 16383)
		b := validateConvert(t, "", auditHTML(s+"字</td><td>"+s+"😀尾"))
		if len(b.labels) != 2 || b.labels[0] != s+"字" || b.labels[1] != s || !b.NeedsCheck() || len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "1 个单元格") {
			t.Errorf("labels=%d warnings=%q", len(b.labels), b.Warnings)
		}
	})
}

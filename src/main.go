package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// html转xls工具：把 HTML 表格转成真正的 Excel .xls（BIFF8），
// 二维码等图片会嵌进表格。免安装，单文件 exe。
// Windows：主窗口，拖入文件、选择输出目录（默认与 html 同目录）。
// 命令行：html2xls [-o 输出目录] 文件.html ...

func main() {
	args := os.Args[1:]
	outputDir := ""
	var paths []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			outputDir = args[i+1]
			i++
		} else {
			paths = append(paths, args[i])
		}
	}
	os.Exit(runApp(paths, outputDir))
}

func isHTMLFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".html" || ext == ".htm"
}

// expandPaths 把文件/文件夹展开成 html 文件列表，返回文件和失败说明
func expandPaths(paths []string) ([]string, []string) {
	var files []string
	var failures []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s：文件找不到", filepath.Base(p)))
			continue
		}
		if info.IsDir() {
			entries, err := os.ReadDir(p)
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s：文件夹读不了", filepath.Base(p)))
				continue
			}
			var found []string
			for _, e := range entries {
				if !e.IsDir() && isHTMLFile(e.Name()) {
					found = append(found, filepath.Join(p, e.Name()))
				}
			}
			sort.Strings(found)
			if len(found) == 0 {
				failures = append(failures, fmt.Sprintf("%s：文件夹里没有 html 文件", filepath.Base(p)))
			}
			files = append(files, found...)
		} else {
			files = append(files, p)
		}
	}
	return files, failures
}

// convertPaths 转换一批路径。outputDir 为空表示输出到各 html 文件同目录。
func convertPaths(paths []string, outputDir string) ([]ConvertResult, []string) {
	files, failures := expandPaths(paths)
	if outputDir != "" {
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			return nil, append(failures, fmt.Sprintf("输出文件夹建不了：%s", outputDir))
		}
	}
	var results []ConvertResult
	for _, f := range files {
		res, err := convertFile(f, outputDir)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s：%s", filepath.Base(f), err.Error()))
			continue
		}
		results = append(results, res)
	}
	return results, failures
}

func convertFile(path, outputDir string) (ConvertResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ConvertResult{}, fmt.Errorf("文件读不了")
	}
	tables, warnings, encNote, err := parseHTMLTablesInfo(data, filepath.Dir(path))
	if err != nil {
		return ConvertResult{}, err
	}
	if encNote != "" {
		// 编码只是推断/晚声明：文件级标「需检查」，与解码损坏分开
		warnings = append([]string{encNote}, warnings...)
	}
	sheets := prepareSheets(tables, &warnings)
	workbook := buildWorkbook(sheets, &warnings)
	xlsData := writeCFB(workbook)

	output, err := uniqueOutputPath(path, outputDir)
	if err == nil {
		err = os.WriteFile(output, xlsData, 0644)
	}
	if err != nil {
		return ConvertResult{}, fmt.Errorf("未确认保存成功，不要转发同名残件，请检查输出目录、文件名长度及剩余空间")
	}
	res := ConvertResult{
		Source:   path,
		Output:   output,
		Sheets:   len(sheets),
		Warnings: warnings,
	}
	// 按源表统计，拆表时重复写入的表头不算新增行。
	for _, t := range tables {
		res.Rows += t.RowCount
	}
	for _, sl := range sheets {
		res.Images += len(sl.images)
	}
	return res, nil
}

// uniqueOutputPath 同名 .xls；outputDir 为空用源文件目录。已存在则加 -1、-2，不覆盖旧文件
func uniqueOutputPath(source, outputDir string) (string, error) {
	dir := outputDir
	if dir == "" {
		dir = filepath.Dir(source)
	}
	base := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	candidate := filepath.Join(dir, base+".xls")
	for i := 1; ; i++ {
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			// 名称超长或没有目录访问权限时继续顺延只会无限重试。
			return "", err
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d.xls", base, i))
	}
}

// NeedsCheck 结果是否需要用户核对（有任何警告：隐藏跳过、编码推断、
// 裁剪、图片没嵌入等）。需检查不计入完整成功（M04）。
func (r ConvertResult) NeedsCheck() bool { return len(r.Warnings) > 0 }

// resultMessage 汇总文案：完成/需检查/失败互斥计数；需检查和失败的
// 明细永远全列（H06：第 21 个之后的警告不消失），只有无警告的
// 已完成明细最多列 20 个。混批不说「全部转换完成」。
func resultMessage(results []ConvertResult, failures []string) string {
	var done, check []ConvertResult
	for _, r := range results {
		if r.NeedsCheck() {
			check = append(check, r)
		} else {
			done = append(done, r)
		}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("已完成 %d 个，需检查 %d 个，失败 %d 个。", len(done), len(check), len(failures)))
	writeOne := func(r ConvertResult) {
		b.WriteString(fmt.Sprintf("\n%s\n  → %s（%d 张表，%d 行", filepath.Base(r.Source), r.Output, r.Sheets, r.Rows))
		if r.Images > 0 {
			b.WriteString(fmt.Sprintf("，嵌入图片 %d 张", r.Images))
		}
		b.WriteString("）")
		for _, warn := range r.Warnings {
			b.WriteString("\n  注意：" + warn)
		}
	}
	if len(check) > 0 {
		b.WriteString("\n\n需检查的（已生成，请核对后再用）：")
		for _, r := range check {
			writeOne(r)
		}
	}
	if len(done) > 0 {
		b.WriteString("\n\n已完成的：")
		shown := done
		if len(shown) > 20 {
			shown = shown[:20]
		}
		for _, r := range shown {
			writeOne(r)
		}
		if len(done) > len(shown) {
			b.WriteString(fmt.Sprintf("\n…其余 %d 个已完成文件未逐个列出（无警告）", len(done)-len(shown)))
		}
	}
	if len(failures) > 0 {
		// 保存失败可能留残件，不承诺未生成文件
		b.WriteString("\n\n失败的：")
		for _, f := range failures {
			b.WriteString("\n" + f)
		}
	}
	return b.String()
}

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
	tables, warnings, err := parseHTMLTables(data, filepath.Dir(path))
	if err != nil {
		return ConvertResult{}, err
	}
	sheets := prepareSheets(tables, &warnings)
	workbook := buildWorkbook(sheets, &warnings)
	xlsData := writeCFB(workbook)

	output := uniqueOutputPath(path, outputDir)
	if err := os.WriteFile(output, xlsData, 0644); err != nil {
		return ConvertResult{}, fmt.Errorf("保存失败，看看输出文件夹是不是只读")
	}
	res := ConvertResult{
		Source:   path,
		Output:   output,
		Sheets:   len(sheets),
		Warnings: warnings,
	}
	for _, sl := range sheets {
		res.Rows += sl.table.RowCount
		res.Images += len(sl.images)
	}
	return res, nil
}

// uniqueOutputPath 同名 .xls；outputDir 为空用源文件目录。已存在则加 -1、-2，不覆盖旧文件
func uniqueOutputPath(source, outputDir string) string {
	dir := outputDir
	if dir == "" {
		dir = filepath.Dir(source)
	}
	base := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	candidate := filepath.Join(dir, base+".xls")
	for i := 1; ; i++ {
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d.xls", base, i))
	}
}

func resultMessage(results []ConvertResult, failures []string) string {
	var b strings.Builder
	if len(results) > 0 {
		b.WriteString(fmt.Sprintf("转换完成，共 %d 个文件：\n", len(results)))
		shown := results
		if len(shown) > 20 {
			shown = shown[:20]
		}
		for _, r := range shown {
			b.WriteString(fmt.Sprintf("\n%s\n  → %s（%d 张表，%d 行", filepath.Base(r.Source), r.Output, r.Sheets, r.Rows))
			if r.Images > 0 {
				b.WriteString(fmt.Sprintf("，嵌入图片 %d 张", r.Images))
			}
			b.WriteString("）")
			for _, warn := range r.Warnings {
				b.WriteString("\n  注意：" + warn)
			}
		}
		if len(results) > len(shown) {
			b.WriteString(fmt.Sprintf("\n…等共 %d 个文件，全部转换完成", len(results)))
		}
	}
	if len(failures) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("没转成的：")
		for _, f := range failures {
			b.WriteString("\n" + f)
		}
	}
	return b.String()
}

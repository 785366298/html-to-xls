//go:build !windows

package main

import "fmt"

// 非 Windows（开发测试用）：命令行模式
func runApp(paths []string, outputDir string) int {
	if len(paths) == 0 {
		fmt.Println("用法：html2xls [-o 输出目录] <文件.html> [更多文件或文件夹...]")
		fmt.Println("不指定输出目录时，保存到 html 文件同目录")
		return 0
	}
	results, failures := convertPaths(paths, outputDir)
	fmt.Println(resultMessage(results, failures))
	if len(failures) > 0 && len(results) == 0 {
		return 1
	}
	return 0
}

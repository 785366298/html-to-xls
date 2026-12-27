# html转xls工具

把 HTML 文件里的表格转成真正的 Excel `.xls` 文件（BIFF8 格式，不是把 html 改后缀），
Excel / WPS 打开不会弹格式警告。二维码等图片会嵌进表格。

免安装，单个 Windows exe，不联网。

## 下载

到 [Releases](../../releases) 下载 `html-to-xls.exe`，双击打开主窗口即可。

## 用法

1. 双击打开主窗口，把 html 文件拖进上方蓝色虚线框
   （也可以拖整个文件夹，或点「添加文件」多选）。
2. 输出目录默认与 html 文件同目录；点「选择文件夹」可改，
   点「默认目录」恢复默认。
3. 点「开始转换」，转完弹窗告诉你保存位置。

同名 xls 已存在时不会覆盖，自动存成 `xxx-1.xls`、`xxx-2.xls`……

## 功能

- 每张 HTML 表格变成一张工作表，表名取表格标题/页面标题
- 表头蓝底白字加粗并冻结；合并单元格、换行、链接保留
- 图片嵌入：网页内嵌图（data:image，如二维码）、本地 png/jpg/gif/bmp；
  网络图片不下载，保留替代文字并提醒
- 单元格按文字保存：编号、UUID、密钥、开头带 0 的数字不会被 Excel 改掉
- 中文编码自动识别（UTF-8 / GBK / GB18030 / Big5 等）
- 行列超过 .xls 上限（65536 行 / 256 列）自动拆表或提醒

## 从源码编译

需要 Go 1.26+：

```sh
cd src
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../html-to-xls.exe .
```

非 Windows 上是命令行模式：`html2xls [-o 输出目录] 文件.html ...`

## 注意

如果 html 里有密钥、二维码等敏感内容，转出的 xls 里同样有，
请当敏感文件保管，不要随手转发。

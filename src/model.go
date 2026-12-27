package main

// 数据模型：HTML 表格解析结果 -> 工作表布局 -> BIFF8 .xls

type ImageRef struct {
	Data     []byte // 原始图片字节（PNG/JPEG）或 DIB 数据（BMP 转换后）
	Kind     string // png / jpeg / dib
	Width    int    // 原始像素宽
	Height   int    // 原始像素高
	DispW    int    // 显示宽（像素），0 表示按原始尺寸缩放
	DispH    int    // 显示高（像素）
	Alt      string
	blipIdx  int // 写入时分配的图片库编号（1 起）
	dispWPx  int // 布局后实际显示宽
	dispHPx  int // 布局后实际显示高
	stackOff int // 同一单元格多图时纵向偏移（像素）
}

type Cell struct {
	Text    string
	Header  bool
	Bold    bool
	Align   string // "" / left / center / right
	Images  []*ImageRef
	ColSpan int
	RowSpan int
}

type PlacedCell struct {
	Row, Col int
	Cell     *Cell
}

type Merge struct {
	R1, R2, C1, C2 int // 含端点
}

type Table struct {
	Name       string
	Cells      []PlacedCell
	RowCount   int
	ColCount   int
	Merges     []Merge
	HeaderRows int // 开头连续的表头行数（整行 th）
}

type ConvertResult struct {
	Source   string
	Output   string
	Sheets   int
	Rows     int
	Images   int
	Warnings []string
}

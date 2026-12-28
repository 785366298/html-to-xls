//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Windows 主窗口 v1.3.2：拖放区 + 状态列表 + 保存到一行 + 蓝色主按钮。
// 逐行保留源/状态/实际输出/原因；成功不弹窗，结果留在窗口里。

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procMessageBoxW        = user32.NewProc("MessageBoxW")
	procSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	procGetOpenFileNameW   = comdlg32.NewProc("GetOpenFileNameW")
	procRegisterClassExW   = user32.NewProc("RegisterClassExW")
	procCreateWindowExW    = user32.NewProc("CreateWindowExW")
	procDefWindowProcW     = user32.NewProc("DefWindowProcW")
	procShowWindow         = user32.NewProc("ShowWindow")
	procUpdateWindow       = user32.NewProc("UpdateWindow")
	procGetMessageW        = user32.NewProc("GetMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessageW   = user32.NewProc("DispatchMessageW")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procPostMessageW       = user32.NewProc("PostMessageW")
	procSendMessageW       = user32.NewProc("SendMessageW")
	procSetWindowTextW     = user32.NewProc("SetWindowTextW")
	procGetWindowTextW     = user32.NewProc("GetWindowTextW")
	procGetWindowTextLenW  = user32.NewProc("GetWindowTextLengthW")
	procEnableWindow       = user32.NewProc("EnableWindow")
	procMoveWindow         = user32.NewProc("MoveWindow")
	procGetClientRect      = user32.NewProc("GetClientRect")
	procBeginPaint         = user32.NewProc("BeginPaint")
	procEndPaint           = user32.NewProc("EndPaint")
	procFillRect           = user32.NewProc("FillRect")
	procDrawTextW          = user32.NewProc("DrawTextW")
	procDrawFocusRect      = user32.NewProc("DrawFocusRect")
	procLoadCursorW        = user32.NewProc("LoadCursorW")
	procLoadIconW          = user32.NewProc("LoadIconW")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procSetWindowLongPtrW  = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW    = user32.NewProc("CallWindowProcW")
	procGetParent          = user32.NewProc("GetParent")
	procIsDialogMessage    = user32.NewProc("IsDialogMessageW")
	procAdjustWindowRectEx = user32.NewProc("AdjustWindowRectEx")
	procDestroyWindow      = user32.NewProc("DestroyWindow")
	procSetTimer           = user32.NewProc("SetTimer")
	procKillTimer          = user32.NewProc("KillTimer")
	procInvalidateRect     = user32.NewProc("InvalidateRect")
	procGetDpiForSystem    = user32.NewProc("GetDpiForSystem")
	procGetDC              = user32.NewProc("GetDC")
	procReleaseDC          = user32.NewProc("ReleaseDC")
	procTrackMouseEvent    = user32.NewProc("TrackMouseEvent")
	procGetSysColor        = user32.NewProc("GetSysColor")
	procSystemParamsInfoW  = user32.NewProc("SystemParametersInfoW")

	procDragAcceptFiles = shell32.NewProc("DragAcceptFiles")
	procDragQueryFileW  = shell32.NewProc("DragQueryFileW")
	procDragFinish      = shell32.NewProc("DragFinish")
	procBrowseForFolder = shell32.NewProc("SHBrowseForFolderW")
	procGetPathFromID   = shell32.NewProc("SHGetPathFromIDListW")
	procOpenFolderSel   = shell32.NewProc("SHOpenFolderAndSelectItems")
	procILCreatePath    = shell32.NewProc("ILCreateFromPathW")
	procILFree          = shell32.NewProc("ILFree")

	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procCreatePen        = gdi32.NewProc("CreatePen")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procRectangle        = gdi32.NewProc("Rectangle")
	procMoveToEx         = gdi32.NewProc("MoveToEx")
	procLineTo           = gdi32.NewProc("LineTo")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procSetTextColor     = gdi32.NewProc("SetTextColor")
	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procGetStockObject   = gdi32.NewProc("GetStockObject")
	procGetDeviceCaps    = gdi32.NewProc("GetDeviceCaps")

	procCoInitializeEx  = ole32.NewProc("CoInitializeEx")
	procCoTaskMemFree   = ole32.NewProc("CoTaskMemFree")
	procGetModuleHandle = kernel32.NewProc("GetModuleHandleW")
	procRtlMoveMemory   = kernel32.NewProc("RtlMoveMemory")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsBorder           = 0x00800000
	wsVScroll          = 0x00200000
	wsTabStop          = 0x00010000
	wsClipSiblings     = 0x04000000
	wsExAcceptFiles    = 0x00000010

	bsPushButton = 0x00000000
	bsOwnerDraw  = 0x0000000B

	lbsNotify           = 0x00000001
	lbsHasStrings       = 0x00000040
	lbsNoIntegralHeight = 0x00000100

	esAutoHScroll = 0x00000080

	ssLeft        = 0x00000000
	ssCenterImage = 0x00000200
	ssNoPrefix    = 0x00000080

	wmCreate          = 0x0001
	wmDestroy         = 0x0002
	wmSize            = 0x0005
	wmPaint           = 0x000F
	wmClose           = 0x0010
	wmCommand         = 0x0111
	wmSetFont         = 0x0030
	wmGetMinMaxInfo   = 0x0024
	wmDrawItem        = 0x002B
	wmTimer           = 0x0113
	wmMouseMove       = 0x0200
	wmMouseLeave      = 0x02A3
	wmDropFiles       = 0x0233
	wmCtlColorEdit    = 0x0133
	wmCtlColorListBox = 0x0134
	wmCtlColorStatic  = 0x0138
	wmApp             = 0x8000
	wmConvertEvent    = wmApp + 1

	lbAddString     = 0x0180
	lbInsertString  = 0x0181
	lbDeleteString  = 0x0182
	lbResetContent  = 0x0184
	lbGetCurSel     = 0x0188
	lbSetCurSel     = 0x0186
	lbGetTopIndex   = 0x018E
	lbSetTopIndex   = 0x0197
	lbSetItemHeight = 0x01A0
	lbnSelChange    = 1
	lbnDblClk       = 2

	enSetFocus  = 0x0100
	enKillFocus = 0x0200
	enChange    = 0x0300

	odsSelected = 0x0001
	odsFocus    = 0x0010
	odsDisabled = 0x0004

	gwlpWndProc = -4

	idAdd     = 101
	idRemove  = 102
	idClear   = 103
	idChoose  = 104
	idDefault = 105
	idConvert = 106
	idList    = 107
	idEdit    = 108
	idOpen    = 109
	idTimer   = 1
)

// 颜色（COLORREF 为 BGR）
const (
	colText     = 0x0037291F // #1F2937
	colMuted    = 0x00746152 // #526174
	colBlue     = 0x00CC6630 // #3066CC
	colBlueHov  = 0x00B65927 // #2759B6
	colBlueDown = 0x00984A21 // #214A98
	colDisBg    = 0x00F0E9E4 // #E4E9F0
	colDisText  = 0x00857366 // #667385
	colGreen    = 0x00477316 // #167347
	colBrown    = 0x00005089 // #895000
	colRed      = 0x001823B4 // #B42318
	colBg       = 0x00FAF7F5 // #F5F7FA
	colDropBg   = 0x00FFF6F1 // #F1F6FF
	colSep      = 0x00E6DBD3 // #D3DBE6
	colWhite    = 0x00FFFFFF
)

const outputPlaceholder = "各自 HTML 所在文件夹"

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type browseInfo struct {
	Owner       uintptr
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Callback    uintptr
	Param       uintptr
	Image       int32
}

type drawItemStruct struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   uintptr
	HDC        uintptr
	RcItem     rect
	ItemData   uintptr
}

type trackMouseEvent struct {
	CbSize    uint32
	Flags     uint32
	HwndTrack uintptr
	HoverTime uint32
}

type highContrast struct {
	CbSize uint32
	Flags  uint32
	Scheme *uint16
}

// 每行状态
type rowState int

const (
	rowPending rowState = iota
	rowConverting
	rowDone
	rowCheck
	rowFailed
)

type fileRow struct {
	source   string
	state    rowState
	output   string // 实际生成文件（失败/未转为 ""）
	warnings []string
	errText  string
	sheets   int
	rows     int
	images   int
}

// 后台到 UI 的事件（缓冲通道交接，PostMessage 只唤醒，WM_TIMER 兜底）
type convertEvent struct {
	idx     int
	started bool
	done    bool // 整批结束
	result  ConvertResult
	errText string
}

type guiApp struct {
	instance   uintptr
	hwnd       uintptr
	dropZone   uintptr
	list       uintptr
	edit       uintptr
	detail     uintptr
	summary    uintptr
	subSummary uintptr
	count      uintptr
	outLabel   uintptr
	btnAdd     uintptr
	btnRemove  uintptr
	btnClear   uintptr
	btnChoose  uintptr
	btnDefault uintptr
	btnOpen    uintptr
	btnConvert uintptr

	rows          []fileRow
	converting    bool
	hasResults    bool
	dirty         bool // 清单已改或当前目录与上批不同，下一次处理全部
	listChanged   bool
	lastOutputDir string
	note          string
	events        chan convertEvent
	batchIndices  []int
	batchTotal    int
	batchDone     int
	currentName   string
	settingEdit   bool
	btnHover      bool
	highContrast  bool

	scale        float64
	minW, minH   int
	sepY         int
	summaryColor uintptr
	detailColor  uintptr

	font        uintptr // 11pt
	fontSmall   uintptr // 10pt
	fontSemi    uintptr // 11pt 600
	fontTitle   uintptr // 14pt 600
	fontBtn     uintptr // 12pt 600
	bgBrush     uintptr
	origList    uintptr
	origBtnProc uintptr
}

var app guiApp

// 窗口回调句柄常驻保存，避免被回收
var (
	wndProcCallback      = syscall.NewCallback(wndProc)
	dropZoneCallback     = syscall.NewCallback(dropZoneProc)
	listSubclassCallback = syscall.NewCallback(listSubclassProc)
	btnSubclassCallback  = syscall.NewCallback(btnSubclassProc)
)

func init() {
	procSetProcessDPIAware.Call()
}

// sc 把 96 DPI 逻辑坐标换算到当前 DPI
func (a *guiApp) sc(v int) int {
	return int(float64(v)*a.scale + 0.5)
}

func systemDPI() int {
	if procGetDpiForSystem.Find() == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi > 0 {
			return int(dpi)
		}
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc != 0 {
		dpi, _, _ := procGetDeviceCaps.Call(hdc, 88) // LOGPIXELSY
		procReleaseDC.Call(0, hdc)
		if dpi > 0 {
			return int(dpi)
		}
	}
	return 96
}

func runApp(paths []string, outputDir string) int {
	// 窗口和消息队列绑定创建它的系统线程。Go 调度器会把 goroutine
	// 换到别的线程上，不锁住的话过一会消息就没人处理，窗口未响应。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED
	instance, _, _ := procGetModuleHandle.Call(0)
	app.instance = instance
	app.scale = float64(systemDPI()) / 96.0
	if app.scale <= 0 {
		app.scale = 1
	}
	app.summaryColor = colText
	app.detailColor = colMuted
	// 高对比度时主按钮改用系统色
	hc := highContrast{}
	hc.CbSize = uint32(unsafe.Sizeof(hc))
	if ret, _, _ := procSystemParamsInfoW.Call(0x0042, uintptr(hc.CbSize), uintptr(unsafe.Pointer(&hc)), 0); ret != 0 {
		app.highContrast = hc.Flags&0x00000001 != 0 // HCF_HIGHCONTRASTON
	}
	cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW
	icon, _, _ := procLoadIconW.Call(0, 32512)     // IDI_APPLICATION
	app.bgBrush, _, _ = procCreateSolidBrush.Call(colBg)
	app.font = createFontPt(11, 400)
	app.fontSmall = createFontPt(10, 400)
	app.fontSemi = createFontPt(11, 600)
	app.fontTitle = createFontPt(14, 600)
	app.fontBtn = createFontPt(12, 600)

	mainClass := wndClassEx{
		Style:      0x0003, // CS_HREDRAW | CS_VREDRAW
		WndProc:    wndProcCallback,
		Instance:   instance,
		Icon:       icon,
		Cursor:     cursor,
		Background: app.bgBrush,
		ClassName:  utf16Ptr("Html2XlsMainWindow"),
		IconSm:     icon,
	}
	mainClass.Size = uint32(unsafe.Sizeof(mainClass))
	if ret, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&mainClass))); ret == 0 {
		messageBox(0, "窗口创建失败", true)
		return 1
	}
	dropClass := wndClassEx{
		Style:      0x0003,
		WndProc:    dropZoneCallback,
		Instance:   instance,
		Cursor:     cursor,
		Background: app.bgBrush,
		ClassName:  utf16Ptr("Html2XlsDropZone"),
	}
	dropClass.Size = uint32(unsafe.Sizeof(dropClass))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&dropClass)))

	// 客户区 800x552 基准，最小客户区 660x450，换算外框
	winW, winH := outerSize(800, 552)
	app.minW, app.minH = outerSize(660, 450)
	screenW, _, _ := procGetSystemMetrics.Call(0)
	screenH, _, _ := procGetSystemMetrics.Call(1)
	x := (int(screenW) - winW) / 2
	y := (int(screenH) - winH) / 2
	hwnd, _, _ := procCreateWindowExW.Call(
		wsExAcceptFiles,
		uintptr(unsafe.Pointer(utf16Ptr("Html2XlsMainWindow"))),
		uintptr(unsafe.Pointer(utf16Ptr("html转xls工具 v1.3.2"))),
		wsOverlappedWindow,
		uintptr(x), uintptr(y), uintptr(winW), uintptr(winH),
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		messageBox(0, "窗口创建失败", true)
		return 1
	}
	app.hwnd = hwnd
	procShowWindow.Call(hwnd, 5) // SW_SHOW
	procUpdateWindow.Call(hwnd)

	if outputDir != "" {
		app.setOutputDir(outputDir)
	}
	if len(paths) > 0 {
		app.addPaths(paths)
	}
	app.refreshAll()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		if ret, _, _ := procIsDialogMessage.Call(hwnd, uintptr(unsafe.Pointer(&m))); ret == 0 {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	return 0
}

// outerSize 逻辑客户区尺寸 -> 外框尺寸
func outerSize(clientW, clientH int) (int, int) {
	rc := rect{0, 0, int32(app.sc(clientW)), int32(app.sc(clientH))}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), wsOverlappedWindow, 0, wsExAcceptFiles)
	return int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}

func createFontPt(pt, weight int) uintptr {
	height := -int(float64(pt)*app.scale*96.0/72.0 + 0.5)
	font, _, _ := procCreateFontW.Call(
		uintptr(height), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei"))),
	)
	return font
}

func createControl(class, text string, style uint32, id int, parent, font uintptr) uintptr {
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr(class))),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(style|wsChild|wsVisible),
		0, 0, 10, 10,
		parent, uintptr(id), app.instance, 0,
	)
	if hwnd != 0 && font != 0 {
		procSendMessageW.Call(hwnd, wmSetFont, font, 1)
	}
	return hwnd
}

func (a *guiApp) createControls(hwnd uintptr) {
	a.settingEdit = true
	// 创建顺序即 Tab 顺序：添加、列表、移除、清空、路径、选择、恢复、定位、开始
	a.dropZone = createControl("Html2XlsDropZone", "", wsClipSiblings, 111, hwnd, a.font)
	a.btnAdd = createControl("BUTTON", "添加文件", bsPushButton|wsTabStop|wsClipSiblings, idAdd, hwnd, a.fontSmall)
	a.list = createControl("LISTBOX", "", lbsNotify|lbsHasStrings|lbsNoIntegralHeight|wsBorder|wsVScroll|wsTabStop, idList, hwnd, a.font)
	a.btnRemove = createControl("BUTTON", "移除选中", bsPushButton|wsTabStop, idRemove, hwnd, a.fontSmall)
	a.btnClear = createControl("BUTTON", "清空", bsPushButton|wsTabStop, idClear, hwnd, a.fontSmall)
	a.edit = createControl("EDIT", outputPlaceholder, esAutoHScroll|wsBorder|wsTabStop, idEdit, hwnd, a.font)
	a.btnChoose = createControl("BUTTON", "选择文件夹", bsPushButton|wsTabStop, idChoose, hwnd, a.fontSmall)
	a.btnDefault = createControl("BUTTON", "恢复默认", bsPushButton|wsTabStop, idDefault, hwnd, a.fontSmall)
	a.btnOpen = createControl("BUTTON", "打开所在文件夹", bsPushButton|wsTabStop, idOpen, hwnd, a.fontSmall)
	a.btnConvert = createControl("BUTTON", "开始转换", bsOwnerDraw|wsTabStop, idConvert, hwnd, a.fontBtn)
	a.count = createControl("STATIC", "文件 0", ssLeft|ssCenterImage|ssNoPrefix, 110, hwnd, a.fontSemi)
	a.detail = createControl("STATIC", "", ssLeft|ssCenterImage|ssNoPrefix, 112, hwnd, a.fontSmall)
	a.outLabel = createControl("STATIC", "保存到", ssLeft|ssCenterImage|ssNoPrefix, 113, hwnd, a.fontSemi)
	a.summary = createControl("STATIC", "", ssLeft|ssCenterImage|ssNoPrefix, 114, hwnd, a.fontSemi)
	a.subSummary = createControl("STATIC", "", ssLeft|ssCenterImage|ssNoPrefix, 115, hwnd, a.fontSmall)
	a.settingEdit = false

	procSendMessageW.Call(a.list, lbSetItemHeight, 0, uintptr(a.sc(26)))
	procDragAcceptFiles.Call(hwnd, 1)
	procDragAcceptFiles.Call(a.dropZone, 1)
	procDragAcceptFiles.Call(a.list, 1)
	// 子类化列表框转发拖放；子类化主按钮跟踪悬停
	gwlpIndex := gwlpWndProc
	orig, _, _ := procSetWindowLongPtrW.Call(a.list, uintptr(int64(gwlpIndex)), listSubclassCallback)
	a.origList = orig
	origBtn, _, _ := procSetWindowLongPtrW.Call(a.btnConvert, uintptr(int64(gwlpIndex)), btnSubclassCallback)
	a.origBtnProc = origBtn
}

// layout 按 v1.3 规格（96 DPI 逻辑坐标）重排
func (a *guiApp) layout() {
	if a.list == 0 || a.btnConvert == 0 {
		return
	}
	var rc rect
	procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	sc := a.sc
	move := func(hwnd uintptr, x, y, cw, ch int) {
		if cw < 10 {
			cw = 10
		}
		if ch < 10 {
			ch = 10
		}
		procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(cw), uintptr(ch), 1)
	}
	move(a.dropZone, sc(20), sc(16), w-sc(40), sc(80))
	move(a.btnAdd, w-sc(164), sc(38), sc(128), sc(36))
	move(a.count, sc(20), sc(108), w-sc(266), sc(32))
	move(a.btnRemove, w-sc(234), sc(108), sc(112), sc(32))
	move(a.btnClear, w-sc(114), sc(108), sc(94), sc(32))
	listH := h - sc(324)
	if listH < sc(126) {
		listH = sc(126)
	}
	move(a.list, sc(20), sc(148), w-sc(40), listH)
	move(a.detail, sc(20), h-sc(170), w-sc(40), sc(22))
	move(a.outLabel, sc(20), h-sc(138), sc(72), sc(34))
	move(a.edit, sc(100), h-sc(138), w-sc(344), sc(34))
	move(a.btnChoose, w-sc(236), h-sc(138), sc(112), sc(34))
	move(a.btnDefault, w-sc(116), h-sc(138), sc(96), sc(34))
	a.sepY = h - sc(92)
	move(a.summary, sc(20), h-sc(76), w-sc(376), sc(24))
	move(a.subSummary, sc(20), h-sc(50), w-sc(376), sc(22))
	move(a.btnOpen, w-sc(344), h-sc(70), sc(152), sc(36))
	move(a.btnConvert, w-sc(180), h-sc(76), sc(160), sc(48))
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmCreate:
		app.hwnd = hwnd
		app.createControls(hwnd)
		app.layout()
		app.refreshAll()
		return 0
	case wmSize:
		if wParam != 1 { // SIZE_MINIMIZED 时跳过
			app.layout()
		}
		return 0
	case wmGetMinMaxInfo:
		// MINMAXINFO.MinTrackSize 在偏移 24 处
		minTrack := point{int32(app.minW), int32(app.minH)}
		procRtlMoveMemory.Call(lParam+24, uintptr(unsafe.Pointer(&minTrack)), 8)
		return 0
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		var rc rect
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		pen, _, _ := procCreatePen.Call(0, 1, colSep) // PS_SOLID
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		procMoveToEx.Call(hdc, uintptr(app.sc(20)), uintptr(app.sepY), 0)
		procLineTo.Call(hdc, uintptr(int(rc.Right)-app.sc(20)), uintptr(app.sepY))
		procSelectObject.Call(hdc, oldPen)
		procDeleteObject.Call(pen)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmClose:
		if app.converting {
			if !confirmBox(hwnd, "正在转换，现在退出可能留下不完整文件，仍要退出吗？") {
				return 0
			}
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmCommand:
		id := int(wParam & 0xFFFF)
		notify := int(wParam >> 16)
		switch id {
		case 1: // IDOK：回车触发主按钮
			app.startConvert()
		case idAdd:
			if !app.converting {
				if files, ok := pickFiles(hwnd); ok {
					app.addPaths(files)
				}
			}
		case idRemove:
			app.removeSelected()
		case idClear:
			app.clearFiles()
		case idChoose:
			if !app.converting {
				if dir, ok := pickFolder(hwnd); ok {
					app.setOutputDir(dir)
					app.markDirty()
					app.note = "保存到：" + dir
					app.refreshAll()
				}
			}
		case idDefault:
			if !app.converting {
				app.setOutputDir("")
				app.markDirty()
				app.note = "已恢复默认：各自 HTML 所在文件夹"
				app.refreshAll()
			}
		case idOpen:
			app.openSelectedFolder()
		case idConvert:
			app.startConvert()
		case idList:
			if notify == lbnSelChange {
				app.refreshDetail()
				app.refreshButtons()
			}
			if notify == lbnDblClk {
				app.showRowDetail()
			}
		case idEdit:
			if notify == enSetFocus && app.editText() == outputPlaceholder {
				app.settingEdit = true
				procSetWindowTextW.Call(app.edit, uintptr(unsafe.Pointer(utf16Ptr(""))))
				app.settingEdit = false
			}
			if notify == enKillFocus && strings.TrimSpace(app.editText()) == "" {
				app.settingEdit = true
				procSetWindowTextW.Call(app.edit, uintptr(unsafe.Pointer(utf16Ptr(outputPlaceholder))))
				app.settingEdit = false
				app.refreshButtons()
			}
			if notify == enChange && !app.settingEdit && !app.converting {
				app.markDirty()
				app.refreshButtons()
				app.refreshSummary()
			}
		}
		return 0
	case wmDropFiles:
		paths := droppedPaths(wParam)
		procDragFinish.Call(wParam) // 忙时也必须释放句柄
		app.addPaths(paths)
		return 0
	case wmConvertEvent, wmTimer:
		app.drainEvents()
		return 0
	case wmDrawItem:
		var dis drawItemStruct
		procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&dis)), lParam, unsafe.Sizeof(dis))
		if dis.CtlID == idConvert {
			app.drawMainButton(&dis)
			return 1
		}
		return 0
	case wmCtlColorStatic, wmCtlColorEdit, wmCtlColorListBox:
		hdc := wParam
		procSetBkMode.Call(hdc, 1) // TRANSPARENT
		switch message {
		case wmCtlColorEdit:
			if app.editText() == outputPlaceholder {
				procSetTextColor.Call(hdc, colMuted)
			} else {
				procSetTextColor.Call(hdc, colText)
			}
			white, _, _ := procGetStockObject.Call(0) // WHITE_BRUSH
			return white
		case wmCtlColorListBox:
			procSetTextColor.Call(hdc, colText)
			white, _, _ := procGetStockObject.Call(0)
			return white
		default:
			color := uintptr(colText)
			switch lParam {
			case app.summary:
				color = app.summaryColor
			case app.detail:
				color = app.detailColor
			case app.subSummary:
				color = colMuted
			}
			procSetTextColor.Call(hdc, color)
			return app.bgBrush
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func dropZoneProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		var rc rect
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		brush, _, _ := procCreateSolidBrush.Call(colDropBg)
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
		procDeleteObject.Call(brush)
		// 1px 蓝色虚线边框（L07：选回旧笔再释放）
		pen, _, _ := procCreatePen.Call(1, 1, colBlue) // PS_DASH, 1px
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		nullBrush, _, _ := procGetStockObject.Call(5) // NULL_BRUSH
		oldBrush, _, _ := procSelectObject.Call(hdc, nullBrush)
		inset := int32(app.sc(2))
		procRectangle.Call(hdc, uintptr(rc.Left+inset), uintptr(rc.Top+inset), uintptr(rc.Right-inset), uintptr(rc.Bottom-inset))
		procSelectObject.Call(hdc, oldPen)
		procSelectObject.Call(hdc, oldBrush)
		procDeleteObject.Call(pen)
		// 标题与说明（左对齐，给右侧添加按钮留位）
		procSetBkMode.Call(hdc, 1)
		procSetTextColor.Call(hdc, colBlue)
		oldFont, _, _ := procSelectObject.Call(hdc, app.fontTitle)
		title := "拖入 HTML 文件或文件夹"
		if len(app.rows) > 0 {
			title = "继续拖入文件或文件夹"
		}
		titleRect := rect{rc.Left + int32(app.sc(20)), rc.Top + int32(app.sc(11)), rc.Right - int32(app.sc(160)), rc.Top + int32(app.sc(41))}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16Ptr(title))), uintptr(^uint(0)), uintptr(unsafe.Pointer(&titleRect)), 0x0020) // SINGLELINE
		procSelectObject.Call(hdc, app.fontSmall)
		procSetTextColor.Call(hdc, colMuted)
		subRect := rect{rc.Left + int32(app.sc(20)), rc.Top + int32(app.sc(42)), rc.Right - int32(app.sc(160)), rc.Top + int32(app.sc(64))}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16Ptr("支持 .html / .htm，文件夹只取当前层"))), uintptr(^uint(0)), uintptr(unsafe.Pointer(&subRect)), 0x0020)
		procSelectObject.Call(hdc, oldFont)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmDropFiles:
		parent, _, _ := procGetParent.Call(hwnd)
		procSendMessageW.Call(parent, wmDropFiles, wParam, lParam)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func listSubclassProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if message == wmDropFiles {
		parent, _, _ := procGetParent.Call(hwnd)
		procSendMessageW.Call(parent, wmDropFiles, wParam, lParam)
		return 0
	}
	ret, _, _ := procCallWindowProcW.Call(app.origList, hwnd, uintptr(message), wParam, lParam)
	return ret
}

func btnSubclassProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmMouseMove:
		if !app.btnHover {
			app.btnHover = true
			tme := trackMouseEvent{CbSize: uint32(unsafe.Sizeof(trackMouseEvent{})), Flags: 0x00000002, HwndTrack: hwnd} // TME_LEAVE
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			procInvalidateRect.Call(hwnd, 0, 0)
		}
	case wmMouseLeave:
		app.btnHover = false
		procInvalidateRect.Call(hwnd, 0, 0)
	}
	ret, _, _ := procCallWindowProcW.Call(app.origBtnProc, hwnd, uintptr(message), wParam, lParam)
	return ret
}

// drawMainButton 蓝色自绘主按钮
func (a *guiApp) drawMainButton(dis *drawItemStruct) {
	hdc := dis.HDC
	rc := dis.RcItem
	disabled := dis.ItemState&odsDisabled != 0
	pressed := dis.ItemState&odsSelected != 0
	var bg, fg uintptr
	if a.highContrast {
		// 高对比度：服从系统色
		bg, _, _ = procGetSysColor.Call(15) // COLOR_BTNFACE
		if disabled {
			fg, _, _ = procGetSysColor.Call(17) // COLOR_GRAYTEXT
		} else {
			fg, _, _ = procGetSysColor.Call(18) // COLOR_BTNTEXT
		}
	} else {
		switch {
		case disabled:
			bg, fg = colDisBg, colDisText
		case pressed:
			bg, fg = colBlueDown, colWhite
		case a.btnHover:
			bg, fg = colBlueHov, colWhite
		default:
			bg, fg = colBlue, colWhite
		}
	}
	brush, _, _ := procCreateSolidBrush.Call(bg)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
	procDeleteObject.Call(brush)
	procSetBkMode.Call(hdc, 1)
	procSetTextColor.Call(hdc, fg)
	oldFont, _, _ := procSelectObject.Call(hdc, a.fontBtn)
	text := windowText(dis.HwndItem)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16Ptr(text))), uintptr(^uint(0)),
		uintptr(unsafe.Pointer(&rc)), 0x0001|0x0004|0x0020) // CENTER|VCENTER|SINGLELINE
	procSelectObject.Call(hdc, oldFont)
	if dis.ItemState&odsFocus != 0 && !disabled {
		focus := rect{rc.Left + 3, rc.Top + 3, rc.Right - 3, rc.Bottom - 3}
		procDrawFocusRect.Call(hdc, uintptr(unsafe.Pointer(&focus)))
	}
}

func windowText(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLenW.Call(hwnd)
	buf := make([]uint16, length+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func droppedPaths(hDrop uintptr) []string {
	count, _, _ := procDragQueryFileW.Call(hDrop, uintptr(0xFFFFFFFF), 0, 0)
	var paths []string
	for i := 0; i < int(count); i++ {
		length, _, _ := procDragQueryFileW.Call(hDrop, uintptr(i), 0, 0)
		buf := make([]uint16, length+1)
		procDragQueryFileW.Call(hDrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		paths = append(paths, syscall.UTF16ToString(buf))
	}
	return paths
}

// ---------- 列表与状态 ----------

func (a *guiApp) selectedIndex() int {
	if a.list == 0 {
		return -1
	}
	sel, _, _ := procSendMessageW.Call(a.list, lbGetCurSel, 0, 0)
	idx := int(int32(sel))
	if idx < 0 || idx >= len(a.rows) {
		return -1
	}
	return idx
}

// rowLabel 文件名（同名时带父目录简称防混淆）
func (a *guiApp) rowLabel(i int) string {
	base := filepath.Base(a.rows[i].source)
	for j, r := range a.rows {
		if j != i && strings.EqualFold(filepath.Base(r.source), base) {
			return filepath.Base(filepath.Dir(a.rows[i].source)) + "/" + base
		}
	}
	return base
}

func (a *guiApp) rowText(i int) string {
	r := a.rows[i]
	name := a.rowLabel(i)
	switch r.state {
	case rowConverting:
		return "[转换中] " + name
	case rowDone:
		return "[已完成] " + name + " → " + filepath.Base(r.output)
	case rowCheck:
		return "[需检查] " + name + " → " + filepath.Base(r.output)
	case rowFailed:
		return "[失败] " + name + " · " + shortReason(r.errText)
	default:
		return "[等待] " + name
	}
}

func shortReason(s string) string {
	runes := []rune(s)
	if len(runes) > 40 {
		return string(runes[:40]) + "…"
	}
	return s
}

// updateRow 原地替换一行文字，保存选择和首个可见行
func (a *guiApp) updateRow(i int) {
	if a.list == 0 || i < 0 || i >= len(a.rows) {
		return
	}
	sel := a.selectedIndex()
	top, _, _ := procSendMessageW.Call(a.list, lbGetTopIndex, 0, 0)
	procSendMessageW.Call(a.list, lbDeleteString, uintptr(i), 0)
	procSendMessageW.Call(a.list, lbInsertString, uintptr(i), uintptr(unsafe.Pointer(utf16Ptr(a.rowText(i)))))
	if sel >= 0 {
		procSendMessageW.Call(a.list, lbSetCurSel, uintptr(sel), 0)
	}
	procSendMessageW.Call(a.list, lbSetTopIndex, top, 0)
}

func (a *guiApp) rebuildList(sel int) {
	if a.list == 0 {
		return
	}
	procSendMessageW.Call(a.list, lbResetContent, 0, 0)
	for i := range a.rows {
		procSendMessageW.Call(a.list, lbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(a.rowText(i)))))
	}
	if sel >= 0 && sel < len(a.rows) {
		procSendMessageW.Call(a.list, lbSetCurSel, uintptr(sel), 0)
	}
	procInvalidateRect.Call(a.dropZone, 0, 1)
}

func (a *guiApp) markDirty() {
	a.note = ""
	a.dirty = a.hasResults && (a.listChanged || a.outputDir() != a.lastOutputDir)
}

func (a *guiApp) addPaths(paths []string) {
	if a.converting {
		a.note = "转换中，新拖入的文件未添加"
		a.refreshSummary()
		return
	}
	files, failures := expandPaths(paths)
	added, ignored, dup := 0, 0, 0
	existing := map[string]bool{}
	for _, r := range a.rows {
		existing[strings.ToLower(r.source)] = true
	}
	for _, f := range files {
		if !isHTMLFile(f) {
			ignored++
			continue
		}
		if existing[strings.ToLower(f)] {
			dup++
			continue
		}
		existing[strings.ToLower(f)] = true
		a.rows = append(a.rows, fileRow{source: f, state: rowPending})
		added++
	}
	if added > 0 {
		a.listChanged = true
		a.markDirty()
	}
	sel := a.selectedIndex()
	if sel < 0 && len(a.rows) > 0 {
		sel = len(a.rows) - added
		if sel < 0 {
			sel = 0
		}
	}
	a.rebuildList(sel)
	var notes []string
	if added > 0 {
		notes = append(notes, fmt.Sprintf("已添加 %d 个文件", added))
	}
	if dup > 0 {
		notes = append(notes, fmt.Sprintf("%d 个重复已跳过", dup))
	}
	if ignored > 0 {
		notes = append(notes, fmt.Sprintf("%d 个非 html 文件已忽略", ignored))
	}
	notes = append(notes, failures...)
	a.note = strings.Join(notes, "；")
	a.refreshAll()
}

func (a *guiApp) removeSelected() {
	if a.converting {
		return
	}
	idx := a.selectedIndex()
	if idx < 0 {
		a.note = "先在列表里选中要移除的文件"
		a.refreshSummary()
		return
	}
	a.rows = append(a.rows[:idx], a.rows[idx+1:]...)
	a.listChanged = true
	a.markDirty()
	sel := idx
	if sel >= len(a.rows) {
		sel = len(a.rows) - 1
	}
	a.rebuildList(sel)
	a.note = "已移除选中文件"
	a.refreshAll()
}

func (a *guiApp) clearFiles() {
	if a.converting {
		return
	}
	a.rows = nil
	a.hasResults = false
	a.dirty = false
	a.listChanged = false
	a.rebuildList(-1)
	a.note = "列表已清空"
	a.refreshAll()
}

func (a *guiApp) counts() (done, check, failed, pending int) {
	for _, r := range a.rows {
		switch r.state {
		case rowDone:
			done++
		case rowCheck:
			check++
		case rowFailed:
			failed++
		default:
			pending++
		}
	}
	return
}

func (a *guiApp) refreshAll() {
	if a.list == 0 {
		return
	}
	procSetWindowTextW.Call(a.count, uintptr(unsafe.Pointer(utf16Ptr(fmt.Sprintf("文件 %d", len(a.rows))))))
	a.refreshButtons()
	a.refreshSummary()
	a.refreshDetail()
}

func (a *guiApp) refreshButtons() {
	if a.list == 0 {
		return
	}
	enable := func(hwnd uintptr, on bool) {
		v := uintptr(0)
		if on {
			v = 1
		}
		procEnableWindow.Call(hwnd, v)
	}
	busy := a.converting
	sel := a.selectedIndex()
	enable(a.btnAdd, !busy)
	enable(a.btnRemove, !busy && sel >= 0)
	enable(a.btnClear, !busy && len(a.rows) > 0)
	enable(a.edit, !busy)
	enable(a.btnChoose, !busy)
	enable(a.btnDefault, !busy && a.outputDir() != "")
	enable(a.btnOpen, !busy && sel >= 0 && a.rows[sel].output != "")
	enable(a.btnConvert, !busy && len(a.rows) > 0)
	// 主按钮文字：重试失败 / 再次转换 / 开始转换
	text := "开始转换"
	if busy {
		text = "转换中…"
	} else if a.hasResults && !a.dirty {
		_, _, failed, _ := a.counts()
		if failed > 0 {
			text = fmt.Sprintf("重试失败 %d", failed)
		} else {
			text = "再次转换"
		}
	}
	if windowText(a.btnConvert) != text {
		procSetWindowTextW.Call(a.btnConvert, uintptr(unsafe.Pointer(utf16Ptr(text))))
	}
	procInvalidateRect.Call(a.btnConvert, 0, 0)
}

func (a *guiApp) refreshSummary() {
	if a.summary == 0 {
		return
	}
	done, check, failed, pending := a.counts()
	var text, sub string
	color := uintptr(colText)
	switch {
	case a.converting:
		text = fmt.Sprintf("正在转换 %d/%d", min(a.batchDone+1, a.batchTotal), a.batchTotal)
		if a.currentName != "" {
			text += " · " + a.currentName
		}
		color = colBlue
		sub = fmt.Sprintf("已处理 %d 个", a.batchDone)
	case len(a.rows) == 0:
		text = "添加文件后即可转换"
		sub = "默认各存原目录，同名加 -1"
	case !a.hasResults:
		text = fmt.Sprintf("文件 %d 个，点「开始转换」", len(a.rows))
		sub = "默认各存原目录，同名加 -1"
	default:
		switch {
		case failed > 0 && check == 0 && done == 0:
			text = fmt.Sprintf("失败 %d 个", failed)
			color = colRed
		case check > 0 && failed == 0 && done == 0:
			text = fmt.Sprintf("已生成，%d 个需检查", check)
			color = colBrown
		case done > 0 && check == 0 && failed == 0 && pending == 0:
			text = fmt.Sprintf("已生成 %d 个文件", done)
			color = colGreen
		default:
			text = fmt.Sprintf("完成 %d · 需检查 %d · 失败 %d", done, check, failed)
			if pending > 0 {
				text += fmt.Sprintf(" · 待转换 %d", pending)
			}
			switch {
			case failed > 0:
				color = colRed
			case check > 0:
				color = colBrown
			default:
				color = colGreen
			}
		}
		images := 0
		for _, r := range a.rows {
			images += r.images
		}
		switch {
		case a.dirty:
			sub = "下一次将处理全部当前文件"
		case images > 0:
			sub = "含图片，转发前请核对二维码"
		default:
			sub = "选中一行可查看原因和实际位置"
		}
	}
	if !a.hasResults && !a.converting && a.outputDir() != "" {
		sub = "保存到所选目录，同名加 -1"
	}
	// 清单或路径改变时旧提示由 markDirty 清掉。新发生的跳过或定位失败仍应可见。
	if a.note != "" {
		if a.dirty && a.hasResults && !a.converting {
			sub += " · " + a.note
		} else {
			sub = a.note
		}
	}
	a.summaryColor = color
	procSetWindowTextW.Call(a.summary, uintptr(unsafe.Pointer(utf16Ptr(text))))
	procSetWindowTextW.Call(a.subSummary, uintptr(unsafe.Pointer(utf16Ptr(sub))))
	procInvalidateRect.Call(a.summary, 0, 1)
}

func (a *guiApp) refreshDetail() {
	if a.detail == 0 {
		return
	}
	sel := a.selectedIndex()
	text := ""
	color := uintptr(colMuted)
	if sel < 0 {
		if len(a.rows) == 0 {
			text = "还没有文件，可以直接拖到列表"
		} else {
			text = "选中一行可查看原因和实际位置"
		}
	} else {
		r := a.rows[sel]
		switch r.state {
		case rowConverting:
			text = "正在转换：" + filepath.Base(r.source)
			color = colBlue
		case rowDone:
			text = "实际位置：" + r.output
		case rowCheck:
			text = strings.Join(r.warnings, "；") + " → " + filepath.Base(r.output)
			color = colBrown
		case rowFailed:
			// 保存失败可能留残件，不承诺「未生成文件」
			text = r.errText
			if strings.Contains(text, "未确认保存成功") && !strings.Contains(text, "残件") {
				text += "，不要转发同名残件"
			}
			color = colRed
		default:
			text = "来源：" + r.source
		}
	}
	a.detailColor = color
	procSetWindowTextW.Call(a.detail, uintptr(unsafe.Pointer(utf16Ptr(a.ellipsis(text)))))
	procInvalidateRect.Call(a.detail, 0, 1)
}

// ellipsis 长文本中间省略，优先保留状态和后缀
func (a *guiApp) ellipsis(s string) string {
	var rc rect
	procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	logicalW := int(float64(rc.Right-rc.Left) / a.scale)
	maxRunes := (logicalW - 40) / 7
	if maxRunes < 20 {
		maxRunes = 20
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	head := maxRunes * 2 / 5
	tail := maxRunes - head - 1
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}

// showRowDetail 双击列表行看详情（不再删除）
func (a *guiApp) showRowDetail() {
	sel := a.selectedIndex()
	if sel < 0 {
		return
	}
	r := a.rows[sel]
	var b strings.Builder
	b.WriteString("来源：" + r.source)
	switch r.state {
	case rowDone, rowCheck:
		b.WriteString("\n实际位置：" + r.output)
		b.WriteString(fmt.Sprintf("\n%d 张表，%d 行", r.sheets, r.rows))
		if r.images > 0 {
			b.WriteString(fmt.Sprintf("，嵌入图片 %d 张（转发前请核对二维码）", r.images))
		}
		for _, w := range r.warnings {
			b.WriteString("\n注意：" + w)
		}
	case rowFailed:
		b.WriteString("\n失败原因：" + r.errText)
		if strings.Contains(r.errText, "未确认保存成功") && !strings.Contains(r.errText, "残件") {
			b.WriteString("\n不要转发同名残件。")
		}
	case rowConverting:
		b.WriteString("\n正在转换…")
	default:
		b.WriteString("\n还没转换。")
	}
	messageBox(a.hwnd, b.String(), r.state == rowFailed)
}

// openSelectedFolder 打开所在文件夹并选中实际生成文件
func (a *guiApp) openSelectedFolder() {
	if a.converting {
		return
	}
	sel := a.selectedIndex()
	if sel < 0 || a.rows[sel].output == "" {
		return
	}
	abs, err := filepath.Abs(a.rows[sel].output)
	if err != nil {
		a.note = "无法确定生成文件的实际位置，请检查输出目录"
		a.refreshSummary()
		return
	}
	if info, err := os.Stat(abs); err != nil || !info.Mode().IsRegular() {
		a.note = "生成文件已不在原位置：" + abs
		a.refreshSummary()
		return
	}
	if procOpenFolderSel.Find() != nil || procILCreatePath.Find() != nil || procILFree.Find() != nil {
		a.note = "这台 Windows 不支持定位文件，实际位置：" + abs
		a.refreshSummary()
		return
	}
	pidl, _, _ := procILCreatePath.Call(uintptr(unsafe.Pointer(utf16Ptr(abs))))
	if pidl == 0 {
		a.note = "打开文件夹失败，实际位置：" + abs
		a.refreshSummary()
		return
	}
	hr, _, _ := procOpenFolderSel.Call(pidl, 0, 0, 0)
	procILFree.Call(pidl)
	if int32(hr) < 0 {
		a.note = "打开文件夹失败，实际位置：" + abs
		a.refreshSummary()
	}
}

func (a *guiApp) editText() string {
	if a.edit == 0 {
		return ""
	}
	return windowText(a.edit)
}

func (a *guiApp) outputDir() string {
	text := strings.TrimSpace(a.editText())
	if text == "" || text == outputPlaceholder {
		return ""
	}
	return text
}

func (a *guiApp) setOutputDir(dir string) {
	a.settingEdit = true
	if dir == "" {
		procSetWindowTextW.Call(a.edit, uintptr(unsafe.Pointer(utf16Ptr(outputPlaceholder))))
	} else {
		procSetWindowTextW.Call(a.edit, uintptr(unsafe.Pointer(utf16Ptr(dir))))
	}
	a.settingEdit = false
}

// ---------- 转换（串行后台，事件通道交接） ----------

func (a *guiApp) startConvert() {
	if a.converting || len(a.rows) == 0 {
		return
	}
	// 有失败且清单/目录未变：只重试失败行；否则处理全部
	var indices []int
	_, _, failed, _ := a.counts()
	if a.hasResults && !a.dirty && failed > 0 {
		for i, r := range a.rows {
			if r.state == rowFailed {
				indices = append(indices, i)
			}
		}
	} else {
		for i := range a.rows {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return
	}
	outputDir := a.outputDir()
	sources := make([]string, len(indices))
	for k, idx := range indices {
		sources[k] = a.rows[idx].source
		a.rows[idx].state = rowPending
		a.rows[idx].errText = ""
		a.updateRow(idx)
	}
	a.converting = true
	a.lastOutputDir = outputDir
	a.batchIndices = indices
	a.batchTotal = len(indices)
	a.batchDone = 0
	a.currentName = ""
	a.note = ""
	events := make(chan convertEvent, 2*len(indices)+2)
	a.events = events
	hwnd := a.hwnd
	procSetTimer.Call(hwnd, idTimer, 200, 0) // PostMessage 投递失败时的兜底
	a.refreshAll()
	go func() {
		send := func(ev convertEvent) {
			events <- ev
			procPostMessageW.Call(hwnd, wmConvertEvent, 0, 0) // 只唤醒，失败有定时器兜底
		}
		if outputDir != "" {
			if err := os.MkdirAll(outputDir, 0755); err != nil {
				for _, idx := range indices {
					send(convertEvent{idx: idx, errText: "输出文件夹建不了：" + outputDir})
				}
				send(convertEvent{done: true})
				return
			}
		}
		for k, idx := range indices {
			send(convertEvent{idx: idx, started: true})
			res, err := convertFile(sources[k], outputDir)
			if err != nil {
				send(convertEvent{idx: idx, errText: err.Error()})
			} else {
				send(convertEvent{idx: idx, result: res})
			}
		}
		send(convertEvent{done: true})
	}()
}

func (a *guiApp) drainEvents() {
	if a.events == nil {
		return
	}
	for {
		select {
		case ev := <-a.events:
			a.applyEvent(ev)
		default:
			return
		}
	}
}

func (a *guiApp) applyEvent(ev convertEvent) {
	if ev.done {
		a.converting = false
		procKillTimer.Call(a.hwnd, idTimer)
		a.hasResults = true
		a.dirty = false
		a.listChanged = false
		a.currentName = ""
		// 清除过期临时提示：结束后不再说「转换中」
		if strings.HasPrefix(a.note, "转换中") {
			a.note = "刚才新拖入的文件未添加，请重新拖入"
		}
		// 自动选中：首个失败，其次首个需检查，否则首个已完成
		sel := -1
		for _, want := range []rowState{rowFailed, rowCheck, rowDone} {
			for _, idx := range a.batchIndices {
				if a.rows[idx].state == want {
					sel = idx
					break
				}
			}
			if sel >= 0 {
				break
			}
		}
		if sel >= 0 {
			procSendMessageW.Call(a.list, lbSetCurSel, uintptr(sel), 0)
		}
		a.refreshAll()
		return
	}
	if ev.idx < 0 || ev.idx >= len(a.rows) {
		return
	}
	r := &a.rows[ev.idx]
	if ev.started {
		r.state = rowConverting
		a.currentName = filepath.Base(r.source)
	} else {
		a.batchDone++
		a.currentName = ""
		if ev.errText != "" {
			r.state = rowFailed
			r.errText = ev.errText
			r.output = ""
			r.warnings = nil
			r.images = 0
		} else {
			r.output = ev.result.Output
			r.warnings = ev.result.Warnings
			r.sheets = ev.result.Sheets
			r.rows = ev.result.Rows
			r.images = ev.result.Images
			r.errText = ""
			if ev.result.NeedsCheck() {
				r.state = rowCheck
			} else {
				r.state = rowDone
			}
		}
	}
	a.updateRow(ev.idx)
	a.refreshSummary()
	if a.selectedIndex() == ev.idx {
		a.refreshDetail()
	}
}

func messageBox(owner uintptr, text string, isError bool) {
	icon := uintptr(0x40) // MB_ICONINFORMATION
	if isError {
		icon = 0x10 // MB_ICONERROR
	}
	procMessageBoxW.Call(
		owner,
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(unsafe.Pointer(utf16Ptr("html转xls工具"))),
		icon,
	)
}

// confirmBox 是/否确认，默认否
func confirmBox(owner uintptr, text string) bool {
	ret, _, _ := procMessageBoxW.Call(
		owner,
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(unsafe.Pointer(utf16Ptr("html转xls工具"))),
		0x00000004|0x00000030|0x00000100, // MB_YESNO|MB_ICONWARNING|MB_DEFBUTTON2
	)
	return ret == 6 // IDYES
}

// ---------- 文件/文件夹选择 ----------

type openFileName struct {
	StructSize      uint32
	Owner           uintptr
	Instance        uintptr
	Filter          *uint16
	CustomFilter    *uint16
	MaxCustomFilter uint32
	FilterIndex     uint32
	File            *uint16
	MaxFile         uint32
	FileTitle       *uint16
	MaxFileTitle    uint32
	InitialDir      *uint16
	Title           *uint16
	Flags           uint32
	FileOffset      uint16
	FileExtension   uint16
	DefExt          *uint16
	CustData        uintptr
	FnHook          uintptr
	TemplateName    *uint16
	PvReserved      uintptr
	DwReserved      uint32
	FlagsEx         uint32
}

const (
	ofnAllowMultiSelect = 0x00000200
	ofnExplorer         = 0x00080000
	ofnFileMustExist    = 0x00001000
	ofnPathMustExist    = 0x00000800
	ofnHideReadOnly     = 0x00000004
)

func pickFiles(owner uintptr) ([]string, bool) {
	filter := utf16Ptr("HTML 文件 (*.html;*.htm)\x00*.html;*.htm\x00所有文件 (*.*)\x00*.*\x00\x00")
	title := utf16Ptr("选择要转成 xls 的 HTML 文件（可多选）")
	buf := make([]uint16, 32768)
	ofn := openFileName{
		Owner:       owner,
		Filter:      filter,
		FilterIndex: 1,
		File:        &buf[0],
		MaxFile:     uint32(len(buf)),
		Title:       title,
		Flags:       ofnAllowMultiSelect | ofnExplorer | ofnFileMustExist | ofnPathMustExist | ofnHideReadOnly,
	}
	ofn.StructSize = uint32(unsafe.Sizeof(ofn))
	ret, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	if ret == 0 {
		return nil, false
	}
	var parts []string
	start := 0
	for i, c := range buf {
		if c == 0 {
			if i == start {
				break
			}
			parts = append(parts, syscall.UTF16ToString(buf[start:i]))
			start = i + 1
		}
	}
	if len(parts) == 0 {
		return nil, false
	}
	if len(parts) == 1 {
		return parts, true
	}
	dir := parts[0]
	files := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		files = append(files, filepath.Join(dir, name))
	}
	return files, true
}

func pickFolder(owner uintptr) (string, bool) {
	displayName := make([]uint16, 260)
	bi := browseInfo{
		Owner:       owner,
		DisplayName: &displayName[0],
		Title:       utf16Ptr("选择输出文件夹（xls 保存到这里）"),
		Flags:       0x00000001 | 0x00000040 | 0x00000010, // RETURNONLYFSDIRS | NEWDIALOGSTYLE | EDITBOX
	}
	pidl, _, _ := procBrowseForFolder.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return "", false
	}
	defer procCoTaskMemFree.Call(pidl)
	buf := make([]uint16, 32768)
	ret, _, _ := procGetPathFromID.Call(pidl, uintptr(unsafe.Pointer(&buf[0])))
	if ret == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		runes := []rune(s)
		buf := make([]uint16, 0, len(runes)+1)
		for _, r := range runes {
			if r > 0xFFFF {
				r1, r2 := encodeSurrogate(r)
				buf = append(buf, r1, r2)
			} else {
				buf = append(buf, uint16(r))
			}
		}
		buf = append(buf, 0)
		return &buf[0]
	}
	return p
}

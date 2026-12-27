//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Windows 主窗口：拖放区 + 文件列表 + 输出目录选择（默认与 html 同目录）。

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
	procLoadCursorW        = user32.NewProc("LoadCursorW")
	procLoadIconW          = user32.NewProc("LoadIconW")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procSetWindowLongPtrW  = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW    = user32.NewProc("CallWindowProcW")
	procGetParent          = user32.NewProc("GetParent")
	procIsDialogMessage    = user32.NewProc("IsDialogMessageW")

	procDragAcceptFiles = shell32.NewProc("DragAcceptFiles")
	procDragQueryFileW  = shell32.NewProc("DragQueryFileW")
	procDragFinish      = shell32.NewProc("DragFinish")
	procBrowseForFolder = shell32.NewProc("SHBrowseForFolderW")
	procGetPathFromID   = shell32.NewProc("SHGetPathFromIDListW")

	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procCreatePen        = gdi32.NewProc("CreatePen")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procRectangle        = gdi32.NewProc("Rectangle")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procSetTextColor     = gdi32.NewProc("SetTextColor")
	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procGetStockObject   = gdi32.NewProc("GetStockObject")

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
	wsHScroll          = 0x00100000
	wsTabStop          = 0x00010000

	bsPushButton    = 0x00000000
	bsDefPushButton = 0x00000001

	lbsNotify           = 0x00000001
	lbsHasStrings       = 0x00000040
	lbsNoIntegralHeight = 0x00000100

	esAutoHScroll = 0x00000080

	ssLeft        = 0x00000000
	ssRight       = 0x00000002
	ssCenterImage = 0x00000200

	wmCreate         = 0x0001
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmPaint          = 0x000F
	wmCommand        = 0x0111
	wmSetFont        = 0x0030
	wmGetMinMaxInfo  = 0x0024
	wmDropFiles      = 0x0233
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmApp            = 0x8000
	wmConvertDone    = wmApp + 1

	lbAddString    = 0x0180
	lbDeleteString = 0x0182
	lbResetContent = 0x0184
	lbGetCurSel    = 0x0188
	lbSetCurSel    = 0x0186
	lbnDblClk      = 2

	enSetFocus  = 0x0100
	enKillFocus = 0x0200

	gwlpWndProc = -4

	idAdd     = 101
	idRemove  = 102
	idClear   = 103
	idChoose  = 104
	idDefault = 105
	idConvert = 106
	idList    = 107
	idEdit    = 108
)

const outputPlaceholder = "默认：与 html 文件同目录（点右侧「选择文件夹」可改）"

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

type guiApp struct {
	instance   uintptr
	hwnd       uintptr
	dropZone   uintptr
	list       uintptr
	edit       uintptr
	status     uintptr
	count      uintptr
	btnAdd     uintptr
	btnRemove  uintptr
	btnClear   uintptr
	btnChoose  uintptr
	btnDefault uintptr
	btnConvert uintptr
	outLabel   uintptr

	files      []string
	converting bool
	results    []ConvertResult
	failures   []string

	font         uintptr
	bigFont      uintptr
	bgBrush      uintptr
	origListProc uintptr
}

var app guiApp

// 窗口回调句柄常驻保存，避免被回收
var (
	wndProcCallback      = syscall.NewCallback(wndProc)
	dropZoneCallback     = syscall.NewCallback(dropZoneProc)
	listSubclassCallback = syscall.NewCallback(listSubclassProc)
)

func init() {
	procSetProcessDPIAware.Call()
}

func runApp(paths []string, outputDir string) int {
	// 窗口和消息队列绑定创建它的系统线程。Go 调度器会把 goroutine
	// 换到别的线程上，不锁住的话过一会消息就没人处理，窗口未响应。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED
	instance, _, _ := procGetModuleHandle.Call(0)
	app.instance = instance
	cursor, _, _ := procLoadCursorW.Call(0, 32512)            // IDC_ARROW
	icon, _, _ := procLoadIconW.Call(0, 32512)                // IDI_APPLICATION
	app.bgBrush, _, _ = procCreateSolidBrush.Call(0x00FAF7F5) // #F5F7FA (BGR)
	app.font = createFont(-16, 400)
	app.bigFont = createFont(-27, 700)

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

	const winW, winH = 780, 580
	screenW, _, _ := procGetSystemMetrics.Call(0)
	screenH, _, _ := procGetSystemMetrics.Call(1)
	x := (int(screenW) - winW) / 2
	y := (int(screenH) - winH) / 2
	hwnd, _, _ := procCreateWindowExW.Call(
		0x00000010, // WS_EX_ACCEPTFILES
		uintptr(unsafe.Pointer(utf16Ptr("Html2XlsMainWindow"))),
		uintptr(unsafe.Pointer(utf16Ptr("html转xls工具 v1.2"))),
		wsOverlappedWindow,
		uintptr(x), uintptr(y), winW, winH,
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

func createFont(height, weight int) uintptr {
	font, _, _ := procCreateFontW.Call(
		uintptr(height), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei"))),
	)
	return font
}

func createControl(class, text string, style uint32, id int, parent uintptr) uintptr {
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr(class))),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(style|wsChild|wsVisible),
		0, 0, 10, 10,
		parent, uintptr(id), app.instance, 0,
	)
	if hwnd != 0 && app.font != 0 {
		procSendMessageW.Call(hwnd, wmSetFont, app.font, 1)
	}
	return hwnd
}

func (a *guiApp) createControls(hwnd uintptr) {
	a.dropZone = createControl("Html2XlsDropZone", "", 0, 111, hwnd)
	a.list = createControl("LISTBOX", "", lbsNotify|lbsHasStrings|lbsNoIntegralHeight|wsBorder|wsVScroll|wsHScroll|wsTabStop, idList, hwnd)
	a.btnAdd = createControl("BUTTON", "添加文件", bsPushButton|wsTabStop, idAdd, hwnd)
	a.btnRemove = createControl("BUTTON", "移除选中", bsPushButton|wsTabStop, idRemove, hwnd)
	a.btnClear = createControl("BUTTON", "清空", bsPushButton|wsTabStop, idClear, hwnd)
	a.count = createControl("STATIC", "未添加文件", ssRight|ssCenterImage, 110, hwnd)
	a.outLabel = createControl("STATIC", "输出目录：", ssLeft|ssCenterImage, 112, hwnd)
	a.edit = createControl("EDIT", outputPlaceholder, esAutoHScroll|wsBorder|wsTabStop, idEdit, hwnd)
	a.btnChoose = createControl("BUTTON", "选择文件夹", bsPushButton|wsTabStop, idChoose, hwnd)
	a.btnDefault = createControl("BUTTON", "默认目录", bsPushButton|wsTabStop, idDefault, hwnd)
	a.status = createControl("STATIC", "就绪。拖入 html 文件后点「开始转换」。", ssLeft|ssCenterImage, 109, hwnd)
	a.btnConvert = createControl("BUTTON", "开始转换", bsDefPushButton|wsTabStop, idConvert, hwnd)

	procDragAcceptFiles.Call(hwnd, 1)
	procDragAcceptFiles.Call(a.dropZone, 1)
	procDragAcceptFiles.Call(a.list, 1)
	// 子类化列表框，把拖放消息转发给主窗口
	gwlpIndex := gwlpWndProc
	orig, _, _ := procSetWindowLongPtrW.Call(a.list, uintptr(int64(gwlpIndex)), listSubclassCallback)
	a.origListProc = orig
}

func (a *guiApp) layout() {
	var rc rect
	procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	const margin = 16
	innerW := w - margin*2
	bottomY := h - 196
	listH := bottomY - 150
	if listH < 60 {
		listH = 60
	}
	move := func(hwnd uintptr, x, y, cw, ch int) {
		procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(cw), uintptr(ch), 1)
	}
	move(a.dropZone, margin, margin, innerW, 112)
	move(a.list, margin, 140, innerW, listH)
	btnY := 140 + listH + 12
	move(a.btnAdd, margin, btnY, 110, 34)
	move(a.btnRemove, margin+118, btnY, 110, 34)
	move(a.btnClear, margin+236, btnY, 90, 34)
	move(a.count, margin+334, btnY, innerW-334, 34)
	outLabelY := btnY + 46
	move(a.outLabel, margin, outLabelY, 90, 22)
	editY := outLabelY + 24
	editW := innerW - 128 - 108 - 16
	move(a.edit, margin, editY, editW, 32)
	move(a.btnChoose, margin+editW+8, editY, 128, 32)
	move(a.btnDefault, margin+editW+144, editY, 108, 32)
	convY := editY + 44
	move(a.status, margin, convY, innerW-200, 44)
	move(a.btnConvert, margin+innerW-190, convY, 190, 44)
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmCreate:
		app.hwnd = hwnd
		app.createControls(hwnd)
		app.layout()
		return 0
	case wmSize:
		if app.list != 0 {
			app.layout()
		}
		return 0
	case wmGetMinMaxInfo:
		// MINMAXINFO.MinTrackSize 在偏移 24 处
		minTrack := point{660, 520}
		procRtlMoveMemory.Call(lParam+24, uintptr(unsafe.Pointer(&minTrack)), 8)
		return 0
	case wmCommand:
		id := int(wParam & 0xFFFF)
		notify := int(wParam >> 16)
		switch id {
		case idAdd:
			if files, ok := pickFiles(hwnd); ok {
				app.addPaths(files)
			}
		case idRemove:
			app.removeSelected()
		case idClear:
			app.clearFiles()
		case idChoose:
			if dir, ok := pickFolder(hwnd); ok {
				app.setOutputDir(dir)
				app.setStatus("输出目录已改为：" + dir)
			}
		case idDefault:
			app.setOutputDir("")
			app.setStatus("输出目录已恢复默认：与 html 文件同目录。")
		case idConvert:
			app.startConvert()
		case idList:
			if notify == lbnDblClk {
				app.removeSelected()
			}
		case idEdit:
			if notify == enSetFocus && app.editText() == outputPlaceholder {
				procSetWindowTextW.Call(app.edit, uintptr(unsafe.Pointer(utf16Ptr(""))))
			}
			if notify == enKillFocus && strings.TrimSpace(app.editText()) == "" {
				procSetWindowTextW.Call(app.edit, uintptr(unsafe.Pointer(utf16Ptr(outputPlaceholder))))
			}
		}
		return 0
	case wmDropFiles:
		paths := droppedPaths(wParam)
		procDragFinish.Call(wParam)
		app.addPaths(paths)
		return 0
	case wmConvertDone:
		app.converting = false
		app.setControlsEnabled(true)
		if len(app.results) > 0 {
			app.setStatus(fmt.Sprintf("完成：成功 %d 个，失败 %d 个。", len(app.results), len(app.failures)))
		} else {
			app.setStatus("转换失败，看弹窗说明。")
		}
		messageBox(hwnd, resultMessage(app.results, app.failures), len(app.results) == 0)
		return 0
	case wmCtlColorStatic, wmCtlColorEdit:
		hdc := wParam
		procSetBkMode.Call(hdc, 1) // TRANSPARENT
		if message == wmCtlColorEdit && app.editText() == outputPlaceholder {
			procSetTextColor.Call(hdc, 0x00969696) // 灰色提示
		} else {
			procSetTextColor.Call(hdc, 0x00333333)
		}
		if message == wmCtlColorEdit {
			white, _, _ := procGetStockObject.Call(0) // WHITE_BRUSH
			return white
		}
		return app.bgBrush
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
		// 浅蓝底
		brush, _, _ := procCreateSolidBrush.Call(0x00FEE9E1) // #E1E9FE -> BGR 近似浅蓝
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
		procDeleteObject.Call(brush)
		// 蓝色虚线边框
		pen, _, _ := procCreatePen.Call(1, 2, 0x00CC6630) // PS_DASH, #3066CC BGR
		oldPen, _, _ := procSelectObject.Call(hdc, pen)
		nullBrush, _, _ := procGetStockObject.Call(5) // NULL_BRUSH
		oldBrush, _, _ := procSelectObject.Call(hdc, nullBrush)
		procRectangle.Call(hdc, uintptr(rc.Left+2), uintptr(rc.Top+2), uintptr(rc.Right-2), uintptr(rc.Bottom-2))
		procSelectObject.Call(hdc, oldPen)
		procSelectObject.Call(hdc, oldBrush)
		procDeleteObject.Call(pen)
		// 文字
		procSetBkMode.Call(hdc, 1)
		procSetTextColor.Call(hdc, 0x00CC6630)
		oldFont, _, _ := procSelectObject.Call(hdc, app.bigFont)
		titleRect := rect{rc.Left, rc.Top + 18, rc.Right, rc.Top + 62}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16Ptr("把 html 文件拖到这里"))), uintptr(^uint(0)), uintptr(unsafe.Pointer(&titleRect)), 0x0001|0x0020) // CENTER|SINGLELINE
		procSelectObject.Call(hdc, app.font)
		procSetTextColor.Call(hdc, 0x00666666)
		subRect := rect{rc.Left, rc.Top + 68, rc.Right, rc.Top + 94}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16Ptr("也可以拖整个文件夹，或点下面「添加文件」"))), uintptr(^uint(0)), uintptr(unsafe.Pointer(&subRect)), 0x0001|0x0020)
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
	ret, _, _ := procCallWindowProcW.Call(app.origListProc, hwnd, uintptr(message), wParam, lParam)
	return ret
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

func (a *guiApp) addPaths(paths []string) {
	files, failures := expandPaths(paths)
	added, ignored, dup := 0, 0, 0
	existing := map[string]bool{}
	for _, f := range a.files {
		existing[strings.ToLower(f)] = true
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
		a.files = append(a.files, f)
		procSendMessageW.Call(a.list, lbAddString, 0, uintptr(unsafe.Pointer(utf16Ptr(f))))
		added++
	}
	a.updateCount()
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
	if len(notes) > 0 {
		a.setStatus(strings.Join(notes, "；") + "。")
	}
}

func (a *guiApp) removeSelected() {
	sel, _, _ := procSendMessageW.Call(a.list, lbGetCurSel, 0, 0)
	idx := int(int32(sel))
	if idx < 0 || idx >= len(a.files) {
		a.setStatus("先在列表里选中要移除的文件。")
		return
	}
	a.files = append(a.files[:idx], a.files[idx+1:]...)
	procSendMessageW.Call(a.list, lbDeleteString, uintptr(idx), 0)
	if len(a.files) > 0 {
		next := idx
		if next >= len(a.files) {
			next = len(a.files) - 1
		}
		procSendMessageW.Call(a.list, lbSetCurSel, uintptr(next), 0)
	}
	a.updateCount()
	a.setStatus("已移除选中文件。")
}

func (a *guiApp) clearFiles() {
	a.files = nil
	procSendMessageW.Call(a.list, lbResetContent, 0, 0)
	a.updateCount()
	a.setStatus("列表已清空。")
}

func (a *guiApp) updateCount() {
	if len(a.files) == 0 {
		procSetWindowTextW.Call(a.count, uintptr(unsafe.Pointer(utf16Ptr("未添加文件"))))
	} else {
		procSetWindowTextW.Call(a.count, uintptr(unsafe.Pointer(utf16Ptr(fmt.Sprintf("已添加 %d 个文件（双击列表项移除）", len(a.files))))))
	}
}

func (a *guiApp) setStatus(text string) {
	procSetWindowTextW.Call(a.status, uintptr(unsafe.Pointer(utf16Ptr(text))))
}

func (a *guiApp) editText() string {
	length, _, _ := procGetWindowTextLenW.Call(a.edit)
	buf := make([]uint16, length+1)
	procGetWindowTextW.Call(a.edit, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func (a *guiApp) outputDir() string {
	text := strings.TrimSpace(a.editText())
	if text == "" || text == outputPlaceholder {
		return ""
	}
	return text
}

func (a *guiApp) setOutputDir(dir string) {
	if dir == "" {
		procSetWindowTextW.Call(a.edit, uintptr(unsafe.Pointer(utf16Ptr(outputPlaceholder))))
	} else {
		procSetWindowTextW.Call(a.edit, uintptr(unsafe.Pointer(utf16Ptr(dir))))
	}
}

func (a *guiApp) setControlsEnabled(enabled bool) {
	v := uintptr(0)
	if enabled {
		v = 1
	}
	for _, hwnd := range []uintptr{a.btnAdd, a.btnRemove, a.btnClear, a.btnChoose, a.btnDefault, a.btnConvert, a.edit} {
		procEnableWindow.Call(hwnd, v)
	}
}

func (a *guiApp) startConvert() {
	if a.converting {
		return
	}
	if len(a.files) == 0 {
		messageBox(a.hwnd, "先把 html 文件拖进来，或点「添加文件」。", false)
		return
	}
	outputDir := a.outputDir()
	files := append([]string(nil), a.files...)
	a.converting = true
	a.setControlsEnabled(false)
	if outputDir == "" {
		a.setStatus(fmt.Sprintf("正在转换 %d 个文件，输出到各自 html 同目录…", len(files)))
	} else {
		a.setStatus(fmt.Sprintf("正在转换 %d 个文件，输出到 %s …", len(files), outputDir))
	}
	go func() {
		results, failures := convertPaths(files, outputDir)
		app.results = results
		app.failures = failures
		procPostMessageW.Call(app.hwnd, wmConvertDone, 0, 0)
	}()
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

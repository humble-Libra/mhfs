//go:build windows

package main

// Windows 图形界面版（纯 Go 标准库 + syscall 调 Win32 API，无 cgo、无第三方依赖）
//
// 设计目标：给不想碰命令行的人一个双击即用的窗口 —— 经典 Win32 灰色对话框风格（和 HFS 一样的硬朗观感），
// 一个窗口看全：运行状态 / 打开网页 / 复制地址 / 换端口 / 换共享目录 / 账户管理 / 运行日志。
// 所有配置变更都复用与控制台完全相同的 confSet / persistConfig / 账户逻辑，两边行为一致。

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsTabStop      = 0x00010000
	wsVScroll      = 0x00200000
	wsPopup        = 0x80000000
	wsClipChildren = 0x02000000
	wsClipSiblings = 0x04000000

	wsExClientEdge   = 0x00000200
	wsExDlgModalFrm  = 0x00000001
	wsExControlParnt = 0x00010000

	wmDestroy         = 0x0002
	wmPaint           = 0x000F
	wmClose           = 0x0010
	wmSetFont         = 0x0030
	wmGetText         = 0x000D
	wmGetTextLen      = 0x000E
	wmCommand         = 0x0111
	wmDrawItem        = 0x002B
	wmCtlColorEdit    = 0x0133
	wmCtlColorListBox = 0x0134
	wmCtlColorSt      = 0x0138
	wmApp             = 0x8000

	esMultiline   = 0x0004
	esPassword    = 0x0020
	esAutoVScroll = 0x0040
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800
	esNoHideSel   = 0x0100

	bsPush         = 0x00000000
	bsGroup        = 0x00000007
	bsDefPush      = 0x00000001
	bsAutoCheckBox = 0x00000003
	bsOwnerDraw    = 0x0000000B
	bmGetCheck     = 0x00F0
	bmSetCheck     = 0x00F1
	bstChecked     = 1
	swHide         = 0
	swShow         = 5

	cbsDropDownList = 0x0003
	lbsNotify       = 0x0001
	lbsNoIntegral   = 0x0100

	emSetSel    = 0x00B1
	lbAddString = 0x0180
	lbInsertStr = 0x0181
	lbDeleteStr = 0x0182
	lbResetCont = 0x0184
	lbSetCurSel = 0x0186
	lbGetCurSel = 0x0188
	lbSelChange = 1
	cbAddString = 0x0143
	cbGetCurSel = 0x0147
	cbResetCont = 0x014B
	cbSetCurSel = 0x014E

	idOK     = 1
	idCancel = 2

	mbOK              = 0x00000000
	mbYesNo           = 0x00000004
	mbYesNoCancel     = 0x00000003
	mbIconError       = 0x00000010
	mbIconWarning     = 0x00000030
	mbIconInformation = 0x00000040
	idYes             = 6
	idNo              = 7
)

// 主窗口里的控件 ID（同时用来在 WM_COMMAND 里分派）
const (
	idOpen = 101 + iota
	idCopyURL
	idApplyPort
	idRestart
	idStop
	idPickDir
	idAddUser
	idChgPwd
	idDelUser
	idClearLog
	idSettings
	idEditUser
	idApplyAnon
)

// 设置对话框内部控件 ID
const (
	idSetList = 3001 + iota
	idSetEdit
	idSetApply
	idSetClose
	idSetPick
	idSetChk
	idSetCombo
)

// 固定窗口尺寸（原生对话框就是这种方正密排：不随缩放变化，所有控件坐标写死）
const (
	guiW = 776
	guiH = 740
)

var guiSupported = true

var (
	u32 = syscall.NewLazyDLL("user32.dll")
	k32 = syscall.NewLazyDLL("kernel32.dll")
	o32 = syscall.NewLazyDLL("ole32.dll")
	s32 = syscall.NewLazyDLL("shell32.dll")
	g32 = syscall.NewLazyDLL("gdi32.dll")

	pRegisterClassEx = u32.NewProc("RegisterClassExW")
	pCreateWindowEx  = u32.NewProc("CreateWindowExW")
	pDefWindowProc   = u32.NewProc("DefWindowProcW")
	pGetMessage      = u32.NewProc("GetMessageW")
	pTranslateMsg    = u32.NewProc("TranslateMessage")
	pDispatchMsg     = u32.NewProc("DispatchMessageW")
	pIsDialogMessage = u32.NewProc("IsDialogMessageW")
	pPostQuitMessage = u32.NewProc("PostQuitMessage")
	pPostMsg         = u32.NewProc("PostMessageW")
	pShowWindow      = u32.NewProc("ShowWindow")
	pUpdateWindow    = u32.NewProc("UpdateWindow")
	pSendMessage     = u32.NewProc("SendMessageW")
	pSetWindowText   = u32.NewProc("SetWindowTextW")
	pMoveWindow      = u32.NewProc("MoveWindow")
	pEnableWindow    = u32.NewProc("EnableWindow")
	pSetForeground   = u32.NewProc("SetForegroundWindow")
	pSetFocus        = u32.NewProc("SetFocus")
	pDestroyWindow   = u32.NewProc("DestroyWindow")
	pMessageBox      = u32.NewProc("MessageBoxW")
	pLoadCursor      = u32.NewProc("LoadCursorW")
	pLoadIcon        = u32.NewProc("LoadIconW")
	pGetSysColorBr   = u32.NewProc("GetSysColorBrush")
	pGetSysMetrics   = u32.NewProc("GetSystemMetrics")
	pOpenClipboard   = u32.NewProc("OpenClipboard")
	pEmptyClipboard  = u32.NewProc("EmptyClipboard")
	pSetClipboard    = u32.NewProc("SetClipboardData")
	pCloseClipboard  = u32.NewProc("CloseClipboard")
	pBeginPaint      = u32.NewProc("BeginPaint")
	pEndPaint        = u32.NewProc("EndPaint")
	pFillRect        = u32.NewProc("FillRect")
	pDrawText        = u32.NewProc("DrawTextW")
	pInvalidateRect  = u32.NewProc("InvalidateRect")
	pRtlMoveMemory   = k32.NewProc("RtlMoveMemory")

	pGetModuleHandle = k32.NewProc("GetModuleHandleW")
	pGlobalAlloc     = k32.NewProc("GlobalAlloc")
	pGlobalLock      = k32.NewProc("GlobalLock")
	pGlobalUnlock    = k32.NewProc("GlobalUnlock")

	pGetStockObject = g32.NewProc("GetStockObject")
	pCreateFont     = g32.NewProc("CreateFontW")
	pCreateBrush    = g32.NewProc("CreateSolidBrush")
	pCreatePen      = g32.NewProc("CreatePen")
	pSelectObject   = g32.NewProc("SelectObject")
	pDeleteObject   = g32.NewProc("DeleteObject")
	pSetBkMode      = g32.NewProc("SetBkMode")
	pSetTextColor   = g32.NewProc("SetTextColor")
	pRoundRect      = g32.NewProc("RoundRect")

	pCoInitializeEx  = o32.NewProc("CoInitializeEx")
	pCoTaskMemFree   = o32.NewProc("CoTaskMemFree")
	pSHBrowseFolder  = s32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromID = s32.NewProc("SHGetPathFromIDListW")
)

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winMsg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       struct{ X, Y int32 }
	lPrivate uint32
}

type browseInfoW struct {
	hwndOwner      uintptr
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
}

type rect struct {
	left, top, right, bottom int32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type drawItem struct {
	ctlID     uint32
	itemState uint32
	hwndItem  uintptr
	hdc       uintptr
	rcItem    rect
}

type drawItem32 struct {
	CtlType   uint32
	CtlID     uint32
	itemID    uint32
	itemState uint32
	hwndItem  uintptr
	hDC       uintptr
	rcItem    rect
	itemData  uintptr
}

// decodeDrawItem 解析父窗口收到的 WM_DRAWITEM lParam。
// 实测 64 位 Windows 的 DRAWITEMSTRUCT 在 itemState 后还有 8 字节保留区（hwndItem 位于偏移 24），
// 所以 64 位按原始字读取；32 位按常规 4 字节指针布局解析。
// 用 RtlMoveMemory 拷贝而不是把 uintptr 强转成 unsafe.Pointer，避免 go vet 的 unsafeptr 告警。
func decodeDrawItem(ptr uintptr) drawItem {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		var q [7]uintptr
		syscall.Syscall(pRtlMoveMemory.Addr(), 3, uintptr(unsafe.Pointer(&q[0])), ptr, unsafe.Sizeof(q))
		return drawItem{
			ctlID:     uint32(q[0] >> 32),
			itemState: uint32(q[1] >> 32),
			hwndItem:  q[3],
			hdc:       q[4],
			rcItem: rect{
				left:   int32(uint32(q[5])),
				top:    int32(uint32(q[5] >> 32)),
				right:  int32(uint32(q[6])),
				bottom: int32(uint32(q[6] >> 32)),
			},
		}
	}
	var d drawItem32
	syscall.Syscall(pRtlMoveMemory.Addr(), 3, uintptr(unsafe.Pointer(&d)), ptr, unsafe.Sizeof(d))
	return drawItem{ctlID: d.CtlID, itemState: d.itemState, hwndItem: d.hwndItem, hdc: d.hDC, rcItem: d.rcItem}
}

func rgb(r, g, b uintptr) uintptr { return r | g<<8 | b<<16 }

var (
	uiText   = rgb(31, 41, 55)
	uiMuted  = rgb(100, 116, 139)
	uiAccent = rgb(37, 99, 235)
	uiOK     = rgb(5, 150, 105)
	uiErr    = rgb(220, 38, 38)
)

// 主窗口卡片区域，与 buildUI 的控件坐标对应，在 WM_PAINT 里画成白底圆角卡片
var mainCards = []rect{
	{20, 76, 740, 240},  // 服务
	{20, 252, 740, 332}, // 匿名访问
	{20, 344, 740, 514}, // 账户与权限
	{20, 526, 740, 678}, // 运行日志
}

// guiApp 主窗口持有的全部句柄与状态
type guiApp struct {
	s     *Server
	hwnd  uintptr
	hInst uintptr

	font, fontBold, fontTitle, fontSmall          uintptr
	whiteBrush, bgBrush, headerBrush, hollowBrush uintptr
	accentBrush, accentPen, borderPen             uintptr
	lblStatus, edURL, edPort                      uintptr
	edDir, edLog, lbUsers                         uintptr
	lblAnonState, cbAnon                          uintptr
	btnOpen, btnRestart, btnStop                  uintptr

	stopped bool
	names   []string // 与 lbUsers 各行一一对应的账户名

	mu     sync.Mutex
	logBuf strings.Builder
	logCh  chan string
}

var (
	guiOnce     sync.Once
	guiAppCur   *guiApp
	guiWndProc  uintptr
	guiFormProc uintptr
	guiSetProc  uintptr
)

func startupWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	a := guiAppCur
	if a == nil {
		r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
		return r
	}
	switch msg {
	case wmCommand:
		a.onCommand(int(wparam & 0xFFFF))
		return 0
	case wmApp:
		a.pumpLog()
		return 0
	case wmPaint:
		a.paintMain()
		return 0
	case wmDrawItem:
		if lparam != 0 {
			di := decodeDrawItem(lparam)
			a.drawOwnerButton(&di)
			return 1
		}
	case wmCtlColorEdit, wmCtlColorListBox:
		pSetBkMode.Call(wparam, 2) // OPAQUE
		pSetTextColor.Call(wparam, uiText)
		return a.whiteBrush
	case wmCtlColorSt:
		// 主窗口所有标签都位于白色卡片上：统一白底 + 不透明，避免透明标签拖影/花屏
		pSetBkMode.Call(wparam, 2) // OPAQUE
		col := uiText
		if lparam == a.lblStatus {
			if a.stopped {
				col = uiErr
			} else {
				col = uiOK
			}
		} else if lparam == a.lblAnonState {
			col = uiMuted
		}
		pSetTextColor.Call(wparam, col)
		return a.whiteBrush
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
	return r
}

// ---------------------------------------------------------------- Win32 基础封装

func setText(h uintptr, s string) {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return
	}
	pSetWindowText.Call(h, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}

func getText(h uintptr) string {
	n, _, _ := pSendMessage.Call(h, wmGetTextLen, 0, 0)
	buf := make([]uint16, int(n)+1)
	pSendMessage.Call(h, wmGetText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	return syscall.UTF16ToString(buf)
}

func messageBox(owner uintptr, text, caption string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(caption)
	r, _, _ := pMessageBox.Call(owner, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	runtime.KeepAlive(t)
	runtime.KeepAlive(c)
	return int(r)
}

func (a *guiApp) createChildFont(class, text string, style, exStyle uint32, x, y, w, h int, id uintptr, font uintptr) uintptr {
	cls, _ := syscall.UTF16PtrFromString(class)
	var txt uintptr
	if text != "" {
		if p, err := syscall.UTF16PtrFromString(text); err == nil {
			txt = uintptr(unsafe.Pointer(p))
			defer runtime.KeepAlive(p)
		}
	}
	hw, _, _ := pCreateWindowEx.Call(uintptr(exStyle), uintptr(unsafe.Pointer(cls)), txt,
		uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		a.hwnd, id, a.hInst, 0)
	if hw != 0 && font != 0 {
		pSendMessage.Call(hw, wmSetFont, font, 1)
	}
	return hw
}

func (a *guiApp) createChild(class, text string, style, exStyle uint32, x, y, w, h int, id uintptr) uintptr {
	return a.createChildFont(class, text, style, exStyle, x, y, w, h, id, a.font)
}

func makeUIFont(height, weight int) uintptr {
	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	h, _, _ := pCreateFont.Call(uintptr(height), 0, 0, 0, uintptr(weight), 0, 0, 0,
		1 /*DEFAULT_CHARSET*/, 0, 0, 5 /*CLEARTYPE_QUALITY*/, 0, uintptr(unsafe.Pointer(face)))
	runtime.KeepAlive(face)
	if h == 0 {
		h, _, _ = pGetStockObject.Call(17)
	}
	return h
}

func drawTextW(dc uintptr, s string, x, y, w, h int, font, color uintptr, flags uintptr) {
	if dc == 0 || s == "" {
		return
	}
	u, err := syscall.UTF16FromString(s)
	if err != nil || len(u) <= 1 {
		return
	}
	r := rect{int32(x), int32(y), int32(x + w), int32(y + h)}
	oldF, _, _ := pSelectObject.Call(dc, font)
	pSetBkMode.Call(dc, 1) // TRANSPARENT
	pSetTextColor.Call(dc, color)
	pDrawText.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags)
	if oldF != 0 {
		pSelectObject.Call(dc, oldF)
	}
}

// paintMain 重绘主窗口：深色顶栏 + 浅灰底 + 白色圆角卡片
func (a *guiApp) paintMain() {
	var ps paintStruct
	pBeginPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	dc := ps.hdc
	if dc != 0 {
		// 顶栏
		hr := rect{0, 0, guiW, 64}
		pFillRect.Call(dc, uintptr(unsafe.Pointer(&hr)), a.headerBrush)
		if a.accentBrush != 0 && a.accentPen != 0 {
			oldB, _, _ := pSelectObject.Call(dc, a.accentBrush)
			oldP, _, _ := pSelectObject.Call(dc, a.accentPen)
			pRoundRect.Call(dc, 22, 18, 46, 42, 8, 8)
			pSelectObject.Call(dc, oldB)
			pSelectObject.Call(dc, oldP)
		}
		// 图标里的字母 M
		drawTextW(dc, "M", 22, 18, 24, 24, a.fontBold, rgb(255, 255, 255), 0x1|0x4|0x20)
		drawTextW(dc, "MINI FILE", 56, 10, 320, 28, a.fontTitle, rgb(255, 255, 255), 0x4|0x20)
		drawTextW(dc, fmt.Sprintf("%s  ·  %s", version, T("本地文件共享", "local file sharing")),
			56, 36, 420, 18, a.fontSmall, rgb(148, 163, 184), 0x4|0x20)

		// 卡片
		for _, c := range mainCards {
			oldB, _, _ := pSelectObject.Call(dc, a.whiteBrush)
			oldP, _, _ := pSelectObject.Call(dc, a.borderPen)
			pRoundRect.Call(dc, uintptr(c.left), uintptr(c.top), uintptr(c.right), uintptr(c.bottom), 12, 12)
			pSelectObject.Call(dc, oldB)
			pSelectObject.Call(dc, oldP)
		}
	}
	pEndPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
}

// drawOwnerButton 自绘按钮：主按钮蓝底白字，次按钮白底描边，危险按钮红字描边
func (a *guiApp) drawOwnerButton(ds *drawItem) {
	dc := ds.hdc
	if dc == 0 {
		return
	}
	disabled := ds.itemState&0x0004 != 0
	id := int(ds.ctlID)
	primary := id == idOpen || id == idApplyPort || id == idSettings || id == idAddUser || id == idApplyAnon
	danger := id == idDelUser

	bg, fg, bd := uintptr(rgb(255, 255, 255)), uiText, uintptr(rgb(203, 213, 225))
	switch {
	case disabled:
		bg, fg, bd = rgb(241, 245, 249), rgb(148, 163, 184), rgb(226, 232, 240)
	case primary:
		bg, fg, bd = uiAccent, rgb(255, 255, 255), uiAccent
	case danger:
		bg, fg, bd = rgb(254, 242, 242), uiErr, rgb(252, 165, 165)
	}

	// DRAWITEMSTRUCT.rcItem 可能是父窗口坐标；统一换算成控件自身 0..w/0..h 再画
	rw := int(ds.rcItem.right - ds.rcItem.left)
	rh := int(ds.rcItem.bottom - ds.rcItem.top)
	if rw <= 0 || rh <= 0 {
		return
	}
	br, _, _ := pCreateBrush.Call(bg)
	pen, _, _ := pCreatePen.Call(0, 1, bd)
	oldB, _, _ := pSelectObject.Call(dc, br)
	oldP, _, _ := pSelectObject.Call(dc, pen)
	oldF, _, _ := pSelectObject.Call(dc, a.font)
	pRoundRect.Call(dc, 0, 0, uintptr(rw), uintptr(rh), 8, 8)
	txt := getText(ds.hwndItem)
	if u, err := syscall.UTF16FromString(txt); err == nil && len(u) > 1 {
		r := rect{0, 0, int32(rw), int32(rh)}
		pSetBkMode.Call(dc, 1)
		pSetTextColor.Call(dc, fg)
		pDrawText.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), 0x1|0x4|0x20)
	}
	pSelectObject.Call(dc, oldF)
	pSelectObject.Call(dc, oldP)
	pSelectObject.Call(dc, oldB)
	pDeleteObject.Call(pen)
	pDeleteObject.Call(br)
}

// logf 追加一行到界面日志（线程安全：任何 goroutine 都可以调用）
func (a *guiApp) logf(format string, args ...interface{}) {
	line := fmt.Sprintf(format, args...)
	if !strings.HasSuffix(line, "\n") {
		line += "\r\n"
	}
	select {
	case a.logCh <- line:
	default:
	}
	if a.hwnd != 0 {
		pPostMsg.Call(a.hwnd, wmApp, 0, 0)
	}
}

// pumpLog 把队列里的日志刷到日志框（只在 UI 线程调用）
func (a *guiApp) pumpLog() {
	if a.edLog == 0 {
		return
	}
	got := false
	for {
		select {
		case line := <-a.logCh:
			a.mu.Lock()
			a.logBuf.WriteString(line)
			if a.logBuf.Len() > 64*1024 { // 超过 64KB 砍掉前半段，只留最新
				s := a.logBuf.String()
				a.logBuf.Reset()
				a.logBuf.WriteString(s[len(s)-32*1024:])
			}
			a.mu.Unlock()
			got = true
			continue
		default:
		}
		if !got {
			return
		}
		a.mu.Lock()
		txt := a.logBuf.String()
		a.mu.Unlock()
		setText(a.edLog, txt)
		n := uintptr(len([]rune(txt)))
		pSendMessage.Call(a.edLog, emSetSel, n, n)
		return
	}
}

// ---------------------------------------------------------------- 界面刷新

func (a *guiApp) listenURL() string {
	a.s.cfg.mu.RLock()
	port := a.s.cfg.Port
	a.s.cfg.mu.RUnlock()
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func (a *guiApp) refreshStatus() {
	state := T("● 运行中", "● running")
	if a.stopped {
		state = T("■ 已停止", "■ stopped")
	}
	setText(a.lblStatus, state)
	setText(a.edURL, a.listenURL())
	if a.stopped {
		setText(a.btnStop, T("启动", "Start"))
	} else {
		setText(a.btnStop, T("停止", "Stop"))
	}
	if a.hwnd != 0 {
		pInvalidateRect.Call(a.lblStatus, 0, 1)
	}
}

var anonModes = []string{"rwd", "r", "none"}

func anonModeShort(mode string) string {
	switch mode {
	case "rwd":
		return T("免密全权", "full access")
	case "r":
		return T("只读", "read-only")
	default:
		return T("禁止匿名", "forbidden")
	}
}

func anonModeLabel(mode string) string {
	switch mode {
	case "rwd":
		return T("免密全权（任何人可读写删除）", "full access (anyone can read/write/delete)")
	case "r":
		return T("只读（可看可下载，不能改）", "read-only")
	default:
		return T("禁止匿名（必须登录）", "forbidden (login required)")
	}
}

// effectiveAnonMode 与鉴权实际行为一致：有 [guest] 用它的 default；
// 没有 guest 时，已有其他账户=禁止匿名，没有任何账户=免密全权。
func (a *guiApp) effectiveAnonMode() (mode string, explicit bool) {
	cfg := a.s.cfg
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	if acc, ok := cfg.lookupAccountLocked("guest"); ok && acc != nil {
		if v, ok := acc.Rules["default"]; ok && len(v) > 0 && v[0] != "" {
			return v[0], true
		}
		return "none", true
	}
	if cfg.hasUserAccountsLocked() {
		return "none", false
	}
	return "rwd", false
}

func (a *guiApp) refreshAnon() {
	mode, explicit := a.effectiveAnonMode()
	idx := 2
	for i, m := range anonModes {
		if m == mode {
			idx = i
			break
		}
	}
	if a.cbAnon != 0 {
		pSendMessage.Call(a.cbAnon, cbSetCurSel, uintptr(idx), 0)
	}
	txt := fmt.Sprintf(T("当前生效：%s", "effective: %s"), anonModeShort(mode))
	if !explicit {
		txt += T("（默认）", " (default)")
	}
	setText(a.lblAnonState, txt)
}

func (a *guiApp) applyAnon() {
	idx, _, _ := pSendMessage.Call(a.cbAnon, cbGetCurSel, 0, 0)
	i := int(int32(idx))
	if i < 0 || i >= len(anonModes) {
		return
	}
	mode := anonModes[i]
	cfg := a.s.cfg
	cfg.mu.Lock()
	key := "guest"
	var acc *Account
	if v, ok := cfg.lookupAccountLocked("guest"); ok && v != nil {
		acc = v
		key = v.Name
	}
	if acc == nil {
		acc = &Account{Name: "guest", Role: RoleUser, Rules: map[string][]string{}}
		cfg.Accounts[key] = acc
		cfg.Order = append(cfg.Order, key)
	}
	if acc.Rules == nil {
		acc.Rules = map[string][]string{}
	}
	if acc.Role == "" {
		acc.Role = RoleUser
	}
	acc.Rules["default"] = []string{mode}
	cfg.mu.Unlock()
	a.saveConfig()
	a.refreshUsers()
	a.logf(T("匿名访问策略已设为：%s", "anonymous policy set to: %s"), anonModeLabel(mode))
}

func (a *guiApp) refreshUsers() {
	cfg := a.s.cfg
	pSendMessage.Call(a.lbUsers, lbResetCont, 0, 0)
	a.names = a.names[:0]
	cfg.mu.RLock()
	for _, name := range cfg.Order {
		acc := cfg.Accounts[name]
		if acc == nil {
			continue
		}
		role := acc.Role
		if role == "" {
			role = RoleUser
		}
		rule := strings.Join(acc.Rules["default"], "|")
		if rule == "" {
			rule = "-"
		}
		pw := T("免密", "no-pw")
		if acc.Password != "" {
			pw = "******"
		}
		line := fmt.Sprintf("%-12s | %-5s | %-4s | %s", acc.Name, role, rule, pw)
		if p, err := syscall.UTF16PtrFromString(line); err == nil {
			pSendMessage.Call(a.lbUsers, lbAddString, 0, uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
		a.names = append(a.names, acc.Name)
	}
	cfg.mu.RUnlock()
	if len(a.names) > 0 {
		pSendMessage.Call(a.lbUsers, lbSetCurSel, 0, 0)
	}
	a.refreshAnon()
}

func (a *guiApp) selectedUser() string {
	idx, _, _ := pSendMessage.Call(a.lbUsers, lbGetCurSel, 0, 0)
	i := int(int32(idx))
	if i < 0 || i >= len(a.names) {
		return ""
	}
	return a.names[i]
}

func (a *guiApp) saveConfig() {
	if err := a.s.persistConfig(); err != nil {
		messageBox(a.hwnd, fmt.Sprintf(T("保存配置失败: %v", "failed to save config: %v"), err),
			"Mini File", mbOK|mbIconError)
		a.logf(T("[错误] 保存配置失败: %v", "[error] save config failed: %v"), err)
	}
}

// ---------------------------------------------------------------- 按钮动作

func (a *guiApp) onCommand(id int) {
	switch id {
	case idOpen:
		u := a.listenURL()
		if err := openURL(u); err != nil {
			messageBox(a.hwnd, T("未能打开浏览器，请手动访问: ", "could not open browser, visit: ")+u,
				"Mini File", mbOK|mbIconWarning)
			return
		}
		a.logf(T("已在浏览器打开 %s", "opened %s in browser"), u)

	case idCopyURL:
		u := a.listenURL()
		if err := clipboardSetText(u); err != nil {
			messageBox(a.hwnd, fmt.Sprintf(T("复制失败: %v", "copy failed: %v"), err), "Mini File", mbOK|mbIconError)
			return
		}
		a.logf(T("已复制地址到剪贴板: %s", "copied to clipboard: %s"), u)

	case idApplyPort:
		v := strings.TrimSpace(getText(a.edPort))
		if _, err := a.s.cfg.confSet("port", v); err != nil {
			messageBox(a.hwnd, fmt.Sprintf(T("端口不合法: %v", "invalid port: %v"), err), "Mini File", mbOK|mbIconWarning)
			return
		}
		a.saveConfig()
		if a.stopped {
			if err := a.s.restart(); err != nil {
				messageBox(a.hwnd, fmt.Sprintf(T("新端口重启失败: %v", "restart on new port failed: %v"), err),
					"Mini File", mbOK|mbIconError)
				a.logf(T("[错误] 新端口重启失败: %v", "[error] restart failed: %v"), err)
				return
			}
			a.stopped = false
		} else {
			if err := a.s.restart(); err != nil {
				a.stopped = true
				a.refreshStatus()
				messageBox(a.hwnd, fmt.Sprintf(T("新端口重启失败: %v", "restart on new port failed: %v"), err),
					"Mini File", mbOK|mbIconError)
				a.logf(T("[错误] 新端口重启失败: %v", "[error] restart failed: %v"), err)
				return
			}
		}
		a.refreshStatus()
		a.logf(T("端口已改为 %d 并生效", "port changed to %d"), a.s.cfg.Port)

	case idRestart:
		if a.stopped {
			if err := a.s.start(); err != nil {
				messageBox(a.hwnd, fmt.Sprintf(T("启动失败: %v", "start failed: %v"), err), "Mini File", mbOK|mbIconError)
				return
			}
			a.stopped = false
		} else if err := a.s.restart(); err != nil {
			messageBox(a.hwnd, fmt.Sprintf(T("重启失败: %v", "restart failed: %v"), err), "Mini File", mbOK|mbIconError)
			return
		}
		a.refreshStatus()
		a.logf(T("服务已重启，监听端口 %d", "restarted on port %d"), a.s.cfg.Port)

	case idStop:
		if a.stopped {
			if err := a.s.start(); err != nil {
				messageBox(a.hwnd, fmt.Sprintf(T("启动失败: %v", "start failed: %v"), err), "Mini File", mbOK|mbIconError)
				return
			}
			a.stopped = false
			a.logf(T("服务已启动，监听端口 %d", "server started on port %d"), a.s.cfg.Port)
		} else {
			a.s.shutdown()
			a.stopped = true
			a.logf(T("HTTP 监听已停止（点“启动”恢复）", "HTTP listener stopped (press Start to resume)"))
		}
		a.refreshStatus()

	case idPickDir:
		dir := pickFolder(a.hwnd, T("选择要共享的目录", "Choose a folder to share"))
		if dir == "" {
			return
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			messageBox(a.hwnd, T("目录不可用: ", "folder not usable: ")+dir, "Mini File", mbOK|mbIconWarning)
			return
		}
		a.s.cfg.mu.RLock()
		existing := append([]string(nil), a.s.cfg.RootPaths...)
		a.s.cfg.mu.RUnlock()
		newRoots := []string{dir}
		if len(existing) > 0 {
			same := len(existing) == 1 && strings.EqualFold(existing[0], dir)
			if !same {
				r := messageBox(a.hwnd,
					T("把这个目录追加到现有共享目录？\n\n是 = 追加    否 = 替换    取消 = 不修改",
						"Append this folder to the existing shared folders?\n\nYes = append    No = replace    Cancel = keep current"),
					"Mini File", mbYesNoCancel|mbIconInformation)
				if r == idCancel {
					return
				}
				if r == idYes {
					newRoots = append(append([]string(nil), existing...), dir)
				}
			}
		}
		a.s.cfg.mu.Lock()
		a.s.cfg.RootPaths = newRoots
		a.s.cfg.mu.Unlock()
		a.s.Roots = append([]string(nil), newRoots...)
		setText(a.edDir, strings.Join(newRoots, " | "))
		a.saveConfig()
		a.logf(T("共享目录已改为 %s", "shared folders changed to %s"), strings.Join(newRoots, " | "))
		if a.stopped {
			if err := a.s.start(); err != nil {
				a.logf(T("[错误] 启动失败: %v", "[error] start failed: %v"), err)
			} else {
				a.stopped = false
				a.refreshStatus()
				a.logf(T("服务已启动，监听端口 %d", "server started on port %d"), a.s.cfg.Port)
			}
		}

	case idApplyAnon:
		a.applyAnon()

	case idSettings:
		a.openSettings()

	case idAddUser:
		a.formAddUser()

	case idChgPwd:
		name := a.selectedUser()
		if name == "" {
			messageBox(a.hwnd, T("请先在列表里选中一个用户", "select a user in the list first"), "Mini File", mbOK|mbIconInformation)
			return
		}
		a.formChangePassword(name)

	case idEditUser:
		name := a.selectedUser()
		if name == "" {
			messageBox(a.hwnd, T("请先在列表里选中一个用户", "select a user in the list first"), "Mini File", mbOK|mbIconInformation)
			return
		}
		a.formEditUser(name)

	case idDelUser:
		name := a.selectedUser()
		if name == "" {
			messageBox(a.hwnd, T("请先在列表里选中一个用户", "select a user in the list first"), "Mini File", mbOK|mbIconInformation)
			return
		}
		a.deleteUser(name)

	case idClearLog:
		a.mu.Lock()
		a.logBuf.Reset()
		a.mu.Unlock()
		setText(a.edLog, "")
	}
}

// deleteUser 删除选中账户；管理员多问一次确认
func (a *guiApp) deleteUser(name string) {
	cfg := a.s.cfg
	cfg.mu.RLock()
	acc, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || acc == nil {
		a.refreshUsers()
		return
	}
	if acc.IsAdmin() && !strings.EqualFold(acc.Name, "guest") {
		msg := fmt.Sprintf(T("%s 是管理员，确认删除？", "%s is an admin, delete it?"), acc.Name)
		if messageBox(a.hwnd, msg, "Mini File", mbYesNo|mbIconWarning) != idYes {
			return
		}
	}
	cfg.mu.Lock()
	realName := acc.Name
	for k := range cfg.Accounts {
		if strings.EqualFold(k, acc.Name) {
			delete(cfg.Accounts, k)
			break
		}
	}
	for i, n := range cfg.Order {
		if strings.EqualFold(n, acc.Name) {
			cfg.Order = append(cfg.Order[:i], cfg.Order[i+1:]...)
			break
		}
	}
	cfg.mu.Unlock()
	a.saveConfig()
	a.refreshUsers()
	a.logf(T("已删除用户 %s", "deleted user %s"), realName)
}

// formAddUser 添加账户：用户名 / 密码 / 确认 / 默认权限 / 角色
func (a *guiApp) formAddUser() {
	var ruleOpts []string
	if isEN() {
		ruleOpts = []string{"rwd — full access", "rw — read+write", "r — read only", "w — write only", "none — no access"}
	} else {
		ruleOpts = []string{"rwd — 全权（读+写+删）", "rw — 读写", "r — 只读", "w — 仅写", "none — 无权限"}
	}
	ruleVals := []string{"rwd", "rw", "r", "w", "none"}
	roles := []string{T("普通用户", "user"), T("管理员", "admin")}
	fields := []formField{
		{label: T("用户名", "User name")},
		{label: T("密码（留空=免密）", "Password (empty = none)"), password: true},
		{label: T("确认密码", "Confirm password"), password: true},
		{label: T("默认权限", "Default rule"), options: ruleOpts, sel: 0},
		{label: T("角色", "Role"), options: roles, sel: 0},
	}
	vals, sels, ok := a.showForm(T("添加用户", "Add user"), fields)
	if !ok {
		return
	}
	name := strings.TrimSpace(vals[0])
	pwd, pwd2 := vals[1], vals[2]
	if name == "" {
		messageBox(a.hwnd, T("用户名不能为空", "user name cannot be empty"), "Mini File", mbOK|mbIconWarning)
		return
	}
	if strings.ContainsAny(name, "[]|=\r\n\t ") {
		messageBox(a.hwnd, T("用户名不能包含空格、方括号、竖线或等号（会写坏 ini 段名）",
			"user name cannot contain spaces, brackets, | or ="), "Mini File", mbOK|mbIconWarning)
		return
	}
	a.s.cfg.mu.RLock()
	_, exists := a.s.cfg.lookupAccountLocked(name)
	a.s.cfg.mu.RUnlock()
	if exists {
		messageBox(a.hwnd, fmt.Sprintf(T("用户 %s 已存在", "user %s already exists"), name), "Mini File", mbOK|mbIconInformation)
		return
	}
	if pwd != pwd2 {
		messageBox(a.hwnd, T("两次输入的密码不一致", "passwords do not match"), "Mini File", mbOK|mbIconWarning)
		return
	}
	if pwd != "" && len(pwd) < 4 {
		messageBox(a.hwnd, T("密码至少 4 位", "password must be at least 4 characters"), "Mini File", mbOK|mbIconWarning)
		return
	}
	rule := ruleVals[0]
	if sels[3] >= 0 && sels[3] < len(ruleVals) {
		rule = ruleVals[sels[3]]
	}
	role := RoleUser
	if strings.EqualFold(name, "admin") || sels[4] == 1 {
		role = RoleAdmin
	}
	a.s.cfg.mu.Lock()
	a.s.cfg.Accounts[name] = &Account{Name: name, Password: hashPassword(pwd), Role: role, Rules: map[string][]string{"default": {rule}}}
	a.s.cfg.Order = append(a.s.cfg.Order, name)
	a.s.cfg.mu.Unlock()
	a.saveConfig()
	a.refreshUsers()
	a.logf(T("已创建用户 %s（权限 %s，角色 %s）", "created user %s (rule %s, role %s)"), name, rule, role)
	if pwd == "" {
		a.logf(T("[注意] %s 没有密码，任何人输入名字即可登录", "[note] %s has no password, anyone can log in as it"), name)
	}
}

func (a *guiApp) formChangePassword(name string) {
	fields := []formField{
		{label: T("新密码（留空=免密）", "New password (empty = none)"), password: true},
		{label: T("确认新密码", "Confirm new password"), password: true},
	}
	vals, _, ok := a.showForm(fmt.Sprintf(T("修改密码 — %s", "Change password — %s"), name), fields)
	if !ok {
		return
	}
	pwd, pwd2 := vals[0], vals[1]
	if pwd != pwd2 {
		messageBox(a.hwnd, T("两次输入的密码不一致", "passwords do not match"), "Mini File", mbOK|mbIconWarning)
		return
	}
	if pwd != "" && len(pwd) < 4 {
		messageBox(a.hwnd, T("密码至少 4 位", "password must be at least 4 characters"), "Mini File", mbOK|mbIconWarning)
		return
	}
	cfg := a.s.cfg
	cfg.mu.Lock()
	acc, found := cfg.lookupAccountLocked(name)
	if found && acc != nil {
		acc.Password = hashPassword(pwd)
		acc.Ver++ // 旧会话立即失效
	}
	cfg.mu.Unlock()
	if !found || acc == nil {
		a.refreshUsers()
		return
	}
	a.saveConfig()
	a.refreshUsers()
	if pwd == "" {
		a.logf(T("用户 %s 已改为免密登录", "user %s is now passwordless"), acc.Name)
	} else {
		a.logf(T("用户 %s 密码已更新（旧会话已失效）", "password updated for %s (old sessions revoked)"), acc.Name)
	}
}

// formEditUser 编辑现有账户的默认权限与角色（密码走“修改密码…”）
func (a *guiApp) formEditUser(name string) {
	cfg := a.s.cfg
	cfg.mu.RLock()
	acc, found := cfg.lookupAccountLocked(name)
	if !found || acc == nil {
		cfg.mu.RUnlock()
		a.refreshUsers()
		return
	}
	curRule := strings.Join(acc.Rules["default"], "|")
	if curRule == "" || curRule == "-" {
		curRule = "rwd"
	}
	curRole := acc.Role
	if curRole == "" {
		curRole = RoleUser
	}
	cfg.mu.RUnlock()

	var ruleOpts []string
	if isEN() {
		ruleOpts = []string{"rwd — full access", "rw — read+write", "r — read only", "w — write only", "none — no access"}
	} else {
		ruleOpts = []string{"rwd — 全权（读+写+删）", "rw — 读写", "r — 只读", "w — 仅写", "none — 无权限"}
	}
	ruleVals := []string{"rwd", "rw", "r", "w", "none"}
	ruleSel := 0
	foundRule := false
	for i, rv := range ruleVals {
		if strings.EqualFold(rv, curRule) {
			ruleSel, foundRule = i, true
			break
		}
	}
	if !foundRule {
		ruleOpts = append(ruleOpts, curRule)
		ruleVals = append(ruleVals, curRule)
		ruleSel = len(ruleVals) - 1
	}
	roles := []string{T("普通用户", "user"), T("管理员", "admin")}
	roleSel := 0
	if strings.EqualFold(curRole, RoleAdmin) {
		roleSel = 1
	}
	fields := []formField{
		{label: T("默认权限", "Default rule"), options: ruleOpts, sel: ruleSel},
		{label: T("角色", "Role"), options: roles, sel: roleSel},
	}
	_, sels, ok := a.showForm(fmt.Sprintf(T("编辑权限 — %s", "Edit access — %s"), name), fields)
	if !ok {
		return
	}
	rule := ruleVals[0]
	if sels[0] >= 0 && sels[0] < len(ruleVals) {
		rule = ruleVals[sels[0]]
	}
	role := RoleUser
	if sels[1] == 1 {
		role = RoleAdmin
	}
	cfg.mu.Lock()
	if acc2, ok2 := cfg.lookupAccountLocked(name); ok2 && acc2 != nil {
		if acc2.Rules == nil {
			acc2.Rules = map[string][]string{}
		}
		acc2.Rules["default"] = []string{rule}
		acc2.Role = role
		acc2.Ver++ // 权限变化后旧会话失效
	}
	cfg.mu.Unlock()
	a.saveConfig()
	a.refreshUsers()
	a.logf(T("已更新用户 %s 的权限（默认权限 %s，角色 %s）", "updated access for %s (default rule %s, role %s)"), name, rule, role)
}

// refreshDirField 把配置里的共享目录同步回主窗口的只读输入框
func (a *guiApp) refreshDirField() {
	a.s.cfg.mu.RLock()
	roots := append([]string(nil), a.s.cfg.RootPaths...)
	a.s.cfg.mu.RUnlock()
	setText(a.edDir, strings.Join(roots, " | "))
}

// ---------------------------------------------------------------- 模态表单（原生 Win32 小对话框）

type formField struct {
	label    string
	value    string
	password bool
	options  []string // 非空则渲染为下拉框
	sel      int
}

type formState struct {
	hwnd  uintptr
	edits []uintptr // 输入框或下拉框句柄
	done  bool
	ok    bool
}

var guiFormCur *formState

func formWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	f := guiFormCur
	if f == nil {
		r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
		return r
	}
	switch msg {
	case wmCommand:
		switch int(wparam & 0xFFFF) {
		case idOK:
			f.done, f.ok = true, true
			return 0
		case idCancel:
			f.done = true
			return 0
		}
	case wmClose:
		f.done = true
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
	return r
}

// showForm 弹出简单的模态表单（标签 + 输入框/下拉框 + 确定/取消），返回各字段值与选中下标
func (a *guiApp) showForm(title string, fields []formField) ([]string, []int, bool) {
	hInst := a.hInst
	cls, _ := syscall.UTF16PtrFromString("MiniFileGuiForm")
	titleP, _ := syscall.UTF16PtrFromString(title)

	const fw, rowH, topPad = 400, 32, 36
	fh := topPad + len(fields)*rowH + 46
	scrW, _, _ := pGetSysMetrics.Call(0) // SM_CXSCREEN
	scrH, _, _ := pGetSysMetrics.Call(1) // SM_CYSCREEN
	x := (int(scrW) - fw) / 2
	y := (int(scrH) - fh) / 2

	hw, _, _ := pCreateWindowEx.Call(wsExDlgModalFrm, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(titleP)),
		wsPopup|wsCaption|wsSysMenu|wsVisible, uintptr(x), uintptr(y), uintptr(fw), uintptr(fh),
		a.hwnd, 0, hInst, 0)
	runtime.KeepAlive(titleP)
	if hw == 0 {
		return nil, nil, false
	}
	st := &formState{hwnd: hw}
	guiFormCur = st
	defer func() { guiFormCur = nil }()

	mk := func(class, text string, style, ex uint32, cx, cy, cw, ch int, id uintptr) uintptr {
		c, _ := syscall.UTF16PtrFromString(class)
		var tp uintptr
		if text != "" {
			if p, err := syscall.UTF16PtrFromString(text); err == nil {
				tp = uintptr(unsafe.Pointer(p))
				defer runtime.KeepAlive(p)
			}
		}
		chw, _, _ := pCreateWindowEx.Call(uintptr(ex), uintptr(unsafe.Pointer(c)), tp, uintptr(style),
			uintptr(cx), uintptr(cy), uintptr(cw), uintptr(ch), hw, id, hInst, 0)
		if chw != 0 && a.font != 0 {
			pSendMessage.Call(chw, wmSetFont, a.font, 1)
		}
		return chw
	}

	for i, fd := range fields {
		rowY := topPad - 14 + i*rowH
		mk("STATIC", fd.label, wsChild|wsVisible, 0, 14, rowY+3, 150, 20, 0)
		if len(fd.options) > 0 {
			cb := mk("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, 170, rowY, 212, 200, uintptr(2000+i))
			for _, o := range fd.options {
				if p, err := syscall.UTF16PtrFromString(o); err == nil {
					pSendMessage.Call(cb, cbAddString, 0, uintptr(unsafe.Pointer(p)))
					runtime.KeepAlive(p)
				}
			}
			sel := fd.sel
			if sel < 0 || sel >= len(fd.options) {
				sel = 0
			}
			pSendMessage.Call(cb, cbSetCurSel, uintptr(sel), 0)
			st.edits = append(st.edits, cb)
			continue
		}
		style := uint32(wsChild | wsVisible | wsTabStop | esAutoHScroll)
		if fd.password {
			style |= esPassword
		}
		st.edits = append(st.edits, mk("EDIT", fd.value, style, wsExClientEdge, 170, rowY, 212, 22, uintptr(2000+i)))
	}
	mk("BUTTON", T("确定", "OK"), wsChild|wsVisible|wsTabStop|bsDefPush, 0, fw-190, fh-38, 80, 26, idOK)
	mk("BUTTON", T("取消", "Cancel"), wsChild|wsVisible|wsTabStop|bsPush, 0, fw-100, fh-38, 80, 26, idCancel)

	pEnableWindow.Call(a.hwnd, 0)
	pShowWindow.Call(hw, 5 /*SW_SHOW*/)
	pUpdateWindow.Call(hw)
	pSetForeground.Call(hw)
	if len(st.edits) > 0 {
		pSetFocus.Call(st.edits[0])
	}

	var m winMsg
	for !st.done {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if dm, _, _ := pIsDialogMessage.Call(hw, uintptr(unsafe.Pointer(&m))); dm == 0 {
			pTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	pDestroyWindow.Call(hw)
	pEnableWindow.Call(a.hwnd, 1)
	pSetForeground.Call(a.hwnd)
	if !st.ok {
		return nil, nil, false
	}
	vals := make([]string, len(fields))
	sels := make([]int, len(fields))
	for i, fd := range fields {
		if len(fd.options) > 0 {
			idx, _, _ := pSendMessage.Call(st.edits[i], cbGetCurSel, 0, 0)
			sels[i] = int(int32(idx))
			if sels[i] >= 0 && sels[i] < len(fd.options) {
				vals[i] = fd.options[sels[i]]
			}
			continue
		}
		vals[i] = getText(st.edits[i])
	}
	return vals, sels, true
}

// ---------------------------------------------------------------- 其他设置对话框

// setDialog 是“其他设置…”模态窗口的状态：左侧列出 confKeySpecs 的全部配置项，
// 右侧编辑选中项并保存，保证 ini/控制台/GUI 三处共用同一张配置表。
type setDialog struct {
	a       *guiApp
	hwnd    uintptr
	lb      uintptr
	ed      uintptr
	chk     uintptr
	cb      uintptr
	btnPick uintptr
	lblKey  uintptr
	lblTip  uintptr
	lblNote uintptr
	done    bool
}

var guiSetCur *setDialog

func settingsWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	sd := guiSetCur
	if sd == nil {
		r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
		return r
	}
	switch msg {
	case wmCommand:
		id := int(wparam & 0xFFFF)
		code := int((wparam >> 16) & 0xFFFF)
		switch id {
		case idSetList:
			if code == lbSelChange {
				sd.showSelected()
			}
			return 0
		case idSetApply:
			sd.applyCurrent()
			return 0
		case idSetPick:
			sd.pickValue()
			return 0
		case idSetClose:
			sd.done = true
			return 0
		}
	case wmClose:
		sd.done = true
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wparam, lparam)
	return r
}

func setListLine(a *guiApp, idx int) string {
	spec := confKeySpecs[idx]
	val, _ := a.s.cfg.confGet(spec.Key)
	return spec.Key + " = " + val
}

func (sd *setDialog) selectIdx() int {
	idx, _, _ := pSendMessage.Call(sd.lb, lbGetCurSel, 0, 0)
	return int(int32(idx))
}

type setControlMode int

const (
	setModeEdit setControlMode = iota
	setModeSwitch
	setModeCombo
)

// setField 描述某个配置项在设置窗口里用什么控件编辑
type setField struct {
	mode   setControlMode
	opts   []string // 下拉框：显示文字
	vals   []string // 下拉框：对应写入值
	pick   string   // ""=无；“dir”=选择目录；“file”=选择文件
	isLang bool
}

func setFieldFor(key string, kind confKind) setField {
	if key == "lang" {
		return setField{
			mode:   setModeCombo,
			opts:   []string{"auto — 跟随浏览器", "zh — 中文", "en — English"},
			vals:   []string{"auto", "zh", "en"},
			isLang: true,
		}
	}
	switch kind {
	case kSwitch:
		return setField{mode: setModeSwitch}
	case kEnum:
		return setField{
			mode: setModeCombo,
			opts: []string{"enable — 开启", "disable — 关闭"},
			vals: []string{"enable", "disable"},
		}
	}
	f := setField{mode: setModeEdit}
	switch key {
	case "path", "log":
		f.pick = "dir"
	case "ssl.cert", "ssl.key", "vfs.file", "events.file":
		f.pick = "file"
	}
	return f
}

func (sd *setDialog) showSelected() {
	idx := sd.selectIdx()
	if idx < 0 || idx >= len(confKeySpecs) {
		setText(sd.lblKey, "")
		setText(sd.lblTip, "")
		return
	}
	spec := &confKeySpecs[idx]
	f := setFieldFor(spec.Key, spec.Kind)
	setText(sd.lblKey, fmt.Sprintf("%s（%s）", spec.Label, spec.Key))
	tip := spec.Usage
	if spec.Kind == kNumber {
		tip += T("\r\n（填数字）", "\r\n(numeric)")
	}
	if len(f.vals) > 0 {
		tip += T("\r\n（下拉选择，无需手填）", "\r\n(pick from the list)")
	}
	if spec.Restart {
		tip += T("\r\n[需重启后生效]", "\r\n[takes effect after restart]")
	}
	setText(sd.lblTip, tip)
	val, _ := sd.a.s.cfg.confGet(spec.Key)

	pShowWindow.Call(sd.ed, swHide)
	pShowWindow.Call(sd.chk, swHide)
	pShowWindow.Call(sd.cb, swHide)
	pShowWindow.Call(sd.btnPick, swHide)

	switch f.mode {
	case setModeSwitch:
		on := false
		if b, err := parseSwitch(val); err == nil {
			on = b
		}
		ck := uintptr(0)
		if on {
			ck = bstChecked
		}
		pSendMessage.Call(sd.chk, bmSetCheck, ck, 0)
		setText(sd.chk, T("启用（true） / 不勾选 = 禁用（false）", "Enabled (true) / unchecked = disabled (false)"))
		pShowWindow.Call(sd.chk, swShow)
	case setModeCombo:
		pSendMessage.Call(sd.cb, cbResetCont, 0, 0)
		sel := 0
		for i, o := range f.opts {
			if p, err := syscall.UTF16PtrFromString(o); err == nil {
				pSendMessage.Call(sd.cb, cbAddString, 0, uintptr(unsafe.Pointer(p)))
				runtime.KeepAlive(p)
			}
			if strings.EqualFold(f.vals[i], val) {
				sel = i
			}
		}
		pSendMessage.Call(sd.cb, cbSetCurSel, uintptr(sel), 0)
		pShowWindow.Call(sd.cb, swShow)
	default:
		setText(sd.ed, val)
		pMoveWindow.Call(sd.ed, 262, 136, 360, 24, 1)
		if f.pick != "" {
			pMoveWindow.Call(sd.ed, 262, 136, 272, 24, 1)
			if f.pick == "dir" {
				setText(sd.btnPick, T("选择目录…", "Choose folder…"))
			} else {
				setText(sd.btnPick, T("选择文件…", "Choose file…"))
			}
			pShowWindow.Call(sd.btnPick, swShow)
		}
		pShowWindow.Call(sd.ed, swShow)
	}
}

func (sd *setDialog) fillList(sel int) {
	pSendMessage.Call(sd.lb, lbResetCont, 0, 0)
	for i := range confKeySpecs {
		p, err := syscall.UTF16PtrFromString(setListLine(sd.a, i))
		if err != nil {
			continue
		}
		pSendMessage.Call(sd.lb, lbAddString, 0, uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
	}
	if sel < 0 || sel >= len(confKeySpecs) {
		sel = 0
	}
	pSendMessage.Call(sd.lb, lbSetCurSel, uintptr(sel), 0)
	sd.showSelected()
}

func (sd *setDialog) pickValue() {
	idx := sd.selectIdx()
	if idx < 0 || idx >= len(confKeySpecs) {
		return
	}
	spec := &confKeySpecs[idx]
	f := setFieldFor(spec.Key, spec.Kind)
	var picked string
	if f.pick == "dir" {
		picked = pickFolder(sd.hwnd, fmt.Sprintf(T("选择目录 — %s", "Choose folder — %s"), spec.Label))
	} else if f.pick == "file" {
		picked = pickFile(sd.hwnd, fmt.Sprintf(T("选择文件 — %s", "Choose file — %s"), spec.Label))
	}
	if picked != "" {
		setText(sd.ed, picked)
	}
}

func (sd *setDialog) applyCurrent() {
	idx := sd.selectIdx()
	if idx < 0 || idx >= len(confKeySpecs) {
		return
	}
	spec := &confKeySpecs[idx]
	f := setFieldFor(spec.Key, spec.Kind)
	var val string
	switch f.mode {
	case setModeSwitch:
		r, _, _ := pSendMessage.Call(sd.chk, bmGetCheck, 0, 0)
		if r == bstChecked {
			val = "true"
		} else {
			val = "false"
		}
	case setModeCombo:
		i, _, _ := pSendMessage.Call(sd.cb, cbGetCurSel, 0, 0)
		n := int(int32(i))
		if n >= 0 && n < len(f.vals) {
			val = f.vals[n]
		} else if cur, ok := sd.a.s.cfg.confGet(spec.Key); ok {
			val = cur
		}
	default:
		val = strings.TrimSpace(getText(sd.ed))
	}
	restart, err := sd.a.s.cfg.confSet(spec.Key, val)
	if err != nil {
		messageBox(sd.hwnd, fmt.Sprintf(T("保存 %s 失败: %v", "failed to save %s: %v"), spec.Key, err),
			"Mini File", mbOK|mbIconWarning)
		return
	}
	sd.a.saveConfig()
	switch spec.Key {
	case "path":
		sd.a.s.cfg.mu.RLock()
		roots := append([]string(nil), sd.a.s.cfg.RootPaths...)
		sd.a.s.cfg.mu.RUnlock()
		sd.a.s.Roots = roots
		sd.a.refreshDirField()
		sd.a.logf(T("共享目录已改为 %s", "shared folders changed to %s"), strings.Join(roots, " | "))
	case "port":
		if ps, ok := sd.a.s.cfg.confGet("port"); ok {
			setText(sd.a.edPort, ps)
		}
		if !sd.a.stopped {
			if rerr := sd.a.s.restart(); rerr != nil {
				sd.a.stopped = true
				messageBox(sd.a.hwnd, fmt.Sprintf(T("新端口重启失败: %v", "restart on new port failed: %v"), rerr),
					"Mini File", mbOK|mbIconError)
				sd.a.logf(T("[错误] 新端口重启失败: %v", "[error] restart failed: %v"), rerr)
			} else {
				sd.a.logf(T("端口已改为 %s 并生效", "port changed to %s"), val)
			}
		}
		sd.a.refreshStatus()
	case "lang":
		sd.a.s.cfg.mu.RLock()
		lang := sd.a.s.cfg.Lang
		sd.a.s.cfg.mu.RUnlock()
		setLang(resolveLang(lang, os.Getenv("LANG")+" "+os.Getenv("LC_ALL")))
	}
	if restart {
		sd.a.logf(T("已保存 %s = %s（需重启服务/程序后生效）", "saved %s = %s (takes effect after restart)"), spec.Key, val)
	} else {
		sd.a.logf(T("已保存 %s = %s", "saved %s = %s"), spec.Key, val)
	}
	// 刷新该行显示，保持选中并重载右侧
	pSendMessage.Call(sd.lb, lbDeleteStr, uintptr(idx), 0)
	if p, e := syscall.UTF16PtrFromString(setListLine(sd.a, idx)); e == nil {
		pSendMessage.Call(sd.lb, lbInsertStr, uintptr(idx), uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
	}
	pSendMessage.Call(sd.lb, lbSetCurSel, uintptr(idx), 0)
	sd.showSelected()
}

// openSettings 打开“其他设置…”窗口，用于在图形界面里修改 ini 支持的每一项配置
func (a *guiApp) openSettings() {
	cls, _ := syscall.UTF16PtrFromString("MiniFileGuiSet")
	titleP, _ := syscall.UTF16PtrFromString(T("其他设置 — Mini File", "Other settings — Mini File"))
	const sw, sh = 640, 480
	scrW, _, _ := pGetSysMetrics.Call(0)
	scrH, _, _ := pGetSysMetrics.Call(1)
	x := (int(scrW) - sw) / 2
	y := (int(scrH) - sh) / 2
	hw, _, _ := pCreateWindowEx.Call(wsExDlgModalFrm, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(titleP)),
		wsPopup|wsCaption|wsSysMenu|wsVisible, uintptr(x), uintptr(y), uintptr(sw), uintptr(sh),
		a.hwnd, 0, a.hInst, 0)
	runtime.KeepAlive(titleP)
	if hw == 0 {
		messageBox(a.hwnd, T("无法创建设置窗口", "failed to create settings window"), "Mini File", mbOK|mbIconError)
		return
	}
	sd := &setDialog{a: a, hwnd: hw}
	guiSetCur = sd

	mk := func(class, text string, style, ex uint32, cx, cy, cw, ch int, id uintptr) uintptr {
		c, _ := syscall.UTF16PtrFromString(class)
		var tp uintptr
		if text != "" {
			if p, err := syscall.UTF16PtrFromString(text); err == nil {
				tp = uintptr(unsafe.Pointer(p))
				defer runtime.KeepAlive(p)
			}
		}
		chw, _, _ := pCreateWindowEx.Call(uintptr(ex), uintptr(unsafe.Pointer(c)), tp, uintptr(style),
			uintptr(cx), uintptr(cy), uintptr(cw), uintptr(ch), hw, id, a.hInst, 0)
		if chw != 0 && a.font != 0 {
			pSendMessage.Call(chw, wmSetFont, a.font, 1)
		}
		return chw
	}
	childVis := uint32(wsChild | wsVisible)
	btnSt := uint32(wsChild | wsVisible | wsTabStop | bsPush)
	edSt := uint32(wsChild | wsVisible | wsTabStop | esAutoHScroll)
	sd.lb = mk("LISTBOX", "", childVis|wsTabStop|wsVScroll|lbsNotify|lbsNoIntegral, wsExClientEdge, 16, 16, 230, 416, idSetList)
	sd.lblKey = mk("STATIC", "", childVis, 0, 262, 18, 360, 22, 0)
	sd.lblTip = mk("STATIC", "", childVis, 0, 262, 44, 360, 86, 0)
	sd.ed = mk("EDIT", "", edSt, wsExClientEdge, 262, 136, 360, 24, idSetEdit)
	sd.chk = mk("BUTTON", T("启用（true） / 不勾选 = 禁用（false）", "Enabled (true) / unchecked = disabled (false)"),
		wsChild|wsTabStop|bsAutoCheckBox, 0, 262, 136, 360, 24, idSetChk)
	sd.cb = mk("COMBOBOX", "", wsChild|wsTabStop|wsVScroll|cbsDropDownList, 0, 262, 136, 230, 200, idSetCombo)
	sd.btnPick = mk("BUTTON", T("选择…", "Choose…"), btnSt, 0, 542, 136, 80, 24, idSetPick)
	mk("BUTTON", T("保存此项", "Save item"), btnSt|bsDefPush, 0, 262, 172, 130, 28, idSetApply)
	mk("BUTTON", T("关闭", "Close"), btnSt, 0, 492, 172, 130, 28, idSetClose)
	note := fmt.Sprintf(T("左侧是全部配置项（key = 当前值）。\r\n开关项用勾选框，枚举/语言用下拉框，路径类可点“选择…”，其余填写文本或数字。\r\n选中左侧某项，修改后点“保存此项”即写入配置文件。\r\n带 [需重启后生效] 的项需点“重启服务”或重启程序。\r\n\r\n配置文件: %s",
		"Left: every setting (key = current value).\r\nToggles use a checkbox, enums/language use a dropdown, paths have a Choose button.\r\nSelect an item on the left, edit, then click \"Save item\".\r\nItems marked [takes effect after restart] need Restart service or program restart.\r\n\r\nConfig file: %s"), a.s.cfg.confPath())
	sd.lblNote = mk("STATIC", note, childVis, 0, 262, 216, 360, 150, 0)
	_ = sd.lblNote

	sd.fillList(0)

	pEnableWindow.Call(a.hwnd, 0)
	pShowWindow.Call(hw, 5 /*SW_SHOW*/)
	pUpdateWindow.Call(hw)
	pSetForeground.Call(hw)
	pSetFocus.Call(sd.lb)

	var m winMsg
	for !sd.done {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if dm, _, _ := pIsDialogMessage.Call(hw, uintptr(unsafe.Pointer(&m))); dm == 0 {
			pTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	guiSetCur = nil
	pDestroyWindow.Call(hw)
	pEnableWindow.Call(a.hwnd, 1)
	pSetForeground.Call(a.hwnd)
}

// ---------------------------------------------------------------- 小工具：剪贴板 / 目录选择

func clipboardSetText(s string) error {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return err
	}
	r, _, _ := pOpenClipboard.Call(0)
	if r == 0 {
		return fmt.Errorf("OpenClipboard failed")
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	mem, _, _ := pGlobalAlloc.Call(0x0002 /*GMEM_MOVEABLE*/, uintptr(len(u)*2))
	if mem == 0 {
		return fmt.Errorf("GlobalAlloc failed")
	}
	ptr, _, _ := pGlobalLock.Call(mem)
	if ptr == 0 {
		pGlobalUnlock.Call(mem)
		return fmt.Errorf("GlobalLock failed")
	}
	// GlobalLock 返回的是 Win32 堆地址（uintptr），先落到 unsafe.Pointer 变量再切片，
	// 避免 unsafe.Pointer(uintptr) 直接转换触发 go vet 的 unsafeptr 告警
	var memPtr unsafe.Pointer
	*(*uintptr)(unsafe.Pointer(&memPtr)) = ptr
	dst := unsafe.Slice((*uint16)(memPtr), len(u))
	copy(dst, u)
	pGlobalUnlock.Call(mem)
	if r, _, _ = pSetClipboard.Call(13 /*CF_UNICODETEXT*/, mem); r == 0 {
		return fmt.Errorf("SetClipboardData failed")
	}
	return nil
}

// pickFile 弹出带文件列表的系统选择框（BIF_BROWSEINCLUDEFILES）；取消返回空串
func pickFile(owner uintptr, title string) string {
	disp := make([]uint16, 260)
	t, _ := syscall.UTF16PtrFromString(title)
	bi := browseInfoW{
		hwndOwner:      owner,
		pszDisplayName: &disp[0],
		lpszTitle:      t,
		ulFlags:        0x0001 | 0x0040 | 0x4000, // BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE | BIF_BROWSEINCLUDEFILES
	}
	pidl, _, _ := pSHBrowseFolder.Call(uintptr(unsafe.Pointer(&bi)))
	runtime.KeepAlive(t)
	if pidl == 0 {
		return ""
	}
	defer pCoTaskMemFree.Call(pidl)
	buf := make([]uint16, 1024)
	ok, _, _ := pSHGetPathFromID.Call(pidl, uintptr(unsafe.Pointer(&buf[0])))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// pickFolder 弹出系统目录选择对话框；取消返回空串
func pickFolder(owner uintptr, title string) string {
	disp := make([]uint16, 260)
	t, _ := syscall.UTF16PtrFromString(title)
	bi := browseInfoW{
		hwndOwner:      owner,
		pszDisplayName: &disp[0],
		lpszTitle:      t,
		ulFlags:        0x0001 | 0x0040, // BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE
	}
	pidl, _, _ := pSHBrowseFolder.Call(uintptr(unsafe.Pointer(&bi)))
	runtime.KeepAlive(t)
	if pidl == 0 {
		return ""
	}
	defer pCoTaskMemFree.Call(pidl)
	buf := make([]uint16, 260)
	ok, _, _ := pSHGetPathFromID.Call(pidl, uintptr(unsafe.Pointer(&buf[0])))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// ---------------------------------------------------------------- 入口

// runGUI 启动图形界面并阻塞直到窗口关闭，返回进程退出码
func runGUI(s *Server, autoOpen bool) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED，供 SHBrowseForFolderW 使用

	hInst, _, _ := pGetModuleHandle.Call(0)
	a := &guiApp{s: s, hInst: hInst, logCh: make(chan string, 256), stopped: guiStartFailed}
	guiAppCur = a

	// 现代浅色主题：雅黑字体 + 深色顶栏 + 白卡片 + 扁平按钮
	a.font = makeUIFont(-14, 400)
	a.fontBold = makeUIFont(-15, 700)
	a.fontTitle = makeUIFont(-26, 700)
	a.fontSmall = makeUIFont(-12, 400)
	a.whiteBrush, _, _ = pCreateBrush.Call(rgb(255, 255, 255))
	a.bgBrush, _, _ = pCreateBrush.Call(rgb(241, 245, 249))
	a.headerBrush, _, _ = pCreateBrush.Call(rgb(30, 41, 59))
	a.accentBrush, _, _ = pCreateBrush.Call(uiAccent)
	a.accentPen, _, _ = pCreatePen.Call(0, 1, uiAccent)
	a.borderPen, _, _ = pCreatePen.Call(0, 1, rgb(221, 227, 235))
	a.hollowBrush, _, _ = pGetStockObject.Call(5) // HOLLOW_BRUSH，用于透明标签
	faceBrush := a.bgBrush                        // 兼容旧变量名：窗口类背景 = 浅灰底

	guiOnce.Do(func() {
		guiWndProc = syscall.NewCallback(startupWndProc)
		guiFormProc = syscall.NewCallback(formWndProc)
		guiSetProc = syscall.NewCallback(settingsWndProc)
	})

	mainCls, _ := syscall.UTF16PtrFromString("MiniFileGuiMain")
	formCls, _ := syscall.UTF16PtrFromString("MiniFileGuiForm")
	setCls, _ := syscall.UTF16PtrFromString("MiniFileGuiSet")
	cursor, _, _ := pLoadCursor.Call(0, 32512) // IDC_ARROW
	icon, _, _ := pLoadIcon.Call(0, 32512)     // IDI_APPLICATION

	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		lpfnWndProc:   guiWndProc,
		hInstance:     hInst,
		hIcon:         icon,
		hCursor:       cursor,
		hbrBackground: faceBrush,
		lpszClassName: mainCls,
	}
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	wc.lpfnWndProc = guiFormProc
	wc.lpszClassName = formCls
	wc.hIcon = 0
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	wc.lpfnWndProc = guiSetProc
	wc.lpszClassName = setCls
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(mainCls)
	runtime.KeepAlive(formCls)
	runtime.KeepAlive(setCls)

	title := fmt.Sprintf("Mini File %s", version)
	titleP, _ := syscall.UTF16PtrFromString(title)
	scrW, _, _ := pGetSysMetrics.Call(0)
	scrH, _, _ := pGetSysMetrics.Call(1)
	wx, wy := (int(scrW)-guiW)/2, (int(scrH)-guiH)/2
	if wx < 0 {
		wx = 0
	}
	if wy < 0 {
		wy = 0
	}
	hwnd, _, _ := pCreateWindowEx.Call(wsExControlParnt, uintptr(unsafe.Pointer(mainCls)), uintptr(unsafe.Pointer(titleP)),
		wsOverlapped|wsCaption|wsSysMenu|wsMinimizeBox|wsClipChildren|wsClipSiblings,
		uintptr(wx), uintptr(wy), guiW, guiH, 0, 0, hInst, 0)
	if hwnd == 0 {
		messageBox(0, T("创建窗口失败", "failed to create window"), "Mini File", mbOK|mbIconError)
		return 1
	}
	a.hwnd = hwnd
	a.buildUI()
	a.cfgToFields()
	a.refreshStatus()
	a.refreshUsers()

	a.logf("MINI FILE %s  %s", version, T("已启动", "started"))
	s.cfg.mu.RLock()
	port := s.cfg.Port
	s.cfg.mu.RUnlock()
	a.logf(T("本机地址: http://127.0.0.1:%d", "local URL: http://127.0.0.1:%d"), port)
	for _, ip := range localIPs() {
		a.logf(T("局域网地址: http://%s:%d", "LAN URL: http://%s:%d"), ip, port)
	}
	a.logf(T("共享目录: %s", "shared folder: %s"), strings.Join(a.s.Roots, " | "))
	a.logf(T("配置文件: %s", "config file: %s"), s.cfg.confPath())
	if strings.TrimSpace(guiInitialNotice) != "" {
		a.logf("%s", strings.TrimRight(guiInitialNotice, "\r\n"))
	}
	if a.stopped {
		a.logf(T("服务当前未启动：请在界面里改端口/共享目录后点“启动”。", "Service is not running: change port/folder above, then click Start."))
	}
	if autoOpen && !a.stopped {
		if err := openURL(a.listenURL()); err != nil {
			a.logf(T("未能自动打开浏览器（可点“打开网页”）", "could not open browser automatically (click Open page)"))
		} else {
			a.logf(T("已在浏览器打开 %s", "opened %s in browser"), a.listenURL())
		}
	}
	a.pumpLog()

	pShowWindow.Call(hwnd, 5 /*SW_SHOW*/)
	pUpdateWindow.Call(hwnd)

	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if dm, _, _ := pIsDialogMessage.Call(hwnd, uintptr(unsafe.Pointer(&m))); dm == 0 {
			pTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
		}
		a.pumpLog()
	}
	a.s.shutdown()
	return 0
}

// buildUI 创建全部子控件（固定窗口，坐标写死，不需要 WM_SIZE 重排）
func (a *guiApp) buildUI() {
	const (
		childVis = wsChild | wsVisible
		btnDraw  = wsChild | wsVisible | wsTabStop | bsOwnerDraw
		edSt     = wsChild | wsVisible | wsTabStop | esAutoHScroll
	)

	// ---- 顶栏右侧：其他设置 ----
	a.createChild("BUTTON", T("其他设置…", "Other settings…"), btnDraw, 0, 636, 17, 104, 30, idSettings)

	// ---- 服务卡片 (20,76,740,240) ----
	a.createChildFont("STATIC", T("服务", "Server"), childVis, 0, 40, 88, 200, 22, 0, a.fontBold)
	a.lblStatus = a.createChild("STATIC", "", childVis, 0, 40, 118, 360, 22, 0)
	a.createChild("STATIC", T("端口", "Port"), childVis, 0, 420, 120, 36, 20, 0)
	a.edPort = a.createChild("EDIT", "", edSt, wsExClientEdge, 458, 116, 56, 26, 0)
	a.createChild("BUTTON", T("应用", "Apply"), btnDraw, 0, 518, 116, 52, 26, idApplyPort)
	a.btnRestart = a.createChild("BUTTON", T("重启服务", "Restart"), btnDraw, 0, 574, 116, 66, 26, idRestart)
	a.btnStop = a.createChild("BUTTON", T("停止", "Stop"), btnDraw, 0, 644, 116, 76, 26, idStop)

	a.createChild("STATIC", T("服务地址", "URL"), childVis, 0, 40, 162, 64, 20, 0)
	a.edURL = a.createChild("EDIT", "", wsChild|wsVisible|wsTabStop|esReadOnly|esAutoHScroll, wsExClientEdge, 108, 157, 396, 26, 0)
	a.createChild("BUTTON", T("复制地址", "Copy URL"), btnDraw, 0, 510, 157, 78, 26, idCopyURL)
	a.btnOpen = a.createChild("BUTTON", T("打开网页", "Open page"), btnDraw, 0, 594, 157, 126, 26, idOpen)

	a.createChild("STATIC", T("共享目录", "Folder"), childVis, 0, 40, 202, 64, 20, 0)
	a.edDir = a.createChild("EDIT", "", wsChild|wsVisible|esReadOnly|esAutoHScroll, wsExClientEdge, 108, 197, 514, 26, 0)
	a.createChild("BUTTON", T("更换目录…", "Change folder…"), btnDraw, 0, 628, 197, 92, 26, idPickDir)

	// ---- 匿名访问卡片 (20,252,740,332) ----
	a.createChildFont("STATIC", T("匿名访问", "Anonymous access"), childVis, 0, 40, 260, 200, 22, 0, a.fontBold)
	a.cbAnon = a.createChild("COMBOBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|cbsDropDownList, 0, 40, 288, 320, 200, 0)
	for _, m := range anonModes {
		if p, err := syscall.UTF16PtrFromString(anonModeLabel(m)); err == nil {
			pSendMessage.Call(a.cbAnon, cbAddString, 0, uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
	}
	a.lblAnonState = a.createChildFont("STATIC", "", childVis, 0, 374, 291, 250, 20, 0, a.fontSmall)
	a.createChild("BUTTON", T("应用策略", "Apply"), btnDraw, 0, 640, 287, 80, 26, idApplyAnon)

	// ---- 账户与权限卡片 (20,344,740,514) ----
	a.createChildFont("STATIC", T("账户与权限", "Accounts & permissions"), childVis, 0, 40, 352, 300, 22, 0, a.fontBold)
	a.lbUsers = a.createChild("LISTBOX", "", wsChild|wsVisible|wsTabStop|wsVScroll|lbsNotify|lbsNoIntegral, wsExClientEdge, 40, 378, 456, 118, 0)
	a.createChild("BUTTON", T("添加用户…", "Add user…"), btnDraw, 0, 510, 378, 210, 26, idAddUser)
	a.createChild("BUTTON", T("修改密码…", "Change password…"), btnDraw, 0, 510, 410, 210, 26, idChgPwd)
	a.createChild("BUTTON", T("编辑权限…", "Edit access…"), btnDraw, 0, 510, 442, 210, 26, idEditUser)
	a.createChild("BUTTON", T("删除用户", "Delete user"), btnDraw, 0, 510, 474, 210, 26, idDelUser)

	// ---- 运行日志卡片 (20,526,740,678) ----
	a.createChildFont("STATIC", T("运行日志", "Log"), childVis, 0, 40, 534, 200, 22, 0, a.fontBold)
	a.edLog = a.createChild("EDIT", "", wsChild|wsVisible|wsVScroll|esMultiline|esReadOnly|esAutoVScroll|esNoHideSel, wsExClientEdge, 40, 560, 588, 104, 0)
	a.createChild("BUTTON", T("清空日志", "Clear log"), btnDraw, 0, 636, 560, 84, 28, idClearLog)
}

// cfgToFields 把配置里的端口/共享目录填到界面上
func (a *guiApp) cfgToFields() {
	a.s.cfg.mu.RLock()
	port := a.s.cfg.Port
	a.s.cfg.mu.RUnlock()
	setText(a.edPort, fmt.Sprintf("%d", port))
	a.refreshDirField()
}

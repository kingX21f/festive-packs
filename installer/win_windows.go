//go:build windows

package main

// The native window: a borderless Win32 window that shows the frames the app draws.

import (
	"math"
	"runtime"
	"syscall"
	"unsafe"
)

func init() { runtime.LockOSThread() } // the window lives on the main thread

var (
	gdi32  = syscall.NewLazyDLL("gdi32.dll")
	dwmapi = syscall.NewLazyDLL("dwmapi.dll")

	pRegisterClassEx  = user32.NewProc("RegisterClassExW")
	pCreateWindowEx   = user32.NewProc("CreateWindowExW")
	pDefWindowProc    = user32.NewProc("DefWindowProcW")
	pGetMessage       = user32.NewProc("GetMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessage  = user32.NewProc("DispatchMessageW")
	pPostQuitMessage  = user32.NewProc("PostQuitMessage")
	pPostMessage      = user32.NewProc("PostMessageW")
	pShowWindow       = user32.NewProc("ShowWindow")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pBeginPaint       = user32.NewProc("BeginPaint")
	pEndPaint         = user32.NewProc("EndPaint")
	pInvalidateRect   = user32.NewProc("InvalidateRect")
	pSetTimer         = user32.NewProc("SetTimer")
	pLoadCursor       = user32.NewProc("LoadCursorW")
	pSetCursor        = user32.NewProc("SetCursor")
	pTrackMouseEvent  = user32.NewProc("TrackMouseEvent")
	pSetWindowPos     = user32.NewProc("SetWindowPos")
	pScreenToClient   = user32.NewProc("ScreenToClient")
	pSetCapture       = user32.NewProc("SetCapture")
	pReleaseCapture   = user32.NewProc("ReleaseCapture")
	pIsIconic         = user32.NewProc("IsIconic")
	pFindWindow       = user32.NewProc("FindWindowW")
	pSetForeground    = user32.NewProc("SetForegroundWindow")
	pSendMessage      = user32.NewProc("SendMessageW")
	pLoadImage        = user32.NewProc("LoadImageW")
	pCreateIconInd    = user32.NewProc("CreateIconIndirect")
	pSysParamsInfo    = user32.NewProc("SystemParametersInfoW")
	pDpiForSystem     = user32.NewProc("GetDpiForSystem")
	pDpiForWindow     = user32.NewProc("GetDpiForWindow")
	pDpiAwareCtx      = user32.NewProc("SetProcessDpiAwarenessContext")
	pDpiAware         = user32.NewProc("SetProcessDPIAware")
	pSetDIBits        = gdi32.NewProc("SetDIBitsToDevice")
	pCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	pCreateBitmap     = gdi32.NewProc("CreateBitmap")
	pDwmSetAttr       = dwmapi.NewProc("DwmSetWindowAttribute")
	pGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	pCreateMutex      = kernel32.NewProc("CreateMutexW")
)

const (
	wsPopup       = 0x80000000
	wsMinimizeBox = 0x00020000
	wsSysMenu     = 0x00080000
	wsExAppWindow = 0x00040000
	csDropShadow  = 0x00020000

	wmDestroy     = 0x0002
	wmPaint       = 0x000F
	wmClose       = 0x0010
	wmEraseBkgnd  = 0x0014
	wmSetCursor   = 0x0020
	wmSetIcon     = 0x0080
	wmNcHitTest   = 0x0084
	wmKeyDown     = 0x0100
	wmTimer       = 0x0113
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmMouseLeave  = 0x02A3
	wmDpiChanged  = 0x02E0
	wmAppRemove   = 0x8001

	htClient  = 1
	htCaption = 2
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
	ptX, ptY int32
	lPrivate uint32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     [4]int32
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type trackMouseEvent struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

const className = "EchoChristmasLobbyWindow"

type win struct {
	hwnd     uintptr
	u        *UI
	frame    *Canvas
	arrow    uintptr
	hand     uintptr
	tracking bool
	closing  bool
}

var theWin *win

func lo16(v uintptr) int { return int(int16(v & 0xFFFF)) }
func hi16(v uintptr) int { return int(int16((v >> 16) & 0xFFFF)) }

// fitScale: the screen's scale, made smaller if the window wouldn't fit on screen.
func fitScale(dpiScale float64) float64 {
	var work [4]int32
	pSysParamsInfo.Call(0x0030, 0, uintptr(unsafe.Pointer(&work)), 0) // SPI_GETWORKAREA
	ww, wh := float64(work[2]-work[0]), float64(work[3]-work[1])
	s := dpiScale
	if ww > 0 && wh > 0 {
		s = math.Min(s, math.Min(ww*0.96/LW, wh*0.94/LH))
	}
	return floorScale(s)
}

func runWindow(u *UI) {
	// already open? bring that window forward instead
	name, _ := syscall.UTF16PtrFromString("Local\\EchoChristmasLobbyWindow")
	if _, _, e := pCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(name))); e == syscall.ERROR_ALREADY_EXISTS {
		cls, _ := syscall.UTF16PtrFromString(className)
		if h, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(cls)), 0); h != 0 {
			if u.dialog == "remove" {
				pPostMessage.Call(h, wmAppRemove, 0, 0)
			}
			pShowWindow.Call(h, 9) // SW_RESTORE
			pSetForeground.Call(h)
			return
		}
	}

	if pDpiAwareCtx.Find() == nil {
		pDpiAwareCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	} else if pDpiAware.Find() == nil {
		pDpiAware.Call()
	}
	dpi := 96.0
	if pDpiForSystem.Find() == nil {
		if d, _, _ := pDpiForSystem.Call(); d > 0 {
			dpi = float64(d)
		}
	}
	u.setScale(fitScale(dpi / 96))

	w := &win{u: u}
	theWin = w
	hInst, _, _ := pGetModuleHandle.Call(0)
	w.arrow, _, _ = pLoadCursor.Call(0, 32512)
	w.hand, _, _ = pLoadCursor.Call(0, 32649)
	bigIcon, smallIcon := appIcons(hInst)

	cls, _ := syscall.UTF16PtrFromString(className)
	wc := wndClassEx{
		style:         csDropShadow,
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInst,
		hIcon:         bigIcon,
		hCursor:       w.arrow,
		lpszClassName: cls,
		hIconSm:       smallIcon,
	}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))

	var work [4]int32
	pSysParamsInfo.Call(0x0030, 0, uintptr(unsafe.Pointer(&work)), 0)
	x := int(work[0]) + (int(work[2]-work[0])-u.W)/2
	y := int(work[1]) + (int(work[3]-work[1])-u.H)/2
	title, _ := syscall.UTF16PtrFromString("Echo VR Christmas Lobby")
	hwnd, _, _ := pCreateWindowEx.Call(wsExAppWindow, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		wsPopup|wsMinimizeBox|wsSysMenu, uintptr(x), uintptr(y), uintptr(u.W), uintptr(u.H), 0, 0, hInst, 0)
	if hwnd == 0 {
		showMessage("Echo VR Christmas Lobby", "The window couldn't be created.")
		return
	}
	w.hwnd = hwnd
	pSendMessage.Call(hwnd, wmSetIcon, 1, bigIcon)
	pSendMessage.Call(hwnd, wmSetIcon, 0, smallIcon)
	pref := int32(2) // Windows 11: rounded corners
	pDwmSetAttr.Call(hwnd, 33, uintptr(unsafe.Pointer(&pref)), 4)
	dark := int32(1)
	pDwmSetAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)

	// the window's own scale may differ from the system's (other monitor)
	if pDpiForWindow.Find() == nil {
		if d, _, _ := pDpiForWindow.Call(hwnd); d > 0 && float64(d) != dpi {
			u.setScale(fitScale(float64(d) / 96))
			pSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(u.W), uintptr(u.H), 0x0002|0x0004|0x0010) // NOMOVE|NOZORDER|NOACTIVATE
		}
	}
	w.frame = u.Frame()
	pShowWindow.Call(hwnd, 5) // SW_SHOW
	pSetForeground.Call(hwnd)
	pSetTimer.Call(hwnd, 1, 33, 0)

	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (w *win) close() {
	if w.closing {
		return
	}
	w.closing = true
	pDestroyWindow.Call(w.hwnd) // a running job finishes in the background (runUI waits for it)
}

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	w := theWin
	if w == nil || w.hwnd == 0 {
		r, _, _ := pDefWindowProc.Call(hwnd, msg, wParam, lParam)
		return r
	}
	u := w.u
	switch msg {
	case wmTimer:
		if iconic, _, _ := pIsIconic.Call(hwnd); iconic != 0 {
			return 0
		}
		w.frame = u.Frame()
		if u.quit {
			u.quit = false
			w.close()
			return 0
		}
		if u.minimize {
			u.minimize = false
			pShowWindow.Call(hwnd, 6) // SW_MINIMIZE
		}
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if f := w.frame; f != nil {
			bi := bitmapInfoHeader{biWidth: int32(f.W), biHeight: -int32(f.H), biPlanes: 1, biBitCount: 32}
			bi.biSize = uint32(unsafe.Sizeof(bi))
			pSetDIBits.Call(hdc, 0, 0, uintptr(f.W), uintptr(f.H), 0, 0, 0, uintptr(f.H),
				uintptr(unsafe.Pointer(&f.Pix[0])), uintptr(unsafe.Pointer(&bi)), 0)
		}
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmEraseBkgnd:
		return 1
	case wmNcHitTest:
		pt := [2]int32{int32(lo16(lParam)), int32(hi16(lParam))}
		pScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if u.Draggable(float64(pt[0]), float64(pt[1])) {
			return htCaption
		}
		return htClient
	case wmSetCursor:
		if lParam&0xFFFF == htClient {
			if u.Cursor() {
				pSetCursor.Call(w.hand)
			} else {
				pSetCursor.Call(w.arrow)
			}
			return 1
		}
	case wmMouseMove:
		if !w.tracking {
			t := trackMouseEvent{dwFlags: 2, hwndTrack: hwnd} // TME_LEAVE
			t.cbSize = uint32(unsafe.Sizeof(t))
			pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
			w.tracking = true
		}
		u.MouseMove(float64(lo16(lParam)), float64(hi16(lParam)))
		return 0
	case wmMouseLeave:
		w.tracking = false
		u.MouseLeave()
		return 0
	case wmLButtonDown:
		pSetCapture.Call(hwnd)
		u.MouseDown(float64(lo16(lParam)), float64(hi16(lParam)))
		return 0
	case wmLButtonUp:
		pReleaseCapture.Call()
		u.MouseUp(float64(lo16(lParam)), float64(hi16(lParam)))
		return 0
	case wmKeyDown:
		switch wParam {
		case 0x1B:
			u.Key("esc")
		case 0x25:
			u.Key("left")
		case 0x27:
			u.Key("right")
		}
		return 0
	case wmDpiChanged:
		u.setScale(fitScale(float64(lo16(wParam)) / 96))
		rc := (*[4]int32)(unsafe.Pointer(lParam))
		pSetWindowPos.Call(hwnd, 0, uintptr(rc[0]), uintptr(rc[1]), uintptr(u.W), uintptr(u.H), 0x0004|0x0010)
		w.frame = u.Frame()
		return 0
	case wmAppRemove:
		if u.snap.anyOn() {
			u.dialog = "remove"
		}
		return 0
	case wmClose:
		w.close()
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}

// appIcons loads the icon built into the exe, or draws one if it's missing.
func appIcons(hInst uintptr) (big, small uintptr) {
	big, _, _ = pLoadImage.Call(hInst, 1, 1, 32, 32, 0)   // IMAGE_ICON, resource #1
	small, _, _ = pLoadImage.Call(hInst, 1, 1, 16, 16, 0) // (LR_DEFAULTCOLOR)
	if big != 0 && small != 0 {
		return
	}
	if u := theWinLogo(); u != nil {
		big, small = makeIcon(u.Resize(32, 32)), makeIcon(u.Resize(16, 16))
	}
	return
}

func theWinLogo() *Img {
	if theWin != nil && theWin.u != nil {
		return theWin.u.logo
	}
	return nil
}

func makeIcon(m *Img) uintptr {
	bi := bitmapInfoHeader{biWidth: int32(m.W), biHeight: int32(m.H), biPlanes: 1, biBitCount: 32}
	bi.biSize = uint32(unsafe.Sizeof(bi))
	var bits uintptr
	color, _, _ := pCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if color == 0 || bits == 0 {
		return 0
	}
	dst := unsafe.Slice((*byte)(unsafe.Pointer(bits)), m.W*m.H*4)
	for y := 0; y < m.H; y++ { // bottom-up rows
		copy(dst[(m.H-1-y)*m.W*4:(m.H-y)*m.W*4], m.Pix[y*m.W*4:(y+1)*m.W*4])
	}
	mask, _, _ := pCreateBitmap.Call(uintptr(m.W), uintptr(m.H), 1, 1, 0)
	ii := iconInfo{fIcon: 1, hbmMask: mask, hbmColor: color}
	h, _, _ := pCreateIconInd.Call(uintptr(unsafe.Pointer(&ii)))
	return h
}

func renderTests(u *UI) {}

//go:build !ios

package app

import (
	"sync"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func TestIsMacCommandPeriodKeyEvent(t *testing.T) {
	const (
		caps   = 1 << 16
		numpad = 1 << 21
		keyUp  = 11
	)
	tests := []struct {
		name      string
		evType    uint
		mods      uint
		charLen   uint
		firstChar uint16
		want      bool
	}{
		{"Cmd+.", nsEventTypeKeyDown, nsEventModifierFlagCommand, 1, '.', true},
		{"Cmd+Caps+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | caps, 1, '.', true},
		{"Cmd+Numpad+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | numpad, 1, '.', true},
		{"Cmd+Shift+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagShift, 1, '.', true},
		{"Cmd+Shift+Caps+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagShift | caps, 1, '.', true},
		{"Cmd+Alt+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagOption, 1, '.', false},
		{"Cmd+Ctrl+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagControl, 1, '.', false},
		{"Cmd+Shift+Alt+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagShift | nsEventModifierFlagOption, 1, '.', false},
		{"Cmd+Shift+Ctrl+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagShift | nsEventModifierFlagControl, 1, '.', false},
		{"Ctrl+.", nsEventTypeKeyDown, nsEventModifierFlagControl, 1, '.', false},
		{"Alt+.", nsEventTypeKeyDown, nsEventModifierFlagOption, 1, '.', false},
		{"Plain .", nsEventTypeKeyDown, 0, 1, '.', false},
		{"Cmd+,", nsEventTypeKeyDown, nsEventModifierFlagCommand, 1, ',', false},
		{"Cmd+/", nsEventTypeKeyDown, nsEventModifierFlagCommand, 1, '/', false},
		{"Cmd+ideographic period", nsEventTypeKeyDown, nsEventModifierFlagCommand, 1, '。', false},
		{"Empty chars", nsEventTypeKeyDown, nsEventModifierFlagCommand, 0, '.', false},
		{"Multi-char string", nsEventTypeKeyDown, nsEventModifierFlagCommand, 2, '.', false},
		{"KeyUp Cmd+.", keyUp, nsEventModifierFlagCommand, 1, '.', false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := isMacCommandPeriodKeyEvent(tc.evType, tc.mods, tc.charLen, tc.firstChar)
			if got != tc.want {
				t.Fatalf("isMacCommandPeriodKeyEvent(%d, %#x, %d, %q) = %v, want %v",
					tc.evType, tc.mods, tc.charLen, rune(tc.firstChar), got, tc.want)
			}
		})
	}
}

type testNSPoint struct{ X, Y float64 }

var (
	testAppKitOnce sync.Once
	testAppKitErr  error
	testMsgKeyEv   func(objc.Class, objc.SEL, uint, testNSPoint, uint, float64, int, uintptr, objc.ID, objc.ID, bool, uint16) objc.ID
)

func loadTestAppKit(t *testing.T) {
	t.Helper()
	testAppKitOnce.Do(func() {
		for _, path := range []string{
			"/System/Library/Frameworks/Foundation.framework/Foundation",
			"/System/Library/Frameworks/AppKit.framework/AppKit",
		} {
			if _, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
				testAppKitErr = err
				return
			}
		}
		lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			testAppKitErr = err
			return
		}
		addr, err := purego.Dlsym(lib, "objc_msgSend")
		if err != nil {
			testAppKitErr = err
			return
		}
		purego.RegisterFunc(&testMsgKeyEv, addr)
	})
	if testAppKitErr != nil {
		t.Fatalf("load AppKit for test: %v", testAppKitErr)
	}
}

func makeTestKeyEvent(evType, mods uint, chars, charsNoMods string, keyCode uint16) objc.ID {
	nsStr := func(s string) objc.ID {
		return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
	}
	return testMsgKeyEv(
		objc.GetClass("NSEvent"),
		objc.RegisterName("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
		evType, testNSPoint{}, mods, 0, 0, 0, nsStr(chars), nsStr(charsNoMods), false, keyCode,
	)
}

func TestInstallCommandPeriodHookOnClass(t *testing.T) {
	loadTestAppKit(t)

	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))

	var (
		keyWindow      = true
		firstResponder objc.ID
		attachedSheet  objc.ID
		menuHandled    bool
		menuReenter    bool
		menuCalls      int
		keyDownEvents  []objc.ID
		superCalls     int
		superResult    bool
		testView       objc.ID
	)

	winCls, err := objc.RegisterClass(
		"HuncrowTestCmdPeriodWindow",
		objc.GetClass("NSObject"),
		nil, nil,
		[]objc.MethodDef{
			{Cmd: objc.RegisterName("isKeyWindow"), Fn: func(self objc.ID, _ objc.SEL) bool { return keyWindow }},
			{Cmd: objc.RegisterName("firstResponder"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return firstResponder }},
			{Cmd: objc.RegisterName("attachedSheet"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return attachedSheet }},
		},
	)
	if err != nil {
		t.Fatalf("register test window class: %v", err)
	}
	mockWin := objc.ID(winCls).Send(objc.RegisterName("new"))
	defer mockWin.Send(objc.RegisterName("release"))

	baseCls, err := objc.RegisterClass(
		"HuncrowTestCmdPeriodBaseView",
		objc.GetClass("NSObject"),
		nil, nil,
		[]objc.MethodDef{
			{Cmd: objc.RegisterName("performKeyEquivalent:"), Fn: func(self objc.ID, _ objc.SEL, ev objc.ID) bool {
				superCalls++
				return superResult
			}},
		},
	)
	if err != nil {
		t.Fatalf("register test base view class: %v", err)
	}

	viewCls, err := objc.RegisterClass(
		"HuncrowTestCmdPeriodSurfaceView",
		baseCls,
		nil, nil,
		[]objc.MethodDef{
			{Cmd: objc.RegisterName("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return mockWin }},
			{Cmd: objc.RegisterName("keyDown:"), Fn: func(self objc.ID, _ objc.SEL, ev objc.ID) {
				keyDownEvents = append(keyDownEvents, ev)
			}},
		},
	)
	if err != nil {
		t.Fatalf("register test surface class: %v", err)
	}

	selPKE := objc.RegisterName("performKeyEquivalent:")
	added, err := installCommandPeriodHookOnClass(viewCls, func(ev objc.ID) bool {
		menuCalls++
		if menuReenter {
			// Verify the re-entrancy guard delegates to super instead of recursing.
			_ = objc.Send[bool](testView, selPKE, ev)
		}
		return menuHandled
	})
	if err != nil || !added {
		t.Fatalf("installCommandPeriodHookOnClass() = (%v, %v), want (true, nil)", added, err)
	}
	// A second installation on the same class must not overwrite the method.
	addedAgain, err := installCommandPeriodHookOnClass(viewCls, nil)
	if err != nil || addedAgain {
		t.Fatalf("second installCommandPeriodHookOnClass() = (%v, %v), want (false, nil)", addedAgain, err)
	}

	testView = objc.ID(viewCls).Send(objc.RegisterName("new"))
	defer testView.Send(objc.RegisterName("release"))

	reset := func() {
		keyWindow = true
		firstResponder = testView
		attachedSheet = 0
		menuHandled = false
		menuReenter = false
		menuCalls = 0
		keyDownEvents = nil
		superCalls = 0
		superResult = false
	}

	// 1. Cmd+. forwards to keyDown: and returns true.
	reset()
	evDot := makeTestKeyEvent(nsEventTypeKeyDown, nsEventModifierFlagCommand, ".", ".", 0x2F)
	if !objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+.) = false, want true")
	}
	if menuCalls != 1 || len(keyDownEvents) != 1 || keyDownEvents[0] != evDot || superCalls != 0 {
		t.Fatalf("Cmd+.: menuCalls=%d keyDown=%v superCalls=%d", menuCalls, keyDownEvents, superCalls)
	}

	// 2. Cmd+Shift+. (characters=">", charactersIgnoringModifiers=".") forwards to keyDown:.
	reset()
	evShiftDot := makeTestKeyEvent(nsEventTypeKeyDown, nsEventModifierFlagCommand|nsEventModifierFlagShift, ">", ".", 0x2F)
	if !objc.Send[bool](testView, selPKE, evShiftDot) {
		t.Fatal("performKeyEquivalent(Cmd+Shift+.) = false, want true")
	}
	if len(keyDownEvents) != 1 || keyDownEvents[0] != evShiftDot {
		t.Fatalf("Cmd+Shift+.: keyDown=%v, want [%#x]", keyDownEvents, evShiftDot)
	}

	// 3. Cmd+CapsLock+. forwards to keyDown:.
	reset()
	evCapsDot := makeTestKeyEvent(nsEventTypeKeyDown, nsEventModifierFlagCommand|(1<<16), ".", ".", 0x2F)
	if !objc.Send[bool](testView, selPKE, evCapsDot) || len(keyDownEvents) != 1 {
		t.Fatalf("Cmd+CapsLock+.: keyDown=%v", keyDownEvents)
	}

	// 4. Native menu item bound to Cmd+. runs menu once and does NOT call keyDown:.
	reset()
	menuHandled = true
	if !objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+. with menu) = false, want true")
	}
	if menuCalls != 1 || len(keyDownEvents) != 0 || superCalls != 0 {
		t.Fatalf("Cmd+. with menu: menuCalls=%d keyDown=%v superCalls=%d", menuCalls, keyDownEvents, superCalls)
	}

	// 5. Re-entrancy inside menuHandler safely falls through to super instead of recursing.
	reset()
	menuReenter = true
	if !objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+. reenter) = false, want true")
	}
	if menuCalls != 1 || superCalls != 1 || len(keyDownEvents) != 1 {
		t.Fatalf("reenter: menuCalls=%d superCalls=%d keyDown=%v", menuCalls, superCalls, keyDownEvents)
	}

	// 6. Background window (isKeyWindow=false) must NOT steal Cmd+. (e.g. from NSOpenPanel).
	reset()
	keyWindow = false
	if objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+. when !isKeyWindow) = true, want false")
	}
	if menuCalls != 0 || len(keyDownEvents) != 0 || superCalls != 1 {
		t.Fatalf("!isKeyWindow: menuCalls=%d keyDown=%v superCalls=%d", menuCalls, keyDownEvents, superCalls)
	}

	// 7. Another firstResponder (e.g. WKWebView) must NOT be intercepted.
	reset()
	firstResponder = mockWin
	if objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+. when other firstResponder) = true, want false")
	}
	if menuCalls != 0 || len(keyDownEvents) != 0 || superCalls != 1 {
		t.Fatalf("other firstResponder: menuCalls=%d keyDown=%v superCalls=%d", menuCalls, keyDownEvents, superCalls)
	}

	// 8. Window with an attached sheet must NOT intercept Cmd+..
	reset()
	attachedSheet = mockWin
	if objc.Send[bool](testView, selPKE, evDot) {
		t.Fatal("performKeyEquivalent(Cmd+. with attachedSheet) = true, want false")
	}
	if menuCalls != 0 || len(keyDownEvents) != 0 || superCalls != 1 {
		t.Fatalf("attachedSheet: menuCalls=%d keyDown=%v superCalls=%d", menuCalls, keyDownEvents, superCalls)
	}

	// 9. Non-Command-Period chords delegate to super and preserve super's return value.
	nonMatching := []struct {
		name   string
		evType uint
		mods   uint
		chars  string
		code   uint16
	}{
		{"Cmd+/", nsEventTypeKeyDown, nsEventModifierFlagCommand, "/", 0x2C},
		{"Cmd+Alt+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagOption, ".", 0x2F},
		{"Cmd+Ctrl+.", nsEventTypeKeyDown, nsEventModifierFlagCommand | nsEventModifierFlagControl, ".", 0x2F},
		{"Cmd+ideographic", nsEventTypeKeyDown, nsEventModifierFlagCommand, "。", 0x2F},
		{"KeyUp Cmd+.", 11, nsEventModifierFlagCommand, ".", 0x2F},
	}
	for _, tc := range nonMatching {
		reset()
		superResult = true
		ev := makeTestKeyEvent(tc.evType, tc.mods, tc.chars, tc.chars, tc.code)
		if !objc.Send[bool](testView, selPKE, ev) {
			t.Fatalf("%s: expected super return value true", tc.name)
		}
		if menuCalls != 0 || len(keyDownEvents) != 0 || superCalls != 1 {
			t.Fatalf("%s: menuCalls=%d keyDown=%v superCalls=%d", tc.name, menuCalls, keyDownEvents, superCalls)
		}
	}
}

//go:build !ios

package app

import (
	"log"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	nsEventTypeKeyDown uint = 10

	nsEventModifierFlagShift   uint = 1 << 17
	nsEventModifierFlagControl uint = 1 << 18
	nsEventModifierFlagOption  uint = 1 << 19
	nsEventModifierFlagCommand uint = 1 << 20
	nsEventModifierCoreMask         = nsEventModifierFlagShift | nsEventModifierFlagControl | nsEventModifierFlagOption | nsEventModifierFlagCommand
)

// isMacCommandPeriodKeyEvent reports whether a macOS key event is one of the
// Command+Period chords (Cmd+. or Cmd+Shift+., ignoring CapsLock/NumericPad)
// that AppKit's NSWindow.sendEvent: intercepts as cancelOperation: instead of
// delivering to NSView.keyDown:.
func isMacCommandPeriodKeyEvent(evType, mods, charLen uint, firstChar uint16) bool {
	if evType != nsEventTypeKeyDown || charLen != 1 || firstChar != '.' {
		return false
	}
	core := mods & nsEventModifierCoreMask
	return core == nsEventModifierFlagCommand || core == (nsEventModifierFlagCommand|nsEventModifierFlagShift)
}

type macObjcSuper struct {
	receiver   objc.ID
	superClass objc.Class
}

type macObjcRuntime struct {
	once sync.Once
	err  error

	msgSendSuperBool func(sup uintptr, sel objc.SEL, ev objc.ID) bool
	msgSendID        func(objc.ID, objc.SEL) objc.ID
	msgSendBool      func(objc.ID, objc.SEL) bool
	msgSendBoolID    func(objc.ID, objc.SEL, objc.ID) bool
	msgSendUint      func(objc.ID, objc.SEL) uint
	msgSendCharAt    func(objc.ID, objc.SEL, uint) uint16
	msgSendVoidID    func(objc.ID, objc.SEL, objc.ID)

	selSharedApplication      objc.SEL
	selMainMenu               objc.SEL
	selPerformKeyEquivalent   objc.SEL
	selKeyDown                objc.SEL
	selWindow                 objc.SEL
	selIsKeyWindow            objc.SEL
	selFirstResponder         objc.SEL
	selAttachedSheet          objc.SEL
	selType                   objc.SEL
	selModifierFlags          objc.SEL
	selCharactersIgnoringMods objc.SEL
	selLength                 objc.SEL
	selCharacterAtIndex       objc.SEL
}

var (
	macObjc                   macObjcRuntime
	macCommandPeriodMu        sync.Mutex
	macCommandPeriodInstalled bool
)

func (rt *macObjcRuntime) init() error {
	rt.once.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			rt.err = err
			return
		}
		msgSendAddr, err := purego.Dlsym(lib, "objc_msgSend")
		if err != nil {
			rt.err = err
			return
		}
		msgSendSuperAddr, err := purego.Dlsym(lib, "objc_msgSendSuper")
		if err != nil {
			rt.err = err
			return
		}
		purego.RegisterFunc(&rt.msgSendSuperBool, msgSendSuperAddr)
		purego.RegisterFunc(&rt.msgSendID, msgSendAddr)
		purego.RegisterFunc(&rt.msgSendBool, msgSendAddr)
		purego.RegisterFunc(&rt.msgSendBoolID, msgSendAddr)
		purego.RegisterFunc(&rt.msgSendUint, msgSendAddr)
		purego.RegisterFunc(&rt.msgSendCharAt, msgSendAddr)
		purego.RegisterFunc(&rt.msgSendVoidID, msgSendAddr)

		rt.selSharedApplication = objc.RegisterName("sharedApplication")
		rt.selMainMenu = objc.RegisterName("mainMenu")
		rt.selPerformKeyEquivalent = objc.RegisterName("performKeyEquivalent:")
		rt.selKeyDown = objc.RegisterName("keyDown:")
		rt.selWindow = objc.RegisterName("window")
		rt.selIsKeyWindow = objc.RegisterName("isKeyWindow")
		rt.selFirstResponder = objc.RegisterName("firstResponder")
		rt.selAttachedSheet = objc.RegisterName("attachedSheet")
		rt.selType = objc.RegisterName("type")
		rt.selModifierFlags = objc.RegisterName("modifierFlags")
		rt.selCharactersIgnoringMods = objc.RegisterName("charactersIgnoringModifiers")
		rt.selLength = objc.RegisterName("length")
		rt.selCharacterAtIndex = objc.RegisterName("characterAtIndex:")
	})
	return rt.err
}

func (rt *macObjcRuntime) performMainMenuKeyEquivalent(ev objc.ID) bool {
	appCls := objc.GetClass("NSApplication")
	if appCls == 0 {
		return false
	}
	app := rt.msgSendID(objc.ID(appCls), rt.selSharedApplication)
	if app == 0 {
		return false
	}
	mainMenu := rt.msgSendID(app, rt.selMainMenu)
	if mainMenu == 0 {
		return false
	}
	return rt.msgSendBoolID(mainMenu, rt.selPerformKeyEquivalent, ev)
}

// installMacCommandPeriodHook adds performKeyEquivalent: to MyGoSurfaceView on
// macOS so Command+Period shortcuts (such as Quick Fix on Cmd+. and Cmd+Shift+.)
// reach keyDown: instead of being consumed as cancelOperation: by AppKit's
// NSWindow.sendEvent:. Native menu items bound to Cmd+., native dialogs/sheets,
// background windows, and non-surface responders keep their standard behavior.
func installMacCommandPeriodHook() {
	macCommandPeriodMu.Lock()
	defer macCommandPeriodMu.Unlock()
	if macCommandPeriodInstalled {
		return
	}
	surfCls := objc.GetClass("MyGoSurfaceView")
	if surfCls == 0 {
		return
	}
	if _, err := installCommandPeriodHookOnClass(surfCls, nil); err != nil {
		log.Printf("huncrow: install macOS Cmd+. hook: %v", err)
		return
	}
	macCommandPeriodInstalled = true
}

func installCommandPeriodHookOnClass(cls objc.Class, menuHandler func(ev objc.ID) bool) (bool, error) {
	if err := macObjc.init(); err != nil {
		return false, err
	}
	superCls := cls.SuperClass()
	if superCls == 0 {
		return false, nil
	}
	if menuHandler == nil {
		menuHandler = macObjc.performMainMenuKeyEquivalent
	}

	callSuper := func(self objc.ID, cmd objc.SEL, ev objc.ID) bool {
		var pin runtime.Pinner
		sup := &macObjcSuper{receiver: self, superClass: superCls}
		pin.Pin(sup)
		defer pin.Unpin()
		return macObjc.msgSendSuperBool(uintptr(unsafe.Pointer(sup)), cmd, ev)
	}

	var inMenuCheck bool
	imp := objc.NewIMP(func(self objc.ID, cmd objc.SEL, ev objc.ID) bool {
		if self == 0 || ev == 0 || inMenuCheck {
			return callSuper(self, cmd, ev)
		}
		evType := macObjc.msgSendUint(ev, macObjc.selType)
		if evType != nsEventTypeKeyDown {
			return callSuper(self, cmd, ev)
		}
		mods := macObjc.msgSendUint(ev, macObjc.selModifierFlags)
		core := mods & nsEventModifierCoreMask
		if core != nsEventModifierFlagCommand && core != (nsEventModifierFlagCommand|nsEventModifierFlagShift) {
			return callSuper(self, cmd, ev)
		}
		win := macObjc.msgSendID(self, macObjc.selWindow)
		if win == 0 || !macObjc.msgSendBool(win, macObjc.selIsKeyWindow) ||
			macObjc.msgSendID(win, macObjc.selFirstResponder) != self ||
			macObjc.msgSendID(win, macObjc.selAttachedSheet) != 0 {
			return callSuper(self, cmd, ev)
		}
		chars := macObjc.msgSendID(ev, macObjc.selCharactersIgnoringMods)
		if chars == 0 {
			return callSuper(self, cmd, ev)
		}
		charLen := macObjc.msgSendUint(chars, macObjc.selLength)
		var firstChar uint16
		if charLen == 1 {
			firstChar = macObjc.msgSendCharAt(chars, macObjc.selCharacterAtIndex, 0)
		}
		if !isMacCommandPeriodKeyEvent(evType, mods, charLen, firstChar) {
			return callSuper(self, cmd, ev)
		}
		// Give the native menu bar first chance so user-rebound Cmd+. menu
		// items still fire once without also falling through to keyDown:.
		inMenuCheck = true
		handledByMenu := menuHandler(ev)
		inMenuCheck = false
		if handledByMenu {
			return true
		}
		macObjc.msgSendVoidID(self, macObjc.selKeyDown, ev)
		return true
	})
	return cls.AddMethod(macObjc.selPerformKeyEquivalent, imp, "B@:@"), nil
}

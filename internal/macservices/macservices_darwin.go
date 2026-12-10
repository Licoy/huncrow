//go:build darwin && !ios

package macservices

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const providerClass = "HuncrowServicesProvider"

// handler is the function of the registered provider. Main thread only.
var handler func(Request)

func register(handle func(Request)) error {
	if handle == nil {
		return errors.New("macservices: nil handler")
	}
	if handler != nil {
		return errors.New("macservices: already registered")
	}
	appKit, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("load AppKit: %w", err)
	}
	methods := make([]objc.MethodDef, len(Messages))
	for i, message := range Messages {
		methods[i] = objc.MethodDef{
			// - (void)<message>:(NSPasteboard *)pboard userData:(NSString *)data error:(NSString **)error
			Cmd: objc.RegisterName(message + ":userData:error:"),
			Fn: func(_ objc.ID, _ objc.SEL, pboard, _ objc.ID, _ uintptr) {
				serve(message, pboard)
			},
		}
	}
	class, err := objc.RegisterClass(providerClass, objc.GetClass("NSObject"), nil, nil, methods)
	if err != nil {
		return err
	}
	handler = handle
	provider := objc.ID(class).Send(objc.RegisterName("new"))
	app := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	app.Send(objc.RegisterName("setServicesProvider:"), provider)
	// Let the pasteboard server read the services of a copy of the app
	// that was just installed or moved, without logging out.
	var updateDynamicServices func()
	purego.RegisterLibFunc(&updateDynamicServices, appKit, "NSUpdateDynamicServices")
	updateDynamicServices()
	return nil
}

// serve reads the file URLs of pboard and passes them to the handler.
func serve(message string, pboard objc.ID) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))

	req, ok := newRequest(message, filePaths(pboard))
	if ok && handler != nil {
		handler(req)
	}
}

// filePaths returns the paths of the file URLs on pboard.
func filePaths(pboard objc.ID) []string {
	if pboard == 0 {
		return nil
	}
	classes := objc.ID(objc.GetClass("NSArray")).Send(objc.RegisterName("arrayWithObject:"), objc.ID(objc.GetClass("NSURL")))
	yes := objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithBool:"), true)
	options := objc.ID(objc.GetClass("NSDictionary")).Send(objc.RegisterName("dictionaryWithObject:forKey:"),
		yes, nsString("NSPasteboardURLReadingFileURLsOnlyKey"))
	urls := pboard.Send(objc.RegisterName("readObjectsForClasses:options:"), classes, options)
	if urls == 0 {
		return nil
	}
	n := objc.Send[uint](urls, objc.RegisterName("count"))
	paths := make([]string, 0, n)
	for i := range n {
		url := urls.Send(objc.RegisterName("objectAtIndex:"), i)
		if path := url.Send(objc.RegisterName("path")); path != 0 {
			paths = append(paths, objc.Send[string](path, objc.RegisterName("UTF8String")))
		}
	}
	return paths
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

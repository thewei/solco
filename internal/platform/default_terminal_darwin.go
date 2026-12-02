//go:build darwin && cgo

package platform

/*
#cgo LDFLAGS: -framework CoreServices -framework CoreFoundation
#include <CoreServices/CoreServices.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>

static char* copyDefaultHandlerForUTI(const char* uti) {
	CFStringRef cfUTI = CFStringCreateWithCString(kCFAllocatorDefault, uti, kCFStringEncodingUTF8);
	if (!cfUTI) return NULL;
	CFStringRef handler = LSCopyDefaultRoleHandlerForContentType(cfUTI, kLSRolesAll);
	CFRelease(cfUTI);
	if (!handler) return NULL;
	CFIndex len = CFStringGetLength(handler);
	CFIndex maxSize = CFStringGetMaximumSizeForEncoding(len, kCFStringEncodingUTF8) + 1;
	char* buf = (char*)malloc((size_t)maxSize);
	if (buf && !CFStringGetCString(handler, buf, maxSize, kCFStringEncodingUTF8)) {
		free(buf);
		buf = NULL;
	}
	CFRelease(handler);
	return buf;
}

static OSStatus setDefaultHandlerForUTI(const char* uti, const char* bundleID) {
	CFStringRef cfUTI = CFStringCreateWithCString(kCFAllocatorDefault, uti, kCFStringEncodingUTF8);
	CFStringRef cfBundle = CFStringCreateWithCString(kCFAllocatorDefault, bundleID, kCFStringEncodingUTF8);
	if (!cfUTI || !cfBundle) {
		if (cfUTI) CFRelease(cfUTI);
		if (cfBundle) CFRelease(cfBundle);
		return -1;
	}
	OSStatus status = LSSetDefaultRoleHandlerForContentType(cfUTI, kLSRolesAll, cfBundle);
	CFRelease(cfUTI);
	CFRelease(cfBundle);
	return status;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

const SolcoBundleID = "com.whstudio.solco"

// DefaultTerminalUTIs are the macOS Uniform Type Identifiers registered by
// Solco when acting as the system's default terminal script handler.
var DefaultTerminalUTIs = []string{
	"com.apple.terminal.shell-script",
	"public.shell-script",
}

// DefaultTerminalStatus reports whether Solco is the default handler for all
// DefaultTerminalUTIs and returns the current bundle ID per UTI.
func DefaultTerminalStatus() (bool, map[string]string, error) {
	handlers := make(map[string]string, len(DefaultTerminalUTIs))
	allMatch := true
	for _, uti := range DefaultTerminalUTIs {
		cUTI := C.CString(uti)
		cHandler := C.copyDefaultHandlerForUTI(cUTI)
		C.free(unsafe.Pointer(cUTI))
		handler := ""
		if cHandler != nil {
			handler = C.GoString(cHandler)
			C.free(unsafe.Pointer(cHandler))
		}
		handlers[uti] = handler
		if !strings.EqualFold(handler, SolcoBundleID) {
			allMatch = false
		}
	}
	return allMatch, handlers, nil
}

// SetDefaultTerminal sets Solco (com.whstudio.solco) as the macOS default
// handler for terminal shell scripts (.command, .sh, .zsh, .bash, .tool).
func SetDefaultTerminal() error {
	for _, uti := range DefaultTerminalUTIs {
		cUTI := C.CString(uti)
		cBundle := C.CString(SolcoBundleID)
		status := C.setDefaultHandlerForUTI(cUTI, cBundle)
		C.free(unsafe.Pointer(cUTI))
		C.free(unsafe.Pointer(cBundle))
		if status != 0 {
			return fmt.Errorf("LSSetDefaultRoleHandlerForContentType(%s) failed with OSStatus %d", uti, int(status))
		}
	}
	return nil
}

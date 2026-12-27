//go:build darwin && cgo

package notifier

// #include <stdlib.h>
import "C"

import "os"

// fbAsk is ask for the click handler, which frees the answer; NULL is none.
//
//export fbAsk
func fbAsk(page *C.char, stay C.int) *C.char {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if tab := ask(exe, C.GoString(page), stay != 0); tab != "" {
		return C.CString(tab)
	}
	return nil
}

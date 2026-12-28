//go:build !windows

package platform

import (
	"fmt"
	"runtime"

	"github.com/ebitengine/purego"
)

func spNativeSharedLibName() string {
	if runtime.GOOS == "darwin" {
		return "libsp_native.dylib"
	}
	return "libsp_native.so"
}

func openNativeLibrary(path string) (uintptr, error) {
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, fmt.Errorf("dlopen %s: %w", path, err)
	}
	return h, nil
}

func bindNativeSymbol(lib uintptr, fnPtr any, name string) error {
	purego.RegisterLibFunc(fnPtr, lib, name)
	return nil
}

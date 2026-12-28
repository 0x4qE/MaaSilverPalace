//go:build windows

package platform

import (
	"fmt"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"
)

func spNativeSharedLibName() string {
	return "sp_native.dll"
}

var (
	winDLLMu       sync.Mutex
	winDLLRegistry = make(map[uintptr]*syscall.LazyDLL)
)

func openNativeLibrary(path string) (uintptr, error) {
	dll := syscall.NewLazyDLL(path)
	if err := dll.Load(); err != nil {
		return 0, fmt.Errorf("load dll %s: %w", path, err)
	}
	h := dll.Handle()
	winDLLMu.Lock()
	winDLLRegistry[h] = dll
	winDLLMu.Unlock()
	return h, nil
}

func bindNativeSymbol(lib uintptr, fnPtr any, name string) error {
	winDLLMu.Lock()
	dll, ok := winDLLRegistry[lib]
	winDLLMu.Unlock()
	if !ok {
		return fmt.Errorf("unknown native dll handle %x", lib)
	}
	proc := dll.NewProc(name)
	if err := proc.Find(); err != nil {
		return fmt.Errorf("find proc %s: %w", name, err)
	}
	purego.RegisterFunc(fnPtr, proc.Addr())
	return nil
}

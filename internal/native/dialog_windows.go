//go:build windows

package native

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32DLL           = windows.NewLazySystemDLL("ole32.dll")
	comdlg32DLL        = windows.NewLazySystemDLL("comdlg32.dll")
	procCoInitEx       = ole32DLL.NewProc("CoInitializeEx")
	procCoUninit       = ole32DLL.NewProc("CoUninitialize")
	procCoCreateInst   = ole32DLL.NewProc("CoCreateInstance")
	procCoTaskMemFree  = ole32DLL.NewProc("CoTaskMemFree")
	procSHCreateItem   = shell32.NewProc("SHCreateItemFromParsingName")
	procGetSaveFileW   = comdlg32DLL.NewProc("GetSaveFileNameW")
	procCommDlgExtErr  = comdlg32DLL.NewProc("CommDlgExtendedError")
	procGetForegroundW = user32.NewProc("GetForegroundWindow")
)

var (
	clsidFileOpenDialog = windows.GUID{
		Data1: 0xDC1C5A9C,
		Data2: 0xE88A,
		Data3: 0x4DDE,
		Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7},
	}
	iidIFileOpenDialog = windows.GUID{
		Data1: 0xD57C7288,
		Data2: 0xD4AD,
		Data3: 0x4768,
		Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60},
	}
	iidIShellItem = windows.GUID{
		Data1: 0x43826D1E,
		Data2: 0xE718,
		Data3: 0x42EE,
		Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE},
	}
)

const (
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	clsctxInprocServer      = 0x1

	fosOverwritePrompt = 0x00000002
	fosNoChangeDir     = 0x00000008
	fosPickFolders     = 0x00000020
	fosForceFileSystem = 0x00000040
	fosPathMustExist   = 0x00000800

	sigdnFileSysPath = 0x80058000

	hrErrorCancelled = 0x800704C7
)

type comObject struct {
	vtbl *uintptr
}

func comVtbl(obj *comObject, index uintptr) uintptr {
	return *(*uintptr)(unsafe.Pointer(uintptr(unsafe.Pointer(obj.vtbl)) + index*unsafe.Sizeof(uintptr(0))))
}

func comRelease(obj *comObject) {
	if obj == nil {
		return
	}
	_, _, _ = syscall.SyscallN(comVtbl(obj, 2), uintptr(unsafe.Pointer(obj)))
}

// PickFolder opens the native modern Windows folder picker dialog (IFileOpenDialog).
// Returns (selectedPath, true, nil) when a folder is chosen, or ("", false, nil) when canceled.
func PickFolder(title, initialDir string) (string, bool, error) {
	type result struct {
		path     string
		selected bool
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
		if hr == 0 || hr == 1 {
			defer procCoUninit.Call()
		}

		var dlg *comObject
		hr, _, _ = procCoCreateInst.Call(
			uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
			0,
			clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
			uintptr(unsafe.Pointer(&dlg)),
		)
		if int32(hr) < 0 || dlg == nil {
			ch <- result{err: fmt.Errorf("create folder picker dialog: 0x%08x", uint32(hr))}
			return
		}
		defer comRelease(dlg)

		// IFileDialog::GetOptions (vtable index 10) & SetOptions (vtable index 9)
		var opts uint32
		_, _, _ = syscall.SyscallN(comVtbl(dlg, 10), uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&opts)))
		opts |= fosPickFolders | fosForceFileSystem | fosPathMustExist | fosNoChangeDir
		_, _, _ = syscall.SyscallN(comVtbl(dlg, 9), uintptr(unsafe.Pointer(dlg)), uintptr(opts))

		if strings.TrimSpace(title) != "" {
			if titlePtr, err := windows.UTF16PtrFromString(title); err == nil {
				// IFileDialog::SetTitle (vtable index 17)
				_, _, _ = syscall.SyscallN(comVtbl(dlg, 17), uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(titlePtr)))
			}
		}

		if dir := strings.TrimSpace(initialDir); dir != "" {
			if dirPtr, err := windows.UTF16PtrFromString(filepath.Clean(dir)); err == nil {
				var folderItem *comObject
				hrItem, _, _ := procSHCreateItem.Call(
					uintptr(unsafe.Pointer(dirPtr)),
					0,
					uintptr(unsafe.Pointer(&iidIShellItem)),
					uintptr(unsafe.Pointer(&folderItem)),
				)
				if int32(hrItem) >= 0 && folderItem != nil {
					// IFileDialog::SetFolder (vtable index 12)
					_, _, _ = syscall.SyscallN(comVtbl(dlg, 12), uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(folderItem)))
					comRelease(folderItem)
				}
			}
		}

		owner, _, _ := procGetForegroundW.Call()
		// IModalWindow::Show (vtable index 3)
		hrShow, _, _ := syscall.SyscallN(comVtbl(dlg, 3), uintptr(unsafe.Pointer(dlg)), owner)
		if uint32(hrShow) == hrErrorCancelled {
			ch <- result{selected: false}
			return
		}
		if int32(hrShow) < 0 {
			ch <- result{err: fmt.Errorf("folder picker dialog failed: 0x%08x", uint32(hrShow))}
			return
		}

		// IFileDialog::GetResult (vtable index 20)
		var item *comObject
		hrRes, _, _ := syscall.SyscallN(comVtbl(dlg, 20), uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&item)))
		if int32(hrRes) < 0 || item == nil {
			ch <- result{err: fmt.Errorf("read folder picker result: 0x%08x", uint32(hrRes))}
			return
		}
		defer comRelease(item)

		// IShellItem::GetDisplayName (vtable index 5)
		var namePtr *uint16
		hrName, _, _ := syscall.SyscallN(comVtbl(item, 5), uintptr(unsafe.Pointer(item)), sigdnFileSysPath, uintptr(unsafe.Pointer(&namePtr)))
		if int32(hrName) < 0 || namePtr == nil {
			ch <- result{err: fmt.Errorf("resolve folder path: 0x%08x", uint32(hrName))}
			return
		}
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(namePtr)))

		selectedPath := strings.TrimSpace(windows.UTF16PtrToString(namePtr))
		if selectedPath == "" {
			ch <- result{selected: false}
			return
		}
		ch <- result{path: filepath.Clean(selectedPath), selected: true}
	}()
	r := <-ch
	return r.path, r.selected, r.err
}

type openFileNameW struct {
	lStructSize       uint32
	hwndOwner         uintptr
	hInstance         uintptr
	lpstrFilter       *uint16
	lpstrCustomFilter *uint16
	nMaxCustFilter    uint32
	nFilterIndex      uint32
	lpstrFile         *uint16
	nMaxFile          uint32
	lpstrFileTitle    *uint16
	nMaxFileTitle     uint32
	lpstrInitialDir   *uint16
	lpstrTitle        *uint16
	flags             uint32
	nFileOffset       uint16
	nFileExtension    uint16
	lpstrDefExt       *uint16
	lCustData         uintptr
	lpfnHook          uintptr
	lpTemplateName    *uint16
	pvReserved        unsafe.Pointer
	dwReserved        uint32
	flagsEx           uint32
}

const (
	ofnOverwritePrompt = 0x00000002
	ofnNoChangeDir     = 0x00000008
	ofnPathMustExist   = 0x00000800
	ofnExplorer        = 0x00080000
)

// PickSaveFile opens the native Windows "Save As" dialog pre-filled with initialDir and defaultFileName.
// Returns (selectedPath, true, nil) when saved, or ("", false, nil) when canceled.
func PickSaveFile(title, initialDir, defaultFileName string) (string, bool, error) {
	type result struct {
		path     string
		selected bool
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		buf := make([]uint16, 32768)
		if name := strings.TrimSpace(filepath.Base(defaultFileName)); name != "" && name != "." {
			if u16, err := windows.UTF16FromString(name); err == nil && len(u16) < len(buf) {
				copy(buf, u16)
			}
		}

		var initDirPtr *uint16
		if dir := strings.TrimSpace(initialDir); dir != "" {
			initDirPtr, _ = windows.UTF16PtrFromString(filepath.Clean(dir))
		}
		var titlePtr *uint16
		if strings.TrimSpace(title) != "" {
			titlePtr, _ = windows.UTF16PtrFromString(title)
		}
		// Filter: "All Files (*.*)\0*.*\0\0"
		filterUTF16 := append(windows.StringToUTF16("All Files (*.*)"), windows.StringToUTF16("*.*")...)
		filterUTF16 = append(filterUTF16, 0)

		owner, _, _ := procGetForegroundW.Call()
		ofn := openFileNameW{
			lStructSize:     uint32(unsafe.Sizeof(openFileNameW{})),
			hwndOwner:       owner,
			lpstrFilter:     &filterUTF16[0],
			nFilterIndex:    1,
			lpstrFile:       &buf[0],
			nMaxFile:        uint32(len(buf)),
			lpstrInitialDir: initDirPtr,
			lpstrTitle:      titlePtr,
			flags:           ofnOverwritePrompt | ofnPathMustExist | ofnNoChangeDir | ofnExplorer,
		}

		ok, _, _ := procGetSaveFileW.Call(uintptr(unsafe.Pointer(&ofn)))
		if ok == 0 {
			extErr, _, _ := procCommDlgExtErr.Call()
			if extErr == 0 {
				ch <- result{selected: false}
				return
			}
			ch <- result{err: fmt.Errorf("save file dialog failed: 0x%x", uint32(extErr))}
			return
		}
		selected := strings.TrimSpace(windows.UTF16ToString(buf))
		if selected == "" {
			ch <- result{selected: false}
			return
		}
		ch <- result{path: filepath.Clean(selected), selected: true}
	}()
	r := <-ch
	return r.path, r.selected, r.err
}

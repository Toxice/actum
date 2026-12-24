package desk

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const linkName = "ActumHub.lnk"

// system asks Windows for the folders, as the desktop may live in OneDrive.
func system() (f Folders, err error) {
	if f.Home, err = os.UserHomeDir(); err != nil {
		return f, err
	}
	for _, x := range []struct {
		to *string
		id *windows.KNOWNFOLDERID
	}{{&f.Menu, windows.FOLDERID_Programs}, {&f.Desktop, windows.FOLDERID_Desktop}, {&f.Login, windows.FOLDERID_Startup}} {
		if *x.to, err = windows.KnownFolderPath(x.id, 0); err != nil {
			return f, err
		}
	}
	return f, nil
}

func items(f Folders) []item {
	one := func(folder string, kind int) item {
		path := filepath.Join(folder, linkName)
		return item{path: path, kind: kind, write: func(o Options) error {
			args, show := []string{"hub"}, 1 // SW_SHOWNORMAL
			if kind == login {
				args, show = append(args, "--no-browser"), 7 // SW_SHOWMINNOACTIVE
			}
			return writeLink(path, shortcut{o.Exe, windows.ComposeCommandLine(append(args, o.Files...)), f.Home, o.Exe, show})
		}}
	}
	out := []item{one(f.Menu, menu)}
	if f.Desktop != "" {
		out = append(out, one(f.Desktop, desktop))
	}
	return append(out, one(f.Login, login))
}

func tidy(Folders) {}

type shortcut struct {
	path, args, dir, icon string
	show                  int
}

// The shortcuts are made through COM, as WScript.Shell breaks on a path in Hebrew.
var (
	coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	clsidShellLink   = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLink     = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile   = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// places of the methods in the tables of IShellLinkW and IPersistFile
const (
	queryInterface      = 0
	release             = 2
	getPath             = 3
	getWorkingDirectory = 8
	setWorkingDirectory = 9
	getArguments        = 10
	setArguments        = 11
	getShowCmd          = 14
	setShowCmd          = 15
	getIconLocation     = 16
	setIconLocation     = 17
	setPath             = 20
	load                = 5
	save                = 6
)

type object struct{ methods *[21]uintptr }

// call keeps what its arguments point to in place and alive while Windows uses it. That holds only for a
// conversion written in the call itself: uintptr(unsafe.Pointer(&x)).
//
//go:uintptrescapes
func (o *object) call(method int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

// withLink runs run with a new shortcut object and its file side.
func withLink(run func(link, file *object) error) error {
	done := make(chan error, 1)
	go func() {
		// COM belongs to a thread
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- func() error {
			// 1 is S_FALSE: initialized already, which counts as ours too
			if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
				return err
			}
			defer windows.CoUninitialize()
			var link, file *object
			hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, // CLSCTX_INPROC_SERVER
				uintptr(unsafe.Pointer(&iidShellLink)), uintptr(unsafe.Pointer(&link)))
			if int32(hr) < 0 {
				return syscall.Errno(hr)
			}
			defer link.call(release)
			if err := link.call(queryInterface, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&file))); err != nil {
				return err
			}
			defer file.call(release)
			return run(link, file)
		}()
	}()
	return <-done
}

func writeLink(path string, s shortcut) error {
	texts := map[int]*uint16{}
	for method, text := range map[int]string{setPath: s.path, setArguments: s.args, setWorkingDirectory: s.dir} {
		p, err := windows.UTF16PtrFromString(text)
		if err != nil {
			return err
		}
		texts[method] = p
	}
	icon, err := windows.UTF16PtrFromString(s.icon)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return withLink(func(link, file *object) error {
		for method, text := range texts {
			if err := link.call(method, uintptr(unsafe.Pointer(text))); err != nil {
				return err
			}
		}
		if err := link.call(setIconLocation, uintptr(unsafe.Pointer(icon)), 0); err != nil {
			return err
		}
		if err := link.call(setShowCmd, uintptr(s.show)); err != nil {
			return err
		}
		return file.call(save, uintptr(unsafe.Pointer(to)), 1)
	})
}

// readLink is for the tests.
func readLink(path string) (s shortcut, err error) {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return s, err
	}
	err = withLink(func(link, file *object) error {
		if err := file.call(load, uintptr(unsafe.Pointer(from)), 0); err != nil {
			return err
		}
		buf, n := make([]uint16, 32768), uintptr(32768)
		var index, show int32
		if err := link.call(getPath, uintptr(unsafe.Pointer(&buf[0])), n, 0, 4); err != nil { // SLGP_RAWPATH
			return err
		}
		s.path = windows.UTF16ToString(buf)
		if err := link.call(getArguments, uintptr(unsafe.Pointer(&buf[0])), n); err != nil {
			return err
		}
		s.args = windows.UTF16ToString(buf)
		if err := link.call(getWorkingDirectory, uintptr(unsafe.Pointer(&buf[0])), n); err != nil {
			return err
		}
		s.dir = windows.UTF16ToString(buf)
		if err := link.call(getIconLocation, uintptr(unsafe.Pointer(&buf[0])), n, uintptr(unsafe.Pointer(&index))); err != nil {
			return err
		}
		s.icon = windows.UTF16ToString(buf)
		err := link.call(getShowCmd, uintptr(unsafe.Pointer(&show)))
		s.show = int(show)
		return err
	})
	return s, err
}

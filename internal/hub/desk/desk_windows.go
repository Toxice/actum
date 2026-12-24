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
	var bad error
	wide := func(text string) uintptr {
		p, err := windows.UTF16PtrFromString(text)
		if err != nil {
			bad = err
		}
		return uintptr(unsafe.Pointer(p))
	}
	return withLink(func(link, file *object) error {
		for _, set := range []struct {
			method int
			args   []uintptr
		}{
			{setPath, []uintptr{wide(s.path)}},
			{setArguments, []uintptr{wide(s.args)}},
			{setWorkingDirectory, []uintptr{wide(s.dir)}},
			{setIconLocation, []uintptr{wide(s.icon), 0}},
			{setShowCmd, []uintptr{uintptr(s.show)}},
		} {
			if bad != nil {
				return bad
			}
			if err := link.call(set.method, set.args...); err != nil {
				return err
			}
		}
		to := wide(path)
		if bad != nil {
			return bad
		}
		return file.call(save, to, 1)
	})
}

func readLink(path string) (s shortcut, err error) {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return s, err
	}
	err = withLink(func(link, file *object) error {
		if err := file.call(load, uintptr(unsafe.Pointer(from)), 0); err != nil {
			return err
		}
		buf := make([]uint16, 32768)
		at, n := uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))
		var index, show int32
		for _, get := range []struct {
			to     *string
			method int
			args   []uintptr
		}{
			{&s.path, getPath, []uintptr{at, n, 0, 4}}, // SLGP_RAWPATH
			{&s.args, getArguments, []uintptr{at, n}},
			{&s.dir, getWorkingDirectory, []uintptr{at, n}},
			{&s.icon, getIconLocation, []uintptr{at, n, uintptr(unsafe.Pointer(&index))}},
		} {
			buf[0] = 0
			if err := link.call(get.method, get.args...); err != nil {
				return err
			}
			*get.to = windows.UTF16ToString(buf)
		}
		err := link.call(getShowCmd, uintptr(unsafe.Pointer(&show)))
		s.show = int(show)
		return err
	})
	return s, err
}

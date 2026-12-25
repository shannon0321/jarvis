//go:build windows

package osproc

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	noElevateEnv        = "PERSONA_NO_ELEVATE"
	seeMaskNoCloseProc  = 0x00000040
	swShowNormal        = 1
	errorCancelledWin32 = windows.Errno(1223)
)

var (
	shell32DLL      = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteExW = shell32DLL.NewProc("ShellExecuteExW")

	// Hooks for unit tests.
	isElevatedFunc       = tokenIsElevated
	relaunchElevatedFunc = shellExecuteElevated
)

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

func tokenIsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// IsElevated reports whether the current process has an elevated Administrator token on Windows.
func IsElevated() bool { return isElevatedFunc() }

// ElevationDisabled reports whether automatic Windows Administrator elevation was explicitly disabled via environment.
func ElevationDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(noElevateEnv))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// EnsureElevated checks that the current Windows process holds Administrator privileges. When running unelevated, it
// relaunches the current executable with the official Win32 "runas" UAC verb, waits for the elevated process to exit,
// and returns restarted=true along with its exit code.
func EnsureElevated(args []string) (restarted bool, exitCode int, err error) {
	if IsElevated() || ElevationDisabled() {
		return false, 0, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, 0, fmt.Errorf("resolve executable for Windows administrator elevation: %w", err)
	}
	cwd, _ := os.Getwd()
	code, err := relaunchElevatedFunc(exe, args, cwd)
	if err != nil {
		return false, 0, err
	}
	return true, code, nil
}

// RequireElevated verifies Administrator privileges for stdio-piped commands (such as `node --stdio` or hub-spawned
// `assistant`) that cannot inherit pipes across a UAC relaunch.
func RequireElevated() error {
	if IsElevated() || ElevationDisabled() {
		return nil
	}
	return fmt.Errorf("administrator privileges are required on Windows; start Persona from an elevated terminal or a Scheduled Task with HighestAvailable (set %s=1 to opt out)", noElevateEnv)
}

// FormatWindowsCommandLine joins argv using Win32 CommandLineToArgvW quoting rules.
func FormatWindowsCommandLine(args []string) string {
	return windows.ComposeCommandLine(args)
}

func shellExecuteElevated(exe string, args []string, cwd string) (int, error) {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return 0, err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	var params *uint16
	if joined := FormatWindowsCommandLine(args); joined != "" {
		params, err = windows.UTF16PtrFromString(joined)
		if err != nil {
			return 0, err
		}
	}
	var dir *uint16
	if cwd != "" {
		dir, err = windows.UTF16PtrFromString(cwd)
		if err != nil {
			return 0, err
		}
	}
	info := shellExecuteInfo{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        swShowNormal,
	}
	r, _, callErr := shellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		if errors.Is(callErr, errorCancelledWin32) {
			return 0, fmt.Errorf("administrator privileges are required to run Persona on Windows (UAC prompt cancelled; set %s=1 to opt out)", noElevateEnv)
		}
		return 0, fmt.Errorf("request Windows administrator privileges: %w", callErr)
	}
	if info.hProcess == 0 {
		return 0, nil
	}
	defer windows.CloseHandle(info.hProcess)
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return 0, fmt.Errorf("wait for elevated Persona process: %w", err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &code); err != nil {
		return 0, fmt.Errorf("read elevated Persona exit code: %w", err)
	}
	return int(code), nil
}

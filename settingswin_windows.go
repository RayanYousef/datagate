//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// appBrowsers are the browsers that can show a page as its own window, with
// no tabs or address bar (the --app switch). Edge comes with Windows.
var appBrowsers = []string{
	`Microsoft\Edge\Application\msedge.exe`,
	`Google\Chrome\Application\chrome.exe`,
}

func findAppBrowser() string {
	var roots []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, v)
		}
	}
	for _, b := range appBrowsers {
		for _, root := range roots {
			p := filepath.Join(root, b)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

// openAppWindow shows url in an Edge (or Chrome) app window: a plain window
// with the page only. Without either browser it opens the default browser.
func openAppWindow(url string) error {
	if b := findAppBrowser(); b != "" {
		cmd := exec.Command(b, "--app="+url, "--window-size=1200,860")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008} // DETACHED_PROCESS
		if err := cmd.Start(); err == nil {
			return cmd.Process.Release()
		}
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func showMessage(title, text string) {
	t, err1 := syscall.UTF16PtrFromString(title)
	m, err2 := syscall.UTF16PtrFromString(text)
	if err1 != nil || err2 != nil {
		return
	}
	const mbIconWarning = 0x30
	proc := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	proc.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconWarning)
}

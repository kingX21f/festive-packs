//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const isWindows = true

var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	shell32           = syscall.NewLazyDLL("shell32.dll")
	user32            = syscall.NewLazyDLL("user32.dll")
	procIsAdmin       = shell32.NewProc("IsUserAnAdmin")
	procShellExecEx   = shell32.NewProc("ShellExecuteExW")
	procMessageBox    = user32.NewProc("MessageBoxW")
	procWaitForSingle = kernel32.NewProc("WaitForSingleObject")
	procGetExitCode   = kernel32.NewProc("GetExitCodeProcess")
)

func showMessage(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x40) // MB_ICONINFORMATION
}

func fakeReadOnly() bool { return false }

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func echoRunning() bool {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq echovr.exe", "/NH")
	hideWindow(cmd)
	out, err := cmd.Output()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "echovr.exe")
}

func isAdmin() bool {
	r, _, _ := procIsAdmin.Call()
	return r != 0
}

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
	hProcess     syscall.Handle
}

// startElevated runs this exe as administrator (Windows asks the user) and returns a wait function
// that gives its exit code.
func startElevated(args ...string) (func() int, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = syscall.EscapeArg(a)
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(strings.Join(q, " "))
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	info := shellExecuteInfo{fMask: 0x40 | 0x100, lpVerb: verb, lpFile: file, lpParameters: params, lpDirectory: dir} // SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC
	info.cbSize = uint32(unsafe.Sizeof(info))
	r, _, e := procShellExecEx.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 || info.hProcess == 0 {
		return nil, fmt.Errorf("not started: %v", e)
	}
	h := info.hProcess
	return func() int {
		procWaitForSingle.Call(uintptr(h), 0xFFFFFFFF)
		var code uint32
		procGetExitCode.Call(uintptr(h), uintptr(unsafe.Pointer(&code)))
		syscall.CloseHandle(h)
		return int(code)
	}, nil
}

func taskExists() bool {
	cmd := exec.Command("schtasks", "/Query", "/TN", taskName)
	hideWindow(cmd)
	return cmd.Run() == nil
}

// pickPicture shows Windows' file picker for a picture.
func pickPicture() (string, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms;` +
		`$f = New-Object System.Windows.Forms.OpenFileDialog;` +
		`$f.Title = 'Choose a picture for the body pillow';` +
		`$f.Filter = 'Pictures (*.png;*.jpg;*.jpeg;*.gif)|*.png;*.jpg;*.jpeg;*.gif';` +
		`$o = New-Object System.Windows.Forms.Form -Property @{TopMost = $true};` +
		`if ($f.ShowDialog($o) -eq 'OK') { [Console]::OutputEncoding = [Text.Encoding]::UTF8; $f.FileName }`
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", ps)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("the file picker couldn't open")
	}
	return strings.TrimSpace(string(out)), nil
}

// pickFolder shows Windows' folder picker.
func pickFolder() (string, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms;` +
		`$f = New-Object System.Windows.Forms.FolderBrowserDialog;` +
		`$f.Description = 'Choose the Echo VR folder (ready-at-dawn-echo-arena)';` +
		`$f.ShowNewFolderButton = $false;` +
		`$o = New-Object System.Windows.Forms.Form -Property @{TopMost = $true};` +
		`if ($f.ShowDialog($o) -eq 'OK') { [Console]::OutputEncoding = [Text.Encoding]::UTF8; $f.SelectedPath }`
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", ps)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("the folder picker couldn't open")
	}
	return strings.TrimSpace(string(out)), nil
}

func showFile(p string) {
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + p + `"`}
	_ = cmd.Start()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// scheduleUpdates registers an hourly + at-logon task that runs "<exe> --update --quiet" as this user.
func scheduleUpdates(exe string) error {
	user := os.Getenv("USERNAME")
	if d := os.Getenv("USERDOMAIN"); d != "" {
		user = d + `\` + user
	}
	level := "LeastPrivilege"
	if isAdmin() { // the game folder needed admin, so the updater will too
		level = "HighestAvailable"
	}
	x := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Keeps the Echo VR Christmas Lobby add-on up to date.</Description></RegistrationInfo>
  <Triggers>
    <TimeTrigger>
      <Repetition><Interval>PT1H</Interval><StopAtDurationEnd>false</StopAtDurationEnd></Repetition>
      <StartBoundary>` + time.Now().Add(2*time.Minute).Format("2006-01-02T15:04:05") + `</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
    <LogonTrigger><Enabled>true</Enabled><UserId>` + xmlEscape(user) + `</UserId><Delay>PT2M</Delay></LogonTrigger>
  </Triggers>
  <Principals><Principal id="Author"><UserId>` + xmlEscape(user) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>` + level + `</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>true</RunOnlyIfNetworkAvailable>
    <ExecutionTimeLimit>PT30M</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author"><Exec><Command>` + xmlEscape(exe) + `</Command><Arguments>--update --quiet</Arguments></Exec></Actions>
</Task>
`
	u := utf16.Encode([]rune(strings.ReplaceAll(x, "\n", "\r\n")))
	b := make([]byte, 2+2*len(u))
	b[0], b[1] = 0xFF, 0xFE
	for i, c := range u {
		b[2+2*i], b[3+2*i] = byte(c), byte(c>>8)
	}
	tmp := filepath.Join(stateDir(), "task.xml")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	defer os.Remove(tmp)
	cmd := exec.Command("schtasks", "/Create", "/TN", taskName, "/XML", tmp, "/F")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	// fallback: plain hourly task
	args := []string{"/Create", "/TN", taskName, "/SC", "HOURLY", "/F", "/TR", `"` + exe + `" --update --quiet`}
	if isAdmin() {
		args = append(args, "/RL", "HIGHEST")
	}
	cmd = exec.Command("schtasks", args...)
	hideWindow(cmd)
	out2, err2 := cmd.CombinedOutput()
	if err2 != nil {
		return fmt.Errorf("%s / %s", strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
	}
	return nil
}

func removeSchedule() {
	cmd := exec.Command("schtasks", "/Delete", "/TN", taskName, "/F")
	hideWindow(cmd)
	_ = cmd.Run()
}

const uninstKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + appName

// registerUninstaller adds the add-on to Settings > Apps so friends can remove it the normal way.
func registerUninstaller(exe string) {
	set := func(name, typ, val string) {
		cmd := exec.Command("reg", "add", uninstKey, "/v", name, "/t", typ, "/d", val, "/f")
		hideWindow(cmd)
		_ = cmd.Run()
	}
	set("DisplayName", "REG_SZ", "Echo VR Christmas Lobby")
	set("DisplayVersion", "REG_SZ", appVersion)
	set("Publisher", "REG_SZ", "Echo VR community")
	set("DisplayIcon", "REG_SZ", exe)
	set("UninstallString", "REG_SZ", `"`+exe+`" --uninstall`)
	set("InstallLocation", "REG_SZ", stateDir())
	set("NoModify", "REG_DWORD", "1")
	set("NoRepair", "REG_DWORD", "1")
}

func unregisterUninstaller() {
	cmd := exec.Command("reg", "delete", uninstKey, "/f")
	hideWindow(cmd)
	_ = cmd.Run()
}

// removeStateDirLater deletes the add-on's own folder once this program has exited.
func removeStateDirLater() {
	exe, _ := os.Executable()
	if !strings.EqualFold(filepath.Dir(exe), stateDir()) {
		_ = os.RemoveAll(stateDir())
		return
	}
	pid := strconv.Itoa(os.Getpid())
	bat := filepath.Join(os.TempDir(), "EchoChristmasLobby-cleanup.bat")
	script := "@echo off\r\n:w\r\n" +
		`tasklist /FI "PID eq ` + pid + `" 2>nul | find "` + pid + `" >nul && (ping -n 2 127.0.0.1 >nul & goto w)` + "\r\n" +
		`rmdir /S /Q "` + stateDir() + `"` + "\r\n" + `del "%~f0"` + "\r\n"
	if os.WriteFile(bat, []byte(script), 0o644) != nil {
		return
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"))
	hideWindow(cmd)
	cmd.SysProcAttr.CmdLine = `cmd.exe /C "` + bat + `"`
	_ = cmd.Start()
}

var procQueryFullImageName = kernel32.NewProc("QueryFullProcessImageNameW")

// runningEchoExes: the full path of every echovr.exe running now.
func runningEchoExes() []string {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	var out []string
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		if !strings.EqualFold(syscall.UTF16ToString(pe.ExeFile[:]), "echovr.exe") {
			continue
		}
		h, err := syscall.OpenProcess(0x1000, false, pe.ProcessID) // PROCESS_QUERY_LIMITED_INFORMATION
		if err != nil {
			continue
		}
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		r, _, _ := procQueryFullImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
		syscall.CloseHandle(h)
		if r != 0 && n > 0 {
			out = append(out, syscall.UTF16ToString(buf[:n]))
		}
	}
	return out
}

// libraryRoots: Echo VR in every library folder the Meta (Oculus) app knows about.
func libraryRoots() []string {
	cmd := exec.Command("reg", "query", `HKCU\Software\Oculus VR, LLC\Oculus\Libraries`, "/s")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	re := regexp.MustCompile(`(?m)^\s+(?:OriginalPath|Path)\s+REG_\w+\s+([A-Za-z]:\\[^\r\n]*?)\s*$`)
	var roots []string
	for _, m := range re.FindAllStringSubmatch(string(out), -1) {
		lib := strings.TrimSpace(m[1])
		for _, r := range []string{filepath.Join(lib, "Software", "ready-at-dawn-echo-arena"), filepath.Join(lib, "ready-at-dawn-echo-arena")} {
			if !containsFold(roots, r) {
				roots = append(roots, r)
			}
		}
	}
	return roots
}

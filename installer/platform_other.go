//go:build !windows

package main

// Non-Windows stand-ins so the logic and the window can be tested on Linux/macOS.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const isWindows = false

func hideWindow(cmd *exec.Cmd)       {}
func echoRunning() bool              { return exists(filepath.Join(stateDir(), "fake-echo-running")) }
func isAdmin() bool                  { return os.Getenv("ECL_FAKE_USER") == "" && os.Geteuid() == 0 }
func registerUninstaller(string)     {}
func unregisterUninstaller()         {}
func fakeReadOnly() bool             { return os.Getenv("ECL_FAKE_READONLY") == "1" && !isAdmin() }
func showMessage(title, text string) { fmt.Println(title + ": " + text) }
func showFile(p string)              { fmt.Println("show:", p) }
func taskExists() bool               { return exists(filepath.Join(stateDir(), "fake-schedule.txt")) }

func pickPicture() (string, error) {
	if p := os.Getenv("ECL_FAKE_PICTURE"); p != "" {
		return p, nil
	}
	return "", errors.New("no file picker here")
}

func pickFolder() (string, error) {
	if p := os.Getenv("ECL_FAKE_PICK"); p != "" {
		return p, nil
	}
	return "", errors.New("no folder picker here")
}

// startElevated runs the helper directly (no elevation on test systems).
func startElevated(args ...string) (func() int, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "ECL_FAKE_USER=")
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() int {
		_ = cmd.Wait()
		return cmd.ProcessState.ExitCode()
	}, nil
}

func scheduleUpdates(exe string) error {
	return os.WriteFile(filepath.Join(stateDir(), "fake-schedule.txt"), []byte(exe+" --update --quiet\n"), 0o644)
}

func removeSchedule() { _ = os.Remove(filepath.Join(stateDir(), "fake-schedule.txt")) }

func removeStateDirLater() { _ = os.RemoveAll(stateDir()) }

// runningEchoExes (tests): ECL_FAKE_RUNNING lists the echovr.exe paths "running".
func runningEchoExes() []string {
	if v := os.Getenv("ECL_FAKE_RUNNING"); v != "" {
		return filepath.SplitList(v)
	}
	return nil
}

func libraryRoots() []string { return nil }

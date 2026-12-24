package app

import (
	"os/exec"
	"syscall"
)

func revealFile(path string) error {
	cmd := exec.Command("explorer.exe")
	// Explorer only understands quotes around the path, not around the whole argument as
	// Go would add them. Filenames can't contain a quote on Windows.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // explorer exits with 1 even when it worked
	return nil
}

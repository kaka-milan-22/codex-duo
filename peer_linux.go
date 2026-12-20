package main

import (
	"fmt"
	"os"
	"syscall"
)

func unixPeer(fd int) (int, string) {
	cred, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil || int(cred.Uid) != os.Geteuid() {
		return 0, ""
	}
	return int(cred.Pid), fmt.Sprintf("/proc/%d/exe", cred.Pid)
}

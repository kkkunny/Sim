//go:build !linux

package tests

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

func isChildSubreaper() bool {
	return false
}

func setChildSubreaper(bool) (bool, error) {
	return false, nil
}

func reapAdoptedZombie(pid int) error {
	return fmt.Errorf("reaping adopted zombie %d requires Linux /proc", pid)
}

// platformProcStat uses ps as a portable zombie-state fallback on non-Linux
// platforms. When ps is unavailable, zombie observations fall back to raw
// kill(pid, 0) polling and rely on init reaping the orphan.
func platformProcStat(pid int) (state string, ppid int, ok bool) {
	if pid <= 0 {
		return "", 0, false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", 0, false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[0] == "" {
		return "", 0, false
	}
	ppid, err = strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, false
	}
	return fields[0][:1], ppid, true
}

func killProcessVerified(pid int, startTime uint64) bool {
	return false
}

func killAndReapVerifiedProcess(pid int, startTime uint64) {
	killVerifiedProcess(pid, startTime)
}

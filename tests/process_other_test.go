//go:build !linux

package tests

import "fmt"

func isChildSubreaper() bool {
	return false
}

func setChildSubreaper(bool) (bool, error) {
	return false, nil
}

func reapAdoptedZombie(pid int) error {
	return fmt.Errorf("reaping adopted zombie %d requires Linux /proc", pid)
}

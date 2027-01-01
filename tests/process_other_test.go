//go:build !linux

package tests

func isChildSubreaper() bool {
	return false
}

func setChildSubreaper(bool) (bool, error) {
	return false, nil
}

func reapAdoptedZombie(int) {}

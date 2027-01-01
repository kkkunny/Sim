//go:build !race

package parse_test

import "time"

func parsePerfDeadline() time.Duration {
	return 2 * time.Second
}

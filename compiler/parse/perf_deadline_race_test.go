//go:build race

package parse_test

import "time"

func parsePerfDeadline() time.Duration {
	return 10 * time.Second
}

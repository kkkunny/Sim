//go:build !race

package parse

import "time"

func parsePerfDeadline() time.Duration {
	return 2 * time.Second
}

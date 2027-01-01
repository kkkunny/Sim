//go:build race

package parse

import "time"

func parsePerfDeadline() time.Duration {
	return 10 * time.Second
}

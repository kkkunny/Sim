//go:build race

package load

import "time"

func loadPerfDeadline() time.Duration {
	return 10 * time.Second
}

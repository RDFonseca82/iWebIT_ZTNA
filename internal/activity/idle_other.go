//go:build !windows

package activity

import "time"

func IdleDuration() time.Duration {
	return 0
}

//go:build !linux

package system

import "errors"

// Disk só é medido no Linux (no desenvolvimento em Windows devolve erro).
func Disk(path string) (total, free uint64, err error) {
	return 0, 0, errors.New("medição de disco só no Linux")
}

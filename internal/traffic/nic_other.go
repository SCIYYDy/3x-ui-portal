//go:build !linux

package traffic

func readProcNetDevFallback() (rxBytes, txBytes int64, source string, ok bool) {
	return 0, 0, NICSourceUnavail, false
}

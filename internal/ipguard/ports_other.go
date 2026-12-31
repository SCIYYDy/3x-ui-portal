//go:build !linux

package ipguard

func readLocalListeningTCPPorts() map[int]bool {
	return nil
}

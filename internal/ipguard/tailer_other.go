//go:build !unix

package ipguard

import "os"

func fileInode(os.FileInfo) uint64 {
	return 0
}

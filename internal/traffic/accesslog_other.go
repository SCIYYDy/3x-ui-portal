//go:build !unix

package traffic

import "os"

func fileInode(info os.FileInfo) uint64 {
	return 0
}

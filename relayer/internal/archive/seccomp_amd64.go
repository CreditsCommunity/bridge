package archive

import "golang.org/x/sys/unix"

// archRefused are the older calls of amd64 that arm64 does not have.
var archRefused = []int{unix.SYS_FORK, unix.SYS_VFORK, unix.SYS_CHMOD, unix.SYS_CHOWN, unix.SYS_LCHOWN, unix.SYS_UTIME,
	unix.SYS_UTIMES, unix.SYS_FUTIMESAT}

package os

import (
	"fmt"
	"syscall"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// stampOf gives what the system keeps of a file that any change to it changes, as darwin names it.
func stampOf(s *syscall.Stat_t) ports.Stamp {
	return ports.Stamp{
		Of: fmt.Sprintf("%d %d %d %d.%09d %d.%09d", s.Dev, s.Ino, s.Size,
			s.Mtimespec.Sec, s.Mtimespec.Nsec, s.Ctimespec.Sec, s.Ctimespec.Nsec),
		Changed: time.Unix(s.Ctimespec.Sec, s.Ctimespec.Nsec),
	}
}

package os

import (
	"fmt"
	"syscall"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// stampOf gives what the system keeps of a file that any change to it changes, as linux names it.
func stampOf(s *syscall.Stat_t) ports.Stamp {
	return ports.Stamp{
		Of: fmt.Sprintf("%d %d %d %d.%09d %d.%09d", s.Dev, s.Ino, s.Size,
			s.Mtim.Sec, s.Mtim.Nsec, s.Ctim.Sec, s.Ctim.Nsec),
		Changed: time.Unix(s.Ctim.Sec, s.Ctim.Nsec),
	}
}

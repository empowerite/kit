package os

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	goos "os"
	"strings"

	"github.com/empowerite/kit/internal/ports"
)

// Presence proves that the person is there, at the machine's terminal: by the machine's own proof of its owner where
// it has one, as macOS does with Touch ID or the account's password, and otherwise by what they type there, the first
// characters of the plan's hash, which is weaker and says so. Either way it asks only where there is a terminal, and
// reads the terminal itself, never kit's input, so nothing piped to kit can answer for the person, and an agent's
// shell, which has no terminal, cannot even ask.
type Presence struct {
	open  func() (io.ReadWriteCloser, error)
	owner owner // the machine's own proof of its owner, or nil where it has none
}

// owner is the machine's own proof that its owner is there.
type owner interface {
	// Can says whether the machine can ask for its owner now.
	Can() bool
	// Ask asks for the owner, showing why, and says whether they proved it, with the machine's words where not. An
	// error is a machine that could not ask.
	Ask(reason string) (proved bool, why string, err error)
}

// NewPresence gives the presence of the machine's terminal, and of its own proof of its owner where it has one.
func NewPresence() Presence {
	return Presence{open: machineTerminal, owner: machineOwner()}
}

// machineTerminal opens the machine's terminal.
func machineTerminal() (io.ReadWriteCloser, error) { return goos.OpenFile("/dev/tty", goos.O_RDWR, 0) }

// typed is how many of the hash's characters the person types.
const typed = 6

func (p Presence) Prove(_ context.Context, reason, hash string) (ports.Proof, error) {
	tty, err := p.open()
	if err != nil {
		return ports.Proof{}, errors.New("presence: nobody is here to approve: run this at a terminal")
	}
	defer tty.Close()
	if p.owner != nil && p.owner.Can() {
		fmt.Fprintf(tty, "%s\nThe machine asks for your Touch ID or your password, to approve it.\n", reason)
		proved, why, err := p.owner.Ask(reason)
		switch {
		case err != nil:
			return ports.Proof{}, fmt.Errorf("presence: the machine could not ask for you: %v", err)
		case !proved:
			return ports.Proof{}, fmt.Errorf("presence: not approved: %s", why)
		}
		return ports.Proof{Kind: "owner"}, nil
	}
	want := hash[:typed]
	fmt.Fprintf(tty, "%s\nThis machine gives kit no proof of its own that you are here, so the approval is weaker.\n"+
		"Type %s to approve it, and press return: ", reason, want)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	if strings.TrimSpace(line) != want {
		return ports.Proof{}, fmt.Errorf("presence: not approved: %s was not typed", want)
	}
	return ports.Proof{Kind: "typed", Weaker: true}, nil
}

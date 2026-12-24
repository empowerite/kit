package os

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	goos "os"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/ports"
)

// terminal is a terminal of the test's making: what the person types, and what kit writes to it.
type terminal struct {
	io.Reader
	bytes.Buffer
	closed bool
}

func (t *terminal) Write(p []byte) (int, error) { return t.Buffer.Write(p) }
func (t *terminal) Read(p []byte) (int, error)  { return t.Reader.Read(p) }
func (t *terminal) Close() error                { t.closed = true; return nil }

func at(typed string) (*terminal, func() (io.ReadWriteCloser, error)) {
	tty := &terminal{Reader: strings.NewReader(typed)}
	return tty, func() (io.ReadWriteCloser, error) { return tty, nil }
}

const hash = "0d065e578f6a9b2c"

var _ ports.Presence = Presence{}

func TestTypedPresenceTakesTheHashsFirstCharacters(t *testing.T) {
	tty, open := at("0d065e\n")
	proof, err := Presence{open: open}.Prove(context.Background(), "approve kit tools add, plan 0d065e578f6a", hash)
	if err != nil || proof != (ports.Proof{Kind: "typed", Weaker: true}) {
		t.Errorf("Prove = %+v, %v; want a typed proof, marked weaker", proof, err)
	}
	if said := tty.String(); !strings.Contains(said, "approve kit tools add, plan 0d065e578f6a") ||
		!strings.Contains(said, "Type 0d065e to approve") || !strings.Contains(said, "weaker") || !tty.closed {
		t.Errorf("the terminal was told %q, and closed %v", said, tty.closed)
	}
}

func TestTypedPresenceRefusesOtherCharacters(t *testing.T) {
	for _, typed := range []string{"0d065f\n", "\n", ""} {
		_, open := at(typed)
		_, err := Presence{open: open}.Prove(context.Background(), "approve", hash)
		if err == nil || !strings.HasPrefix(err.Error(), "presence: ") {
			t.Errorf("Prove with %q typed gave %v; want a refusal", typed, err)
		}
	}
}

func TestPresenceRefusesWithNoTerminal(t *testing.T) {
	open := func() (io.ReadWriteCloser, error) { return nil, errors.New("device not configured") }
	_, err := Presence{open: open}.Prove(context.Background(), "approve", hash)
	if err == nil || err.Error() != "presence: nobody is here to approve: run this at a terminal" {
		t.Errorf("Prove with no terminal gave %v", err)
	}
}

// machine is a proof of the machine's owner of the test's making: whether it can ask, and what it answers.
type machine struct {
	can    bool
	proved bool
	why    string
	err    error
	asked  string
}

func (m *machine) Can() bool { return m.can }
func (m *machine) Ask(reason string) (bool, string, error) {
	m.asked = reason
	return m.proved, m.why, m.err
}

func TestPresenceTakesTheMachinesProofOfItsOwner(t *testing.T) {
	tty, open := at("")
	owner := &machine{can: true, proved: true}
	reason := "approve kit trust, plan 0d065e578f6a"
	proof, err := Presence{open: open, owner: owner}.Prove(context.Background(), reason, hash)
	if err != nil || proof != (ports.Proof{Kind: "owner"}) {
		t.Errorf("Prove = %+v, %v; want the owner's proof, not weaker", proof, err)
	}
	if owner.asked != reason {
		t.Errorf("the machine was asked %q; want the reason, which names the plan", owner.asked)
	}
	if said := tty.String(); !strings.Contains(said, "approve kit trust") || !strings.Contains(said, "Touch ID") ||
		strings.Contains(said, "Type ") || !tty.closed {
		t.Errorf("the terminal was told %q, and closed %v", said, tty.closed)
	}
}

func TestPresenceRefusesWhatTheMachineDoesNotProve(t *testing.T) {
	for _, owner := range []*machine{
		{can: true, why: "Canceled by user."},
		{can: true, err: errors.New("no framework")},
	} {
		_, open := at("0d065e\n")
		_, err := Presence{open: open, owner: owner}.Prove(context.Background(), "approve", hash)
		if err == nil || !strings.HasPrefix(err.Error(), "presence: ") {
			t.Errorf("Prove with %+v gave %v; want a refusal, and no typed answer taken in its place", owner, err)
		}
	}
}

func TestPresenceIsTypedWhereTheMachineCannotAsk(t *testing.T) {
	_, open := at("0d065e\n")
	owner := &machine{}
	proof, err := Presence{open: open, owner: owner}.Prove(context.Background(), "approve", hash)
	if err != nil || proof != (ports.Proof{Kind: "typed", Weaker: true}) || owner.asked != "" {
		t.Errorf("Prove = %+v, %v, and the machine was asked %q; want a typed proof alone", proof, err, owner.asked)
	}
}

func TestPresenceDoesNotAskTheMachineWithNoTerminal(t *testing.T) {
	open := func() (io.ReadWriteCloser, error) { return nil, errors.New("device not configured") }
	owner := &machine{can: true, proved: true}
	if _, err := (Presence{open: open, owner: owner}).Prove(context.Background(), "approve", hash); err == nil ||
		owner.asked != "" {
		t.Errorf("Prove with no terminal gave %v, and asked the machine %q; an agent's shell must not reach it", err,
			owner.asked)
	}
}

func TestNewPresenceIsTheMachinesTerminalAndOwner(t *testing.T) {
	p := NewPresence()
	if p.owner != machineOwner() {
		t.Errorf("NewPresence's owner is %+v; want the machine's, %+v", p.owner, machineOwner())
	}
	// Whether the test has a terminal depends on where it runs. Either way, what NewPresence opens is the machine's
	// terminal, /dev/tty: the file it opened, or the path the system's error names.
	tty, err := p.open()
	if err == nil {
		defer tty.Close()
		if f, ok := tty.(*goos.File); !ok || f.Name() != "/dev/tty" {
			t.Errorf("NewPresence opened %v; want /dev/tty", tty)
		}
		return
	}
	var refused *fs.PathError
	if !errors.As(err, &refused) || refused.Path != "/dev/tty" {
		t.Errorf("NewPresence's terminal gave %v; want the system's error for /dev/tty", err)
	}
}

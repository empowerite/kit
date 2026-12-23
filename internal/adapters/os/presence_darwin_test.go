package os

import (
	"strings"
	"testing"
)

// These reach macOS's LocalAuthentication itself, quietly: a quiet owner forbids the dialog, and the framework then
// refuses at once, so every call runs with nobody there.

func TestMacOSAsksLocalAuthenticationForItsOwner(t *testing.T) {
	if owner := machineOwner(); owner != (laOwner{framework: localAuthentication}) {
		t.Errorf("machineOwner() = %+v; want LocalAuthentication", owner)
	}
}

func TestLocalAuthenticationAskedQuietlyRefusesAtOnceInItsOwnWords(t *testing.T) {
	owner := laOwner{framework: localAuthentication, quiet: true}
	// A Mac with a password or Touch ID can ask, and a runner may not: either way the answer is the framework's, and a
	// quiet ask is refused, since it may not show the dialog.
	t.Logf("LocalAuthentication can ask here: %v", owner.Can())
	proved, why, err := owner.Ask("approve kit trust, plan 0d065e578f6a")
	if err != nil || proved || strings.TrimSpace(why) == "" {
		t.Errorf("Ask, quietly = %v, %q, %v; want a refusal in the framework's words", proved, why, err)
	}
}

func TestAFrameworkThatDoesNotOpenCanNeitherSayNorAsk(t *testing.T) {
	missing := laOwner{framework: "/System/Library/Frameworks/Nothing.framework/Nothing"}
	if missing.Can() {
		t.Error("Can() = true, with no framework")
	}
	if _, _, err := missing.Ask("approve"); err == nil {
		t.Error("Ask gave no error, with no framework")
	}
}

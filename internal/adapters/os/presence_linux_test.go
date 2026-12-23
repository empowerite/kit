package os

import "testing"

func TestLinuxHasNoProofOfItsOwnerYet(t *testing.T) {
	if owner := machineOwner(); owner != nil {
		t.Errorf("machineOwner() = %+v; want none on Linux, so that presence is typed", owner)
	}
}

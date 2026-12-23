package os

// machineOwner gives no proof of the machine's owner: kit knows none on Linux yet, so presence there is typed.
func machineOwner() owner { return nil }

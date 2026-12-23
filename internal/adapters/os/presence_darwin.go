package os

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// localAuthentication is Apple's framework that asks for the machine's owner. kit reaches it through purego, without
// cgo, so that one build of kit serves every platform.
const localAuthentication = "/System/Library/Frameworks/LocalAuthentication.framework/LocalAuthentication"

// ownerAuthentication is LAPolicyDeviceOwnerAuthentication: Touch ID, or the account's password, in one dialog.
const ownerAuthentication = 2

// laOwner asks macOS for the machine's owner, through the framework at that path. quiet forbids the framework's
// dialog, which then refuses at once, so that a test runs every call with nobody there.
type laOwner struct {
	framework string
	quiet     bool
}

// machineOwner gives macOS's proof of the machine's owner.
func machineOwner() owner { return laOwner{framework: localAuthentication} }

// The selectors kit sends.
var (
	alloc         = objc.RegisterName("alloc")
	initialize    = objc.RegisterName("init")
	release       = objc.RegisterName("release")
	withUTF8      = objc.RegisterName("initWithUTF8String:")
	utf8          = objc.RegisterName("UTF8String")
	description   = objc.RegisterName("localizedDescription")
	canEvaluate   = objc.RegisterName("canEvaluatePolicy:error:")
	evaluate      = objc.RegisterName("evaluatePolicy:localizedReason:reply:")
	noInteraction = objc.RegisterName("setInteractionNotAllowed:")
)

// context makes an LAContext, which the caller releases.
func (o laOwner) context() (objc.ID, error) {
	if _, err := purego.Dlopen(o.framework, purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		return 0, err
	}
	return objc.ID(objc.GetClass("LAContext")).Send(alloc).Send(initialize), nil
}

func (o laOwner) Can() bool {
	context, err := o.context()
	if err != nil {
		return false
	}
	defer context.Send(release)
	return objc.Send[bool](context, canEvaluate, ownerAuthentication, uintptr(0))
}

// reply is what the framework answers: whether the owner proved it, and its words where not.
type reply struct {
	proved bool
	why    string
}

func (o laOwner) Ask(reason string) (bool, string, error) {
	context, err := o.context()
	if err != nil {
		return false, "", err
	}
	defer context.Send(release)
	context.Send(noInteraction, o.quiet)
	text := objc.ID(objc.GetClass("NSString")).Send(alloc).Send(withUTF8, reason)
	defer text.Send(release)
	replies := make(chan reply, 1)
	// The framework answers on a queue of its own. Its error is nil where the owner proved it, and a message to nil
	// gives nil, which purego reads as "".
	block := objc.NewBlock(func(_ objc.Block, proved bool, failure objc.ID) {
		replies <- reply{proved, objc.Send[string](failure.Send(description), utf8)}
	})
	defer block.Release()
	context.Send(evaluate, ownerAuthentication, text, block)
	answer := <-replies
	return answer.proved, answer.why, nil
}

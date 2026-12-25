// Package securitykey asks a FIDO2 security key to sign a website's challenge. Linux and
// macOS talk to USB keys directly. Windows allows that only to administrators, so there its
// own dialog does it, which also asks for the PIN.
package securitykey

import (
	"errors"
	"fmt"
)

// Request is a challenge for the keys that are registered with a website.
type Request struct {
	RelyingParty string
	ClientData   []byte
	Credentials  [][]byte
	PIN          string // "" until Sign returns a PINError
}

// Assertion is the key's answer.
type Assertion struct {
	AuthenticatorData, Signature, CredentialID, UserHandle []byte
}

var (
	ErrNoKey      = errors.New("no security key found: insert it and try again")
	ErrWrongKey   = errors.New("this security key isn't registered with your Apple account")
	ErrTimeout    = errors.New("the security key wasn't touched in time")
	ErrDenied     = errors.New("the request was declined on the security key")
	ErrPermission = errors.New("no permission to use the security key: on Linux this needs a udev rule, " +
		"which most distributions install with the libfido2 package. Install it, then insert the key again")
	ErrPINLocked = errors.New("too many wrong PINs: remove the security key, insert it and try again")
	ErrPINDead   = errors.New("the security key is locked after too many wrong PINs, and only a reset unlocks it")
	ErrPINChange = errors.New("the security key wants a new PIN: change it with the app of its maker first")
)

// PINError asks for the PIN.
type PINError struct {
	Wrong bool // The PIN in the request was wrong.
	Tries int  // How many are left if Wrong, or 0 if unknown.
}

func (e *PINError) Error() string {
	if e.Wrong {
		return fmt.Sprintf("wrong security key PIN, %d tries left", e.Tries)
	}
	return "the security key needs its PIN"
}

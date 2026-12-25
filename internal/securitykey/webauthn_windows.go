package securitykey

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/telesma-app/ctap/credential"
	"github.com/telesma-app/winhello"
	"golang.org/x/sys/windows"
)

// Sign shows the security-key dialog of Windows. If the key insists on its PIN, the
// dialog asks for it, so Sign never returns a PINError.
func Sign(ctx context.Context, req Request) (Assertion, error) {
	cancelID, err := winhello.CancellationID()
	if err != nil {
		return Assertion{}, errors.New("this version of Windows doesn't support security keys")
	}
	stop := context.AfterFunc(ctx, func() { _ = winhello.CancelCurrentOperation(cancelID) })
	defer stop()

	var allowed []credential.PublicKeyCredentialDescriptor
	for _, id := range req.Credentials {
		allowed = append(allowed, credential.PublicKeyCredentialDescriptor{
			Type: credential.PublicKeyCredentialTypePublicKey, ID: id,
		})
	}
	answer, err := winhello.GetAssertion(ownWindow(), req.RelyingParty, req.ClientData, allowed, nil,
		&winhello.AuthenticatorGetAssertionOptions{
			Timeout:                     2 * time.Minute,
			AuthenticatorAttachment:     winhello.WinHelloAuthenticatorAttachmentCrossPlatform,
			UserVerificationRequirement: winhello.WinHelloUserVerificationRequirementDiscouraged,
			CancellationID:              cancelID,
		})
	if ctx.Err() != nil {
		return Assertion{}, ctx.Err()
	}
	if err != nil {
		return Assertion{}, friendly(err)
	}
	assertion := Assertion{
		AuthenticatorData: answer.AuthDataRaw,
		Signature:         answer.Signature,
		CredentialID:      answer.Credential.ID,
	}
	if answer.User != nil {
		assertion.UserHandle = answer.User.ID
	}
	return assertion, nil
}

// ownWindow is the window that the dialog belongs to. Without one, Windows can open the
// dialog behind the app.
func ownWindow() windows.HWND {
	window := windows.GetForegroundWindow()
	var process uint32
	if _, err := windows.GetWindowThreadProcessId(window, &process); err == nil && process == uint32(os.Getpid()) {
		return window
	}
	return windows.GetDesktopWindow()
}

func friendly(err error) error {
	code, ok := errors.AsType[windows.Errno](err)
	if !ok {
		return fmt.Errorf("the security key failed: %w", err)
	}
	switch windows.Handle(code) {
	case windows.NTE_USER_CANCELLED:
		return ErrDenied
	case windows.NTE_NOT_FOUND:
		return ErrWrongKey
	case windows.NTE_DEVICE_NOT_FOUND:
		return ErrNoKey
	}
	return fmt.Errorf("the security key failed: Windows error 0x%08X", uint32(code))
}

//go:build !windows

package securitykey

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/telesma-app/ctap/authenticator"
	"github.com/telesma-app/ctap/backend"
	"github.com/telesma-app/ctap/backend/hid"
	"github.com/telesma-app/ctap/credential"
	"github.com/telesma-app/ctap/protocol"
	"github.com/telesma-app/ctap/transport"
)

const (
	insertTimeout = time.Minute
	touchTimeout  = time.Minute
	pollInterval  = 300 * time.Millisecond
	// permissionGrace is how long a key that was just inserted may refuse access, because
	// udev is still granting it.
	permissionGrace = 2 * time.Second
)

// Sign waits for a security key and for its touch.
func Sign(ctx context.Context, req Request) (Assertion, error) {
	return sign(ctx, req, hid.Enumerate)
}

func sign(ctx context.Context, req Request, enumerate backend.Enumerator) (Assertion, error) {
	devices, err := waitForKeys(ctx, enumerate)
	if err != nil {
		return Assertion{}, err
	}
	defer func() {
		for _, device := range devices {
			device.Close()
		}
	}()

	ctx, cancel := context.WithTimeoutCause(ctx, touchTimeout, ErrTimeout)
	defer cancel()
	device, id, err := chooseKey(ctx, devices, req)
	if err != nil {
		return Assertion{}, friendly(ctx, err)
	}
	assertion, err := signWith(ctx, device, id, req)
	return assertion, friendly(ctx, err)
}

func waitForKeys(ctx context.Context, enumerate backend.Enumerator) ([]*authenticator.Device, error) {
	started := time.Now()
	var refusedSince time.Time
	for {
		var devices []*authenticator.Device
		var refused bool
		for conn, err := range enumerate(ctx) {
			if err != nil {
				refused = refused || errors.Is(err, fs.ErrPermission)
				continue
			}
			device, err := authenticator.New(ctx, conn)
			if err != nil {
				conn.Close() // Not a FIDO2 key, or it was just removed.
				continue
			}
			devices = append(devices, device)
		}
		switch {
		case len(devices) > 0:
			return devices, nil
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case !refused:
			refusedSince = time.Time{}
		case refusedSince.IsZero():
			refusedSince = time.Now()
		case time.Since(refusedSince) > permissionGrace:
			return nil, ErrPermission
		}
		if time.Since(started) > insertTimeout {
			return nil, ErrNoKey
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// chooseKey finds the key that is registered, without a touch. The ID is nil if the key may
// know it but only tells after its PIN.
func chooseKey(ctx context.Context, devices []*authenticator.Device, req Request) (*authenticator.Device, []byte, error) {
	for _, device := range devices {
		id, err := findCredential(ctx, device, nil, req)
		if err != nil {
			return nil, nil, err
		}
		if id != nil {
			return device, id, nil
		}
	}
	if len(devices) > 1 { // A PIN for one key would use up the tries of another.
		return nil, nil, ErrWrongKey
	}
	info, err := devices[0].GetInfo(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !info.Options[protocol.OptionClientPIN] {
		return nil, nil, ErrWrongKey
	}
	return devices[0], nil, nil
}

// findCredential asks for one credential at a time, because some keys take no more at once.
func findCredential(ctx context.Context, device *authenticator.Device, token []byte, req Request) ([]byte, error) {
	for _, id := range req.Credentials {
		_, err := getAssertion(ctx, device, token, id, req, map[protocol.Option]bool{protocol.OptionUserPresence: false})
		if err == nil {
			return id, nil
		}
		if _, answered := errors.AsType[*transport.CTAPError](err); !answered {
			return nil, err
		}
	}
	return nil, nil
}

func signWith(ctx context.Context, device *authenticator.Device, id []byte, req Request) (Assertion, error) {
	token, err := verifyUser(ctx, device, req)
	if err != nil {
		return Assertion{}, err
	}
	if id == nil {
		if id, err = findCredential(ctx, device, token, req); err != nil {
			return Assertion{}, err
		}
		if id == nil {
			return Assertion{}, ErrWrongKey
		}
	}
	answer, err := getAssertion(ctx, device, token, id, req, nil)
	if err != nil {
		return Assertion{}, err
	}
	assertion := Assertion{
		AuthenticatorData: answer.AuthDataRaw,
		Signature:         answer.Signature,
		CredentialID:      id,
	}
	if answer.User != nil {
		assertion.UserHandle = answer.User.ID
	}
	return assertion, nil
}

// verifyUser does what browsers do unless a website asks otherwise: a key that has a
// fingerprint or PIN checks it, and any other key only needs a touch.
func verifyUser(ctx context.Context, device *authenticator.Device, req Request) (token []byte, err error) {
	info, err := device.GetInfo(ctx)
	if err != nil {
		return nil, err
	}
	hasPIN := info.Options[protocol.OptionClientPIN]
	if info.Options[protocol.OptionUserVerification] && req.PIN == "" {
		token, err := device.GetPinUvAuthTokenUsingUV(ctx, protocol.PermissionGetAssertion, req.RelyingParty)
		if err == nil || ctx.Err() != nil {
			return token, err
		}
	}
	if !hasPIN {
		return nil, nil
	}
	if req.PIN == "" {
		return nil, &PINError{}
	}
	token, err = device.GetPinUvAuthTokenUsingPIN(ctx, req.PIN, protocol.PermissionGetAssertion, req.RelyingParty)
	if status, ok := errors.AsType[*transport.CTAPError](err); ok && status.StatusCode == transport.CTAP2_ERR_PIN_INVALID {
		tries, _, _ := device.GetPINRetries(ctx) // 0 if it can't be read
		return nil, &PINError{Wrong: true, Tries: int(tries)}
	}
	return token, err
}

func getAssertion(ctx context.Context, device *authenticator.Device, token, id []byte, req Request,
	options map[protocol.Option]bool) (protocol.AuthenticatorGetAssertionResponse, error) {
	allowed := []credential.PublicKeyCredentialDescriptor{{Type: credential.PublicKeyCredentialTypePublicKey, ID: id}}
	for answer, err := range device.GetAssertion(ctx, token, req.RelyingParty, req.ClientData, allowed, nil, options) {
		return answer, err
	}
	return protocol.AuthenticatorGetAssertionResponse{}, errors.New("no answer")
}

func friendly(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, authenticator.ErrPinChangeRequired) {
		return ErrPINChange
	}
	if status, ok := errors.AsType[*transport.CTAPError](err); ok {
		switch status.StatusCode {
		case transport.CTAP2_ERR_USER_ACTION_TIMEOUT, transport.CTAP1_ERR_TIMEOUT:
			return ErrTimeout
		case transport.CTAP2_ERR_OPERATION_DENIED, transport.CTAP2_ERR_KEEPALIVE_CANCEL:
			return ErrDenied
		case transport.CTAP2_ERR_NO_CREDENTIALS:
			return ErrWrongKey
		case transport.CTAP2_ERR_PIN_AUTH_BLOCKED:
			return ErrPINLocked
		case transport.CTAP2_ERR_PIN_BLOCKED:
			return ErrPINDead
		}
	}
	if _, ok := errors.AsType[*PINError](err); ok || errors.Is(err, ErrWrongKey) {
		return err
	}
	return fmt.Errorf("the security key failed: %w", err)
}

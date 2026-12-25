package icloud

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"

	"leaks-manager/internal/grandslam"
	"leaks-manager/internal/models"
	"leaks-manager/internal/securitykey"
)

// keySignInTTL is how long the password stays in memory for a security key.
const keySignInTTL = 10 * time.Minute

// Tests replace these: Apple's servers, the security key, and the store's sign-in.
var (
	appleTransport http.RoundTripper // nil connects to Apple
	signWithKey    = securitykey.Sign
	startLogin     = (*amcore.Manager).StartLogin
	busyDelay      = 5 * time.Second
)

// keySignIn is a sign-in that waits for a security key.
type keySignIn struct {
	id                 string
	username, password string
	client             *grandslam.Client
	session            grandslam.Session
	verified           bool // Apple accepted the key.

	running sync.Mutex      // held while the key is in use
	ctx     context.Context // ends when the sign-in is dropped
	stop    context.CancelCauseFunc
}

// errKeySignInExpired is why a sign-in was dropped if the user didn't do it.
var errKeySignInExpired = friendly(amcore.ErrLoginSessionNotFound)

func (p *keySignIn) canceled() bool { return context.Cause(p.ctx) == context.Canceled }

// stepError names the step that failed, so that a report tells where to look.
func stepError(step string, err error) error { return fmt.Errorf("%s: %w", step, err) }

// SignIn checks the password. The store's sign-in, which the SDK does, knows only two-factor
// codes. So first ask GrandSlam whether the account uses security keys.
func (a *Account) SignIn(ctx context.Context, username, password string) (models.AppleSignIn, error) {
	manager, err := a.open()
	if err != nil {
		return models.AppleSignIn{}, err
	}
	a.dropKeySignIn("", context.Canceled)

	pending, keyErr := a.startKeySignIn(ctx, username, password)
	switch {
	case keyErr == nil:
		return models.AppleSignIn{LoginID: &pending.id, SecurityKey: true}, nil
	case !mayAskStore(keyErr), ctx.Err() != nil:
		return models.AppleSignIn{}, keyErr
	}

	result, err := startLogin(manager, ctx, username, password)
	if errors.Is(keyErr, grandslam.ErrNoSecurityKey) {
		keyErr = nil
	}
	if err != nil {
		if keyErr != nil {
			return models.AppleSignIn{}, fmt.Errorf("%w (also, %w)", friendly(err), keyErr)
		}
		return models.AppleSignIn{}, friendly(err)
	}
	if result.Status != amcore.LoginStatusNeedsTwoStep {
		return models.AppleSignIn{}, nil
	}
	signIn := models.AppleSignIn{LoginID: &result.LoginID}
	if keyErr != nil {
		signIn.KeyProblem = new(keyErr.Error())
	}
	return signIn, nil
}

// mayAskStore reports whether the store's sign-in may try the password after GrandSlam failed.
// Once Apple has refused a password, sending it again could lock the account.
func mayAskStore(err error) bool {
	if refused, ok := errors.AsType[*grandslam.RefusedError](err); ok && refused.PasswordSent {
		return false
	}
	return !errors.Is(err, grandslam.ErrWrongPassword) && !errors.Is(err, grandslam.ErrLocked)
}

// startKeySignIn returns grandslam.ErrNoSecurityKey if the account doesn't use one.
func (a *Account) startKeySignIn(ctx context.Context, username, password string) (*keySignIn, error) {
	p := &keySignIn{
		id:       rand.Text(),
		username: username,
		password: password,
		client:   grandslam.New(filepath.Join(a.dir, "grandslam.json"), appleTransport),
	}
	if err := p.login(ctx); err != nil {
		return nil, stepError("password check", err)
	}
	if p.session.Token != "" && !p.session.SecondFactor { // Nothing is left to confirm.
		return nil, grandslam.ErrNoSecurityKey
	}
	if _, err := p.client.SecurityKeyChallenge(ctx, p.session); err != nil {
		return nil, stepError("security key lookup", err)
	}
	p.ctx, p.stop = context.WithCancelCause(context.Background())
	time.AfterFunc(keySignInTTL, func() { a.dropKeySignIn(p.id, errKeySignInExpired) })
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = p
	return p, nil
}

func (p *keySignIn) login(ctx context.Context) (err error) {
	// The name is part of the proof of the password, and Apple only takes it in lower case.
	p.session, err = p.client.Login(ctx, strings.ToLower(strings.TrimSpace(p.username)), p.password)
	return err
}

// dropKeySignIn forgets the sign-in with this ID, or any if it is "".
func (a *Account) dropKeySignIn(id string, why error) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil || id != "" && a.pending.id != id {
		return false
	}
	a.pending.stop(why)
	a.pending = nil
	return true
}

// UseSecurityKey has the user's security key confirm the sign-in, and completes it. After an
// error or a request for the PIN it can be called again. If the user cancels, the result is empty.
func (a *Account) UseSecurityKey(ctx context.Context, loginID, pin string) (models.AppleKeyResult, error) {
	a.mu.Lock()
	p := a.pending
	a.mu.Unlock()
	if p == nil || p.id != loginID {
		return models.AppleKeyResult{}, errKeySignInExpired
	}
	if !p.running.TryLock() {
		return models.AppleKeyResult{}, errors.New("already waiting for the security key")
	}
	defer p.running.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()

	result, err := a.useSecurityKey(ctx, p, pin)
	switch {
	case err == nil || p.ctx.Err() == nil:
		return result, err
	case p.canceled():
		return models.AppleKeyResult{}, nil
	default:
		return models.AppleKeyResult{}, context.Cause(p.ctx)
	}
}

func (a *Account) useSecurityKey(ctx context.Context, p *keySignIn, pin string) (models.AppleKeyResult, error) {
	if !p.verified {
		err := p.verify(ctx, pin)
		if needed, ok := errors.AsType[*securitykey.PINError](err); ok {
			return models.AppleKeyResult{NeedsPIN: true, WrongPIN: needed.Wrong, PINTries: needed.Tries}, nil
		}
		if err != nil {
			return models.AppleKeyResult{}, err
		}
		p.verified = true
	}
	if err := a.finishKeySignIn(ctx, p); err != nil {
		return models.AppleKeyResult{}, err
	}
	a.dropKeySignIn(p.id, context.Canceled)
	return models.AppleKeyResult{Done: true}, nil
}

func (p *keySignIn) verify(ctx context.Context, pin string) error {
	// Every try needs a new challenge: Apple takes each one only once.
	challenge, err := p.client.SecurityKeyChallenge(ctx, p.session)
	if err != nil {
		return stepError("security key challenge", err)
	}
	assertion, err := signWithKey(ctx, securitykey.Request{
		RelyingParty: grandslam.RelyingParty,
		ClientData:   challenge.ClientData(),
		Credentials:  challenge.Credentials,
		PIN:          pin,
	})
	if err != nil {
		return err // It says that it is about the key.
	}
	if err := p.client.SubmitAssertion(ctx, p.session, challenge, assertion); err != nil {
		return stepError("security key confirmation", err)
	}
	return nil
}

// finishKeySignIn trades the confirmed sign-in for a session of the store.
func (a *Account) finishKeySignIn(ctx context.Context, p *keySignIn) error {
	err := p.login(ctx)
	if errors.Is(err, grandslam.StatusError(http.StatusServiceUnavailable)) {
		// Apple does this right after a confirmation at times.
		select {
		case <-ctx.Done():
		case <-time.After(busyDelay):
		}
		err = p.login(ctx)
	}
	if err != nil {
		return stepError("sign-in token", err)
	}
	if p.session.Token == "" {
		p.verified = false // Only another touch can help.
		return stepError("sign-in token", errors.New("Apple accepted the security key but sent no token"))
	}

	manager, err := a.open()
	if err != nil {
		return err
	}
	result, err := startLogin(manager, ctx, p.username, p.session.Token)
	if err != nil {
		return stepError("Apple Music sign-in after the security key", friendly(err))
	}
	if result.Status == amcore.LoginStatusNeedsTwoStep {
		manager.CancelLogin(result.LoginID)
		return stepError("Apple Music sign-in after the security key", errors.New("Apple asked for a code anyway"))
	}
	return nil
}

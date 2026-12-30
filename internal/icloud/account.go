package icloud

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"sync"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/ampapi/library"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
)

const machineName = "Leaks Manager"

var (
	// ErrSignedOut means that nobody is signed in.
	ErrSignedOut = errors.New("sign in to Apple Music in Settings first")
	// ErrExpired means that only signing in again can help.
	ErrExpired = errors.New("your Apple Music sign-in expired: sign out and in again in Settings")
)

// knownErrors has what to show instead of an error of the SDK.
var knownErrors = []struct{ err, shown error }{
	{amcore.ErrNoAccount, ErrSignedOut},
	{amcore.ErrInvalidTwoStepCode, errors.New("that code was not accepted")},
	{amcore.ErrLoginSessionNotFound, errors.New("the sign-in took too long: start again")},
	{amcore.ErrSessionExpired, ErrExpired},
	{amcore.ErrReauthRequired, ErrExpired},
	{amcore.ErrDeviceLimitReached, errors.New("this Apple account has reached its device limit")},
	{amcore.ErrSubscriptionInactive, errors.New("this Apple account has no active Apple Music subscription")},
	{context.DeadlineExceeded, errors.New("the connection timed out")},
	{ErrFormat, ErrFormat},
}

// Account is the Apple account that songs are uploaded to. The SDK keeps its session in dir
// unencrypted, readable only by this user. It never stores the password.
type Account struct {
	dir string

	mu      sync.Mutex
	manager *amcore.Manager
	pending *keySignIn
}

func NewAccount(dir string) *Account { return &Account{dir: dir} }

// open loads the SDK on first use, because loading a saved session contacts Apple.
func (a *Account) open() (*amcore.Manager, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.manager == nil {
		manager, err := amcore.Open(a.dir, amcore.ManagerOptions{DisableDiskKeyCache: true})
		if err != nil {
			return nil, err
		}
		a.manager = manager
	}
	return a.manager, nil
}

// Username returns the Apple ID that is signed in, or "".
func (a *Account) Username() (string, error) {
	if _, err := os.Stat(a.dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil // Nobody ever signed in, so there is nothing to load.
	}
	manager, err := a.open()
	if err != nil {
		return "", err
	}
	return signedIn(manager).Name, nil
}

// signedIn returns the account in use, or an empty one.
func signedIn(manager *amcore.Manager) amcore.AccountInfo {
	for _, account := range manager.Accounts() {
		if account.Ready {
			return account
		}
	}
	return amcore.AccountInfo{}
}

// Key identifies the account that is signed in without naming it, or is "".
func (a *Account) Key() (string, error) {
	if username, err := a.Username(); err != nil || username == "" {
		return "", err
	}
	manager, err := a.open()
	if err != nil {
		return "", err
	}
	info := signedIn(manager)
	if info.ID == "" {
		return "", nil // signed out just now
	}
	sum := sha256.Sum256([]byte("leaks-manager\x00" + cmp.Or(info.DSID, info.ID)))
	return hex.EncodeToString(sum[:16]), nil
}

func (a *Account) SubmitCode(ctx context.Context, loginID, code string) error {
	manager, err := a.open()
	if err != nil {
		return err
	}
	if _, err := manager.SubmitTwoFactor(ctx, loginID, code); err != nil {
		return friendly(err)
	}
	return nil
}

// CancelSignIn stops a sign-in that is waiting for its code or security key, and forgets the
// password.
func (a *Account) CancelSignIn(loginID string) error {
	if a.dropKeySignIn(loginID, context.Canceled) {
		return nil
	}
	manager, err := a.open()
	if err == nil {
		manager.CancelLogin(loginID)
	}
	return err
}

// SignOut deletes the saved session. The SDK keeps the device identity, so that signing in
// again doesn't register another device with Apple.
func (a *Account) SignOut() error {
	a.dropKeySignIn("", context.Canceled)
	manager, err := a.open()
	if err != nil {
		return err
	}
	for _, account := range manager.Accounts() {
		if err := manager.RemoveAccount(account.ID); err != nil {
			return friendly(err)
		}
	}
	return nil
}

// OpenLibrary loads the signed-in user's iCloud Music Library.
func (a *Account) OpenLibrary(ctx context.Context) (*Library, error) {
	remote, err := a.OpenRemote()
	if err != nil {
		return nil, err
	}
	_, cloud, err := a.openCloud()
	if err != nil {
		return nil, err
	}
	library, err := OpenLibrary(ctx, remote.Account(), cloud)
	if err != nil {
		return nil, err
	}
	library.ReadWith(remote)
	return library, nil
}

// OpenRemote returns the signed-in user's iCloud Music Library for reading. It belongs to
// this sign-in and stops working after it.
func (a *Account) OpenRemote() (*Remote, error) {
	key, err := a.Key()
	if err != nil {
		return nil, err
	}
	manager, cloud, err := a.openCloud()
	if err != nil {
		return nil, err
	}
	binding, err := manager.BindPlayback(signedIn(manager).ID)
	if err != nil {
		return nil, friendly(err)
	}
	return &Remote{account: key, tracks: cloud, http: newBlobClient(),
		songs: &accountSongs{binding: binding, library: library.New(manager.AMPClient())}}, nil
}

func (a *Account) openCloud() (*amcore.Manager, watchedCloud, error) {
	username, err := a.Username()
	if err != nil {
		return nil, watchedCloud{}, err
	}
	if username == "" {
		return nil, watchedCloud{}, ErrSignedOut
	}
	manager, err := a.open()
	if err != nil {
		return nil, watchedCloud{}, err
	}
	client, _, err := manager.Account("")
	if err != nil {
		return nil, watchedCloud{}, friendly(err)
	}
	cloud, err := openWatchedCloud(client,
		cloudlibrary.WithLibraryName(machineName), cloudlibrary.WithMachineName(machineName),
		cloudlibrary.WithMaxCourierRounds(courierRounds))
	if err != nil {
		return nil, watchedCloud{}, friendly(err)
	}
	return manager, cloud, nil
}

func (a *Account) Close() error {
	a.dropKeySignIn("", context.Canceled)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.manager == nil {
		return nil
	}
	return a.manager.Close()
}

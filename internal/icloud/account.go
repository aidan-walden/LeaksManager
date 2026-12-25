package icloud

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
)

const machineName = "Leaks Manager"

const expired = "your Apple Music sign-in expired: sign out and in again in Settings"

var knownErrors = []struct {
	err     error
	message string
}{
	{amcore.ErrNoAccount, "sign in to Apple Music in Settings first"},
	{amcore.ErrInvalidTwoStepCode, "that code was not accepted"},
	{amcore.ErrLoginSessionNotFound, "the sign-in took too long: start again"},
	{amcore.ErrSessionExpired, expired},
	{amcore.ErrReauthRequired, expired},
	{amcore.ErrDeviceLimitReached, "this Apple account has reached its device limit"},
	{amcore.ErrSubscriptionInactive, "this Apple account has no active Apple Music subscription"},
	{context.DeadlineExceeded, "the connection timed out"},
}

// Account is the Apple account that songs are uploaded to. The SDK keeps its session in dir
// unencrypted, readable only by this user. It never stores the password.
type Account struct {
	dir string

	mu      sync.Mutex
	manager *amcore.Manager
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
	for _, account := range manager.Accounts() {
		if account.Ready {
			return account.Name, nil
		}
	}
	return "", nil
}

// SignIn returns a login ID if Apple wants a two-factor code, which SubmitCode takes. It
// returns "" if the user is signed in.
func (a *Account) SignIn(ctx context.Context, username, password string) (loginID string, err error) {
	manager, err := a.open()
	if err != nil {
		return "", err
	}
	result, err := manager.StartLogin(ctx, username, password)
	if err != nil {
		return "", friendly(err)
	}
	if result.Status == amcore.LoginStatusNeedsTwoStep {
		return result.LoginID, nil
	}
	return "", nil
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

// CancelSignIn forgets a sign-in that is waiting for its code, and the password with it.
func (a *Account) CancelSignIn(loginID string) error {
	manager, err := a.open()
	if err == nil {
		manager.CancelLogin(loginID)
	}
	return err
}

// SignOut deletes the saved session. The SDK keeps the device identity, so that signing in
// again doesn't register another device with Apple.
func (a *Account) SignOut() error {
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
	username, err := a.Username()
	if err != nil {
		return nil, err
	}
	if username == "" {
		return nil, friendly(amcore.ErrNoAccount)
	}
	manager, err := a.open()
	if err != nil {
		return nil, err
	}
	client, _, err := manager.Account("")
	if err != nil {
		return nil, friendly(err)
	}
	cloud, err := client.CloudLibrary(
		cloudlibrary.WithLibraryName(machineName), cloudlibrary.WithMachineName(machineName))
	if err != nil {
		return nil, friendly(err)
	}
	return OpenLibrary(ctx, cloud)
}

func (a *Account) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.manager == nil {
		return nil
	}
	return a.manager.Close()
}

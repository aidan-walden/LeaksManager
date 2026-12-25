package icloud

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"

	"leaks-manager/internal/grandslam/grandslamtest"
	"leaks-manager/internal/models"
	"leaks-manager/internal/securitykey"
)

const appleID, password = grandslamtest.Username, grandslamtest.Password

// fakeStore records the passwords that the store's sign-in gets.
type fakeStore struct {
	secrets []string
	result  string
	err     error
}

func replace[T any](t *testing.T, target *T, value T) {
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

// newSignIn returns an account whose sign-in talks only to the fakes.
func newSignIn(t *testing.T, server *grandslamtest.Server) (*Account, *fakeStore) {
	t.Helper()
	server.T = t
	store := &fakeStore{result: amcore.LoginStatusLoggedIn}
	a := NewAccount(filepath.Join(t.TempDir(), "account"))
	grandslamtest.SaveDevice(t, filepath.Join(a.dir, "grandslam.json"))
	replace(t, &appleTransport, http.RoundTripper(server))
	replace(t, &busyDelay, time.Millisecond)
	replace(t, &signWithKey, func(_ context.Context, req securitykey.Request) (securitykey.Assertion, error) {
		return server.Sign(req), nil
	})
	replace(t, &startLogin, func(_ *amcore.Manager, _ context.Context, username, secret string) (amcore.LoginResult, error) {
		if username != appleID {
			t.Errorf("username = %q", username)
		}
		store.secrets = append(store.secrets, secret)
		return amcore.LoginResult{Status: store.result, LoginID: "code-login"}, store.err
	})
	t.Cleanup(func() { a.Close() })
	return a, store
}

func startWithKey(t *testing.T, a *Account) string {
	t.Helper()
	signIn, err := a.SignIn(t.Context(), appleID, password)
	if err != nil || signIn.LoginID == nil || !signIn.SecurityKey {
		t.Fatalf("%+v, %v", signIn, err)
	}
	return *signIn.LoginID
}

func TestSignInWithASecurityKey(t *testing.T) {
	server := &grandslamtest.Server{BusyOnce: true}
	a, store := newSignIn(t, server)
	id := startWithKey(t, a)
	if len(store.secrets) != 0 {
		t.Error("the store got the password, which makes Apple send a code")
	}
	result, err := a.UseSecurityKey(t.Context(), id, "")
	if err != nil || !result.Done {
		t.Fatalf("%+v, %v", result, err)
	}
	if len(store.secrets) != 1 || store.secrets[0] != grandslamtest.Token {
		t.Errorf("the store got %q", store.secrets)
	}
	if _, err := a.UseSecurityKey(t.Context(), id, ""); err == nil {
		t.Error("a finished sign-in can be used again")
	}
	checkNoSecrets(t, a.dir)
}

func checkNoSecrets(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), password) || strings.Contains(string(data), grandslamtest.Token) {
			t.Errorf("%s holds a secret", path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

func TestSecurityKeyPINAndRetry(t *testing.T) {
	server := &grandslamtest.Server{}
	a, store := newSignIn(t, server)
	id := startWithKey(t, a)

	var challenges []string
	answers := []error{&securitykey.PINError{}, &securitykey.PINError{Wrong: true, Tries: 7}, securitykey.ErrNoKey, nil}
	signWithKey = func(_ context.Context, req securitykey.Request) (securitykey.Assertion, error) {
		challenges = append(challenges, string(req.ClientData))
		err := answers[len(challenges)-1]
		if err != nil {
			return securitykey.Assertion{}, err
		}
		if req.PIN != "1234" {
			t.Errorf("PIN = %q", req.PIN)
		}
		return server.Sign(req), nil
	}
	for _, want := range []models.AppleKeyResult{{NeedsPIN: true}, {NeedsPIN: true, WrongPIN: true, PINTries: 7}} {
		if got, err := a.UseSecurityKey(t.Context(), id, "0000"); err != nil || got != want {
			t.Errorf("%+v, %v; want %+v", got, err, want)
		}
	}
	if _, err := a.UseSecurityKey(t.Context(), id, "1234"); !errors.Is(err, securitykey.ErrNoKey) {
		t.Errorf("no key: %v", err)
	}

	// The key was fine but the store failed: the next try doesn't need the key again.
	store.err = errors.New("Apple Music: offline")
	if _, err := a.UseSecurityKey(t.Context(), id, "1234"); err == nil || !strings.Contains(err.Error(), "after the security key") {
		t.Errorf("store failure: %v", err)
	}
	store.err = nil
	if got, err := a.UseSecurityKey(t.Context(), id, ""); err != nil || !got.Done {
		t.Errorf("%+v, %v", got, err)
	}
	if len(challenges) != 4 || challenges[0] == challenges[1] {
		t.Errorf("challenges = %q", challenges)
	}
}

func TestSecurityKeyErrorsNameTheirStep(t *testing.T) {
	for want, test := range map[string]struct {
		server grandslamtest.Server
		store  string
	}{
		"security key confirmation: Apple answered with HTTP 412, code -21669":      {server: grandslamtest.Server{SubmitFails: true}},
		"sign-in token: Apple accepted the security key but sent no token":          {server: grandslamtest.Server{NoToken: true}},
		"Apple Music sign-in after the security key: Apple asked for a code anyway": {store: amcore.LoginStatusNeedsTwoStep},
	} {
		a, store := newSignIn(t, &test.server)
		if test.store != "" {
			store.result = test.store
		}
		_, err := a.UseSecurityKey(t.Context(), startWithKey(t, a), "")
		if err == nil || err.Error() != want {
			t.Errorf("err = %v\nwant %s", err, want)
		}
	}
}

func TestSignInWithoutASecurityKey(t *testing.T) {
	for name, test := range map[string]struct {
		server  grandslamtest.Server
		problem string
	}{
		"codes":           {server: grandslamtest.Server{NoKeys: true}},
		"no factor":       {server: grandslamtest.Server{NoFactor: true}},
		"refused":         {grandslamtest.Server{PasswordErr: -22410}, "password check: Apple refused with code -22410"},
		"unknown factors": {grandslamtest.Server{LookupFails: 403}, "security key lookup: Apple answered with HTTP 403"},
	} {
		t.Run(name, func(t *testing.T) {
			a, store := newSignIn(t, &test.server)
			store.result = amcore.LoginStatusNeedsTwoStep
			got, err := a.SignIn(t.Context(), appleID, password)
			if err != nil || got.SecurityKey || got.LoginID == nil || *got.LoginID != "code-login" {
				t.Fatalf("%+v, %v", got, err)
			}
			if len(store.secrets) != 1 || store.secrets[0] != password {
				t.Errorf("the store got %q", store.secrets)
			}
			if test.problem == "" && got.KeyProblem != nil ||
				test.problem != "" && (got.KeyProblem == nil || !strings.HasPrefix(*got.KeyProblem, test.problem)) {
				t.Errorf("problem = %v, want %q", got.KeyProblem, test.problem)
			}
		})
	}
}

func TestWrongPasswordIsSentOnce(t *testing.T) {
	a, store := newSignIn(t, &grandslamtest.Server{})
	_, err := a.SignIn(t.Context(), appleID, "wrong secret")
	if err == nil || strings.Contains(err.Error(), "wrong secret") || len(store.secrets) != 0 {
		t.Errorf("err = %v, store got %q", err, store.secrets)
	}
}

func TestRefusedPasswordStopsTheSignIn(t *testing.T) {
	for _, code := range []int{-22406, -20209, -20210, -20283, -22421} {
		server := &grandslamtest.Server{ProofErr: code}
		a, store := newSignIn(t, server)
		if _, err := a.SignIn(t.Context(), appleID, password); err == nil || server.Proofs != 1 || len(store.secrets) != 0 {
			t.Errorf("%d: %v after %d proofs, store got %d", code, err, server.Proofs, len(store.secrets))
		}
	}
}

func TestMissingTokenAsksForTheKeyAgain(t *testing.T) {
	server := &grandslamtest.Server{NoToken: true}
	a, _ := newSignIn(t, server)
	id := startWithKey(t, a)
	touches := 0
	signWithKey = func(_ context.Context, req securitykey.Request) (securitykey.Assertion, error) {
		touches++
		return server.Sign(req), nil
	}
	if _, err := a.UseSecurityKey(t.Context(), id, ""); err == nil {
		t.Error("no error without a token")
	}
	server.NoToken = false
	if got, err := a.UseSecurityKey(t.Context(), id, ""); err != nil || !got.Done || touches != 2 {
		t.Errorf("%+v, %v after %d touches", got, err, touches)
	}
}

func TestCancelStopsWaitingForTheKey(t *testing.T) {
	a, store := newSignIn(t, &grandslamtest.Server{})
	id := startWithKey(t, a)
	waiting := make(chan struct{})
	signWithKey = func(ctx context.Context, _ securitykey.Request) (securitykey.Assertion, error) {
		close(waiting)
		<-ctx.Done()
		return securitykey.Assertion{}, ctx.Err()
	}
	go func() {
		<-waiting
		if _, err := a.UseSecurityKey(t.Context(), id, ""); err == nil {
			t.Error("the key was asked twice at once")
		}
		if err := a.CancelSignIn(id); err != nil {
			t.Error(err)
		}
	}()
	if got, err := a.UseSecurityKey(t.Context(), id, ""); err != nil || got != (models.AppleKeyResult{}) {
		t.Errorf("%+v, %v", got, err)
	}
	if a.dropKeySignIn(id, context.Canceled) || len(store.secrets) != 0 {
		t.Error("the sign-in goes on")
	}
}

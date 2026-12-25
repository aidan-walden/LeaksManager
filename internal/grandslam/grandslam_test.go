package grandslam

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/account"

	"leaks-manager/internal/grandslam/grandslamtest"
	"leaks-manager/internal/securitykey"
)

const username, password = grandslamtest.Username, grandslamtest.Password

func newClient(t *testing.T, server *grandslamtest.Server) *Client {
	t.Helper()
	server.T = t
	path := filepath.Join(t.TempDir(), "device.json")
	grandslamtest.SaveDevice(t, path)
	replace(t, &provision, func(context.Context, *http.Client, provisionOptions) (*account.DeviceProfile, error) {
		return nil, errors.New("must not register a device")
	})
	return New(path, server)
}

func replace[T any](t *testing.T, target *T, value T) {
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

// The values are from the tests of amcore-hiro-go, which got them from another implementation.
func TestSRPVectors(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	server := new(big.Int).Exp(big.NewInt(2), big.NewInt(12345), srpN).Bytes()
	for protocol, want := range map[string][3]string{
		"s2k": {
			"0b2d67b581244dc23a708f7d27f89b070770fc895b9f2c89cbb22f351b9cf18c",
			"8c6697bd59af9f06f9dd1a98492ac0417e1f24d4c6991d672c3dbd4f0211370c",
			"3129f98b10d42c3149e3d2adb7cd549f1a9efb9398bb1d83797fb69e8dc7d5c8",
		},
		"s2k_fo": {
			"301c1862029b24a1b8dc74165683828b40351b7c9ce4014fcafa461e27e53946",
			"8d4cd4d034ed2f24d8132057ba8aab443277775a34d1f680bc15f5c307541b90",
			"31aa948c0d51a97024bcbe70c0fc4f486997aed9a589232c44a80b6e1092ec7a",
		},
	} {
		proof, err := srpClientFrom(secret).prove(server, []byte("0123456789abcdef"), 1000, "alice@example.com", "secret-pass", protocol)
		if err != nil {
			t.Fatal(err)
		}
		got := [3]string{hex.EncodeToString(proof.client), hex.EncodeToString(proof.server), hex.EncodeToString(proof.key)}
		if got != want {
			t.Errorf("%s: %v", protocol, got)
		}
	}
}

func TestSignInWithASecurityKey(t *testing.T) {
	for name, server := range map[string]*grandslamtest.Server{
		"JSON":         {},
		"web page":     {HTML: true},
		"s2k_fo":       {Protocol: "s2k_fo"},
		"Xcode only":   {XcodeOnly: true},
		"browser only": {BrowserOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			client := newClient(t, server)
			session, err := client.Login(t.Context(), username, password)
			if err != nil || session.Token != "" {
				t.Fatalf("token %q, %v", session.Token, err)
			}
			challenge, err := client.SecurityKeyChallenge(t.Context(), session)
			if err != nil {
				t.Fatal(err)
			}
			if len(challenge.Credentials) != 2 || string(challenge.Credentials[1]) != "key-2" {
				t.Errorf("credentials = %q", challenge.Credentials)
			}
			assertion := server.Sign(securitykey.Request{RelyingParty: RelyingParty, ClientData: challenge.ClientData()})
			if err := client.SubmitAssertion(t.Context(), session, challenge, assertion); err != nil {
				t.Fatal(err)
			}
			session, err = client.Login(t.Context(), username, password)
			if err != nil || session.Token != grandslamtest.Token {
				t.Errorf("token %q, %v", session.Token, err)
			}
		})
	}
}

func TestBadAssertionIsRefused(t *testing.T) {
	server := &grandslamtest.Server{}
	client := newClient(t, server)
	session, err := client.Login(t.Context(), username, password)
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := client.SecurityKeyChallenge(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	other := server.Sign(securitykey.Request{RelyingParty: "example.com", ClientData: challenge.ClientData()})
	if err := client.SubmitAssertion(t.Context(), session, challenge, other); !errors.Is(err, StatusError(401)) || server.Verified {
		t.Errorf("another website's answer: %v", err)
	}
	server.SubmitFails = true
	err = client.SubmitAssertion(t.Context(), session, challenge, other)
	if err == nil || err.Error() != "Apple answered with HTTP 412, code -21669" {
		t.Errorf("err = %v", err)
	}
}

func TestWrongPasswordIsTriedOnce(t *testing.T) {
	server := &grandslamtest.Server{}
	client := newClient(t, server)
	if _, err := client.Login(t.Context(), username, "wrong"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("err = %v", err)
	}
}

func TestSecondFactorLookup(t *testing.T) {
	for _, test := range []struct {
		server grandslamtest.Server
		want   error
	}{
		{grandslamtest.Server{NoKeys: true}, ErrNoSecurityKey},
		{grandslamtest.Server{LookupFails: 401}, StatusError(401)},
		{grandslamtest.Server{KeyPageFails: 412}, StatusError(412)},
	} {
		client := newClient(t, &test.server)
		session, err := client.Login(t.Context(), username, password)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.SecurityKeyChallenge(t.Context(), session); !errors.Is(err, test.want) {
			t.Errorf("err = %v, want %v", err, test.want)
		}
		if want := 2 * len(pages); test.want != ErrNoSecurityKey && test.server.Pages != want {
			t.Errorf("%d requests, want %d", test.server.Pages, want)
		}
	}
}

func TestParseChallenge(t *testing.T) {
	for page, want := range map[string]string{
		`{}`:                      "",
		`{"fsaChallenge":{}}`:     "",
		`{"fsaChallenge":"what"}`: "unreadable",
		`{"fsaChallenge":{"challenge":"YQ","rpId":"example.com","keyHandles":["YQ"]}}`:                                        "not for apple.com",
		`{"fsaChallenge":{"challenge":"YQ","rpId":"apple.com"}}`:                                                              "unreadable",
		`{"fsaChallenge":{"challenge":"-_8=","rpId":"apple.com","allowedCredentials":"YQ==,+/8"}}`:                            "ok",
		`{"fsaChallenge":null,"direct":{"fsaChallenge":{"challenge":"-_8=","rpId":"apple.com","keyHandles":["YQ==","+/8"]}}}`: "ok",
	} {
		challenge, err := parseChallenge([]byte(page))
		switch {
		case want == "":
			if challenge != nil || err != nil {
				t.Errorf("%s: %v, %v", page, challenge, err)
			}
		case want == "ok":
			if err != nil || string(challenge.Bytes) != "\xfb\xff" || len(challenge.Credentials) != 2 {
				t.Errorf("%s: %v, %v", page, challenge, err)
			}
		case err == nil || !strings.Contains(err.Error(), want):
			t.Errorf("%s: %v", page, err)
		}
	}
}

func TestDeviceIsReplacedOnlyWhenRefused(t *testing.T) {
	server := &grandslamtest.Server{RefuseOnce: -45061}
	client := newClient(t, server)
	registered := 0
	provision = func(_ context.Context, _ *http.Client, opts provisionOptions) (*account.DeviceProfile, error) {
		registered++
		if opts.StartHeaders["X-MMe-Client-Info"] != windowsInfo {
			t.Errorf("headers = %v", opts.StartHeaders)
		}
		device := grandslamtest.SaveDevice(t, filepath.Join(t.TempDir(), "new.json"))
		device.DeviceID = "NEW"
		return device, nil
	}
	if _, err := client.Login(t.Context(), username, password); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(t.Context(), username, password); err != nil {
		t.Fatal(err)
	}
	if saved := loadDevice(client.devicePath); registered != 1 || saved == nil || saved.DeviceID != "NEW" {
		t.Errorf("registered %d times, saved %v", registered, saved)
	}
	if info, err := os.Stat(client.devicePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}

	server.PasswordErr = -22410
	_, err := client.Login(t.Context(), username, password)
	if refused, ok := errors.AsType[*RefusedError](err); !ok || refused.Code != -22410 || registered != 2 {
		t.Errorf("err = %v after %d devices", err, registered)
	}
}

func TestRefusedPasswordIsNeverSentTwice(t *testing.T) {
	for _, code := range []int{-20209, -22421} {
		server := &grandslamtest.Server{ProofErr: code}
		client := newClient(t, server) // fails if it registers a device
		_, err := client.Login(t.Context(), username, password)
		if err == nil || server.Proofs != 1 {
			t.Errorf("%d: %v after %d proofs", code, err, server.Proofs)
		}
		locked := code == -20209
		if errors.Is(err, ErrLocked) != locked || (loadDevice(client.devicePath) != nil) != locked {
			t.Errorf("%d: %v, or the wrong device is kept", code, err)
		}
	}
}

func TestEveryRequestGetsItsOwnConnection(t *testing.T) {
	var opened atomic.Int32
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	client := New("", nil)
	for range 4 {
		if _, _, err := client.do(t.Context(), http.MethodPost, server.URL, nil, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if opened.Load() != 4 {
		t.Errorf("4 requests used %d connections", opened.Load())
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// The linked function reads our struct as its own type, so every field must be in place.
func TestProvisionOptionsMatchTheSDK(t *testing.T) {
	var got *http.Request
	client := &http.Client{Transport: roundTripper(func(req *http.Request) (*http.Response, error) {
		got = req
		return &http.Response{StatusCode: http.StatusTeapot, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	_, err := provisionDevice(t.Context(), client, provisionOptions{
		DeviceID: "device", LocalUserHash: "user", Hardware: make([]byte, 20), MachineGUID: "guid", Storefront: "store",
		Now:      time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC),
		StartURL: "https://start.example/x", FinishURL: "https://finish.example/x",
		StartHeaders: map[string]string{"User-Agent": "agent", "X-MMe-Client-Info": "info"},
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 418") || got.URL.String() != "https://start.example/x" {
		t.Fatalf("%v, %v", got, err)
	}
	for name, want := range map[string]string{
		"User-Agent": "agent", "X-MMe-Client-Info": "info", "X-Mme-Device-Id": "DEVICE", "X-Apple-I-MD-LU": "USER",
		"X-Apple-I-Client-Time": "2001-02-03T04:05:06Z",
	} {
		if got.Header.Get(name) != want {
			t.Errorf("%s = %q", name, got.Header.Get(name))
		}
	}
	// A size other than 20 is refused, which shows that Hardware arrives.
	_, err = provisionDevice(t.Context(), client, provisionOptions{Hardware: make([]byte, 3)})
	if err == nil || !strings.Contains(err.Error(), "got 3") {
		t.Errorf("err = %v", err)
	}
}

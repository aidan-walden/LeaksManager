//go:build !windows

package securitykey

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io/fs"
	"iter"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/fxamacker/cbor/v2"
	"github.com/telesma-app/ctap/backend"
	"github.com/telesma-app/ctap/cose"
	"github.com/telesma-app/ctap/credential"
	"github.com/telesma-app/ctap/crypto"
	"github.com/telesma-app/ctap/protocol"
	"github.com/telesma-app/ctap/transport"
)

// virtualKey is a security key in software. It follows CTAP 2.1, and like the strictest
// YubiKeys it takes only one credential at a time.
type virtualKey struct {
	t           *testing.T
	credentials map[string]*ecdsa.PrivateKey
	pin         string
	alwaysPIN   bool // It signs nothing without the PIN.
	noTouch     transport.StatusCode
	waitForever bool

	agreement *crypto.PinUvAuthProtocol
	token     []byte
	tries     uint
	touches   int
	closed    bool
}

func newKey(t *testing.T, ids ...string) *virtualKey {
	agreement, err := crypto.NewPinUvAuthProtocol(protocol.PinUvAuthProtocolTwo)
	if err != nil {
		t.Fatal(err)
	}
	k := &virtualKey{t: t, credentials: map[string]*ecdsa.PrivateKey{}, agreement: agreement, tries: 8}
	for _, id := range ids {
		if k.credentials[id], err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func (k *virtualKey) Close() error { k.closed = true; return nil }

func (k *virtualKey) CBOR(ctx context.Context, data []byte) (transport.CBORResponse, error) {
	command := protocol.Command(data[0])
	var answer any
	status := transport.CTAP2_OK
	switch command {
	case protocol.AuthenticatorGetInfo:
		answer = protocol.AuthenticatorGetInfoResponse{
			Versions: protocol.Versions{"FIDO_2_0", "FIDO_2_1"},
			Options: map[protocol.Option]bool{
				protocol.OptionClientPIN: k.pin != "", protocol.OptionPinUvAuthToken: true, protocol.OptionUserPresence: true,
				protocol.OptionAlwaysUv: k.alwaysPIN,
			},
			PinUvAuthProtocols:       []protocol.PinUvAuthProtocol{protocol.PinUvAuthProtocolTwo},
			MaxCredentialCountInList: 1,
		}
	case protocol.AuthenticatorClientPIN:
		var req protocol.AuthenticatorClientPINRequest
		k.decode(data[1:], &req)
		answer, status = k.clientPIN(req)
	case protocol.AuthenticatorGetAssertion:
		var req protocol.AuthenticatorGetAssertionRequest
		k.decode(data[1:], &req)
		if up, set := req.Options[protocol.OptionUserPresence]; k.waitForever && (up || !set) {
			<-ctx.Done()
			return transport.CBORResponse{}, ctx.Err()
		}
		answer, status = k.getAssertion(req)
	default:
		k.t.Errorf("unexpected command %v", command)
		status = transport.CTAP1_ERR_INVALID_COMMAND
	}
	if status != transport.CTAP2_OK {
		return transport.CBORResponse{}, &transport.CTAPError{Command: command, StatusCode: status}
	}
	body, err := cbor.Marshal(answer)
	return transport.CBORResponse{StatusCode: status, Data: body}, err
}

func (k *virtualKey) decode(data []byte, into any) {
	if err := cbor.Unmarshal(data, into); err != nil {
		k.t.Error(err)
	}
}

func (k *virtualKey) clientPIN(req protocol.AuthenticatorClientPINRequest) (any, transport.StatusCode) {
	switch req.SubCommand {
	case protocol.ClientPINSubCommandGetKeyAgreement:
		public, _, err := k.agreement.Encapsulate(k.publicKeyOfSomeone())
		if err != nil {
			k.t.Error(err)
		}
		return protocol.AuthenticatorClientPINResponse{KeyAgreement: public}, transport.CTAP2_OK
	case protocol.ClientPINSubCommandGetPINRetries:
		return protocol.AuthenticatorClientPINResponse{PinRetries: &k.tries}, transport.CTAP2_OK
	case protocol.ClientPINSubCommandGetPinUvAuthTokenUsingPinWithPermissions:
		if req.Permissions != protocol.PermissionGetAssertion || req.RPID != "apple.com" {
			k.t.Errorf("token for %v on %q", req.Permissions, req.RPID)
		}
		secret, err := k.agreement.ECDH(req.KeyAgreement)
		if err != nil {
			k.t.Error(err)
		}
		if k.tries == 0 {
			return nil, transport.CTAP2_ERR_PIN_BLOCKED
		}
		got, _ := k.agreement.Decrypt(secret, req.PinHashEnc)
		if want := sha256.Sum256([]byte(k.pin)); !bytes.Equal(got, want[:16]) {
			k.tries--
			return nil, transport.CTAP2_ERR_PIN_INVALID
		}
		k.token = bytes.Repeat([]byte{7}, 32)
		encrypted, err := k.agreement.Encrypt(secret, k.token)
		if err != nil {
			k.t.Error(err)
		}
		return protocol.AuthenticatorClientPINResponse{PinUvAuthToken: encrypted}, transport.CTAP2_OK
	}
	k.t.Errorf("unexpected PIN command %v", req.SubCommand)
	return nil, transport.CTAP1_ERR_INVALID_COMMAND
}

// publicKeyOfSomeone is only there because Encapsulate also returns the key's own public key.
func (k *virtualKey) publicKeyOfSomeone() cose.Key {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		k.t.Fatal(err)
	}
	public, err := key.PublicKey.ECDH()
	if err != nil {
		k.t.Fatal(err)
	}
	encoded, err := cose.KeyFromP256PublicKey(public)
	if err != nil {
		k.t.Fatal(err)
	}
	return encoded
}

func (k *virtualKey) getAssertion(req protocol.AuthenticatorGetAssertionRequest) (any, transport.StatusCode) {
	if len(req.AllowList) != 1 {
		k.t.Errorf("%d credentials at once", len(req.AllowList))
		return nil, transport.CTAP2_ERR_LIMIT_EXCEEDED
	}
	verified := false
	if req.PinUvAuthParam != nil {
		if !bytes.Equal(req.PinUvAuthParam, crypto.Authenticate(protocol.PinUvAuthProtocolTwo, k.token, req.ClientDataHash)) {
			return nil, transport.CTAP2_ERR_PIN_AUTH_INVALID
		}
		verified = true
	}
	id := req.AllowList[0].ID
	private := k.credentials[string(id)]
	if private == nil {
		return nil, transport.CTAP2_ERR_NO_CREDENTIALS
	}
	var flags protocol.AuthDataFlag
	if up, set := req.Options[protocol.OptionUserPresence]; up || !set {
		if k.alwaysPIN && !verified {
			return nil, transport.CTAP2_ERR_PUAT_REQUIRED
		}
		if k.noTouch != 0 {
			return nil, k.noTouch
		}
		k.touches++
		flags |= protocol.AuthDataFlagUserPresent
	}
	if verified {
		flags |= protocol.AuthDataFlagUserVerified
	}
	site := sha256.Sum256([]byte(req.RPID))
	authData := append(site[:], byte(flags), 0, 0, 0, 9)
	digest := sha256.Sum256(slices.Concat(authData, req.ClientDataHash))
	signature, err := ecdsa.SignASN1(rand.Reader, private, digest[:])
	if err != nil {
		k.t.Error(err)
	}
	return protocol.AuthenticatorGetAssertionResponse{
		Credential:  req.AllowList[0],
		AuthDataRaw: authData,
		Signature:   signature,
		User:        &credential.PublicKeyCredentialUserEntity{ID: []byte("user")},
	}, transport.CTAP2_OK
}

func plugged(keys ...*virtualKey) backend.Enumerator {
	return func(context.Context) iter.Seq2[transport.Device, error] {
		return func(yield func(transport.Device, error) bool) {
			for _, key := range keys {
				if !yield(key, nil) {
					return
				}
			}
		}
	}
}

func request(pin string) Request {
	return Request{
		RelyingParty: "apple.com",
		ClientData:   []byte(`{"type":"webauthn.get"}`),
		Credentials:  [][]byte{[]byte("other"), []byte("mine")},
		PIN:          pin,
	}
}

// checkAssertion verifies the answer in the way that the website does.
func checkAssertion(t *testing.T, key *virtualKey, req Request, got Assertion, flags protocol.AuthDataFlag) {
	t.Helper()
	if string(got.CredentialID) != "mine" || string(got.UserHandle) != "user" {
		t.Errorf("credential %q of %q", got.CredentialID, got.UserHandle)
	}
	site := sha256.Sum256([]byte("apple.com"))
	if !bytes.HasPrefix(got.AuthenticatorData, site[:]) || got.AuthenticatorData[32] != byte(flags) {
		t.Errorf("authenticator data = %x", got.AuthenticatorData)
	}
	clientHash := sha256.Sum256(req.ClientData)
	digest := sha256.Sum256(slices.Concat(got.AuthenticatorData, clientHash[:]))
	if !ecdsa.VerifyASN1(&key.credentials["mine"].PublicKey, digest[:], got.Signature) {
		t.Error("the signature is wrong")
	}
	if key.touches != 1 || !key.closed {
		t.Errorf("touches = %d, closed = %v", key.touches, key.closed)
	}
}

func TestSignWithATouch(t *testing.T) {
	key, stranger := newKey(t, "mine"), newKey(t)
	got, err := sign(t.Context(), request(""), plugged(stranger, key))
	if err != nil {
		t.Fatal(err)
	}
	checkAssertion(t, key, request(""), got, protocol.AuthDataFlagUserPresent)
	if !stranger.closed {
		t.Error("the other key was left open")
	}
}

func TestSignDoesNotNeedThePIN(t *testing.T) {
	key := newKey(t, "mine")
	key.pin = "1234"
	got, err := sign(t.Context(), request(""), plugged(key))
	if err != nil {
		t.Fatal(err)
	}
	checkAssertion(t, key, request(""), got, protocol.AuthDataFlagUserPresent)
}

func TestSignWithAPIN(t *testing.T) {
	key := newKey(t, "mine")
	key.pin, key.alwaysPIN = "1234", true

	_, err := sign(t.Context(), request(""), plugged(key))
	if needed, ok := errors.AsType[*PINError](err); !ok || needed.Wrong {
		t.Fatalf("without a PIN: %v", err)
	}
	_, err = sign(t.Context(), request("9999"), plugged(key))
	if needed, ok := errors.AsType[*PINError](err); !ok || !needed.Wrong || needed.Tries != 7 {
		t.Fatalf("wrong PIN: %v", err)
	}
	if key.touches != 0 {
		t.Error("asked for a touch before the PIN")
	}
	got, err := sign(t.Context(), request("1234"), plugged(key))
	if err != nil {
		t.Fatal(err)
	}
	checkAssertion(t, key, request("1234"), got, protocol.AuthDataFlagUserPresent|protocol.AuthDataFlagUserVerified)
}

func TestSignFailures(t *testing.T) {
	stranger, strangerWithPIN, dead := newKey(t, "x"), newKey(t, "x"), newKey(t, "mine")
	strangerWithPIN.pin, dead.pin, dead.tries = "1234", "1234", 0
	dead.alwaysPIN = true
	untouched, declined := newKey(t, "mine"), newKey(t, "mine")
	untouched.noTouch = transport.CTAP2_ERR_USER_ACTION_TIMEOUT
	declined.noTouch = transport.CTAP2_ERR_OPERATION_DENIED

	for name, test := range map[string]struct {
		keys []*virtualKey
		want error
	}{
		"wrong key":          {[]*virtualKey{stranger}, ErrWrongKey},
		"wrong key with PIN": {[]*virtualKey{strangerWithPIN}, ErrWrongKey},
		"two wrong keys":     {[]*virtualKey{stranger, strangerWithPIN}, ErrWrongKey},
		"locked":             {[]*virtualKey{dead}, ErrPINDead},
		"no touch":           {[]*virtualKey{untouched}, ErrTimeout},
		"declined":           {[]*virtualKey{declined}, ErrDenied},
	} {
		if _, err := sign(t.Context(), request("1234"), plugged(test.keys...)); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSignWaitsForTheKey(t *testing.T) {
	refused := func(context.Context) iter.Seq2[transport.Device, error] {
		return func(yield func(transport.Device, error) bool) {
			yield(nil, &fs.PathError{Op: "open", Path: "/dev/hidraw0", Err: fs.ErrPermission})
		}
	}
	synctest.Test(t, func(t *testing.T) {
		if _, err := sign(t.Context(), request(""), plugged()); !errors.Is(err, ErrNoKey) {
			t.Errorf("no key: %v", err)
		}
		if _, err := sign(t.Context(), request(""), refused); !errors.Is(err, ErrPermission) {
			t.Errorf("no permission: %v", err)
		}

		// udev grants access a moment after the key appears.
		key, calls := newKey(t, "mine"), 0
		late := func(ctx context.Context) iter.Seq2[transport.Device, error] {
			if calls++; calls < 4 {
				return plugged()(ctx)
			} else if calls < 8 {
				return refused(ctx)
			}
			return plugged(key)(ctx)
		}
		if _, err := sign(t.Context(), request(""), late); err != nil {
			t.Errorf("inserted late: %v", err)
		}

		key.waitForever = true
		if _, err := sign(t.Context(), request(""), plugged(key)); !errors.Is(err, ErrTimeout) {
			t.Errorf("never touched: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		go func() { synctest.Wait(); cancel() }()
		if _, err := sign(ctx, request(""), plugged(key)); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled: %v", err)
		}
	})
}

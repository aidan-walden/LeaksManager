// Package grandslamtest imitates Apple's side of GrandSlam for tests.
package grandslamtest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/SyngUp/amcore-hiro-go/account"
	"howett.net/plist"

	"leaks-manager/internal/securitykey"
)

const (
	Username = "me@example.com"
	Password = "correct horse"
	Token    = "the-token-for-the-store"

	identityToken = "id-1:secret-session"
	salt          = "0123456789abcdef"
	iterations    = 50
)

// Server is an account at Apple. It is an http.RoundTripper, so nothing leaves the test.
type Server struct {
	T *testing.T

	Protocol     string // "s2k" if empty
	NoKeys       bool   // The account uses codes.
	NoFactor     bool   // The password is enough.
	HTML         bool   // The challenge comes in a web page instead of as JSON.
	LookupFails  int    // the status of the second-factor pages
	PasswordErr  int    // the error code for the password check
	ProofErr     int    // like PasswordErr, but only when the proof of the password arrives
	RefuseOnce   int    // like PasswordErr, but only for the first request
	SubmitFails  bool
	KeyPageFails int  // the status of only the page that has the challenge
	NoToken      bool // Apple accepts the key but sends no token.
	Busy         int  // how many password checks get HTTP 503 once the key was accepted
	XcodeOnly    bool // Only one of the header styles works.
	BrowserOnly  bool

	Verified bool
	Logins   int // completed password checks
	Proofs   int // how often the proof of a password arrived
	Pages    int // requests for the second factor

	key       *ecdsa.PrivateKey
	challenge []byte
	b, v, a   *big.Int
}

// SaveDevice writes a made-up device, because only Apple can register a real one.
func SaveDevice(t *testing.T, path string) *account.DeviceProfile {
	t.Helper()
	device := &account.DeviceProfile{
		GUID: "guid", DeviceID: "DEVICE", LocalUserHash: "USER", RoutingInfo: "17106176", PlatformName: "windows",
		State: account.StateBody{
			Profile:       ^uint64(1),
			ProfileData:   bytes.Repeat([]byte{1}, 60),
			Secondary:     bytes.Repeat([]byte{2}, 208),
			EncryptedSeed: bytes.Repeat([]byte{3}, 32),
			ExtraData:     make([]byte, 8),
		},
	}
	if err := account.SaveProfile(path, device); err != nil {
		t.Fatal(err)
	}
	return device
}

// Sign is the registered security key.
func (s *Server) Sign(req securitykey.Request) securitykey.Assertion {
	site := sha256.Sum256([]byte(req.RelyingParty))
	authData := append(site[:], 1, 0, 0, 0, 1)
	clientHash := sha256.Sum256(req.ClientData)
	digest := sha256.Sum256(slices.Concat(authData, clientHash[:]))
	signature, err := ecdsa.SignASN1(rand.Reader, s.privateKey(), digest[:])
	if err != nil {
		s.T.Error(err)
	}
	return securitykey.Assertion{
		AuthenticatorData: authData, Signature: signature, CredentialID: []byte("key-2"), UserHandle: []byte("user"),
	}
}

func (s *Server) privateKey() *ecdsa.PrivateKey {
	if s.key == nil {
		s.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	return s.key
}

func (s *Server) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	if req.URL.Scheme != "https" || req.URL.Host != "gsa.apple.com" {
		s.T.Errorf("request to %s", req.URL)
	}
	if req.URL.Path == "/grandslam/GsService2/lookup" { // starts to register a device
		return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
	}
	for _, name := range []string{"X-Apple-I-MD", "X-Apple-I-MD-M", "X-Apple-I-MD-LU", "X-Mme-Device-Id", "X-MMe-Client-Info"} {
		if req.Header.Get(name) == "" {
			s.T.Errorf("%s has no %s", req.URL.Path, name)
		}
	}
	status, answer := http.StatusNotFound, []byte(nil)
	switch req.Method + " " + req.URL.Path {
	case "POST /grandslam/GsService2":
		status, answer = s.checkPassword(body)
	case "GET /auth", "GET /auth/verify/security/key":
		if status = s.checkPage(req); s.KeyPageFails != 0 && status == http.StatusOK {
			answer = []byte("<html></html>")
			if req.URL.Path != "/auth" {
				status = s.KeyPageFails
			}
		} else if status == http.StatusOK {
			answer = s.page(req.URL.Path != "/auth")
		}
	case "POST /auth/verify/security/key":
		if status = s.checkPage(req); status == http.StatusOK {
			status, answer = s.checkKey(body)
		}
	default:
		s.T.Errorf("unexpected %s %s", req.Method, req.URL.Path)
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(answer)), Request: req}, nil
}

func (s *Server) checkPassword(body []byte) (int, []byte) {
	var req struct {
		Request struct {
			Operation string         `plist:"o"`
			Username  string         `plist:"u"`
			PublicKey []byte         `plist:"A2k"`
			Protocols []string       `plist:"ps"`
			Proof     []byte         `plist:"M1"`
			Challenge string         `plist:"c"`
			Client    map[string]any `plist:"cpd"`
		}
	}
	if _, err := plist.Unmarshal(body, &req); err != nil {
		s.T.Error(err)
	}
	r := req.Request
	if r.Client["X-Apple-I-MD"] == nil {
		s.T.Error("cpd has no one-time password")
	}
	if code := s.RefuseOnce; code != 0 {
		s.RefuseOnce = 0
		return refuse(code)
	}
	if s.PasswordErr != 0 {
		return refuse(s.PasswordErr)
	}
	if s.Verified && s.Busy > 0 {
		s.Busy--
		return http.StatusServiceUnavailable, nil
	}

	protocol := s.Protocol
	if protocol == "" {
		protocol = "s2k"
	}
	if r.Operation == "init" {
		s.start(r.PublicKey, protocol)
		return reply(map[string]any{
			"i": iterations, "s": []byte(salt), "B": s.publicKey().Bytes(), "sp": protocol, "c": "cookie",
		})
	}
	if r.Operation != "complete" || r.Challenge != "cookie" {
		s.T.Errorf("operation %q with %q", r.Operation, r.Challenge)
	}
	s.Proofs++
	if s.ProofErr != 0 {
		return refuse(s.ProofErr)
	}
	client, server, key := s.proofs(r.Username)
	if r.Username != Username || !bytes.Equal(client, r.Proof) {
		return refuse(-22406)
	}
	s.Logins++
	session := map[string]any{"adsid": "id-1", "GsIdmsToken": "secret-session", "t": map[string]any{}}
	if (s.NoFactor || s.Verified) && !s.NoToken {
		session["t"] = map[string]any{"com.apple.gs.idms.pet": map[string]any{"token": Token}}
	}
	return reply(map[string]any{"M2": server, "spd": encrypt(key, session)})
}

func (s *Server) checkPage(req *http.Request) int {
	s.Pages++
	if req.Header.Get("X-Apple-Identity-Token") != base64.StdEncoding.EncodeToString([]byte(identityToken)) {
		s.T.Error("wrong identity token")
	}
	xcode := req.Header.Get("User-Agent") == "Xcode"
	if xcode && s.BrowserOnly || !xcode && s.XcodeOnly {
		return http.StatusForbidden
	}
	if s.LookupFails != 0 {
		return s.LookupFails
	}
	return http.StatusOK
}

func (s *Server) page(keys bool) []byte {
	if s.NoKeys {
		return []byte(`{"trustedPhoneNumbers":[],"fsaChallenge":null}`)
	}
	if !keys {
		return []byte(`{"keyNames":["blue","green"]}`)
	}
	s.challenge = make([]byte, 32)
	_, _ = rand.Read(s.challenge)
	fsa, _ := json.Marshal(map[string]any{
		"challenge":          base64.StdEncoding.EncodeToString(s.challenge),
		"keyHandles":         []string{"a2V5LTE=", "a2V5LTI="}, // key-1 and key-2
		"allowedCredentials": "a2V5LTE=,a2V5LTI=",
		"rpId":               "apple.com",
	})
	if s.HTML {
		return fmt.Appendf(nil, `<html><script type="application/json" class="boot_args">{"direct":{"fsaChallenge": %s}}</script></html>`, fsa)
	}
	return fmt.Appendf(nil, `{"keyNames":["blue","green"],"fsaChallenge":%s}`, fsa)
}

// checkKey verifies the assertion like a website, and that the answer has Apple's format.
func (s *Server) checkKey(body []byte) (int, []byte) {
	if s.SubmitFails {
		return http.StatusPreconditionFailed, []byte(`{"serviceErrors":[{"code":"-21669","message":"no"}]}`)
	}
	var answer map[string]string
	if err := json.Unmarshal(body, &answer); err != nil {
		s.T.Error(err)
	}
	decoded := map[string][]byte{}
	for _, name := range []string{"clientData", "authenticatorData", "signatureData", "credentialID", "userHandle"} {
		data, err := base64.StdEncoding.DecodeString(answer[name])
		if err != nil || len(data) == 0 {
			s.T.Errorf("%s: %q, %v", name, answer[name], err)
		}
		decoded[name] = data
	}
	want := fmt.Sprintf(`{"type":"webauthn.get","challenge":%q,"origin":"https://idmsa.apple.com","crossOrigin":true,"topOrigin":"https://account.apple.com"}`,
		base64.RawURLEncoding.EncodeToString(s.challenge))
	if got := string(decoded["clientData"]); got != want {
		s.T.Errorf("client data = %s\nwant %s", got, want)
	}
	if answer["challenge"] != base64.StdEncoding.EncodeToString(s.challenge) || answer["rpId"] != "apple.com" ||
		string(decoded["credentialID"]) != "key-2" {
		s.T.Errorf("answer = %v", answer)
	}
	site, clientHash := sha256.Sum256([]byte("apple.com")), sha256.Sum256(decoded["clientData"])
	digest := sha256.Sum256(slices.Concat(decoded["authenticatorData"], clientHash[:]))
	if !bytes.HasPrefix(decoded["authenticatorData"], site[:]) ||
		!ecdsa.VerifyASN1(&s.privateKey().PublicKey, digest[:], decoded["signatureData"]) {
		return http.StatusUnauthorized, nil
	}
	s.challenge = nil
	s.Verified = true
	return http.StatusOK, nil
}

func refuse(code int) (int, []byte) {
	return reply(map[string]any{"Status": map[string]any{"ec": code, "em": "Try again."}})
}

func reply(response map[string]any) (int, []byte) {
	if response["Status"] == nil {
		response["Status"] = map[string]any{"ec": 0}
	}
	body, err := plist.Marshal(map[string]any{"Response": response}, plist.XMLFormat)
	if err != nil {
		panic(err)
	}
	return http.StatusOK, body
}

// The server's half of SRP-6a, written from RFC 5054.
var n, _ = new(big.Int).SetString("AC6BDB41324A9A9BF166DE5E1389582FAF72B6651987EE07FC3192943DB56050"+
	"A37329CBB4A099ED8193E0757767A13DD52312AB4B03310DCD7F48A9DA04FD50E8083969EDB767B0CF6095179A163AB3"+
	"661A05FBD5FAAAE82918A9962F0B93B855F97993EC975EEAA80D740ADBF4FF747359D041D5C33EA71D281E446B14773B"+
	"CA97B43A23FB801676BD207A436C6481F1D2B9078717461A5B9D32E688F87748544523B524B0D57D5EA77A2775D2ECFA"+
	"032CFBDBF52FB3786160279004E57AE6AF874E7303CE53299CCC041C7BC308D82A5698F3A8D0C38271AE35F8E9DBFBB6"+
	"94B5C803D89F7AE435DE236D525F54759B65E372FCD68EF20FA7111F9E4AFF73", 16)

func sum(parts ...[]byte) []byte {
	digest := sha256.Sum256(slices.Concat(parts...))
	return digest[:]
}

func generator() []byte { return append(make([]byte, 255), 2) }

func (s *Server) start(clientKey []byte, protocol string) {
	password := sum([]byte(Password))
	if protocol == "s2k_fo" {
		password = []byte(hex.EncodeToString(password))
	}
	derived, err := pbkdf2.Key(sha256.New, string(password), []byte(salt), iterations, 32)
	if err != nil {
		s.T.Error(err)
	}
	x := new(big.Int).SetBytes(sum([]byte(salt), sum([]byte(":"), derived)))
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	s.a = new(big.Int).SetBytes(clientKey)
	s.b = new(big.Int).SetBytes(secret)
	s.v = new(big.Int).Exp(big.NewInt(2), x, n)
}

func (s *Server) publicKey() *big.Int { // k*v + g^b
	k := new(big.Int).SetBytes(sum(n.Bytes(), generator()))
	public := new(big.Int).Exp(big.NewInt(2), s.b, n)
	return public.Add(public, k.Mul(k, s.v)).Mod(public, n)
}

func (s *Server) proofs(username string) (client, server, key []byte) {
	A, B := s.a.Bytes(), s.publicKey().Bytes()
	u := new(big.Int).SetBytes(sum(A, B))
	secret := new(big.Int).Exp(s.v, u, n) // (A * v^u) ^ b
	secret.Mul(secret, s.a).Exp(secret, s.b, n)
	key = sum(secret.Bytes())
	group := sum(n.Bytes())
	for i, b := range sum(generator()) {
		group[i] ^= b
	}
	client = sum(group, sum([]byte(username)), []byte(salt), A, B, key)
	return client, sum(A, client, key), key
}

func encrypt(key []byte, session map[string]any) []byte {
	data, err := plist.Marshal(session, plist.XMLFormat)
	if err != nil {
		panic(err)
	}
	pad := aes.BlockSize - len(data)%aes.BlockSize
	data = append(data, strings.Repeat(string(rune(pad)), pad)...)
	derive := func(label string) []byte {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(label))
		return mac.Sum(nil)
	}
	block, err := aes.NewCipher(derive("extra data key:"))
	if err != nil {
		panic(err)
	}
	cipher.NewCBCEncrypter(block, derive("extra data iv:")[:16]).CryptBlocks(data, data)
	return data
}

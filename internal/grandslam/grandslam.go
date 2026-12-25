// Package grandslam signs in to GrandSlam, the service behind Apple's own sign-in dialogs.
// Unlike the store's sign-in it accepts security keys. The result is a token that the store
// takes in place of the password and a two-factor code.
//
// The protocol is undocumented. This follows amcore-hiro-go (SRP and device), and the
// security-key sign-ins of github.com/fdkevin0/ipatool (branch feat/security-key-login),
// github.com/zheznanohana/nekodrop and github.com/MatthewKuKanich/FindMyFlipper#145.
//
// Errors never contain a password, token or response body.
package grandslam

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SyngUp/amcore-hiro-go/account"
	"howett.net/plist"

	"leaks-manager/internal/securitykey"
)

const (
	loginURL = "https://gsa.apple.com/grandslam/GsService2"
	authURL  = "https://gsa.apple.com/auth"
	keyURL   = "https://gsa.apple.com/auth/verify/security/key"

	maxBody = 4 << 20

	startTries = 3
	startDelay = 500 * time.Millisecond
)

var (
	ErrWrongPassword = errors.New("the Apple ID or password is wrong")
	ErrLocked        = errors.New("Apple has locked this account. Unlock it at iforgot.apple.com before you try again")
	ErrNoSecurityKey = errors.New("this account has no security keys")
)

// RefusedError is an error code from Apple that isn't about the password.
type RefusedError struct {
	Code    int
	Message string

	// PasswordSent is set if Apple refused the proof of the password. That can count as a
	// failed attempt, and too many of those lock the account.
	PasswordSent bool
}

func (e *RefusedError) Error() string {
	return strings.TrimSpace(fmt.Sprintf("Apple refused with code %d. %s", e.Code, e.Message))
}

// StatusError is an unexpected HTTP status.
type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("Apple answered with HTTP %d", int(e)) }

// identity is the program that a request claims to come from. For the password it must fit
// the virtual device, or Apple refuses with code -22410.
type identity struct{ userAgent, clientInfo string }

const windowsInfo = "<PC> <Windows;11 (26100);26100> <com.apple.AuthKitWin/7.3 (com.apple.iCloud/15.11)>"

var (
	iCloud = identity{"akd/1.0 CFNetwork/978.0.7 Darwin/18.7.0", windowsInfo}

	// pages have both opened the second factor of accounts with security keys. Apple
	// answers iCloud with HTTP 403 there. The second one is the browser inside iCloud.
	pages = []identity{
		{"Xcode", "<MacBookPro13,3> <Mac OS X;10.12.6;16G29> <com.apple.AuthKit/1 (com.apple.akd/1.0)>"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/105.0.0.0 Safari/537.36", windowsInfo},
	}
)

// Client is for one sign-in: it keeps the cookies between its steps.
type Client struct {
	http       *http.Client
	devicePath string
	device     *account.DeviceProfile
	confirmed  bool     // Apple accepted a security key from this device.
	page       identity // the one that Apple accepted
}

// New returns a client whose device is saved at devicePath. A nil transport connects to
// Apple, whose servers for this use Apple's own root certificates.
func New(devicePath string, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = newTransport()
	}
	jar, _ := cookiejar.New(nil) // never fails
	return &Client{
		http: &http.Client{
			Transport: transport,
			Jar:       jar,
			Timeout:   30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse // Never send tokens elsewhere.
			},
		},
		devicePath: devicePath,
	}
}

// newTransport opens a connection for every request: Apple answers the fourth request on one,
// and at times the third, with HTTP 503. It then does so for all that follow.
func newTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = account.WithAppleRootCAs(nil)
	transport.DisableKeepAlives = true
	return transport
}

// Session is what Apple returns for a correct password.
type Session struct {
	// Token takes the place of the password in the store's sign-in. It is "" until the
	// second factor is verified.
	Token string

	// SecondFactor is set if Apple still wants more than the password.
	SecondFactor bool

	identityToken string
}

// Login checks the password. Call it again after the second factor to get the token. It never
// sends the proof of the password twice.
func (c *Client) Login(ctx context.Context, username, password string) (Session, error) {
	if c.device == nil {
		c.device = loadDevice(c.devicePath)
	}
	var refusal error
	if c.device != nil {
		session, err := c.login(ctx, username, password)
		refused, ok := errors.AsType[*RefusedError](err)
		if !ok || c.confirmed {
			return session, err
		}
		if refused.PasswordSent {
			// The device may be at fault, so the user's next attempt gets a new one.
			c.device = nil
			_ = os.Remove(c.devicePath)
			return session, err
		}
		refusal = err // Apple may have forgotten the saved device.
	}
	device, err := newDevice(ctx, c.http, c.devicePath)
	if err != nil {
		err = fmt.Errorf("register device: %w", plain(err))
		return Session{}, errors.Join(refusal, err)
	}
	c.device = device
	return c.login(ctx, username, password)
}

type loginStart struct {
	Iterations int    `plist:"i"`
	Salt       []byte `plist:"s"`
	PublicKey  []byte `plist:"B"`
	Protocol   string `plist:"sp"`
	Challenge  string `plist:"c"`
}

// start begins a password check. Some of Apple's servers are busy when others are not, so it
// tries again, which is safe because nothing in it depends on the password.
func (c *Client) start(ctx context.Context, srp srpClient, username string) (start loginStart, err error) {
	for try := range startTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return start, ctx.Err()
			case <-time.After(startDelay):
			}
		}
		start, err = call[loginStart](ctx, c, map[string]any{
			"o": "init", "u": username, "A2k": srp.pub.Bytes(), "ps": []string{"s2k", "s2k_fo"},
		})
		if !errors.Is(err, StatusError(http.StatusServiceUnavailable)) {
			break
		}
	}
	return start, err
}

func (c *Client) login(ctx context.Context, username, password string) (Session, error) {
	srp := newSRPClient()
	start, err := c.start(ctx, srp, username)
	if err != nil {
		return Session{}, err
	}
	proof, err := srp.prove(start.PublicKey, start.Salt, start.Iterations, username, password, start.Protocol)
	if err != nil {
		return Session{}, err
	}

	complete, err := call[struct {
		Proof   []byte `plist:"M2"`
		Session []byte `plist:"spd"`
		Status  struct {
			SecondFactor string `plist:"au"`
		}
	}](ctx, c, map[string]any{
		"o": "complete", "u": username, "c": start.Challenge, "M1": proof.client,
	})
	if refused, ok := errors.AsType[*RefusedError](err); ok {
		refused.PasswordSent = true
	}
	if err != nil {
		return Session{}, err
	}
	if subtle.ConstantTimeCompare(complete.Proof, proof.server) != 1 {
		return Session{}, errors.New("the server could not prove that it is Apple")
	}
	data, err := proof.decrypt(complete.Session)
	if err != nil {
		return Session{}, err
	}
	var session struct {
		ID     string `plist:"adsid"`
		Token  string `plist:"GsIdmsToken"`
		Tokens map[string]struct {
			Token string `plist:"token"`
		} `plist:"t"`
	}
	if _, err := plist.Unmarshal(data, &session); err != nil {
		return Session{}, errors.New("unreadable session")
	}
	if session.ID == "" || session.Token == "" {
		return Session{}, errors.New("incomplete session")
	}
	return Session{
		Token:         session.Tokens["com.apple.gs.idms.pet"].Token,
		SecondFactor:  complete.Status.SecondFactor != "",
		identityToken: base64.StdEncoding.EncodeToString([]byte(session.ID + ":" + session.Token)),
	}, nil
}

// call sends one request of the password check.
func call[T any](ctx context.Context, c *Client, request map[string]any) (response T, err error) {
	headers, err := c.headers(iCloud)
	if err != nil {
		return response, err
	}
	client := map[string]any{"bootstrap": true, "icscrec": true, "pbe": false, "prkgen": true, "svct": "iCloud"}
	for name, value := range headers {
		if name != "User-Agent" {
			client[name] = value
		}
	}
	request["cpd"] = client
	body, err := plist.Marshal(map[string]any{
		"Header": map[string]any{"Version": "1.0.1"}, "Request": request,
	}, plist.XMLFormat)
	if err != nil {
		return response, err
	}
	headers["Content-Type"] = "text/x-xml-plist"
	headers["Accept"] = "*/*"
	status, answer, err := c.do(ctx, http.MethodPost, loginURL, headers, body)
	if err != nil {
		return response, err
	}
	if status != http.StatusOK {
		return response, StatusError(status)
	}

	var result struct {
		Response struct {
			Status struct {
				Code    int    `plist:"ec"`
				Message string `plist:"em"`
			}
		}
	}
	if _, err := plist.Unmarshal(answer, &result); err != nil {
		return response, errors.New("unreadable answer from Apple")
	}
	switch s := result.Response.Status; s.Code {
	case 0:
	case -22406, -20101, -20970: // Never repeat these: Apple locks the account.
		return response, ErrWrongPassword
	case -20209, -20210:
		return response, ErrLocked
	default:
		return response, &RefusedError{Code: s.Code, Message: s.Message}
	}
	filled := struct{ Response T }{}
	if _, err := plist.Unmarshal(answer, &filled); err != nil {
		return response, errors.New("unreadable answer from Apple")
	}
	return filled.Response, nil
}

// headers describe the device. The one-time password in them expires after a moment.
func (c *Client) headers(id identity) (map[string]string, error) {
	now := time.Now().UTC()
	otp, err := c.device.OTPHeader(now.Unix())
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"User-Agent":            id.userAgent,
		"X-MMe-Client-Info":     id.clientInfo,
		"X-Apple-I-MD":          otp,
		"X-Apple-I-MD-M":        c.device.MachineIDHeader(),
		"X-Apple-I-MD-LU":       c.device.LocalUserHash,
		"X-Apple-I-MD-RINFO":    c.device.RoutingInfo,
		"X-Mme-Device-Id":       c.device.DeviceID,
		"X-Apple-I-Client-Time": now.Format(time.RFC3339),
		"X-Apple-I-TimeZone":    "UTC",
		"X-Apple-Locale":        "en_US",
	}, nil
}

func (c *Client) do(ctx context.Context, method, target string, headers map[string]string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, plain(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return resp.StatusCode, answer, err
}

// plain leaves out the address, which means nothing to the user.
func plain(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// Challenge is what a security key has to sign.
type Challenge struct {
	encoded     string // Apple wants it back as it sent it.
	Bytes       []byte
	Credentials [][]byte
}

// SecurityKeyChallenge returns ErrNoSecurityKey if the account doesn't use security keys.
// Every call returns a new challenge.
func (c *Client) SecurityKeyChallenge(ctx context.Context, session Session) (*Challenge, error) {
	var err error
	for _, c.page = range pages {
		var challenge *Challenge
		challenge, err = c.challenge(ctx, session)
		if _, refused := errors.AsType[StatusError](err); !refused {
			return challenge, err
		}
	}
	return nil, err
}

func (c *Client) challenge(ctx context.Context, session Session) (*Challenge, error) {
	// The first address starts the session that the second needs. Either can have the
	// challenge, and some accounts get an error from the first.
	var status int
	var bodies [][]byte
	for _, target := range []string{authURL, keyURL} {
		headers, err := c.pageHeaders(session)
		if err != nil {
			return nil, err
		}
		headers["Accept"] = "application/json, text/html"
		var body []byte
		if status, body, err = c.do(ctx, http.MethodGet, target, headers, nil); err != nil {
			return nil, err
		}
		bodies = append([][]byte{body}, bodies...) // The newest first.
	}
	for _, body := range bodies {
		if challenge, err := parseChallenge(body); challenge != nil || err != nil {
			return challenge, err
		}
	}
	for _, body := range bodies {
		var options struct{ KeyNames []string }
		if json.Unmarshal(body, &options) == nil && len(options.KeyNames) > 0 {
			return nil, errors.New("the account has security keys, but Apple sent no challenge")
		}
	}
	// Only the second address knows whether the account has keys.
	if !succeeded(status) {
		return nil, StatusError(status)
	}
	return nil, ErrNoSecurityKey
}

// parseChallenge returns nil if there is none. Apple sends it as JSON or inside a script of
// a web page.
func parseChallenge(page []byte) (*Challenge, error) {
	for {
		_, rest, found := bytes.Cut(page, []byte(`"fsaChallenge"`))
		if !found {
			return nil, nil
		}
		// An empty one can come before the real one.
		if challenge, err := decodeChallenge(rest); challenge != nil || err != nil {
			return challenge, err
		}
		page = rest
	}
}

// decodeChallenge reads the value after its name. It returns nil for null and {}.
func decodeChallenge(rest []byte) (*Challenge, error) {
	rest, found := bytes.CutPrefix(bytes.TrimSpace(rest), []byte(":"))
	var fsa struct {
		Challenge          string
		RPID               string
		KeyHandles         []string
		AllowedCredentials string
	}
	if !found || json.NewDecoder(bytes.NewReader(rest)).Decode(&fsa) != nil {
		return nil, errors.New("unreadable security-key challenge")
	}
	if fsa.Challenge == "" {
		return nil, nil
	}
	if fsa.RPID != RelyingParty {
		return nil, errors.New("the security-key challenge is not for apple.com")
	}
	handles := fsa.KeyHandles
	if len(handles) == 0 {
		handles = strings.Split(fsa.AllowedCredentials, ",")
	}
	challenge := &Challenge{encoded: fsa.Challenge}
	var err error
	if challenge.Bytes, err = decodeBase64(fsa.Challenge); err != nil {
		return nil, err
	}
	for _, handle := range handles {
		id, err := decodeBase64(handle)
		if err != nil {
			return nil, err
		}
		challenge.Credentials = append(challenge.Credentials, id)
	}
	return challenge, nil
}

// decodeBase64 takes the standard and the URL alphabet, with or without padding: Apple has
// used both.
func decodeBase64(value string) ([]byte, error) {
	value = strings.NewReplacer("-", "+", "_", "/", "=", "").Replace(strings.TrimSpace(value))
	data, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil || len(data) == 0 {
		return nil, errors.New("unreadable security-key challenge")
	}
	return data, nil
}

// RelyingParty is the website that Apple registers security keys for.
const RelyingParty = "apple.com"

// ClientData is the text that the security key signs a hash of. It has the values and the
// order of Apple's sign-in page, where a frame from idmsa.apple.com asks for the key.
func (c *Challenge) ClientData() []byte {
	data, _ := json.Marshal(struct { // never fails
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
		TopOrigin   string `json:"topOrigin"`
	}{"webauthn.get", base64.RawURLEncoding.EncodeToString(c.Bytes), "https://idmsa.apple.com", true, "https://account.apple.com"})
	return data
}

// SubmitAssertion completes the second factor. Call Login after it.
func (c *Client) SubmitAssertion(ctx context.Context, session Session, challenge *Challenge, a securitykey.Assertion) error {
	encode := base64.StdEncoding.EncodeToString
	answer := map[string]string{
		"challenge":         challenge.encoded,
		"rpId":              RelyingParty,
		"clientData":        encode(challenge.ClientData()),
		"authenticatorData": encode(a.AuthenticatorData),
		"signatureData":     encode(a.Signature),
		"credentialID":      encode(a.CredentialID),
	}
	if len(a.UserHandle) > 0 {
		answer["userHandle"] = encode(a.UserHandle)
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	headers, err := c.pageHeaders(session)
	if err != nil {
		return err
	}
	headers["Accept"] = "application/json"
	headers["Content-Type"] = "application/json"
	status, page, err := c.do(ctx, http.MethodPost, keyURL, headers, body)
	if err != nil {
		return err
	}
	if !succeeded(status) {
		return serviceError(status, page)
	}
	c.confirmed = true
	return nil
}

func (c *Client) pageHeaders(session Session) (map[string]string, error) {
	headers, err := c.headers(c.page)
	if err != nil {
		return nil, err
	}
	headers["Accept-Language"] = "en-us"
	headers["X-Apple-Identity-Token"] = session.identityToken
	if c.page == pages[0] {
		headers["X-Apple-App-Info"] = "com.apple.gs.xcode.auth"
		headers["X-Xcode-Version"] = "11.2 (11B41)"
	}
	return headers, nil
}

func succeeded(status int) bool { return status >= 200 && status < 300 }

// serviceError adds Apple's own error code, which is safe to show.
func serviceError(status int, page []byte) error {
	var body struct {
		ServiceErrors []struct{ Code string }
	}
	if json.Unmarshal(page, &body) == nil && len(body.ServiceErrors) > 0 {
		if code, err := strconv.Atoi(body.ServiceErrors[0].Code); err == nil {
			return fmt.Errorf("%w, code %d", StatusError(status), code)
		}
	}
	return StatusError(status)
}

package grandslam

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

// The 2048-bit group of RFC 5054.
var (
	srpN, _ = new(big.Int).SetString("AC6BDB41324A9A9BF166DE5E1389582FAF72B6651987EE07FC3192943DB56050"+
		"A37329CBB4A099ED8193E0757767A13DD52312AB4B03310DCD7F48A9DA04FD50E8083969EDB767B0CF6095179A163AB3"+
		"661A05FBD5FAAAE82918A9962F0B93B855F97993EC975EEAA80D740ADBF4FF747359D041D5C33EA71D281E446B14773B"+
		"CA97B43A23FB801676BD207A436C6481F1D2B9078717461A5B9D32E688F87748544523B524B0D57D5EA77A2775D2ECFA"+
		"032CFBDBF52FB3786160279004E57AE6AF874E7303CE53299CCC041C7BC308D82A5698F3A8D0C38271AE35F8E9DBFBB6"+
		"94B5C803D89F7AE435DE236D525F54759B65E372FCD68EF20FA7111F9E4AFF73", 16)
	srpG = big.NewInt(2)
)

// srpClient proves the password to Apple without sending it (SRP-6a, RFC 5054), with
// Apple's changes: the username isn't part of x, and the password is hashed first.
type srpClient struct{ a, pub *big.Int }

func newSRPClient() srpClient {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // never fails
	return srpClientFrom(secret)
}

func srpClientFrom(secret []byte) srpClient {
	a := new(big.Int).SetBytes(secret)
	return srpClient{a: a, pub: new(big.Int).Exp(srpG, a, srpN)}
}

type srpProof struct{ client, server, key []byte }

func (c srpClient) prove(serverPub, salt []byte, iterations int, username, password, protocol string) (srpProof, error) {
	x, err := srpPrivateKey(salt, iterations, password, protocol)
	if err != nil {
		return srpProof{}, err
	}
	B := new(big.Int).SetBytes(serverPub)
	if new(big.Int).Mod(B, srpN).Sign() == 0 {
		return srpProof{}, errors.New("invalid server key")
	}
	n := srpN.Bytes()
	g := srpG.FillBytes(make([]byte, len(n)))
	u := new(big.Int).SetBytes(hash(c.pub.Bytes(), B.Bytes()))
	k := new(big.Int).SetBytes(hash(n, g))

	// S = (B - k*g^x) ^ (a + u*x)
	base := new(big.Int).Exp(srpG, x, srpN)
	base.Sub(B, base.Mul(base, k)).Mod(base, srpN)
	exponent := new(big.Int).Mul(u, x)
	key := hash(new(big.Int).Exp(base, exponent.Add(exponent, c.a), srpN).Bytes())

	group, generator := hash(n), hash(g)
	for i := range group {
		group[i] ^= generator[i]
	}
	client := hash(group, hash([]byte(username)), salt, c.pub.Bytes(), B.Bytes(), key)
	return srpProof{client: client, server: hash(c.pub.Bytes(), client, key), key: key}, nil
}

func srpPrivateKey(salt []byte, iterations int, password, protocol string) (*big.Int, error) {
	digest := hash([]byte(password))
	switch protocol {
	case "s2k":
	case "s2k_fo":
		digest = []byte(hex.EncodeToString(digest))
	default:
		return nil, fmt.Errorf("unknown password protocol %q", protocol)
	}
	if len(salt) == 0 || iterations <= 0 || iterations > 1_000_000 {
		return nil, errors.New("invalid password parameters")
	}
	derived, err := pbkdf2.Key(sha256.New, string(digest), salt, iterations, 32)
	if err != nil {
		return nil, err
	}
	return new(big.Int).SetBytes(hash(salt, hash([]byte(":"), derived))), nil
}

// decrypt opens the session that Apple encrypts with the key of the SRP exchange.
func (p srpProof) decrypt(data []byte) ([]byte, error) {
	block, err := aes.NewCipher(p.derive("extra data key:"))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("invalid session data")
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, p.derive("extra data iv:")[:aes.BlockSize]).CryptBlocks(out, data)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.HasSuffix(out, bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errors.New("invalid session data")
	}
	return out[:len(out)-pad], nil
}

func (p srpProof) derive(label string) []byte {
	mac := hmac.New(sha256.New, p.key)
	mac.Write([]byte(label))
	return mac.Sum(nil)
}

func hash(parts ...[]byte) []byte {
	h := sha256.New()
	for _, part := range parts {
		h.Write(part)
	}
	return h.Sum(nil)
}

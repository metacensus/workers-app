package seed

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SecretSize is the fewest bytes a seed secret holds.
const SecretSize = 32

// infoKey is the HKDF info label, followed by a zero byte and the user's
// dataset key. Changing it changes every simulated user's identity in every
// environment.
const infoKey = "metacensus.seed/1 p256-key"

// scalarSize is FIPS 186-5 A.2.1's draw for P-256: the order's 256 bits and
// 64 more, so the reduction's bias is negligible.
const scalarSize = 40

// ReadSecret reads the seed secret from the file at path: base64 text, as
// `openssl rand -base64 32` writes it, in the standard or URL alphabet, padded
// or not, whitespace ignored. It refuses fewer than SecretSize decoded bytes.
// No error carries the file's content.
func ReadSecret(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("seed secret: %w", err)
	}
	text := strings.Join(strings.Fields(string(raw)), "")
	text = strings.TrimRight(text, "=")
	text = strings.NewReplacer("-", "+", "_", "/").Replace(text)
	secret, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("seed secret %s is not base64", path)
	}
	if len(secret) < SecretSize {
		return nil, fmt.Errorf("seed secret %s holds %d bytes, want at least %d", path, len(secret), SecretSize)
	}
	return secret, nil
}

// Identities derives each simulated user's identity from one seed secret. It
// is safe for concurrent use.
type Identities struct {
	prk []byte
}

// NewIdentities returns the Identities of secret, which must hold at least
// SecretSize bytes. It keeps no reference to secret.
func NewIdentities(secret []byte) (*Identities, error) {
	if len(secret) < SecretSize {
		return nil, fmt.Errorf("seed secret holds %d bytes, want at least %d", len(secret), SecretSize)
	}
	prk, err := hkdf.Extract(sha256.New, secret, nil)
	if err != nil {
		return nil, fmt.Errorf("seed secret: %w", err)
	}
	return &Identities{prk: prk}, nil
}

// Derive returns the identity of the user the dataset names userKey: the same
// key for the same secret and userKey, every time.
//
// The key's scalar is FIPS 186-5 A.2.1's: c, 40 bytes of HKDF-SHA256 output,
// gives d = (c mod (n−1)) + 1.
func (ids *Identities) Derive(userKey string) (*Identity, error) {
	if userKey == "" {
		return nil, errors.New("derive identity: no user key")
	}
	c, err := hkdf.Expand(sha256.New, ids.prk, info(infoKey, userKey), scalarSize)
	if err != nil {
		return nil, fmt.Errorf("derive identity %q: %w", userKey, err)
	}
	priv, err := p256Key(c)
	if err != nil {
		return nil, fmt.Errorf("derive identity %q: %w", userKey, err)
	}
	keyID, err := signing.KeyID(&priv.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("derive identity %q: %w", userKey, err)
	}
	pub, err := signing.EncodePublicKey(&priv.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("derive identity %q: %w", userKey, err)
	}
	return &Identity{
		KeyID:     keyID,
		PublicKey: pub,
		key:       priv,
	}, nil
}

func info(label, userKey string) string {
	return label + "\x00" + userKey
}

// p256Key returns the P-256 key whose scalar is (c mod (n−1)) + 1.
func p256Key(c []byte) (*ecdsa.PrivateKey, error) {
	n := elliptic.P256().Params().N
	nMinus1 := new(big.Int).Sub(n, big.NewInt(1))
	d := new(big.Int).SetBytes(c)
	d.Mod(d, nMinus1)
	d.Add(d, big.NewInt(1))
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), d.FillBytes(make([]byte, 32)))
}

// Identity is one simulated user's: the key it signs and logs in with.
type Identity struct {
	// KeyID is signing.KeyID of the public key: what Signature.key_id carries.
	KeyID string
	// PublicKey is base64url SPKI DER: what SignUpRequest.public_key carries.
	PublicKey string

	key *ecdsa.PrivateKey
}

// String names the identity by KeyID alone, so formatting one never prints
// its key.
func (id Identity) String() string { return "Identity{KeyID:" + id.KeyID + "}" }

// GoString is String, for %#v.
func (id Identity) GoString() string { return id.String() }

// CredentialID is the credential id of the passkey this identity stands in
// for, as SignUpRequest.credential_id carries it: its KeyID, which is
// base64url and fixed by the key.
func (id *Identity) CredentialID() string { return id.KeyID }

// UserHandle is the account's user handle, as SignUpRequest.user_handle
// carries it: base64url of the SHA-256 of KeyID, 32 bytes, fixed by the key.
func (id *Identity) UserHandle() string {
	sum := sha256.Sum256([]byte(id.KeyID))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Sign signs content as a software authenticator would, at the time at, for
// the origin a browser would name: a participant signature that
// signing.ParticipantPolicy(origin) accepts. origin is as assert takes it.
func (id *Identity) Sign(content proto.Message, at time.Time, origin string) (*v1.Interpretation, *v1.Signature, error) {
	if content == nil {
		return nil, nil, errors.New("sign: no content")
	}
	if at.IsZero() {
		return nil, nil, errors.New("sign: no time")
	}
	interp := signing.Interpretation(content)
	ts := timestamppb.New(at)
	challenge, err := signing.UserChallenge(content, interp, id.KeyID, ts)
	if err != nil {
		return nil, nil, fmt.Errorf("sign: %w", err)
	}
	assertion, err := id.assert(challenge, origin)
	if err != nil {
		return nil, nil, fmt.Errorf("sign: %w", err)
	}
	return interp, &v1.Signature{KeyId: id.KeyID, Time: ts, Assertion: assertion}, nil
}

// Login answers a LoginChallenge's challenge, decoded, as a software
// authenticator would for origin: the assertion LoginRequest carries, which
// the API verifies under signing.ParticipantPolicy(origin) against the key
// the account enrolled at sign-up. origin is as assert takes it.
func (id *Identity) Login(challenge []byte, origin string) (*v1.Signature_Assertion, error) {
	if len(challenge) == 0 {
		return nil, errors.New("login: no challenge")
	}
	assertion, err := id.assert(challenge, origin)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	return assertion, nil
}

// assert makes a webauthn.get assertion over challenge for origin, an
// absolute http or https URL with a host and no path beyond "/";
// clientDataJSON carries it as scheme://host[:port], and the rpId is its
// host. The flags are UP and UV: the key is not a synced passkey, so BE and
// BS stay clear.
func (id *Identity) assert(challenge []byte, origin string) (*v1.Signature_Assertion, error) {
	webOrigin, rpID, err := parseOrigin(origin)
	if err != nil {
		return nil, err
	}
	authData := signing.AuthenticatorData(rpID, signing.FlagUP|signing.FlagUV)
	return signing.Assert(id.key, challenge, authData, signing.ClientData{Type: signing.TypeGet, Origin: webOrigin})
}

// parseOrigin returns origin as a browser serializes it, scheme://host[:port],
// and its rpId, the host without its port.
func parseOrigin(origin string) (string, string, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return "", "", fmt.Errorf("origin %q: %w", origin, err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "", "", fmt.Errorf("origin %q is not an http or https URL", origin)
	case u.Hostname() == "":
		return "", "", fmt.Errorf("origin %q has no host", origin)
	case u.User != nil, u.Opaque != "", u.RawQuery != "", u.ForceQuery, u.Fragment != "", u.Path != "" && u.Path != "/":
		return "", "", fmt.Errorf("origin %q is more than scheme, host and port", origin)
	}
	return u.Scheme + "://" + u.Host, u.Hostname(), nil
}

package seed_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"google.golang.org/protobuf/proto"

	seed "github.com/metacensus/workers-app/lib/seed/v1"
)

// goldenSecret is the bytes 0x00 through 0x1f.
var goldenSecret = func() []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(i)
	}
	return b
}()

// The identity goldenSecret derives for "dana". A change to the derivation,
// or to Go's crypto beneath it, changes these and every simulated user in
// every environment with them. A pure-Python HKDF and P-256 implementation,
// sharing no code with Go's, gives the same value.
const goldenKeyID = "aekMb4K3C5mV4uZ9hyZ26QEdNnsupp9TY0NuBd9DLvw"

const signOrigin = "https://app.metacensus.example"

func fillSecret(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func deriveIdentity(t *testing.T, secret []byte, userKey string) *seed.Identity {
	t.Helper()
	ids, err := seed.NewIdentities(secret)
	if err != nil {
		t.Fatalf("NewIdentities: %v", err)
	}
	id, err := ids.Derive(userKey)
	if err != nil {
		t.Fatalf("Derive(%q): %v", userKey, err)
	}
	return id
}

// independentIdentity derives the public point for secret and userKey along
// a path apart from the package's: hkdf.Key with the info strings written
// out, the reduction in math/big, and the public point from crypto/ecdh.
func independentIdentity(t *testing.T, secret []byte, userKey string) []byte {
	t.Helper()
	c, err := hkdf.Key(sha256.New, secret, nil, "metacensus.seed/1 p256-key\x00"+userKey, 40)
	if err != nil {
		t.Fatal(err)
	}
	nMinus1 := new(big.Int).Sub(elliptic.P256().Params().N, big.NewInt(1))
	d := new(big.Int).Mod(new(big.Int).SetBytes(c), nMinus1)
	d.Add(d, big.NewInt(1))
	priv, err := ecdh.P256().NewPrivateKey(d.FillBytes(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return priv.PublicKey().Bytes()
}

func TestReadSecret(t *testing.T) {
	secret := bytes.Repeat([]byte{0xfb, 0xff, 0xbf}, 11) // 33 bytes, using + and / (- and _)
	std := base64.StdEncoding.EncodeToString(secret[:32])
	url := base64.URLEncoding.EncodeToString(secret[:32])

	tests := []struct {
		name    string
		content *string // nil leaves the file absent
		want    []byte
		wantErr bool
	}{
		{name: "error - missing file", wantErr: true},
		{name: "error - not base64", content: fileContent("this-is!not*base64 and it is the secret\n"), wantErr: true},
		{name: "error - fewer than 32 bytes", content: fileContent(base64.StdEncoding.EncodeToString(secret[:31]) + "\n"), wantErr: true},
		{name: "error - empty", content: fileContent("\n"), wantErr: true},
		{name: "success - standard alphabet, padded, trailing newline", content: fileContent(std + "\n"), want: secret[:32]},
		{name: "success - standard alphabet, unpadded", content: fileContent(strings.TrimRight(std, "=")), want: secret[:32]},
		{name: "success - URL alphabet, padded", content: fileContent(url), want: secret[:32]},
		{name: "success - URL alphabet, unpadded, surrounding whitespace", content: fileContent("  " + strings.TrimRight(url, "=") + " \r\n"), want: secret[:32]},
		{name: "success - more than 32 bytes, wrapped", content: fileContent(wrapLines(base64.StdEncoding.EncodeToString(secret), 16)), want: secret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "seed")
			if tt.content != nil {
				if err := os.WriteFile(path, []byte(*tt.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := seed.ReadSecret(path)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ReadSecret: got %x, want an error", got)
				}
				if tt.content != nil && strings.TrimSpace(*tt.content) != "" && strings.Contains(err.Error(), strings.TrimSpace(*tt.content)) {
					t.Errorf("ReadSecret: error %q carries the file's content", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadSecret: %v", err)
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("ReadSecret: got %x, want %x", got, tt.want)
			}
		})
	}
}

func TestNewIdentities(t *testing.T) {
	tests := []struct {
		name    string
		secret  []byte
		wantErr bool
	}{
		{name: "error - no secret", wantErr: true},
		{name: "error - 31 bytes", secret: goldenSecret[:31], wantErr: true},
		{name: "success - 32 bytes", secret: goldenSecret},
		{name: "success - 64 bytes", secret: append(fillSecret(1), fillSecret(2)...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			secret := bytes.Clone(tt.secret)
			ids, err := seed.NewIdentities(secret)
			if tt.wantErr {
				if err == nil {
					t.Fatal("NewIdentities: want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewIdentities: %v", err)
			}
			before, err := ids.Derive("dana")
			if err != nil {
				t.Fatalf("Derive: %v", err)
			}
			clear(secret)
			after, err := ids.Derive("dana")
			if err != nil {
				t.Fatalf("Derive: %v", err)
			}
			if !sameIdentity(before, after) {
				t.Error("Derive changed when the caller's secret was cleared; NewIdentities kept a reference to it")
			}
		})
	}
}

func TestIdentities_Derive(t *testing.T) {
	type other struct {
		secret  []byte
		userKey string
		same    bool
	}
	tests := []struct {
		name      string
		secret    []byte
		userKey   string
		other     *other
		wantKeyID string
		wantErr   bool
	}{
		{name: "error - empty user key", secret: goldenSecret, wantErr: true},
		{name: "success - golden vector", secret: goldenSecret, userKey: "dana", wantKeyID: goldenKeyID},
		{name: "success - same secret and key derive the same identity", secret: fillSecret(7), userKey: "dana", other: &other{secret: fillSecret(7), userKey: "dana", same: true}},
		{name: "success - another key derives another identity", secret: fillSecret(7), userKey: "dana", other: &other{secret: fillSecret(7), userKey: "eli"}},
		{name: "success - a key differing only in case derives another identity", secret: fillSecret(7), userKey: "dana", other: &other{secret: fillSecret(7), userKey: "Dana"}},
		{name: "success - another secret derives another identity", secret: fillSecret(7), userKey: "dana", other: &other{secret: fillSecret(8), userKey: "dana"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ids, err := seed.NewIdentities(tt.secret)
			if err != nil {
				t.Fatalf("NewIdentities: %v", err)
			}
			got, err := ids.Derive(tt.userKey)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Derive: got %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Derive: %v", err)
			}

			pub, err := signing.EnrolledKey(got.PublicKey, got.KeyID)
			if err != nil {
				t.Fatalf("EnrolledKey: %v", err)
			}
			point := independentIdentity(t, tt.secret, tt.userKey)
			ecdhPub, err := pub.ECDH()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(ecdhPub.Bytes(), point) {
				t.Errorf("Derive: public point %x, the independent derivation gives %x", ecdhPub.Bytes(), point)
			}

			if tt.wantKeyID != "" && got.KeyID != tt.wantKeyID {
				t.Errorf("Derive: KeyID %q, want %q", got.KeyID, tt.wantKeyID)
			}

			if tt.other != nil {
				o := deriveIdentity(t, tt.other.secret, tt.other.userKey)
				if tt.other.same {
					if !sameIdentity(o, got) {
						t.Errorf("Derive: %+v then %+v, want the same identity", got, o)
					}
				} else if o.KeyID == got.KeyID || o.PublicKey == got.PublicKey {
					t.Errorf("Derive: %+v and %+v share a field, want distinct identities", got, o)
				}
			}

			want := "Identity{KeyID:" + got.KeyID + "}"
			for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
				if s := fmt.Sprintf(verb, got); s != want {
					t.Errorf("Sprintf(%q) = %s, want %s alone", verb, s, want)
				}
				if s := fmt.Sprintf(verb, *got); s != want {
					t.Errorf("Sprintf(%q) of the value = %s, want %s alone", verb, s, want)
				}
			}
		})
	}
}

func TestIdentity_Sign(t *testing.T) {
	at := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	topic := &v1.Topic{Name: "DPYD and fluoropyrimidine toxicity", Description: "Simulated."}
	prop := &v1.Prop{TopicId: "t-1", Type: v1.Prop_Statement, Description: "Genotype before dosing."}
	vote := &v1.Vote{TopicId: "t-1", PropId: "p-1", UserId: "u-1", Position: v1.Vote_For, Explanation: "Simulated."}

	tests := []struct {
		name       string
		content    proto.Message
		tampered   proto.Message
		at         time.Time
		origin     string
		wantOrigin string
		wantRPID   string
		wantErr    bool
	}{
		{name: "error - no content", at: at, origin: signOrigin, wantErr: true},
		{name: "error - no time", content: topic, origin: signOrigin, wantErr: true},
		{name: "error - no origin", content: topic, at: at, wantErr: true},
		{name: "error - origin without a scheme", content: topic, at: at, origin: "app.metacensus.example", wantErr: true},
		{name: "error - origin not http or https", content: topic, at: at, origin: "ftp://app.metacensus.example", wantErr: true},
		{name: "error - origin without a host", content: topic, at: at, origin: "https:///", wantErr: true},
		{name: "error - origin with a path", content: topic, at: at, origin: signOrigin + "/topics", wantErr: true},
		{name: "error - origin with a query", content: topic, at: at, origin: signOrigin + "/?a=b", wantErr: true},
		{name: "error - origin with a fragment", content: topic, at: at, origin: signOrigin + "#a", wantErr: true},
		{name: "error - origin with user info", content: topic, at: at, origin: "https://dana@app.metacensus.example", wantErr: true},
		{
			name: "success - topic", content: topic, at: at, origin: signOrigin,
			tampered:   &v1.Topic{Name: topic.Name + ".", Description: topic.Description},
			wantOrigin: signOrigin, wantRPID: "app.metacensus.example",
		},
		{
			name: "success - prop", content: prop, at: at, origin: signOrigin,
			tampered:   &v1.Prop{TopicId: prop.TopicId, Type: v1.Prop_TopicQuestion, Description: prop.Description},
			wantOrigin: signOrigin, wantRPID: "app.metacensus.example",
		},
		{
			name: "success - vote", content: vote, at: at, origin: signOrigin,
			tampered:   &v1.Vote{TopicId: vote.TopicId, PropId: vote.PropId, UserId: vote.UserId, Position: v1.Vote_Against, Explanation: vote.Explanation},
			wantOrigin: signOrigin, wantRPID: "app.metacensus.example",
		},
		{
			name: "success - origin with a port names the host as rpId", content: topic, at: at, origin: "http://localhost:5173",
			tampered:   &v1.Topic{Name: topic.Name},
			wantOrigin: "http://localhost:5173", wantRPID: "localhost",
		},
		{
			name: "success - origin with a trailing slash signs as a browser names it", content: topic, at: at, origin: signOrigin + "/",
			tampered:   &v1.Topic{Name: topic.Name},
			wantOrigin: signOrigin, wantRPID: "app.metacensus.example",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := deriveIdentity(t, goldenSecret, "dana")
			interp, sig, err := id.Sign(tt.content, tt.at, tt.origin)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Sign: got %v, want an error", sig)
				}
				return
			}
			if err != nil {
				t.Fatalf("Sign: %v", err)
			}

			if !proto.Equal(interp, signing.Interpretation(tt.content)) {
				t.Errorf("Sign: interpretation %v, want %v", interp, signing.Interpretation(tt.content))
			}
			if sig.GetKeyId() != id.KeyID {
				t.Errorf("Sign: keyId %q, want %q", sig.GetKeyId(), id.KeyID)
			}
			if !sig.GetTime().AsTime().Equal(tt.at) {
				t.Errorf("Sign: time %v, want %v", sig.GetTime().AsTime(), tt.at)
			}
			authData, err := base64.RawURLEncoding.DecodeString(sig.GetAssertion().GetAuthenticatorData())
			if err != nil {
				t.Fatal(err)
			}
			if want := signing.AuthenticatorData(tt.wantRPID, signing.FlagUP|signing.FlagUV); !bytes.Equal(authData, want) {
				t.Errorf("Sign: authenticatorData %x, want %x (rpId %q, UP|UV)", authData, want, tt.wantRPID)
			}

			pub, err := signing.EnrolledKey(id.PublicKey, sig.GetKeyId())
			if err != nil {
				t.Fatalf("EnrolledKey: %v", err)
			}
			if err := signing.VerifyUser(pub, tt.content, interp, sig, signing.ParticipantPolicy(tt.wantOrigin)); err != nil {
				t.Errorf("VerifyUser: %v", err)
			}
			if err := signing.VerifyUser(pub, tt.tampered, interp, sig, signing.ParticipantPolicy(tt.wantOrigin)); err == nil {
				t.Error("VerifyUser: accepted tampered content")
			}
			if err := signing.VerifyUser(pub, tt.content, interp, sig, signing.ParticipantPolicy("https://other.metacensus.example")); err == nil {
				t.Error("VerifyUser: accepted the signature under another origin's policy")
			}
			otherPub, err := signing.DecodePublicKey(deriveIdentity(t, goldenSecret, "eli").PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			if err := signing.VerifyUser(otherPub, tt.content, interp, sig, signing.ParticipantPolicy(tt.wantOrigin)); err == nil {
				t.Error("VerifyUser: accepted the signature under another user's key")
			}
		})
	}
}

// TestIdentity_Login holds a login assertion to what the API's Login checks:
// the key it recovers from the signature is the one enrolled at sign-up, and
// the assertion stands under the participant policy for the challenge it
// carries.
func TestIdentity_Login(t *testing.T) {
	challenge := bytes.Repeat([]byte{0xa5}, 32)
	tests := []struct {
		name       string
		challenge  []byte
		origin     string
		wantOrigin string
		wantRPID   string
		wantErr    bool
	}{
		{name: "error - no challenge", origin: signOrigin, wantErr: true},
		{name: "error - no origin", challenge: challenge, wantErr: true},
		{name: "error - origin with a path", challenge: challenge, origin: signOrigin + "/login", wantErr: true},
		{name: "success - origin", challenge: challenge, origin: signOrigin, wantOrigin: signOrigin, wantRPID: "app.metacensus.example"},
		{name: "success - origin with a port names the host as rpId", challenge: challenge, origin: "http://localhost:5173", wantOrigin: "http://localhost:5173", wantRPID: "localhost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := deriveIdentity(t, goldenSecret, "dana")
			assertion, err := id.Login(tt.challenge, tt.origin)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Login: got %v, want an error", assertion)
				}
				return
			}
			if err != nil {
				t.Fatalf("Login: %v", err)
			}

			authData, err := base64.RawURLEncoding.DecodeString(assertion.GetAuthenticatorData())
			if err != nil {
				t.Fatal(err)
			}
			if want := signing.AuthenticatorData(tt.wantRPID, signing.FlagUP|signing.FlagUV); !bytes.Equal(authData, want) {
				t.Errorf("Login: authenticatorData %x, want %x (rpId %q, UP|UV)", authData, want, tt.wantRPID)
			}
			candidates, err := signing.CandidateKeys(assertion)
			if err != nil {
				t.Fatalf("CandidateKeys: %v", err)
			}
			var recovered bool
			for _, k := range candidates {
				if keyID, err := signing.KeyID(k); err == nil && keyID == id.KeyID {
					recovered = true
				}
			}
			if !recovered {
				t.Errorf("CandidateKeys: none of %d is the enrolled key %s", len(candidates), id.KeyID)
			}

			pub, err := signing.EnrolledKey(id.PublicKey, id.KeyID)
			if err != nil {
				t.Fatalf("EnrolledKey: %v", err)
			}
			if err := signing.VerifyAssertion(pub, assertion, tt.challenge, signing.ParticipantPolicy(tt.wantOrigin)); err != nil {
				t.Errorf("VerifyAssertion: %v", err)
			}
			if err := signing.VerifyAssertion(pub, assertion, bytes.Repeat([]byte{0x5a}, 32), signing.ParticipantPolicy(tt.wantOrigin)); err == nil {
				t.Error("VerifyAssertion: accepted the assertion under another challenge")
			}
			if err := signing.VerifyAssertion(pub, assertion, tt.challenge, signing.ParticipantPolicy("https://other.metacensus.example")); err == nil {
				t.Error("VerifyAssertion: accepted the assertion under another origin's policy")
			}
			otherPub, err := signing.DecodePublicKey(deriveIdentity(t, goldenSecret, "eli").PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			if err := signing.VerifyAssertion(otherPub, assertion, tt.challenge, signing.ParticipantPolicy(tt.wantOrigin)); err == nil {
				t.Error("VerifyAssertion: accepted the assertion under another user's key")
			}
		})
	}
}

func sameIdentity(a, b *seed.Identity) bool {
	return a.KeyID == b.KeyID && a.PublicKey == b.PublicKey
}

func fileContent(s string) *string { return &s }

// wrapLines breaks s into lines of n characters, as openssl does at 64.
func wrapLines(s string, n int) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + "\n")
		s = s[n:]
	}
	b.WriteString(s + "\n")
	return b.String()
}

func TestIdentity_PasskeyFields(t *testing.T) {
	ids, err := seed.NewIdentities(bytes.Repeat([]byte{7}, seed.SecretSize))
	if err != nil {
		t.Fatalf("NewIdentities: %v", err)
	}
	id, err := ids.Derive("dana")
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if id.CredentialID() == "" {
		t.Error("CredentialID is empty")
	}
	raw, err := base64.RawURLEncoding.DecodeString(id.UserHandle())
	if err != nil || len(raw) < 1 || len(raw) > 64 {
		t.Errorf("UserHandle %q decodes to %d bytes, err %v; want 1 to 64 base64url bytes", id.UserHandle(), len(raw), err)
	}
}

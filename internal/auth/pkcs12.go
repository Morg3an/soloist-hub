package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"unicode/utf16"
)

// PKCS #12 (RFC 7292), the file phones import a client certificate from, written the way
// OpenSSL 3 does by default: the key encrypted with PBES2 (PBKDF2-HMAC-SHA256, AES-256-CBC),
// the certificate in the clear, the whole file protected by an HMAC-SHA256.
// Go's standard library only has the building blocks; this avoids a dependency (AGENTS.md rule 5).

var (
	oidData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidShroudedKey   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 2}
	oidCertBag       = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}
	oidX509Cert      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 22, 1}
	oidLocalKeyID    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 21}
	oidFriendlyName  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 20}
	oidPBES2         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACSHA256    = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidAES256CBC     = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidSHA256        = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	asn1Null         = asn1.RawValue{Tag: asn1.TagNull}
	pkcs12Iterations = 2048 // as OpenSSL 3; the password is random (128 bits), so more buys nothing
)

type algorithm struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"tag:0,explicit,optional"`
}

type attribute struct {
	ID     asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

type safeBag struct {
	ID         asn1.ObjectIdentifier
	Value      asn1.RawValue `asn1:"tag:0,explicit"`
	Attributes []attribute   `asn1:"set,optional"`
}

type macData struct {
	Mac struct {
		Algorithm algorithm
		Digest    []byte
	}
	Salt       []byte
	Iterations int
}

type pfx struct {
	Version  int
	AuthSafe contentInfo
	MacData  macData
}

// explicit wraps DER as the [0] EXPLICIT content of a ContentInfo or SafeBag.
func explicit(der []byte) asn1.RawValue {
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: der}
}

func mustMarshal(v any) []byte {
	b, err := asn1.Marshal(v)
	if err != nil {
		panic(err) // only fixed structures are marshalled here; a failure is a programming error
	}
	return b
}

// PKCS12 returns cert and key as a PKCS #12 file protected by password.
func PKCS12(cert *x509.Certificate, key *ecdsa.PrivateKey, name, password string) ([]byte, error) {
	p8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	salt, iv, macSalt := make([]byte, 16), make([]byte, aes.BlockSize), make([]byte, 16)
	_, _ = rand.Read(salt) // crypto/rand.Read never fails (Go ≥ 1.24)
	_, _ = rand.Read(iv)
	_, _ = rand.Read(macSalt)

	// PBES2 (RFC 8018): PBKDF2 over the UTF-8 password, then AES-256-CBC with PKCS #7 padding.
	k, err := pbkdf2.Key(sha256.New, password, salt, pkcs12Iterations, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(p8)%aes.BlockSize
	plain := append(p8, make([]byte, pad)...)
	for i := len(p8); i < len(plain); i++ {
		plain[i] = byte(pad)
	}
	enc := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc, plain)
	params := mustMarshal(struct {
		KDF    algorithm
		Scheme algorithm
	}{
		algorithm{oidPBKDF2, asn1.RawValue{FullBytes: mustMarshal(struct {
			Salt       []byte
			Iterations int
			PRF        algorithm
		}{salt, pkcs12Iterations, algorithm{oidHMACSHA256, asn1Null}})}},
		algorithm{oidAES256CBC, asn1.RawValue{FullBytes: mustMarshal(iv)}},
	})
	shrouded := mustMarshal(struct {
		Algorithm algorithm
		Data      []byte
	}{algorithm{oidPBES2, asn1.RawValue{FullBytes: params}}, enc})

	// Both bags carry the same localKeyId, which is how importers pair the key with its cert.
	keyID := sha256.Sum256(cert.Raw)
	attrs := []attribute{
		{oidLocalKeyID, []asn1.RawValue{{FullBytes: mustMarshal(keyID[:20])}}},
		{oidFriendlyName, []asn1.RawValue{{FullBytes: mustMarshal(bmp(name))}}},
	}
	certBag := mustMarshal(struct {
		ID    asn1.ObjectIdentifier
		Value asn1.RawValue `asn1:"tag:0,explicit"`
	}{oidX509Cert, explicit(mustMarshal(cert.Raw))})
	bags := mustMarshal([]safeBag{
		{oidCertBag, explicit(certBag), attrs},
		{oidShroudedKey, explicit(shrouded), attrs},
	})
	authSafe := mustMarshal([]contentInfo{{oidData, explicit(mustMarshal(bags))}})

	var m macData
	m.Mac.Algorithm = algorithm{oidSHA256, asn1Null}
	m.Salt, m.Iterations = macSalt, pkcs12Iterations
	mac := hmac.New(sha256.New, pkcs12MacKey(password, macSalt, pkcs12Iterations))
	mac.Write(authSafe)
	m.Mac.Digest = mac.Sum(nil)
	return asn1.Marshal(pfx{3, contentInfo{oidData, explicit(mustMarshal(authSafe))}, m})
}

// bmp is a BMPString: UTF-16 big-endian, as PKCS #12 wants for names and the MAC password.
func bmp(s string) asn1.RawValue {
	var b []byte
	for _, r := range utf16.Encode([]rune(s)) {
		b = binary.BigEndian.AppendUint16(b, r)
	}
	return asn1.RawValue{Tag: 30, Bytes: b} // 30: BMPString
}

// pkcs12MacKey is the RFC 7292 appendix B.2 key derivation with SHA-256 and ID 3 (MAC key).
// The MAC key is exactly one hash long, so the spec's step for longer outputs never runs.
func pkcs12MacKey(password string, salt []byte, iterations int) []byte {
	const v = 64 // SHA-256 block size
	pass := append(bmp(password).Bytes, 0, 0)
	fill := func(b []byte) []byte {
		out := make([]byte, 0, (len(b)+v-1)/v*v)
		for len(b) > 0 && len(out) < cap(out) {
			out = append(out, b[:min(len(b), cap(out)-len(out))]...)
		}
		return out
	}
	h := sha256.New()
	for range v {
		h.Write([]byte{3})
	}
	h.Write(fill(salt))
	h.Write(fill(pass))
	a := h.Sum(nil)
	for range iterations - 1 {
		s := sha256.Sum256(a)
		a = s[:]
	}
	return a
}

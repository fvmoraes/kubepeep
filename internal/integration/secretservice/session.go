// Package secretservice implements the aisettings.Vault contract over the
// freedesktop Secret Service on the session D-Bus (Linux). It uses a protected
// DH session (dh-ietf1024-sha256-aes128-cbc-pkcs7), a protected unlocked
// collection, and search attributes that carry no private data. It never
// unlocks a collection silently and never requires a desktop: a missing bus,
// service or secure collection is reported as unavailable so the core can offer
// the consented memory-only fallback. Secrets never appear in labels,
// attributes, errors or logs.
package secretservice

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"

	"golang.org/x/crypto/hkdf"
)

// dhAlgorithm is the protected session algorithm mandated by the plan.
const dhAlgorithm = "dh-ietf1024-sha256-aes128-cbc-pkcs7"

// oakleyGroup2Prime is the RFC 2409 1024-bit MODP group prime (generator 2).
var oakleyGroup2Prime, _ = new(big.Int).SetString(
	"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1"+
		"29024E088A67CC74020BBEA63B139B22514A08798E3404DD"+
		"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245"+
		"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED"+
		"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381"+
		"FFFFFFFFFFFFFFFF", 16)

var oakleyGroup2Generator = big.NewInt(2)

// dhSession holds the derived AES key for one protected Secret Service session.
type dhSession struct {
	aesKey []byte
}

// newClientDH generates the client private/public pair for the protected
// session. The public value is padded to the group size (128 bytes).
func newClientDH() (private *big.Int, public []byte, err error) {
	// private in [2, p-2]
	max := new(big.Int).Sub(oakleyGroup2Prime, big.NewInt(3))
	x, err := rand.Int(rand.Reader, max)
	if err != nil {
		return nil, nil, fmt.Errorf("secretservice: dh private: %w", err)
	}
	x.Add(x, big.NewInt(2))
	pub := new(big.Int).Exp(oakleyGroup2Generator, x, oakleyGroup2Prime)
	return x, padToGroupSize(pub.Bytes()), nil
}

// deriveSession validates the server public value and derives the 16-byte AES
// key from the shared secret via HKDF-SHA256 (empty salt/info), per the Secret
// Service specification.
func deriveSession(private *big.Int, serverPublic []byte) (*dhSession, error) {
	y := new(big.Int).SetBytes(serverPublic)
	// Reject invalid / small-subgroup public values.
	lower := big.NewInt(2)
	upper := new(big.Int).Sub(oakleyGroup2Prime, big.NewInt(2))
	if y.Cmp(lower) < 0 || y.Cmp(upper) > 0 {
		return nil, errors.New("secretservice: invalid server public value")
	}
	shared := new(big.Int).Exp(y, private, oakleyGroup2Prime)
	key := make([]byte, 16)
	reader := hkdf.New(sha256.New, padToGroupSize(shared.Bytes()), nil, nil)
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, fmt.Errorf("secretservice: derive session key: %w", err)
	}
	return &dhSession{aesKey: key}, nil
}

func padToGroupSize(b []byte) []byte {
	const size = 128 // 1024 bits
	if len(b) >= size {
		return b
	}
	padded := make([]byte, size)
	copy(padded[size-len(b):], b)
	return padded
}

// encrypt protects a secret with AES-128-CBC PKCS7 and a random IV. It returns
// (iv, ciphertext).
func (session *dhSession) encrypt(plaintext []byte) (iv, ciphertext []byte, err error) {
	block, err := aes.NewCipher(session.aesKey)
	if err != nil {
		return nil, nil, fmt.Errorf("secretservice: aes: %w", err)
	}
	iv = make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return nil, nil, fmt.Errorf("secretservice: iv: %w", err)
	}
	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ciphertext = make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)
	return iv, ciphertext, nil
}

// decrypt reverses encrypt. It never includes secret material in errors.
func (session *dhSession) decrypt(iv, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(session.aesKey)
	if err != nil {
		return nil, fmt.Errorf("secretservice: aes: %w", err)
	}
	if len(iv) != aes.BlockSize || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("secretservice: malformed encrypted secret")
	}
	plaintext := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plaintext, ciphertext)
	return pkcs7Unpad(plaintext, aes.BlockSize)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - len(data)%blockSize
	padded := make([]byte, len(data)+padLen)
	copy(padded, data)
	for i := len(data); i < len(padded); i++ {
		padded[i] = byte(padLen)
	}
	return padded
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("secretservice: invalid padding")
	}
	padLen := int(data[len(data)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(data) {
		return nil, errors.New("secretservice: invalid padding")
	}
	for _, b := range data[len(data)-padLen:] {
		if int(b) != padLen {
			return nil, errors.New("secretservice: invalid padding")
		}
	}
	return data[:len(data)-padLen], nil
}

package scrypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"
)

const (
	argonSaltLen = 16
	argonKeyLen  = 32
)

type ArgonParams struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
}

// Limit concurrent Argon2id derivations so a burst of login attempts cannot OOM a Raspberry Pi.
var argonSem = make(chan struct{}, 2)

// Precomputed dummy salt+hash parameters used to equalize timing when a user does not exist.
var dummyHash string

func InitDummyHash(params ArgonParams) {
	h, err := HashPassword("reelay-dummy-timing-shield-never-matches", params)
	if err == nil {
		dummyHash = h
	}
}

func HashPassword(password string, params ArgonParams) (string, error) {
	if len(password) == 0 {
		return "", errors.New("password cannot be empty")
	}
	if len(password) > 1024 {
		return "", errors.New("password too long")
	}
	if params.MemoryKiB < 16*1024 {
		params.MemoryKiB = 64 * 1024
	}
	if params.Time < 1 {
		params.Time = 3
	}
	if params.Threads < 1 {
		params.Threads = 2
	}

	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}

	argonSem <- struct{}{}
	key := argon2.IDKey([]byte(password), salt, params.Time, params.MemoryKiB, params.Threads, argonKeyLen)
	<-argonSem

	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Key := base64.RawStdEncoding.EncodeToString(key)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.MemoryKiB, params.Time, params.Threads, b64Salt, b64Key), nil
}

func VerifyPassword(password, encodedHash string) (bool, error) {
	if len(password) == 0 || len(password) > 1024 {
		return false, nil
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("invalid argon2id hash format")
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2id version")
	}

	var mem uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
		return false, errors.New("invalid argon2id parameters")
	}
	if mem == 0 || mem > 512*1024 || timeCost == 0 || timeCost > 20 || threads == 0 || threads > 16 {
		return false, errors.New("argon2id parameters out of bounds")
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, errors.New("invalid argon2id salt encoding")
	}
	expectedKey, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, errors.New("invalid argon2id key encoding")
	}

	argonSem <- struct{}{}
	derived := argon2.IDKey([]byte(password), salt, timeCost, mem, threads, uint32(len(expectedKey)))
	<-argonSem

	return subtle.ConstantTimeCompare(derived, expectedKey) == 1, nil
}

func DummyVerify(password string, params ArgonParams) {
	if dummyHash == "" {
		salt := make([]byte, argonSaltLen)
		argonSem <- struct{}{}
		_ = argon2.IDKey([]byte(password), salt, params.Time, params.MemoryKiB, params.Threads, argonKeyLen)
		<-argonSem
		return
	}
	_, _ = VerifyPassword(password, dummyHash)
}

func GenerateToken(numBytes int) (raw string, hashHex string, err error) {
	if numBytes < 32 {
		numBytes = 32
	}
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("csprng read: %w", err)
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	hashHex = SHA256Hex(raw)
	return raw, hashHex, nil
}

func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func IsValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func ConstantTimeHexEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func NewUUID() string {
	return uuid.NewString()
}

func IsValidUUID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == strings.ToLower(s)
}

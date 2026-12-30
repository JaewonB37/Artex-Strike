// Package protocol implements the native C2 wire format for script implants
// (PowerShell / Python): HMAC-authenticated registration plus AES-256-GCM
// envelopes for poll/result traffic.
//
// 설계 경계:
//   - 인증서 고정은 하지 않는다. 스크립트 임플란트는 보통 인증서를 제대로 검증할 수 없으므로 기밀성은 세션별 키가 제공한다.
//   - 재전송 방어: 등록은 시간 창 + nonce, 세션 트래픽은 단조 증가 seq + 시간 창을 쓴다(nonce
//     집합보다 저렴하고 스크립트 쪽 구현도 쉽다).
//   - 모든 길이에 상한이 있으며 호출자는 먼저 제한한 뒤 복호화해야 한다.
package protocol

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

const (
	// MaxClockSkew는 등록/세션 타임스탬프에 허용하는 편차다.
	MaxClockSkew = 5 * time.Minute
	// MaxBody는 호출자가 적용해야 하는 요청 본문 상한이다(평문 또는 봉투).
	MaxBody = 1 << 20
	// SessionKeyLen은 AES-256 키 길이다.
	SessionKeyLen = 32
)

var (
	ErrReplay     = errors.New("c2: replay detected")
	ErrClockSkew  = errors.New("c2: timestamp outside allowed skew")
	ErrBadAuth    = errors.New("c2: authentication failed")
	ErrBadPayload = errors.New("c2: malformed envelope")
)

// DeriveSessionKey returns the AES-256 key for one payload+session pair. The
// bootstrap secret never travels; both sides derive independently.
func DeriveSessionKey(secret []byte, listenerToken, sessionID string) ([]byte, error) {
	if len(secret) == 0 || listenerToken == "" || sessionID == "" {
		return nil, errors.New("c2: derive key: empty input")
	}
	r := hkdf.New(sha256.New, secret, []byte(listenerToken), []byte("c2-session-v1:"+sessionID))
	key := make([]byte, SessionKeyLen)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

// Sign returns hex(HMAC-SHA256(secret, body)). Used for the register request so
// the plaintext bootstrap secret is never sent.
func Sign(secret, body []byte) string {
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// VerifySign checks a hex HMAC in constant time.
func VerifySign(secret, body []byte, sig string) bool {
	got, err := hex.DecodeString(strings.TrimSpace(sig))
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

// Seal encrypts plaintext with AES-256-GCM and returns base64(nonce||ciphertext).
func Seal(key, plaintext []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(out), nil
}

// Open decrypts a value produced by Seal.
func Open(key []byte, encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, ErrBadPayload
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrBadPayload
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, ErrBadAuth
	}
	return pt, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != SessionKeyLen {
		return nil, fmt.Errorf("c2: key must be %d bytes", SessionKeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// CheckTS rejects timestamps outside MaxClockSkew.
func CheckTS(ts int64) error {
	d := time.Since(time.Unix(ts, 0))
	if d < 0 {
		d = -d
	}
	if d > MaxClockSkew {
		return ErrClockSkew
	}
	return nil
}

// ReplayGuard tracks registration nonces and per-session sequence numbers.
// It is in-memory and intentionally conservative: a process restart accepts a
// fresh window, which is acceptable for short-lived script implants.
type ReplayGuard struct {
	nonces map[string]int64 // nonce -> expires unix
	seqs   map[string]int64 // session id -> last seq
}

func NewReplayGuard() *ReplayGuard {
	return &ReplayGuard{nonces: map[string]int64{}, seqs: map[string]int64{}}
}

// UseNonce records a registration nonce until ts+skew, rejecting duplicates.
func (g *ReplayGuard) UseNonce(nonce string, ts int64) error {
	if nonce == "" {
		return ErrBadPayload
	}
	now := time.Now().Unix()
	for k, exp := range g.nonces {
		if exp < now {
			delete(g.nonces, k)
		}
	}
	if _, ok := g.nonces[nonce]; ok {
		return ErrReplay
	}
	g.nonces[nonce] = ts + int64(MaxClockSkew/time.Second)
	return nil
}

// NextSeq requires a strictly increasing sequence per session.
func (g *ReplayGuard) NextSeq(sessionID string, seq int64) error {
	if seq <= g.seqs[sessionID] {
		return ErrReplay
	}
	g.seqs[sessionID] = seq
	return nil
}

// ForgetSession drops a session's sequence cursor. Callers must keep the guard's
// external lock discipline; the native manager already serializes guard access
// with its own mutex. Without this, seqs grows for every session ever registered
// even after the session key is discarded.
func (g *ReplayGuard) ForgetSession(sessionID string) {
	delete(g.seqs, sessionID)
}

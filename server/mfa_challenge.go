package server

// 로그인 2차 요소의 불투명 챌린지 티켓(issue #34).
//
// 「반쪽 인증 JWT」를 안 씀: parseJWTClaims는 HMAC과 만료만 검사하고 authChangePassword 등의
// 경로가 verifyJWT를 직접 쓰므로 pending token이 완전한 세션과 같아진다. 티켓은 서버 메모리의
// SHA-256만 저장, 5분, 1회용, 최대 5번 시도, IP/UA/상태 epoch에 바인딩.
// loginLimit처럼 프로세스 내 상태: 재시작은 진행 중 로그인만 잃음(단일 인스턴스 배치).

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"sync"
	"time"
)

const (
	mfaChallengeTTL      = 5 * time.Minute
	mfaChallengeMaxTries = 5
	mfaChallengeMaxItems = 1024
	mfaChallengeTokenLen = 32
)

type mfaChallenge struct {
	expires  time.Time
	attempts int
	ip       string
	uaHash   string
	epoch    int64
}

type mfaChallengeStore struct {
	mu sync.Mutex
	m  map[string]*mfaChallenge
}

func newMFAChallengeStore() *mfaChallengeStore {
	return &mfaChallengeStore{m: map[string]*mfaChallenge{}}
}

func hashMFAToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func hashMFAUA(ua string) string {
	sum := sha256.Sum256([]byte(ua))
	return hex.EncodeToString(sum[:])
}

func (c *mfaChallengeStore) create(ip, ua string, epoch int64, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	buf := make([]byte, mfaChallengeTokenLen)
	if _, err := rand.Read(buf); err != nil {
		return "", false
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	key := hashMFAToken(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeLocked(now)
	if len(c.m) >= mfaChallengeMaxItems {
		// 극단 상황에서는 가장 먼저 만료되는 항목을 버려 map이 무한히 커지지 않게 함.
		var oldestKey string
		var oldest time.Time
		for k, v := range c.m {
			if oldestKey == "" || v.expires.Before(oldest) {
				oldestKey, oldest = k, v.expires
			}
		}
		delete(c.m, oldestKey)
	}
	c.m[key] = &mfaChallenge{
		expires: now.Add(mfaChallengeTTL),
		ip:      ip,
		uaHash:  hashMFAUA(ua),
		epoch:   epoch,
	}
	return token, true
}

func (c *mfaChallengeStore) get(token string, now time.Time) (mfaChallenge, bool) {
	if c == nil {
		return mfaChallenge{}, false
	}
	key := hashMFAToken(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.m[key]
	if !ok {
		return mfaChallenge{}, false
	}
	if now.After(ch.expires) {
		delete(c.m, key)
		return mfaChallenge{}, false
	}
	return *ch, true
}

func (c *mfaChallengeStore) fail(token string) (attempts int, deleted bool) {
	if c == nil {
		return mfaChallengeMaxTries, true
	}
	key := hashMFAToken(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.m[key]
	if !ok {
		return mfaChallengeMaxTries, true
	}
	ch.attempts++
	if ch.attempts >= mfaChallengeMaxTries {
		delete(c.m, key)
		return ch.attempts, true
	}
	return ch.attempts, false
}

func (c *mfaChallengeStore) delete(token string) {
	if c == nil {
		return
	}
	key := hashMFAToken(token)
	c.mu.Lock()
	delete(c.m, key)
	c.mu.Unlock()
}

func (c *mfaChallengeStore) purgeLocked(now time.Time) {
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
}

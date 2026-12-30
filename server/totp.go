package server

// TOTP 2차 요소(issue #34): 상태 머신, 키/복구 코드, QR 코드.
//
// 상태는 dataDir/mfa/totp.json에 저장(디렉터리 0700, 파일 0600, 임시 파일 + rename).
// settings 테이블은 안 씀: GET /api/settings와 진단 패키지가 그대로 가져감. 테이블도 안 만듦: 단일 인스턴스에서는
// 0600 파일과 같은 위협 모델. Docker의 유일한 영속 볼륨은 /app/data라
// dataDir에 두어야 하며 keyDir(컨테이너에서는 /app, 비영속)은 안 됨.
//
// 검증은 server/authcheck.go의 totpCode(HMAC-SHA1/6자리/30초)를 재사용하고
// QR 인코딩 의존성 github.com/boombuler/barcode만 추가.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"
)

const (
	totpVersion       = 1
	totpSecretBytes   = 20 // 160 bit
	totpPeriodSeconds = 30
	totpPendingTTL    = 10 * time.Minute
	totpRecoveryCount = 10
	totpRecoveryBytes = 16 // 128 bit
	totpIssuer        = "Pojun"
	totpAccount       = "POJUN"
)

var (
	errTOTPNoPending      = errors.New("먼저 바인딩 QR 코드를 생성하세요")
	errTOTPPendingExpired = errors.New("바인딩 QR 코드가 만료됨, 다시 생성하세요")
	errTOTPCode           = errors.New("인증 코드가 틀립니다")
)

type totpRecoveryEntry struct {
	Hash string `json:"hash"`
	Used bool   `json:"used"`
}

type totpState struct {
	Version          int                 `json:"version"`
	Enabled          bool                `json:"enabled"`
	Secret           string              `json:"secret"`
	PendingSecret    string              `json:"pending_secret"`
	PendingCreatedAt int64               `json:"pending_created_at"`
	Recovery         []totpRecoveryEntry `json:"recovery"`
	LastUsedStep     int64               `json:"last_used_step"`
	BoundAt          string              `json:"bound_at"`
	Epoch            int64               `json:"epoch"`
}

type totpSnapshot struct {
	Enabled           bool
	Epoch             int64
	RecoveryRemaining int
	BoundAt           string
}

// totpStore는 상태 파일의 읽기-수정-쓰기를 직렬화. 작업마다 디스크를 다시 읽음: 외부에서 totp.json을 삭제하면
// 즉시 적용(비상 해제/비활성에 재시작 불필요).
type totpStore struct {
	mu  sync.Mutex
	dir string
}

func newTOTPStore(dataDir string) *totpStore {
	if strings.TrimSpace(dataDir) == "" {
		return &totpStore{}
	}
	warnTOTPPerms(dataDir)
	return &totpStore{dir: dataDir}
}

// warnTOTPPerms는 keyperm 의미의 TOTP 부분(공개판에는 독립 keyperm 파일이 없음):
// TOTP 상태는 공유 씨앗과 복구 코드 해시를 담아 같은 머신의 다른 사용자가 읽으면 2차 요소를 복제할 수 있음.
// 경고만 하고 막지 않음 — 권한 조이기는 배치 측 책임.
func warnTOTPPerms(dataDir string) {
	mfaDir := filepath.Join(dataDir, "mfa")
	if fi, err := os.Stat(mfaDir); err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 != 0 {
		log.Printf("[security] MFA 상태 디렉터리 %s 권한이 %04o입니다, 0700 권장", mfaDir, fi.Mode().Perm())
	}
	totpPath := filepath.Join(mfaDir, "totp.json")
	if fi, err := os.Stat(totpPath); err == nil && !fi.IsDir() && fi.Mode().Perm()&0o077 != 0 {
		log.Printf("[security] MFA 상태 파일 %s 권한이 %04o입니다, 0600 권장(제2 요소를 복사할 수 있음)", totpPath, fi.Mode().Perm())
	}
}

func (t *totpStore) filePath() string {
	return filepath.Join(t.dir, "mfa", "totp.json")
}

func (t *totpStore) read() (totpState, error) {
	var st totpState
	if t == nil || t.dir == "" {
		return st, nil
	}
	b, err := os.ReadFile(t.filePath())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("MFA 상태 읽기: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("MFA 상태 파싱: %w", err)
	}
	return st, nil
}

func (t *totpStore) write(st totpState) error {
	if t == nil || t.dir == "" {
		return errors.New("MFA 상태 디렉터리가 설정되지 않음")
	}
	dir := filepath.Join(t.dir, "mfa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("MFA 디렉터리 생성: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	st.Version = totpVersion
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".totp-*.tmp")
	if err != nil {
		return fmt.Errorf("임시 파일 생성: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return renameRetry(tmpName, t.filePath())
}

// renameRetry는 Windows에서 백신/색인이 잠깐 점유해 rename이 실패하는 경우를 처리.
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("MFA 상태 쓰기: %w", err)
}

func (t *totpStore) snapshot() (totpSnapshot, error) {
	if t == nil {
		return totpSnapshot{}, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return totpSnapshot{}, err
	}
	return totpSnapshot{
		Enabled:           st.Enabled,
		Epoch:             st.Epoch,
		RecoveryRemaining: recoveryRemaining(st),
		BoundAt:           st.BoundAt,
	}, nil
}

// verifyCode는 6자리 코드를 검증. 적중하면 같은 잠금 안에서 last_used_step을 진행시키고 저장.
// step <= last_used_step이면 재생/동시 중복 사용으로 보고 거부. 저장 실패는 fail closed.
func (t *totpStore) verifyCode(code string, now time.Time) (remaining int, ok bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return 0, false, err
	}
	if !st.Enabled || st.Secret == "" {
		return recoveryRemaining(st), false, nil
	}
	step, matched, err := matchTOTPStep(st.Secret, code, now)
	if err != nil {
		return 0, false, err
	}
	if !matched || step <= st.LastUsedStep {
		return recoveryRemaining(st), false, nil
	}
	st.LastUsedStep = step
	st.Epoch++
	if err := t.write(st); err != nil {
		return 0, false, err
	}
	return recoveryRemaining(st), true, nil
}

// verifyRecovery는 복구 코드를 1회 소비. 안 쓴 항목 전체를 상수 시간 비교하며 일찍 반환 안 함.
func (t *totpStore) verifyRecovery(code string) (remaining int, ok bool, err error) {
	canonical := canonicalRecoveryCode(code)
	if canonical == "" {
		return 0, false, nil
	}
	sum := sha256.Sum256([]byte(canonical))
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return 0, false, err
	}
	if !st.Enabled {
		return recoveryRemaining(st), false, nil
	}
	found := -1
	for i := range st.Recovery {
		if st.Recovery[i].Used {
			continue
		}
		hash, decErr := hex.DecodeString(st.Recovery[i].Hash)
		if decErr != nil {
			continue
		}
		if subtle.ConstantTimeCompare(hash, sum[:]) == 1 && found < 0 {
			found = i
		}
	}
	if found < 0 {
		return recoveryRemaining(st), false, nil
	}
	st.Recovery[found].Used = true
	st.Epoch++
	if err := t.write(st); err != nil {
		return 0, false, err
	}
	return recoveryRemaining(st), true, nil
}

func (t *totpStore) setPending(secret string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return err
	}
	st.PendingSecret = secret
	st.PendingCreatedAt = now.Unix()
	st.Epoch++
	return t.write(st)
}

// enable은 확인 대기 키를 정식 전환하고 한 번만 보여주는 복구 코드 평문을 반환.
// 바인딩 확인은 로그인과 같은 ±1 창을 쓰고 적중 step을 last_used_step에 기록: 아니면 같은 코드를
// 90초 창 안에 훔쳐본 뒤 첫 로그인에 바로 쓸 수 있음.
func (t *totpStore) enable(code string, now time.Time) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return nil, err
	}
	if st.PendingSecret == "" || st.PendingCreatedAt <= 0 {
		return nil, errTOTPNoPending
	}
	if now.Sub(time.Unix(st.PendingCreatedAt, 0)) > totpPendingTTL {
		return nil, errTOTPPendingExpired
	}
	step, matched, err := matchTOTPStep(st.PendingSecret, code, now)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, errTOTPCode
	}
	codes, entries, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	st.Enabled = true
	st.Secret = st.PendingSecret
	st.PendingSecret = ""
	st.PendingCreatedAt = 0
	st.Recovery = entries
	st.LastUsedStep = step
	st.BoundAt = now.Format(time.RFC3339)
	st.Epoch++
	if err := t.write(st); err != nil {
		return nil, err
	}
	return codes, nil
}

func (t *totpStore) disable() error {
	if t == nil || t.dir == "" {
		return errors.New("MFA 상태 디렉터리가 설정되지 않음")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	err := os.Remove(t.filePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (t *totpStore) regenerateRecovery(now time.Time) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return nil, err
	}
	if !st.Enabled {
		return nil, errors.New("TOTP가 활성화되지 않았습니다")
	}
	codes, entries, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	st.Recovery = entries
	st.Epoch++
	if err := t.write(st); err != nil {
		return nil, err
	}
	return codes, nil
}

func recoveryRemaining(st totpState) int {
	n := 0
	for _, entry := range st.Recovery {
		if !entry.Used {
			n++
		}
	}
	return n
}

func newRecoveryCodes() ([]string, []totpRecoveryEntry, error) {
	plain := make([]string, 0, totpRecoveryCount)
	entries := make([]totpRecoveryEntry, 0, totpRecoveryCount)
	for i := 0; i < totpRecoveryCount; i++ {
		buf := make([]byte, totpRecoveryBytes)
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		code := strings.ToUpper(hex.EncodeToString(buf))
		sum := sha256.Sum256([]byte(code))
		plain = append(plain, formatRecoveryCode(code))
		entries = append(entries, totpRecoveryEntry{Hash: hex.EncodeToString(sum[:])})
	}
	return plain, entries, nil
}

func formatRecoveryCode(code string) string {
	parts := make([]string, 0, len(code)/4)
	for i := 0; i < len(code); i += 4 {
		end := i + 4
		if end > len(code) {
			end = len(code)
		}
		parts = append(parts, code[i:end])
	}
	return strings.Join(parts, "-")
}

func canonicalRecoveryCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(code)) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func generateTOTPSecret() (string, error) {
	buf := make([]byte, totpSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

func otpauthURI(secret string) string {
	label := totpIssuer + ":" + totpAccount
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", totpIssuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	u := url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + label, RawQuery: q.Encode()}
	return u.String()
}

func qrPNGDataURL(text string) (string, error) {
	code, err := qr.Encode(text, qr.M, qr.Auto)
	if err != nil {
		return "", err
	}
	code, err = barcode.Scale(code, 256, 256)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, code); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// matchTOTPStep은 적중한 시간 step을 반환. 후보 step(현재, 이전, 다음)을 모두 비교해야
// 응답 시간으로 어느 것이 적중했는지 새지 않음.
func matchTOTPStep(secret, submitted string, now time.Time) (int64, bool, error) {
	if len(submitted) != 6 || !allDigits(submitted) {
		return 0, false, nil
	}
	base := now.Unix() / totpPeriodSeconds
	found := int64(-1)
	for _, d := range []int64{0, -1, 1} {
		step := base + d
		code, err := totpCode(secret, time.Unix(step*totpPeriodSeconds, 0))
		if err != nil {
			return 0, false, err
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(submitted)) == 1 && found < 0 {
			found = step
		}
	}
	return found, found >= 0, nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// logMFAAudit은 이벤트/결과/IP/남은 횟수만 기록하며 secret, otpauth URI,
// QR 코드, 사용자가 낸 코드는 절대 기록 안 함.
func logMFAAudit(event, ip, detail string) {
	if detail == "" {
		log.Printf("[mfa] %s ip=%s", event, ip)
		return
	}
	log.Printf("[mfa] %s ip=%s %s", event, ip, detail)
}

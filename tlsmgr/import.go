package tlsmgr

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
	"time"
)

const maxImportBytes = 1 << 20 // 1 MiB per file

// Import validates and stores an unencrypted PEM certificate chain + key.
func (m *Manager) Import(certPEM, keyPEM []byte) (CertInfo, error) {
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return CertInfo{}, fmt.Errorf("인증서와 개인 키 모두 비어 있을 수 없습니다")
	}
	if len(certPEM) > maxImportBytes || len(keyPEM) > maxImportBytes {
		return CertInfo{}, fmt.Errorf("인증서 또는 개인 키가 1 MiB 상한을 초과함")
	}
	if block, _ := pem.Decode(keyPEM); block == nil {
		return CertInfo{}, fmt.Errorf("개인 키가 PEM 형식이 아닙니다")
	} else if strings.Contains(strings.ToUpper(block.Type), "ENCRYPTED") {
		return CertInfo{}, fmt.Errorf("암호화된 개인 키는 지원하지 않음, 암호화되지 않은 PEM 개인 키를 업로드하세요")
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return CertInfo{}, fmt.Errorf("인증서와 개인 키가 맞지 않거나 형식 오류: %w", err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return CertInfo{}, fmt.Errorf("인증서 파싱: %w", err)
	}
	now := time.Now()
	if leaf.NotAfter.Before(now) {
		return CertInfo{}, fmt.Errorf("인증서가 만료됨(NotAfter=%s)", leaf.NotAfter.Format(time.RFC3339))
	}
	if leaf.NotBefore.After(now.Add(5 * time.Minute)) {
		return CertInfo{}, fmt.Errorf("인증서가 아직 유효하지 않음(NotBefore=%s), 시스템 시간을 확인하세요", leaf.NotBefore.Format(time.RFC3339))
	}
	// 흔한 오입력: CA/루트 인증서를 사이트 인증서로 가져옴. 브라우저는 리프 인증서만 받으며
	// 이런 “가져오기 성공”은 현장에서 “인증서가 적용 안 됨”으로 나타남.
	if leaf.IsCA {
		return CertInfo{}, fmt.Errorf("이것은 CA 인증서임(IsCA=true), 사이트 리프 인증서를 가져오세요(중간 인증서 포함 fullchain도 가능)")
	}
	if len(leaf.ExtKeyUsage) > 0 {
		serverAuth := false
		for _, u := range leaf.ExtKeyUsage {
			if u == x509.ExtKeyUsageServerAuth || u == x509.ExtKeyUsageAny {
				serverAuth = true
				break
			}
		}
		if !serverAuth {
			return CertInfo{}, fmt.Errorf("인증서 용도에 TLS 서버 인증(ExtKeyUsage)이 없어 HTTPS 리스닝에 쓸 수 없음")
		}
	}
	// 리프만 주고 중간 인증서 누락: 하드 오류는 아님(자체 CA의 클라이언트가 루트를 신뢰하면 허용),
	// 단 상태에 흔적을 남겨야 함. 아니면 사용자는 브라우저의 “첫 인증서를 확인할 수 없음”만 본다.
	missingIntermediate := len(cert.Certificate) == 1 && leaf.Issuer.String() != leaf.Subject.String()
	cert.Leaf = leaf
	info, err := m.installPair(certPEM, keyPEM, "import")
	if err != nil {
		return CertInfo{}, err
	}
	if missingIntermediate {
		m.setLastErr("가져온 인증서에 리프만 있고 중간 인증서가 없음; 브라우저가 「첫 인증서를 검증할 수 없음」이라고 하면 중간 인증서를 포함한 전체 체인을 붙여 넣으세요")
	}
	return info, nil
}

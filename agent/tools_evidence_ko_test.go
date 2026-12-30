package agent

import "testing"

func evidenceOK(r EvidenceReview, id string) bool {
	for _, c := range r.Checks {
		if c.ID == id {
			return c.OK
		}
	}
	return false
}

// 한국어로 쓴 증거도 중국어/영어 증거와 같은 기준으로 인식해야 한다.
func TestReviewEvidenceRecognizesKorean(t *testing.T) {
	ev := `대상: https://t.example/api/orders/2
신원: 일반 사용자 A (계정 qa1)
GET /api/orders/2 HTTP/1.1
HTTP/1.1 200 OK
재현 단계
1. A로 로그인해 B의 주문을 조회
수평 권한 우회: 총 25건, 필드: 휴대폰, 이메일, 주소. 샘플 마스킹 없음`
	r := ReviewEvidence("high", "未授权访问", ev)
	for _, id := range []string{"identity", "reproduction", "target", "impact", "data_volume", "permission", "no_mask"} {
		if !evidenceOK(r, id) {
			t.Errorf("한국어 증거에서 %s 항목을 인식하지 못함: missing=%v", id, r.Missing)
		}
	}
	if !r.SRCReady {
		t.Errorf("완전한 한국어 증거가 SRC-ready가 아님: score=%d missing=%v", r.Score, r.Missing)
	}
}

func TestReviewEvidenceKoreanMaskAndWeakEvidence(t *testing.T) {
	for _, ev := range []string{"휴대폰 번호는 마스킹 처리됨", "비식별화된 샘플", "phone: 138****0000"} {
		if evidenceOK(ReviewEvidence("high", "信息泄露", ev), "no_mask") {
			t.Errorf("마스킹된 증거를 놓침: %q", ev)
		}
	}
	// 버전 일치와 수정 권고만으로는 영향 증명이 되지 않는다.
	if evidenceOK(ReviewEvidence("high", "已知漏洞", "버전 일치, 수정 권고: 업그레이드"), "impact") {
		t.Error("버전 일치만으로 impact가 통과함")
	}
}

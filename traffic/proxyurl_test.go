package traffic

import "testing"

// 일괄 가져오기의 진입점은 ValidateProxyURL이다: url.Parse는 「坏行这不是地址」처럼 공백이 없는
// 쓰레기 문자열에 거의 오류를 내지 않으므로(path로 취급) 깨진 문자가 정상 프록시로 들어온다.
// 여기서는 이 방어선을 점검한다.
func TestValidateProxyURLRejectsGarbage(t *testing.T) {
	bad := []string{
		"http://坏行这不是地址",
		"http://has space",
		"not-a-url",
		"ftp://1.2.3.4:21",
		"http://",
		"http://1.2.3.4:abc",
	}
	for _, raw := range bad {
		if _, err := ValidateProxyURL(raw); err == nil {
			t.Errorf("ValidateProxyURL(%q) 应报错", raw)
		}
	}
	good := []string{
		"http://1.2.3.4:8080",
		"https://proxy.example.com:3128",
		"socks5://user:pass@5.6.7.8:1080",
		"http://a:1", // 단일 레이블 호스트명: 내부망에서 흔하므로 오탐으로 막으면 안 된다
		"http://[::1]:8080",
	}
	for _, raw := range good {
		if _, err := ValidateProxyURL(raw); err != nil {
			t.Errorf("ValidateProxyURL(%q) 不该报错: %v", raw, err)
		}
	}
}

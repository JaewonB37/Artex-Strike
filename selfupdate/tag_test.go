package selfupdate

import "testing"

// 버전 번호 두 표기(v 유무)는 서로 바뀌어야 함 — Release tag는 v0.3.23,
// 바이너리에 주입한 버전은 0.3.23이고 도우미가 뒤것으로 조회하면 404.
func TestAlternateTag(t *testing.T) {
	cases := map[string]string{
		"v0.3.23": "0.3.23",
		"0.3.23":  "v0.3.23",
		"v1.0.0":  "1.0.0",
		"1.0.0":   "v1.0.0",
	}
	for in, want := range cases {
		if got := alternateTag(in); got != want {
			t.Errorf("alternateTag(%q)=%q，期望 %q", in, got, want)
		}
	}
}

// ValidVersionTag는 hostd /self-upgrade의 유일한 입력 검증이며 꼼수를 막아야 함.
func TestValidVersionTag(t *testing.T) {
	ok := []string{"0.3.23", "v0.3.23", "1.0.0"}
	for _, s := range ok {
		if !ValidVersionTag(s) {
			t.Errorf("%q 应被接受", s)
		}
	}
	bad := []string{"", "latest", "0.3", "0.3.23.4", "../etc/passwd", "0.3.23;id", "v0.3.23\n"}
	for _, s := range bad {
		if ValidVersionTag(s) {
			t.Errorf("%q 应被拒绝", s)
		}
	}
}

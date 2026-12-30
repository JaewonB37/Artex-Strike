package server

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// 공개판 webui 아키텍처(webuiHandler + withPrefix)에서의 센티널 치환 회귀:
// 문서와 자산 두 서비스 경로 모두 치환을 수행해야 하며, 센티널이 없는 콘텐츠는 그대로 반환한다.
func TestWebuiHandlerPrefix(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":        {Data: []byte(`<script src="/__PJ_BASE__/_next/app.js"></script>`)},
		"plain.html":        {Data: []byte(`<p>no sentinel</p>`)},
		"_next/app.js":      {Data: []byte(`fetch("/__PJ_BASE__/api/x")`)},
		"_next/static/x.js": {Data: []byte(`const base="/__PJ_BASE__";`)},
		"blob.bin":          {Data: []byte{0x00, 0x01, 0x02}},
	}
	h := newWebuiHandler(fsys)
	h.prefixFn = func() string { return "/p-test" }

	// 문서 경로: 센티널을 현재 접두사로 치환한다.
	b := h.withPrefix(h.docs["index.html"])
	got := string(b)
	if strings.Contains(got, webBaseSentinel) || !strings.Contains(got, "/p-test/_next/app.js") {
		t.Fatalf("HTML 哨兵替换失败：%s", got)
	}

	// 센티널 없는 문서: 그대로 반환한다.
	if got := string(h.withPrefix([]byte(`<p>no sentinel</p>`))); got != `<p>no sentinel</p>` {
		t.Fatalf("无哨兵文本应原样返回：%s", got)
	}

	// 자산 경로: JS 안의 센티널도 똑같이 치환한다(serveAsset이 읽은 뒤 같은 withPrefix를 거친다).
	asset, err := fs.ReadFile(fsys, "_next/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(h.withPrefix(asset)); strings.Contains(got, webBaseSentinel) || !strings.Contains(got, `fetch("/p-test/api/x")`) {
		t.Fatalf("JS 哨兵替换失败：%s", got)
	}

	// 바이너리 콘텐츠는 잘못 수정되지 않는다(센티널이 없을 때 원형 유지).
	bin := []byte{0x00, 0x01, 0x02}
	if got := h.withPrefix(bin); string(got) != string(bin) {
		t.Fatalf("二进制内容被破坏：%v", got)
	}

	// 접두사 비활성화: 빈 문자열로 치환되어 리소스가 루트 경로로 돌아간다.
	h.prefixFn = func() string { return "" }
	if got := string(h.withPrefix([]byte(`const base="/__PJ_BASE__";`))); strings.Contains(got, webBaseSentinel) || got != `const base="";` {
		t.Fatalf("关闭前缀替换错误：%q", got)
	}
}

func TestApplyBasePrefixMissingSentinel(t *testing.T) {
	// 센티널이 없을 때 applyBasePrefix는 같은 콘텐츠(바이너리 포함)를 그대로 반환해야 한다.
	in := []byte{0x00, 0x01, 0x02, 0xff}
	if got := applyBasePrefix(in, "/p"); string(got) != string(in) {
		t.Fatalf("无哨兵内容被改动：%v", got)
	}
}

// 접두사를 끌 때 이스케이프 형태의 접두사 슬래시는 basePath에 속하므로 통째로 삭제해야 한다;
// 그렇지 않으면 고립된 백슬래시나 프로토콜 상대 경로가 남는다. 비어 있지 않은 접두사는 기존 범용 2패스 치환을 탄다.
func TestApplyBasePrefixEscapedForms(t *testing.T) {
	bs := `\`
	escapedU := bs + "u002f"
	sent := "__PJ_BASE__"
	cases := []struct{ name, in, want string }{
		{"double-backslash", `regexp:"^` + bs + bs + `/` + sent + `(?:\` + bs + `/(_next`, `regexp:"^(?:\` + bs + `/(_next`},
		{"single-backslash", `"` + bs + `/` + sent + `/_next"`, `"/_next"`},
		{"unicode-escape", `"` + escapedU + sent + `/_next"`, `"/_next"`},
	}
	for _, tc := range cases {
		if got := string(applyBasePrefix([]byte(tc.in), "")); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	in := `regexp:"^` + bs + bs + `/` + sent + `(?:\` + bs + `/(_next`
	want := `regexp:"^` + bs + bs + `/p-x(?:\` + bs + `/(_next`
	if got := string(applyBasePrefix([]byte(in), "/p-x")); got != want {
		t.Fatalf("prefix: got %q want %q", got, want)
	}
}
